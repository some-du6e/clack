package composer

import (
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// Karim posted "test", edited it and attached an image; Save showed
// "test (edited)" and dropped the image (karim-1113c). Slack's edit
// composer (cjbg) takes files: onFilesSelected → messageEditUploadNewFiles
// uploads them at once (attachUploadToMessage), and Save
// (prepareAndSaveEditMessage → saveMessageEditWithFiles) waits for the
// uploads, then commitMessageEdit sends chat.update with file_ids: the
// files the message had, then the new ones (getFormData joins them with
// commas). An edit whose files didn't change sends no file_ids.
func TestEditAttachesFiles(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	var mu sync.Mutex
	var updates []url.Values
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		if method != "chat.update" {
			return nil, false
		}
		mu.Lock()
		updates = append(updates, form)
		mu.Unlock()
		return map[string]any{"ok": true, "channel": form.Get("channel"), "ts": form.Get("ts")}, true
	})
	t.Cleanup(func() { fs.SetHook(nil) })
	app := core.New(slack.New(fs.Creds()), store.New(""))
	app.ServeOffline()
	stubTyping(t)
	h := &slickHost{app: app, th: theme.New(false)}
	ch := fs.ChannelIDs()[2]

	ops := new(op.Ops)
	frame := func(c *Composer) {
		ops.Reset()
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(900, 600)}, Now: time.Now()}
		slackc.Frame(gtx)
		c.Layout(gtx)
	}
	update := func(n int) url.Values {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			if len(updates) >= n {
				u := updates[n-1]
				mu.Unlock()
				return u
			}
			mu.Unlock()
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("no chat.update #%d (uploads %d)", n, fs.CallCount("files.getUploadURL"))
		return nil
	}
	msg := func(ts string, files ...string) core.Message {
		m := core.Message{Channel: ch, TS: ts, User: app.Self().ID, Text: "test"}
		m.Doc.Blocks = []richtext.Block{{Kind: richtext.Paragraph, Spans: []richtext.Span{{Kind: richtext.Text, Text: "test"}}}}
		for _, id := range files {
			m.Doc.Blocks = append(m.Doc.Blocks, richtext.Block{Kind: richtext.FileBlock, File: &richtext.File{ID: id, Name: id + ".png"}})
		}
		return m
	}

	// "test" with no file: attach an image in the edit, Save
	c := NewEdit(h, msg("1762700000.000100"), func() {})
	t.Cleanup(c.Close)
	frame(c)
	if !c.TakesEditFiles() {
		t.Fatal("the edit composer refuses files (disable_file_attach_after_send is unset)")
	}
	c.att.Add("image.png", imgSynthPNG(t, 120, 80))
	frame(c)
	c.submit()
	if !c.Done() {
		t.Error("the edit composer stayed open after Save")
	}
	u := update(1)
	if fs.CallCount("files.getUploadURL") != 1 {
		t.Errorf("%d uploads, want the one eager upload", fs.CallCount("files.getUploadURL"))
	}
	ids := u.Get("file_ids")
	if ids == "" || strings.Contains(ids, ",") || !strings.HasPrefix(ids, "F") {
		t.Errorf("file_ids %q, want the new file's id", ids)
	}
	if u.Get("skip_dlp_user_warning") != "false" || u.Get("channel") != ch || u.Get("ts") != "1762700000.000100" {
		t.Errorf("chat.update %v", u)
	}
	var blocks []map[string]any
	if err := json.Unmarshal([]byte(u.Get("blocks")), &blocks); err != nil || len(blocks) == 0 || !strings.Contains(u.Get("blocks"), `"test"`) {
		t.Errorf("blocks %s (%v), want the message's rich_text", u.Get("blocks"), err)
	}

	// a message that already has a file keeps it, first; the edit shows
	// it in its attachments row (editComposerFiles)
	c2 := NewEdit(h, msg("1762700000.000200", "F0KEEP"), func() {})
	t.Cleanup(c2.Close)
	frame(c2)
	if c2.att.Len() != 1 || c2.att.chips[0].prepared == nil || c2.att.chips[0].prepared.ID != "F0KEEP" || c2.att.chips[0].data != nil {
		t.Fatalf("the edit's attachments %d, want the message's F0KEEP as a sent file", c2.att.Len())
	}
	c2.att.Add("second.png", imgSynthPNG(t, 64, 64))
	frame(c2)
	c2.submit()
	u = update(2)
	if got := strings.Split(u.Get("file_ids"), ","); len(got) != 2 || got[0] != "F0KEEP" || got[1] == "" {
		t.Errorf("file_ids %q, want F0KEEP then the new file", u.Get("file_ids"))
	}

	// a text-only edit: saveMessageEdit, no file_ids
	c3 := NewEdit(h, msg("1762700000.000300", "F0KEEP"), func() {})
	t.Cleanup(c3.Close)
	frame(c3)
	c3.submit()
	u = update(3)
	if _, has := u["file_ids"]; has {
		t.Errorf("a text-only edit sent file_ids %q", u.Get("file_ids"))
	}

	// removing one of the message's files (onRemoveEditFile) saves the
	// rest; removing the last with text left sends an empty file_ids
	c5 := NewEdit(h, msg("1762700000.000500", "F0ONE", "F0TWO"), func() {})
	t.Cleanup(c5.Close)
	frame(c5)
	if c5.att.Len() != 2 {
		t.Fatalf("%d files in the edit, want 2", c5.att.Len())
	}
	c5.att.remove(c5.att.chips[0])
	c5.submit()
	if u = update(4); u.Get("file_ids") != "F0TWO" {
		t.Errorf("file_ids %q after removing F0ONE, want F0TWO", u.Get("file_ids"))
	}
	c6 := NewEdit(h, msg("1762700000.000600", "F0ONE"), func() {})
	t.Cleanup(c6.Close)
	frame(c6)
	c6.att.remove(c6.att.chips[0])
	c6.submit()
	if u = update(5); u.Get("file_ids") != "" {
		t.Errorf("file_ids %q after removing the only file, want empty", u.Get("file_ids"))
	} else if _, has := u["file_ids"]; !has {
		t.Error("no file_ids after removing the only file (the file would stay)")
	}

	// disable_file_attach_after_send: no + in the edit composer, and drops
	// go to the draft instead
	app.SetTeamPrefs(map[string]json.RawMessage{"disable_file_attach_after_send": json.RawMessage("true")})
	c4 := NewEdit(h, msg("1762700000.000400"), func() {})
	t.Cleanup(c4.Close)
	frame(c4)
	if c4.TakesEditFiles() {
		t.Error("the edit takes files with disable_file_attach_after_send")
	}
	if st := c4.cs; !st.NoEditFiles || c4.ui.itemVisible(crAttach) {
		t.Errorf("NoEditFiles %v, + visible %v; want no + while editing", st.NoEditFiles, c4.ui.itemVisible(crAttach))
	}
	if items := c.att.plusMenuItems(c.plusMenu()); len(items) == 0 || items[len(items)-1].Icon != "laptop" {
		t.Errorf("edit + menu %+v, want Upload from your computer", items)
	} else {
		for _, it := range items {
			if it.Icon == "text-snippet" {
				t.Error("the edit + menu has Text snippet (Slack's has none while editing)")
			}
		}
	}
}

// firstChip is the composer's first attached file once its eager upload
// has its Slack id.
func firstChip(t *testing.T, c *Composer) *attChip {
	t.Helper()
	var ch *attChip
	waitUntil(t, "the attached image's upload", func() bool {
		c.att.mu.Lock()
		defer c.att.mu.Unlock()
		if len(c.att.chips) == 0 || c.att.chips[0].prepared == nil {
			return false
		}
		ch = c.att.chips[0]
		return true
	})
	return ch
}

// layEditFile lays the open Edit file dialog out once (its body reads
// the fields).
func layEditFile(d *editFileDialog) {
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1200, 800))}
	d.m.Layout(gtx)
}

// The pending viewer (W9QH, isPendingView) and EditFileDialog (e4hN):
// the attached image opens in the viewer; Edit file details shows the
// name and the Description; Done sends editFileApi's files.edit {file,
// title, alt_txt, is_canvas_template: false} for the uploaded file; a
// name is required.
func TestEditFileDetailsLikeSlack(t *testing.T) {
	app, fs := syntheticApp(t, func(*store.Store) {})
	stubTyping(t)
	h := &ovHost{slickHost: &slickHost{app: app, th: theme.New(false)}}
	c := freshComposer(t, h)
	c.att.Add("cat.png", imgSynthPNG(t, 64, 48))
	chip := firstChip(t, c)

	c.att.openPreview(chip)
	if _, ok := h.last().(*popups.Lightbox); !ok {
		t.Fatalf("the attached image opened %T, want the pending file viewer", h.last())
	}

	d := c.att.openEditFile([]*attChip{chip}, 0, editFileOpts{entry: "media_viewer_button"})
	if d == nil || h.last() != d.m {
		t.Fatal("no Edit file details dialog")
	}
	layEditFile(d)
	if d.titles[0].Text() != chip.title || !d.init[0].image {
		t.Fatalf("fields: name %q, image %v", d.titles[0].Text(), d.init[0].image)
	}
	d.titles[0].SetText("")
	if d.valid() {
		t.Error("an empty name passed validation (EditFileDialogTitle is required)")
	}
	d.titles[0].SetText("a cat.png")
	d.alts[0].SetText("A grey cat asleep on a keyboard")
	if !d.valid() || !d.submit() {
		t.Fatal("Done didn't submit")
	}
	waitUntil(t, "files.edit", func() bool { return len(fs.called("files.edit")) == 1 })
	e := fs.called("files.edit")[0]
	if e.Get("file") != chip.prepared.ID || e.Get("title") != "a cat.png" || e.Get("alt_txt") != "A grey cat asleep on a keyboard" || e.Get("is_canvas_template") != "false" {
		t.Errorf("files.edit %v", e)
	}
	c.att.mu.Lock()
	title, alt := chip.title, chip.alt
	c.att.mu.Unlock()
	if title != "a cat.png" || alt != "A grey cat asleep on a keyboard" {
		t.Errorf("chip now %q / %q", title, alt)
	}
}

// maybeOpenEditFileDialogForImages (6Lt3): with alt text reminders on, a
// send with an image lacking alt text opens "Edit alt text" with "Send";
// submitting it saves the alt text and sends the message.
func TestAltTextSpeedBumpLikeSlack(t *testing.T) {
	app, fs := syntheticApp(t, func(*store.Store) {})
	app.SetTeamPrefs(map[string]json.RawMessage{"alt_text_reminders": json.RawMessage("true")})
	stubTyping(t)
	h := &ovHost{slickHost: &slickHost{app: app, th: theme.New(false)}}
	c := freshComposer(t, h)
	c.att.Add("dog.png", imgSynthPNG(t, 40, 40))
	firstChip(t, c)
	d0 := NewDoc()
	d0.Insert(0, "look", Attr{})
	c.ed.SetDoc(d0)

	c.submit()
	d := lastEditFile
	if d == nil || h.last() != d.m || !d.opts.altOnly || d.opts.submitLabel != "Send" || d.opts.entry != "alt_text_speedbump" {
		t.Fatalf("speed bump %+v", d)
	}
	if c.att.Len() != 1 || len(fs.called("files.share")) != 0 || c.ed.Doc().Text() != "look" {
		t.Fatal("the message went before the alt text")
	}
	layEditFile(d)
	d.alts[0].SetText("A dog")
	if !d.submit() {
		t.Fatal("Send didn't submit")
	}
	waitUntil(t, "the share after the speed bump", func() bool { return len(fs.called("files.share")) == 1 })
	if c.att.Len() != 0 {
		t.Error("the image stayed in the composer")
	}

	// alt text there now: no speed bump the next time
	c.att.Add("dog2.png", imgSynthPNG(t, 40, 40))
	chip := firstChip(t, c)
	c.att.setDetails(chip, "dog2.png", "Another dog", true)
	c.ed.SetDoc(d0.Clone())
	before := lastEditFile
	c.submit()
	if lastEditFile != before {
		t.Error("the speed bump opened for an image with alt text")
	}
}

// What an edit keeps, and when /s may edit, as Slack's saveMessageEdit
// (boot-shared IHC0) and getLastEditableMessage (qszY W4) decide:
//
//   - the saved blocks are the edit's rich text, then the message's other
//     blocks (shouldPreserveBlockForEdit, qIlP: type !== rich_text): a
//     header, divider, section, context or image block survives /s and
//     an edit in the inline editor;
//   - the edit is in the store before chat.update (editMessage, wVuW
//     u_), so a second /s right after the first sees it; a failed save
//     puts the message back;
//   - during a slow connect's catch-up the window doesn't reach the end
//     (dTxY tp is empty until reachedEnd): "Message not found", the
//     command goes back in the composer.

// ekOthers are a message's non-rich_text blocks, one of each kind.
const ekOthers = `{"type":"header","block_id":"h1","text":{"type":"plain_text","text":"Plan"}},` +
	`{"type":"divider","block_id":"d1"},` +
	`{"type":"section","block_id":"s1","text":{"type":"mrkdwn","text":"*notes*"}},` +
	`{"type":"context","block_id":"c1","elements":[{"type":"mrkdwn","text":"from CI"}]},` +
	`{"type":"image","block_id":"i1","image_url":"https://example.com/a.png","alt_text":"chart"}`

func ekBlocks(text string) json.RawMessage {
	b, _ := json.Marshal(text)
	return json.RawMessage(`[{"type":"header","block_id":"h0","text":{"type":"plain_text","text":"Plan"}},` +
		`{"type":"rich_text","block_id":"r1","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":` + string(b) + `}]}]},` +
		ekOthers + `]`)
}

// ekTypes is the block types (and the header's text) chat.update sent.
func ekTypes(t *testing.T, u url.Values) string {
	t.Helper()
	var bs []struct {
		Type string `json:"type"`
		Text *struct {
			Text string `json:"text"`
		} `json:"text"`
	}
	if err := json.Unmarshal([]byte(u.Get("blocks")), &bs); err != nil {
		t.Fatalf("chat.update blocks %s: %v", u.Get("blocks"), err)
	}
	var out []string
	for _, b := range bs {
		s := b.Type
		if b.Type == "header" && b.Text != nil {
			s += ":" + b.Text.Text
		}
		out = append(out, s)
	}
	return strings.Join(out, ",")
}

// the saved order: the new rich text, then every other block in the
// message's order
const ekWantTypes = "rich_text,header:Plan,header:Plan,divider,section,context,image"

type ekEnv struct {
	t   *testing.T
	app *core.App
	fs  *fakeSlack
	c   *Composer
}

func newEKEnv(t *testing.T, seed func(*store.Store), root string) *ekEnv {
	t.Helper()
	app, fs := syntheticApp(t, seed)
	// Karim's group (core/testdata/account_experiments.json): canEditMessage
	// takes a message with blocks other than rich_text and context
	app.SetExperimentGroup("portable_content_composer", "treatment")
	stubTyping(t)
	h := &slickHost{app: app, th: theme.New(false)}
	c := New(h, tChGen, root)
	t.Cleanup(c.Close)
	return &ekEnv{t: t, app: app, fs: fs, c: c}
}

func (e *ekEnv) submit(s string) {
	d := NewDoc()
	d.Insert(0, s, Attr{})
	e.c.ed.SetDoc(d)
	e.c.submit()
}

// updates waits up to wait for n chat.update calls and returns them all.
func (e *ekEnv) updates(n int, wait time.Duration) []url.Values {
	deadline := time.Now().Add(wait)
	for {
		runRestores()
		ups := e.fs.called("chat.update")
		if len(ups) >= n || time.Now().After(deadline) {
			return ups
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func ekSeed(s *store.Store) {
	s.SetLatest(tChGen, []slack.Message{elMsg(elOwnTS, tSelf, "Plan ship it of", ekBlocks("ship it of"))}, false)
}

func TestEditKeeps(t *testing.T) {
	t.Run("EditLastKeepsOtherBlocks", subEditLastKeepsOtherBlocks)
	t.Run("EditKeepsOtherBlocks", subEditKeepsOtherBlocks)
	t.Run("EditLastTwiceInARow", subEditLastTwiceInARow)
	t.Run("EditLastWaitsForCatchUp", subEditLastWaitsForCatchUp)
	t.Run("EditLastFailedSaveRollsBack", subEditLastFailedSaveRollsBack)
}

// /s keeps the message's header, divider, section, context and image
// blocks after the edited rich text.
func subEditLastKeepsOtherBlocks(t *testing.T) {
	e := newEKEnv(t, ekSeed, "")
	e.submit("/s/of/off")
	ups := e.updates(1, 5*time.Second)
	if len(ups) != 1 {
		t.Fatalf("%d chat.update calls, want 1", len(ups))
	}
	if got := ekTypes(t, ups[0]); got != ekWantTypes {
		t.Fatalf("chat.update blocks %s, want %s", got, ekWantTypes)
	}
	if !strings.Contains(ups[0].Get("blocks"), `"ship it off"`) {
		t.Errorf("chat.update blocks %s lack the edited text", ups[0].Get("blocks"))
	}
}

// The inline editor (Up, Edit message) saves the same way: its edit of
// the rich text, then the message's other blocks.
func subEditKeepsOtherBlocks(t *testing.T) {
	app, fs := syntheticApp(t, ekSeed)
	stubTyping(t)
	h := &slickHost{app: app, th: theme.New(false)}
	m := core.Message{Channel: tChGen, TS: elOwnTS, User: tSelf, Text: "Plan ship it of", Blocks: ekBlocks("ship it of")}
	c := NewEdit(h, m, func() {})
	t.Cleanup(c.Close)
	d := c.ed.Doc()
	d.Insert(d.Len(), " today", Attr{})
	c.ed.Touch()
	c.submit()
	deadline := time.Now().Add(5 * time.Second)
	var ups []url.Values
	for time.Now().Before(deadline) {
		runRestores()
		if ups = fs.called("chat.update"); len(ups) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(ups) != 1 {
		t.Fatalf("%d chat.update calls, want 1", len(ups))
	}
	if got := ekTypes(t, ups[0]); got != ekWantTypes {
		t.Fatalf("chat.update blocks %s, want %s", got, ekWantTypes)
	}
	if !strings.Contains(ups[0].Get("blocks"), "ship it of today") {
		t.Errorf("chat.update blocks %s lack the edit", ups[0].Get("blocks"))
	}
}

// Two /s in a row: the second sees the first's edit (editMessage put it
// in the store), so it edits the edited text.
func subEditLastTwiceInARow(t *testing.T) {
	e := newEKEnv(t, ekSeed, "")
	e.submit("/s/of/off")
	if ups := e.updates(1, 5*time.Second); len(ups) != 1 {
		t.Fatalf("first /s: %d chat.update calls", len(ups))
	}
	e.submit("/s/off/on")
	ups := e.updates(2, 5*time.Second)
	if len(ups) != 2 {
		t.Fatalf("second /s: %d chat.update calls in all, want 2 (it didn't see the first edit)", len(ups))
	}
	if !strings.Contains(ups[1].Get("blocks"), `"ship it on"`) {
		t.Errorf("second chat.update blocks %s, want the text ship it on", ups[1].Get("blocks"))
	}
}

// During a slow connect's catch-up the channel's window and the thread's
// newest slice don't reach the end: nothing is edited and the command
// goes back in the composer.
func subEditLastWaitsForCatchUp(t *testing.T) {
	for _, root := range []string{"", elRootTS} {
		e := newEKEnv(t, func(s *store.Store) {
			ekSeed(s)
			r := elMsg(elRootTS, "UALICE", "a question", elBlocks(elText("a question")))
			r.ThreadTS, r.ReplyCount = elRootTS, 1
			reply := elMsg(elReplyTS, tSelf, "is it of", elBlocks(elText("is it of")))
			reply.ThreadTS = elRootTS
			s.SetThread(tChGen, elRootTS, []slack.Message{r, reply})
			s.ResetReachedEnd(nil)
		}, root)
		e.submit("/s/of/off")
		if ups := e.updates(1, 600*time.Millisecond); len(ups) != 0 {
			t.Errorf("root %q: %d chat.update calls during the catch-up", root, len(ups))
		}
		if got := e.c.ed.Doc().Text(); got != "/s/of/off" {
			t.Errorf("root %q: composer holds %q, want the command back", root, got)
		}
	}
}

// A save the server refuses puts the message back in the store as it was
// and the command back in the composer.
func subEditLastFailedSaveRollsBack(t *testing.T) {
	e := newEKEnv(t, ekSeed, "")
	e.fs.mu.Lock()
	e.fs.reply = map[string]any{"chat.update": map[string]any{"ok": false, "error": "cant_update_message"}}
	e.fs.mu.Unlock()
	e.submit("/s/of/off")
	if ups := e.updates(1, 5*time.Second); len(ups) != 1 {
		t.Fatalf("%d chat.update calls, want 1", len(ups))
	}
	deadline := time.Now().Add(5 * time.Second)
	for e.c.ed.Doc().Text() != "/s/of/off" && time.Now().Before(deadline) {
		runRestores()
		time.Sleep(10 * time.Millisecond)
	}
	if got := e.c.ed.Doc().Text(); got != "/s/of/off" {
		t.Errorf("composer holds %q, want the command back", got)
	}
	m, ok := e.app.S.Find(tChGen, elOwnTS)
	if !ok || string(m.Blocks) != string(ekBlocks("ship it of")) {
		t.Errorf("the store's message after the failed save: %s", m.Blocks)
	}
}

// The edit composer loads a message the way Slack's does
// (getDeltaForMessageObject → convertBlocksToDelta, docForMessage), so an
// unchanged edit saves the blocks it started from. Karim, 2026-11-12: a
// message_mention (a message permalink, with its unfurl) came up as the
// plain label "clod in #clack" glued to the next word, and saving would
// have dropped the link and its unfurl. Synthetic workspace only.

const (
	erPermalink = "https://hackclub.slack.com/archives/C0GENERAL/p1700000050000100"
	erLinkedTS  = "1700000050.000100"
)

// erSlugEl is a message_mention as Slack's composer writes it
// (createSlugChunkFromOp: text is the url).
const erSlugEl = `{"type":"message_mention","message_ts":"` + erLinkedTS + `","channel_id":"C0GENERAL","text":"` + erPermalink +
	`","url":"` + erPermalink + `","author_id":"UALICE"}`

// erUnfurl is the message unfurl that rides along with a permalink.
const erUnfurl = `[{"id":1,"is_msg_unfurl":true,"from_url":"` + erPermalink + `","original_url":"` + erPermalink +
	`","author_id":"UALICE","author_name":"alice","channel_id":"C0GENERAL","ts":"` + erLinkedTS + `","text":"a synthetic linked message","fallback":"[a synthetic linked message]"}]`

func erSeed(s *store.Store) {
	s.Groups = append(s.Groups, slack.Usergroup{ID: "S0SYNTH", Handle: "devs", Name: "Devs"})
}

func erMessage(blocks string) core.Message {
	return core.Message{Channel: tChGen, TS: "1700000100.000100", User: tSelf, Text: "synthetic",
		Blocks: json.RawMessage(blocks), Attachments: json.RawMessage(erUnfurl)}
}

// erCanon decodes blocks for comparison, without block_id.
func erCanon(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	var v []map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("blocks %s: %v", raw, err)
	}
	for _, b := range v {
		delete(b, "block_id")
	}
	return v
}

// Every rich_text element type a person's message can carry, loaded into
// the edit composer and saved unchanged, comes out as it went in.
func TestEditRoundTripEveryElement(t *testing.T) {
	app, _ := syntheticApp(t, erSeed)
	r := AtomResolver(app.S)
	for _, tc := range []struct{ name, blocks string }{
		{"permalink with unfurl", `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[` + erSlugEl +
			`,{"type":"text","text":"the short things are nice"}]}]}]`},
		{"inline elements", `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[` +
			`{"type":"text","text":"see "},{"type":"link","url":"https://example.com/plain"},` +
			`{"type":"text","text":" and "},{"type":"link","url":"https://example.com/labelled","text":"a label"},` +
			`{"type":"text","text":" "},{"type":"link","url":"https://example.com/bold","text":"bold link","style":{"bold":true}},` +
			`{"type":"text","text":" hi "},{"type":"user","user_id":"UALICE"},` +
			`{"type":"text","text":" in "},{"type":"channel","channel_id":"C0GENERAL"},` +
			`{"type":"text","text":" cc "},{"type":"usergroup","usergroup_id":"S0SYNTH"},` +
			`{"type":"text","text":" "},{"type":"broadcast","range":"here"},` +
			`{"type":"text","text":" "},{"type":"emoji","name":"wave","unicode":"1f44b"},` +
			`{"type":"emoji","name":"partyparrot"},` +
			`{"type":"text","text":" "},{"type":"text","text":"bold","style":{"bold":true}},` +
			`{"type":"text","text":" "},{"type":"text","text":"italic","style":{"italic":true}},` +
			`{"type":"text","text":" "},{"type":"text","text":"strike","style":{"strike":true}},` +
			`{"type":"text","text":" "},{"type":"text","text":"code","style":{"code":true}},` +
			`{"type":"text","text":" then "},` + erSlugEl + `]}]}]`},
		{"bullet list", `[{"type":"rich_text","elements":[{"type":"rich_text_list","elements":[` +
			`{"type":"rich_text_section","elements":[{"type":"text","text":"one "},{"type":"user","user_id":"UALICE"}]},` +
			`{"type":"rich_text_section","elements":[{"type":"link","url":"https://example.com/two","text":"two"}]}],` +
			`"style":"bullet","indent":0,"border":0}]}]`},
		{"quote", `[{"type":"rich_text","elements":[{"type":"rich_text_quote","elements":[` +
			`{"type":"text","text":"quoted "},` + erSlugEl + `]}]}]`},
		{"code block", `[{"type":"rich_text","elements":[{"type":"rich_text_preformatted","elements":[` +
			`{"type":"text","text":"go vet ./...\nok"}],"border":0}]}]`},
		{"truncated link", `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[` +
			`{"type":"text","text":"the guide "},` + lsTruncatedEl() + `,{"type":"text","text":" (pasted)"}]}]}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := erMessage(tc.blocks)
			d := docForMessage(m, r)
			got := d.RichTextBlocks()
			if want := erCanon(t, m.Blocks); !reflect.DeepEqual(erCanon(t, got), want) {
				t.Errorf("an unchanged edit saves different blocks\n got: %s\nwant: %s", got, m.Blocks)
			}
			text := d.Mrkdwn()
			if strings.Contains(tc.blocks, "message_mention") && !strings.Contains(text, "<"+erPermalink+">") {
				t.Errorf("text %q lost the permalink", text)
			}
			if tc.name == "inline elements" {
				for _, tok := range []string{"<@UALICE>", "<#C0GENERAL>", "<!subteam^S0SYNTH>", "<!here>", "https://example.com/plain", "a label"} {
					if !strings.Contains(text, tok) {
						t.Errorf("text %q has no %s", text, tok)
					}
				}
			}
		})
	}
}

// What Slack's convertTextChunks makes of the elements it doesn't keep:
// a date is its fallback text, a color its value.
func TestEditDateAndColorLikeSlack(t *testing.T) {
	m := erMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[` +
		`{"type":"text","text":"on "},{"type":"date","timestamp":1700000000,"format":"{date_short}","fallback":"Nov 14"},` +
		`{"type":"text","text":" in "},{"type":"color","value":"#1264A3"}]}]}]`)
	d := docForMessage(m, nil)
	if got := d.Text(); got != "on Nov 14 in #1264A3" {
		t.Errorf("text %q, want Slack's fallback and value", got)
	}
}

// Karim's message in the edit composer: the message slug (a chip, with
// its url, author and channel) and then the text, as Slack's edit
// composer shows it; Save without a change sends the slug back.
func TestEditComposerMessageSlug(t *testing.T) {
	app, _ := syntheticApp(t, erSeed)
	stubTyping(t)
	h := &keysHost{slickHost: &slickHost{app: app, th: theme.New(false)}}
	m := erMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[` + erSlugEl +
		`,{"type":"text","text":"the short things are nice"}]}]}]`)
	// the rendered message, as the list drew it: the slug's label only
	m.Doc.Blocks = []richtext.Block{{Kind: richtext.Paragraph, Spans: []richtext.Span{
		{Kind: richtext.MessageMention, Text: "alice in #general", ID: erLinkedTS, URL: erPermalink},
		{Kind: richtext.Text, Text: "the short things are nice"}}}}
	saved := make(chan [2]string, 1)
	c := NewEdit(h, m, func() {})
	t.Cleanup(c.Close)
	c.SaveEdit = func(_ context.Context, _, _, text string, blocks json.RawMessage, _ []string) error {
		saved <- [2]string{text, string(blocks)}
		return nil
	}
	d := c.ed.Doc()
	if d.Len() == 0 || d.Attrs[0].Atom == nil {
		t.Fatalf("the edit starts with %q, not the message slug", d.Text())
	}
	a := d.Attrs[0].Atom
	if a.Kind != AtomMessage || a.ID != erLinkedTS || a.Channel != tChGen || a.Author != "UALICE" || a.URL != erPermalink {
		t.Errorf("slug %+v", *a)
	}
	// getMessageSlugAttributes' label on the chip, the text after it
	if a.Text != "alice in #general" {
		t.Errorf("slug label %q, want %q", a.Text, "alice in #general")
	}
	if got := d.rtPlain(0, d.Len()); got != "alice in #generalthe short things are nice" {
		t.Errorf("visible text %q", got)
	}
	if got := string(d.Runes[1:]); got != "the short things are nice" {
		t.Errorf("text after the slug %q", got)
	}
	c.submit()
	select {
	case s := <-saved:
		if want := erCanon(t, m.Blocks); !reflect.DeepEqual(erCanon(t, json.RawMessage(s[1])), want) {
			t.Errorf("saved blocks %s, want %s", s[1], m.Blocks)
		}
		if !strings.HasPrefix(s[0], "<"+erPermalink+">") {
			t.Errorf("saved text %q doesn't start with the permalink", s[0])
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Save didn't save")
	}
}

// A rendered message_mention span (drafts, a message without blocks)
// comes back as the slug from its permalink, never as its label alone.
func TestDocFromRichtextMessageMention(t *testing.T) {
	d := DocFromRichtext([]richtext.Block{{Kind: richtext.Paragraph, Spans: []richtext.Span{
		{Kind: richtext.MessageMention, Text: "alice in #general", ID: erLinkedTS, URL: erPermalink},
		{Kind: richtext.Text, Text: "after"}}}})
	if a := d.Attrs[0].Atom; a == nil || a.Kind != AtomMessage || a.ID != erLinkedTS || a.Channel != tChGen || a.URL != erPermalink {
		t.Fatalf("doc %q starts with %+v", d.Text(), d.Attrs[0])
	}
	// the private one Slack can't show has no url: its label stays text
	d = DocFromRichtext([]richtext.Block{{Kind: richtext.Paragraph, Spans: []richtext.Span{
		{Kind: richtext.MessageMention, Text: "Private message", ID: erLinkedTS, Off: true}}}})
	if d.Text() != "Private message" {
		t.Errorf("off slug %q", d.Text())
	}
}

// TestEditComposerSlugShots draws the edit composer on Karim's message
// shape, light and dark at 2x, into COMPOSER_AUDIT_SHOTS_DIR (the
// composer-audit-shots workflow). Synthetic data only.
func TestEditComposerSlugShots(t *testing.T) {
	dir := os.Getenv("COMPOSER_AUDIT_SHOTS_DIR")
	if dir == "" {
		t.Skip("COMPOSER_AUDIT_SHOTS_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	app, _ := syntheticApp(t, erSeed)
	stubTyping(t)
	const scale, w, hgt = 2, 760, 200
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		t.Run(mode, func(t *testing.T) {
			th := theme.New(dark)
			h := &keysHost{slickHost: &slickHost{app: app, th: th}}
			m := erMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[` + erSlugEl +
				`,{"type":"text","text":" the short things are nice, "},{"type":"user","user_id":"UALICE"},` +
				`{"type":"text","text":" "},{"type":"link","url":"https://example.com/labelled","text":"a label"},` +
				`{"type":"text","text":" "},{"type":"emoji","name":"wave","unicode":"1f44b"}]}]}]`)
			c := NewEdit(h, m, func() {})
			t.Cleanup(c.Close)
			var ops op.Ops
			var r input.Router
			for i := 0; i < 5; i++ {
				time.Sleep(40 * time.Millisecond)
				ops.Reset()
				paint.FillShape(&ops, th.C.Bg, clip.Rect{Max: image.Pt(w*scale, hgt*scale)}.Op())
				gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
					Constraints: layout.Constraints{Max: image.Pt(w*scale, hgt*scale)}, Now: time.Now(), Source: r.Source()}
				slackc.Frame(gtx)
				off := op.Offset(image.Pt(0, 16*scale)).Push(gtx.Ops)
				c.Layout(gtx)
				off.Pop()
				r.Frame(&ops)
			}
			img := pixeltest.Render(t, w*scale, hgt*scale, &ops)
			f, err := os.Create(filepath.Join(dir, "edit-message-slug-"+mode+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
		})
	}
}
