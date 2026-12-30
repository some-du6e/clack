package views

import (
	"encoding/json"
	"fmt"
	"image"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Activity's hover actions as Slack's ActivityRowContentActions: Mark as
// read on an unread item (Mark as unread on a read one, none on a read
// reaction), Clear, More actions; each a MessageActionButton with its
// label for a tooltip. More actions opens the item's menu under the
// button (bottom-right, 6px below, 300px wide), and the bar stays up while
// the menu is open, whatever the pointer does (setActionsVisible), until
// Escape or a click outside closes it; then it goes with the pointer off
// the row.
func TestActivityHoverBarLikeSlack(t *testing.T) {
	v, h, e, _ := vaFakeActivity(t, false)
	// the window's pointer, as the ui root gives it (the More menu's
	// anchor is the button under it)
	var last image.Point
	old := theme.WindowPointer
	theme.WindowPointer = func() (image.Point, bool) { return last, true }
	t.Cleanup(func() { theme.WindowPointer = old })
	// room under every row for the 300px menu (keepInBounds would move it)
	e.size.Y = 2400
	e.frame()
	e.frame()
	for _, c := range []struct {
		key  string
		want []actBtn
	}{
		{"fa-reaction", []actBtn{actBtnMarkRead, actBtnClear, actBtnMore}},
		{"fa-dm-reacted", []actBtn{actBtnMarkUnread, actBtnClear, actBtnMore}},
	} {
		r := v.rowFor(c.key)
		if got := v.hoverButtons(r.it, v.isUnread(r.it, c.key)); !slicesEqual(got, c.want) {
			t.Errorf("%s: buttons %v, want %v", c.key, got, c.want)
		}
	}
	const rowKey = "fa-dm-reacted"
	r := v.rowFor(rowKey)
	at := func(c interface{}) (image.Rectangle, bool) {
		full, _, ok := e.r.AreaBounds(c)
		return full, ok
	}
	move := func(p image.Point) {
		last = p
		e.r.Queue(asEvents([]pointer.Event{{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(p.X)+.5, float32(p.Y)+.5)}})...)
		e.frame()
		e.frame()
	}
	row, ok := at(&r.click)
	if !ok {
		t.Fatal("the row isn't drawn")
	}
	move(image.Pt(row.Min.X+40, row.Min.Y+row.Dy()/2))
	more, ok := at(&r.btns[actBtnMore])
	if !ok {
		t.Fatal("the hovered row has no More actions button")
	}
	if _, ok := at(&r.btns[actBtnMarkUnread]); !ok {
		t.Error("the hovered read row has no Mark as unread button")
	}
	// the button's tooltip is its label
	if _, label := actBtnIcon(actBtnMore); label != "More actions" {
		t.Errorf("More actions' label %q", label)
	}
	open := func() *popups.Menu {
		n := len(h.open())
		c := &rxCase{e: e}
		last = image.Pt(more.Min.X+more.Dx()/2, more.Min.Y+more.Dy()/2)
		c.click(f32.Pt(float32(last.X)+.5, float32(last.Y)+.5))
		os := h.open()
		for i := len(os) - 1; i >= n; i-- {
			if m, ok := os[i].(*popups.Menu); ok {
				return m
			}
		}
		t.Fatal("More actions opened no menu")
		return nil
	}
	m := open()
	e.frame()
	mr := m.Rect()
	if mr.Dx() != 300 {
		t.Errorf("the menu is %dpx wide, want 300", mr.Dx())
	}
	if mr.Min.Y < more.Max.Y+5 || mr.Min.Y > more.Max.Y+7 { // 6, the press's sub-pixel aside
		t.Errorf("the menu's top at %d, want 6px under the button (bottom %d)", mr.Min.Y, more.Max.Y)
	}
	if mr.Max.X > more.Max.X+1 || mr.Max.X < more.Max.X-1 {
		t.Errorf("the menu's right edge at %d, want the button's (%d)", mr.Max.X, more.Max.X)
	}
	// the pointer leaves the row for the menu: the bar stays
	move(image.Pt(mr.Min.X+20, mr.Min.Y+20))
	if _, ok := at(&r.btns[actBtnMore]); !ok {
		t.Error("the bar went while its menu is open")
	}
	// Escape closes it; with the pointer off the row the bar goes
	e.r.Queue(key.Event{Name: key.NameEscape, State: key.Press}, key.Event{Name: key.NameEscape, State: key.Release})
	e.frame()
	move(image.Pt(5, e.size.Y-5))
	if !m.Dismissed() {
		t.Fatal("Escape didn't close the menu")
	}
	if v.selOK && v.selKey == rowKey {
		t.Fatal("the row got selected: the bar's own rule keeps it")
	}
	if _, ok := at(&r.btns[actBtnMore]); ok {
		t.Error("the bar stayed after the menu closed with the pointer off the row")
	}
	// a click outside closes it too
	move(image.Pt(row.Min.X+40, row.Min.Y+row.Dy()/2))
	if more, ok = at(&r.btns[actBtnMore]); !ok {
		t.Fatal("hovered again, the row has no bar")
	}
	m = open()
	e.frame()
	c := &rxCase{e: e}
	last = image.Pt(5, e.size.Y-5)
	c.click(f32.Pt(5, float32(e.size.Y-5)))
	move(image.Pt(5, e.size.Y-5))
	if !m.Dismissed() {
		t.Fatal("a click outside didn't close the menu")
	}
	if _, ok := at(&r.btns[actBtnMore]); ok {
		t.Error("the bar stayed after an outside click closed its menu")
	}
}

func slicesEqual(a, b []actBtn) bool {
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

// Activity's rows preview a message as Slack's SimpleRichTextPreview
// does: a rich_text link is a plain hyperlink, a truncated one (a pasted
// link's slug) too, never the message's RichTextSlug chip with its link
// icon (Karim's 2026-11-22 "fix": a dense row's link chip after its type
// icon), in the dense and the detailed layout.
func TestActivityPreviewLinksArePlain(t *testing.T) {
	for _, dense := range []bool{false, true} {
		const ts = "1762700500.000100" // fa-reaction's (vaFakeActivity's store holds the mentions' already)
		ch := fakeslack.ViewsChannel
		blocks := json.RawMessage(`[{"type":"rich_text","block_id":"b1","elements":[{"type":"rich_text_section","elements":[` +
			`{"type":"link","url":"` + rhLink + `","text":"example.com/doc","truncated":true},{"type":"text","text":" is the plan"}]}]}]`)
		v, _, e, _ := vaFakeActivityWith(t, false, func(fs *fakeslack.Server) {
			fs.SetActivityMessage(slack.Message{Type: "message", Channel: ch, TS: ts, User: fakeslack.SelfID,
				Text: "<" + rhLink + "|example.com/doc> is the plan", Blocks: blocks,
				Reactions: []slack.Reaction{{Name: "tada", Count: 2, Users: []string{"U0FAKE00001", "U0FAKE00002"}}}})
		})
		v.dense, v.rows, v.dirty = dense, map[string]*actRow{}, true
		e.frame()
		e.frame()
		var ent *richEntry
		e.until(t, "the row's preview", func() bool {
			for k, x := range v.rich {
				if strings.HasSuffix(k, ch+"/"+ts) && len(x.v.LinkRects()) > 0 {
					ent = x
					return true
				}
			}
			return false
		})
		doc := ent.v.Doc()
		links := 0
		for _, b := range doc.Blocks {
			for _, sp := range b.Spans {
				if sp.Kind == richtext.Link {
					links++
					if sp.Truncated {
						t.Errorf("dense %v: the preview draws the link as its slug chip (truncated)", dense)
					}
					if sp.Text != "example.com/doc" || sp.URL != rhLink {
						t.Errorf("dense %v: the link reads %q -> %q", dense, sp.Text, sp.URL)
					}
				}
			}
		}
		if links != 1 {
			t.Errorf("dense %v: %d links in the preview, want 1", dense, links)
		}
		if lr := ent.v.LinkRects(); lr[0].URL != rhLink {
			t.Errorf("dense %v: the drawn link goes to %q", dense, lr[0].URL)
		}
	}
}

// Every Activity row is cursor: pointer, so a mention row's text (no
// subtext before it) shows the hand as a reply's does, in the dense and
// the detailed layout.
func TestActivityEveryRowHasTheHand(t *testing.T) {
	for _, dense := range []bool{false, true} {
		v, _, e, _ := vaFakeActivity(t, false)
		e.size.Y = 2400
		v.dense, v.rows, v.dirty = dense, map[string]*actRow{}, true
		e.frame()
		e.frame()
		ch, ts := fakeslack.ViewsChannel, "1762700100.000100" // fa-at-user's
		var ent *richEntry
		e.until(t, "the mention's preview", func() bool {
			for k, x := range v.rich {
				if strings.HasSuffix(k, ch+"/"+ts) {
					ent = x
					return true
				}
			}
			return false
		})
		e.frame()
		full, _, ok := e.r.AreaBounds(ent.v)
		if !ok {
			t.Fatalf("dense %v: the mention's preview has no area", dense)
		}
		q := full.Min.Add(textPoint(t, ent.v))
		if cur := pointerAt(e, f32.Pt(float32(q.X)+.5, float32(q.Y)+.5)); cur != pointer.CursorPointer {
			t.Errorf("dense %v: the cursor over a mention row's text is %v, want the row's hand", dense, cur)
		}
	}
}

// A row click whose press and release came in one frame is decided in the
// next window frame (clickLater), however long that frame takes to come
// and however often a frame lays the row out (the peek measures it, then
// draws it); one whose next frame doesn't lay the row out (the view not
// drawn) is dropped, not opened later.
func TestActivityLateClickExpires(t *testing.T) {
	v, h, e, _ := vaFakeActivity(t, false)
	fh := &actFrameHost{vaHost: h}
	v.h = fh
	e.size.Y = 2400
	twice := func(gtx layout.Context) {
		m := op.Record(gtx.Ops) // the peek's measure: laid out, not drawn
		v.Layout(gtx)
		m.Stop()
		v.Layout(gtx)
	}
	e.draw = twice
	frame := func() { fh.seq.Add(1); e.frame() }
	frame()
	const rowKey = "fa-dm-reacted"
	r := v.rowFor(rowKey)
	row, _, ok := e.r.AreaBounds(&r.click)
	if !ok {
		t.Fatal("the row isn't drawn")
	}
	p := f32.Pt(float32(row.Min.X+row.Dx()/2), float32(row.Min.Y+row.Dy()/2)) // the row's middle: no avatar or link
	click := func() {
		e.r.Queue(asEvents([]pointer.Event{{Kind: pointer.Move, Source: pointer.Mouse, Position: p},
			{Kind: pointer.Press, Source: pointer.Mouse, Position: p, Buttons: pointer.ButtonPrimary},
			{Kind: pointer.Release, Source: pointer.Mouse, Position: p}})...)
	}
	// the view isn't drawn in the click's next frame: its click goes
	click()
	frame()
	if v.selOK && v.selKey == rowKey {
		t.Error("a press and release in one frame opened the row in that frame: what took the press isn't known yet")
	}
	e.draw = func(gtx layout.Context) {}
	frame()
	e.draw = twice
	frame()
	frame()
	if v.selOK && v.selKey == rowKey {
		t.Error("a deferred click opened the row frames after its next one")
	}
	if v.rowFor(rowKey).clickLater {
		t.Error("the dropped click is still waiting")
	}
	// its next frame comes late (a slow frame): it decides it, and opens
	// the row
	if v.selOK {
		t.Fatalf("the row %q is open before the click: the test checks nothing", v.selKey)
	}
	click()
	frame()
	time.Sleep(600 * time.Millisecond)
	frame()
	if !v.selOK || v.selKey != rowKey {
		t.Errorf("a click decided in its next frame, 600ms later, didn't open the row (open %v %q)", v.selOK, v.selKey)
	}
	// the rule itself, on a click deferred in the last frame (clickLater
	// as the click's frame leaves it): the next frame decides it however
	// late it comes, once (the second layout of that frame would close
	// the row again); a frame that doesn't lay the row out drops it
	rr := v.rowFor(rowKey)
	v.selOK = false
	rr.clickLater, rr.clickSplit, rr.clickFrame = true, false, fh.seq.Load()
	time.Sleep(600 * time.Millisecond)
	frame()
	if !v.selOK || v.selKey != rowKey || rr.clickLater {
		t.Errorf("a deferred click's next frame, 600ms late: open %v %q, still waiting %v; want it opened", v.selOK, v.selKey, rr.clickLater)
	}
	v.selOK = false
	rr.clickLater, rr.clickFrame = true, fh.seq.Load()
	e.draw = func(gtx layout.Context) {}
	frame()
	e.draw = twice
	frame()
	if v.selOK || v.rowFor(rowKey).clickLater {
		t.Errorf("a deferred click whose next frame didn't lay the row out: open %v, still waiting %v; want it dropped", v.selOK, v.rowFor(rowKey).clickLater)
	}
}

// actFrameHost is vaHost with the window's frame count (frameNo).
type actFrameHost struct {
	*vaHost
	seq atomic.Uint64
}

func (h *actFrameHost) FrameSeq() uint64 { return h.seq.Load() }

// An Activity inbox row's preview, as Slack draws it (n17J ActivityList,
// build 66e72b57ade1): every dense row is ActivityRowContentSingleLine and
// every multi-line one ActivityRowContentMultiLine, whose ActivityMessage
// draws the mentions and links as such (withFormat true) under CSS
// pointer-events:none. So in both layouts the preview's @mention and
// #channel open no card and its link stays a link. Karim (α.161,
// Windows): "u sure u can click from here". Synthetic data on
// internal/fakeslack.

// cards sweeps the pointer over size and returns every member and
// channel whose hover card a trigger reported.
func (s *hvSweep) cards(size image.Point, draw func(gtx layout.Context)) map[string]bool {
	out := map[string]bool{}
	s.frame(size, draw)
	for y := 2; y < size.Y; y += 5 {
		for x := 2; x < size.X; x += 9 {
			s.ptr = image.Pt(x, y)
			s.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(x), float32(y))})
			s.frame(size, draw)
			if req, ok := s.ctl.Pending(); ok {
				out[req.UserID+req.ChannelID] = true
			}
		}
	}
	return out
}

func testActivityDenseMentionPreviewIsInert(t *testing.T) {
	sz := fakeslack.Small
	sz.Views = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	ch := fakeslack.ViewsChannel
	ts := fmt.Sprintf("%d.000100", time.Now().Add(-5*time.Minute).Unix())
	fs.PostAtQuiet(ch, ts, "U0FAKE00001", "<@"+fakeslack.SelfID+"> <https://example.invalid/doc|doc> the plan is in <#"+ch+">")
	key := "at_user-" + ch + "-" + ts
	fs.UpsertActivity(map[string]any{"key": key, "feed_ts": ts, "is_unread": true, "is_bot": false,
		"item": map[string]any{"type": "at_user", "message": map[string]any{"ts": ts, "channel": ch, "author_user_id": "U0FAKE00001"}}})
	app := actOrderBoot(t, fs, t.TempDir())
	v, e := actOrderView(app)
	e.until(t, "the mention's row", func() bool {
		for _, it := range actPage(v).Items {
			if actKey(&it) == key {
				return !v.data.busy()
			}
		}
		return false
	})
	// links reports whether a preview view of the message holds the link
	// as a link (not its text alone)
	links := func() bool {
		for k, en := range v.rich {
			if !strings.HasSuffix(k, ch+"/"+ts) {
				continue
			}
			for _, b := range en.v.Doc().Blocks {
				for _, sp := range b.Spans {
					if sp.Kind == richtext.Link && sp.URL == "https://example.invalid/doc" {
						return true
					}
				}
			}
		}
		return false
	}
	size := image.Pt(1000, 300)
	draw := func(gtx layout.Context) { v.Layout(gtx) }
	for _, dense := range []bool{false, true} {
		name := map[bool]string{false: "detailed", true: "dense"}[dense]
		v.dense, v.densitySet, v.dirty = dense, true, true
		v.rows = map[string]*actRow{}
		clear(v.rich)
		got := newHvSweep(t).cards(size, draw)
		if got[fakeslack.SelfID] || got[ch] {
			t.Errorf("%s: the mention row's preview opens a hover card (@mention %v, #channel %v): Slack's row is pointer-events:none", name, got[fakeslack.SelfID], got[ch])
		}
		if !links() {
			t.Errorf("%s: the preview's link isn't a link any more (Slack's ActivityMessage keeps withFormat true: c-link)", name)
		}
	}
}

// Without the activity inbox Slack's older rows keep the preview live;
// with it, every row type's preview is inert, DMs and threads included.
func testActivityPreviewInertUnderTheInbox(t *testing.T) {
	app := actFeedApp(t)
	h := &slickHost{app: app, th: theme.New(false)}
	v := NewActivity(h)
	for _, typ := range []string{"at_user", "dm", "mpdm", "channel", "thread_v2", "message_reaction"} {
		for _, dense := range []bool{false, true} {
			v.dense = dense
			r := &actRow{v: v, it: &core.ActivityItem{Type: typ}}
			app.SetExperimentGroup("activity_inbox", "on")
			if !r.inertPreview() {
				t.Errorf("inbox on, %s (dense %v): the preview isn't inert", typ, dense)
			}
			app.SetExperimentGroup("activity_inbox", "off")
			if r.inertPreview() {
				t.Errorf("inbox off, %s (dense %v): the preview is inert; Slack's older rows keep it live", typ, dense)
			}
		}
	}
}

// An inert and a live preview of one message are two views: sharing one,
// each frame set it back and forth (a frame loop with MentionProfiles).
func testActivityPreviewInertKeyedApart(t *testing.T) {
	app := actFeedApp(t)
	h := &slickHost{app: app, th: theme.New(false)}
	v := NewActivity(h)
	m := &core.Message{TS: "1700000000.000100", Channel: "C1", User: "U2", Text: "see the plan"}
	m.Doc = richtext.Doc{Blocks: richtext.FromMrkdwn(nil, m.Text)}
	v.frame() // the palette and the theme, as Layout sets them
	var ops op.Ops
	for range 2 {
		gtx := actFrame(&ops, image.Pt(600, 200))
		v.msgBodySub(gtx, m, false, 1, "", true)
		v.msgBodySub(gtx, m, false, 1, "", false)
	}
	n := 0
	for k := range v.rich {
		if strings.HasSuffix(k, "C1/1700000000.000100") {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d cached views for the message, want an inert and a live one", n)
	}
}

func TestActivityPreviewLinks(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"DenseMentionPreviewIsInert", testActivityDenseMentionPreviewIsInert},
		{"PreviewInertKeyedApart", testActivityPreviewInertKeyedApart},
		{"PreviewInertUnderTheInbox", testActivityPreviewInertUnderTheInbox},
	} {
		t.Run(c.name, c.run)
	}
}
