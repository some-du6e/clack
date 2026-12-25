package blockkit

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/theme"
)

func TestSurfaceLayout(t *testing.T) {
	t.Run("AppDMAboutPageGate", testAppDMAboutPageGate)
	t.Run("SurfaceAlertFills", testSurfaceAlertFills)
	t.Run("BuilderPreviewButtons", testBuilderPreviewButtons)
	t.Run("CardButtonsOneRow", testCardButtonsOneRow)
	t.Run("CarouselCardElements", testCarouselCardElements)
	t.Run("SurfaceCollapseSurvivesUpdate", testSurfaceCollapseSurvivesUpdate)
	t.Run("SurfaceNestedActionError", testSurfaceNestedActionError)
	t.Run("SurfaceLateEmoji", testSurfaceLateEmoji)
	t.Run("PlainTextEmoji", testPlainTextEmoji)
	t.Run("InputBlockWraps", testInputBlockWraps)
	t.Run("MultiSelectPickClearsRows", testMultiSelectPickClearsRows)
	t.Run("SectionFieldsMarginLikeSlack", testSectionFieldsMarginLikeSlack)
	t.Run("ViewBlocksProps", testViewBlocksProps)
	t.Run("MessageVisibleTo", testMessageVisibleTo)
	t.Run("SurfaceVisibleTo", testSurfaceVisibleTo)
}

// An app DM's About tab (apphome.go): BaseAppSpace (2Fle) draws Slack's
// About page with agent_about_page on (the account's group) and the
// older layout in control or unassigned. Fake Slack only (Size.Gallery's
// Deploy Bot DM).

func testAppDMAboutPageGate(t *testing.T) {
	sz := fakeslack.Small
	sz.Gallery = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	a := core.New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	h := &bkHost{a: a, th: theme.New(false)}
	h.img = imgcache.New(func(context.Context, string) ([]byte, error) { return nil, context.Canceled }, "", nil)
	e := &wfEnv{t: t, h: h, fs: fs, a: a}

	var dm *AppDM
	e.until("the app DM", func() bool { dm = AppDMFor(h, fakeslack.AppDMID); return dm != nil })
	dm.SetTab("about")
	var ops op.Ops
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1200, 800))}
		dm.LayoutBody(gtx)
	}

	// the account's group: the About page, for the DM's app
	if g := a.Experiment(core.ExpAgentAboutPage); g != "on" {
		t.Fatalf("agent_about_page %q, want the account's on", g)
	}
	p := dm.AboutPage()
	if p == nil || p.AppID() != fakeslack.AppAppID {
		t.Fatalf("About page %v", p)
	}
	e.until("apps.about.info", func() bool { frame(); return p.Model().Loaded })
	if m := p.Model(); m.AppName != "Deploy Bot" || len(m.Security) == 0 {
		t.Errorf("model %+v", m)
	}
	if dm.about != nil {
		t.Error("the older layout's apps.profile.get ran for the About page")
	}

	// control and unassigned: BaseAppSpace's older layout
	for _, g := range []string{"control", ""} {
		a.SetExperimentGroup(core.ExpAgentAboutPage, g)
		if dm.AboutPage() != nil {
			t.Errorf("agent_about_page %q: the About page", g)
		}
		e.until("the older About", func() bool { frame(); return dm.about != nil })
	}
	a.ClearExperimentGroup(core.ExpAgentAboutPage)
	if dm.AboutPage() != p {
		t.Error("the page wasn't kept across the experiment's change")
	}
}

// testSurfaceAlertFills: modals and App Home lay their blocks out as a
// view's (richview FillBlocks): WSwB's block wrappers aren't flex, so an
// alert fills the view, a container's children too.
func testSurfaceAlertFills(t *testing.T) {
	h, _ := visibleHost()
	raw, _ := json.Marshal([]any{
		map[string]any{"type": "alert", "level": "warning", "text": map[string]any{"type": "plain_text", "text": "Pick a date"}},
		map[string]any{"type": "container", "block_id": "c1", "title": map[string]any{"type": "plain_text", "text": "Deploy"},
			"child_blocks": []any{map[string]any{"type": "actions", "block_id": "a1", "elements": []any{visBtn("go")}}}},
	})
	for _, typ := range []string{"modal", "home"} {
		s := newSurface(h, &core.View{Type: typ, Blocks: raw})
		s.Layout(visGtx(480))
		if len(s.texts) < 2 {
			t.Fatalf("%s: %d block views, want the alert's and the container's", typ, len(s.texts))
		}
		for k, v := range s.texts {
			if !viewFills(v) {
				t.Errorf("%s: block view %q doesn't fill (a view's blocks aren't flex items)", typ, k)
			}
		}
	}
}

// Karim (#clack, 2026-11-21): Block Kit Builder's Send to Slack posts its
// template as you, and in Clack it "doesn't work": every button of it
// ended in the block's error, "This app is no longer installed." (core
// refuses blocks.actions without a service_id). Slack's message blocks'
// onAction (boot-shared, the message renderer: canDispatch = !!serviceId,
// serviceId = bot_id || (isSlackbotMessage && hasQuipMigrationFeedbackBlocks
// ? "BSLACKBOT")) returns before sendActions for a message with no service,
// unless the block is a widget: (then BSLACKBOT); its interactive-state
// wrapper (useBlockKitInteractiveState) sets the block loading, calls it,
// and takes the loading state off in the same tick when nothing comes
// back. So in Slack a person's buttons send nothing, show no spinner and
// no error, and a url button opens its link. Synthetic fixtures (the
// template is Slack's public example).

// builderMessage is the gallery's builder/preview as core serves it.
func builderMessage(t *testing.T, e *bkEnv) core.Message {
	t.Helper()
	ts := e.fs.GalleryTS(fakeslack.GalleryBuilderPreview)
	if ts == "" {
		t.Fatalf("no gallery message %s", fakeslack.GalleryBuilderPreview)
	}
	before := ""
	for range 10 {
		pg, err := e.h.a.History(context.Background(), fakeslack.GalleryChannelID, before)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range pg.Messages {
			if m.TS == ts {
				return m
			}
		}
		if len(pg.Messages) == 0 || !pg.HasMore {
			break
		}
		before = pg.Messages[0].TS // ascending: the next page is older
	}
	t.Fatalf("%s (%s) not in #%s's history", fakeslack.GalleryBuilderPreview, ts, fakeslack.GalleryChannelName)
	return core.Message{}
}

// testBuilderPreviewButtons: the template posted by the viewer (no bot_id,
// bot_profile or app) draws its three buttons live. Farmhouse sends
// nothing and shows nothing; Kin Khao and Ler Ros open https://google.com
// and send nothing either.
func testBuilderPreviewButtons(t *testing.T) {
	e := newBKEnv(t, false, false)
	m := builderMessage(t, e)
	if m.User != fakeslack.SelfID || m.BotID != "" || m.BotProfile != nil || m.Subtype != "" || m.IsBot {
		t.Fatalf("builder/preview: user %q bot %q profile %+v subtype %q, want the viewer's own message", m.User, m.BotID, m.BotProfile, m.Subtype)
	}
	var act *richtext.Block
	for i := range m.Doc.Blocks {
		if m.Doc.Blocks[i].Kind == richtext.Actions {
			act = &m.Doc.Blocks[i]
		}
	}
	if act == nil || len(act.Buttons) != 3 {
		t.Fatalf("no actions block with the template's 3 buttons (%+v)", act)
	}
	e.msgs["builder"] = m
	me := e.show("builder")
	n0 := len(e.fs.BlockActionCalls())
	var want []string
	for _, bt := range act.Buttons {
		w := e.clickEl(bt.BlockID, bt.ActionID)
		if w.busy || me.loading(bt.BlockID) {
			t.Errorf("%s: loading after the click; Slack takes the state off in the same tick", bt.Text)
		}
		e.noNewCall(n0, 400*time.Millisecond, bt.Text+" on a person's message")
		if len(me.errs) != 0 || w.busy || me.loading(bt.BlockID) {
			t.Errorf("%s: block errors %q, busy %v, loading %v; Slack shows nothing", bt.Text, me.errs, w.busy, me.loading(bt.BlockID))
		}
		if bt.URL != "" {
			want = append(want, bt.URL)
		}
		if !slices.Equal(e.urls, want) {
			t.Errorf("after %s: opened %q, want %q", bt.Text, e.urls, want)
		}
	}
	if !slices.Equal(want, []string{"https://google.com", "https://google.com"}) {
		t.Errorf("the template's url buttons: %q", want)
	}
	if len(e.h.toasts) != 0 {
		t.Errorf("toasts %q", e.h.toasts)
	}
}

// TestBlockActionsWithoutService: on a message with no bot_id, only a
// widget: block's action goes out (to Slackbot, BSLACKBOT); a Slackbot
// message's goes out as BSLACKBOT when it has a quip_migration_feedback
// block, and otherwise not at all.
func TestBlockActionsWithoutService(t *testing.T) {
	e := newBKEnv(t, false, false)
	const blocks = `[{"type":"actions","block_id":%q,"elements":[{"type":"button","action_id":"go","text":{"type":"plain_text","text":"Go"},"value":"v"}]}]`
	for i, tc := range []struct {
		name, user, bid, want string
	}{
		{"widget", fakeslack.SelfID, "widget:pins", "BSLACKBOT"},
		{"person", fakeslack.SelfID, "plain", ""},
		{"quip feedback", "USLACKBOT", "quip_migration_feedback_survey", "BSLACKBOT"},
		{"slackbot", "USLACKBOT", "plain", ""},
	} {
		raw := json.RawMessage(fmt.Sprintf(blocks, tc.bid))
		ts := fmt.Sprintf("1795228900.%06d", i+1)
		sm := slack.Message{Type: "message", TS: ts, User: tc.user, Text: tc.name, Blocks: raw}
		m := core.Message{TS: ts, Channel: fakeslack.GalleryChannelID, User: tc.user, Text: tc.name, Blocks: raw,
			Doc: richtext.FromMessage(e.h.a.S, &sm)}
		e.msgs[tc.name] = m
		me := e.show(tc.name)
		n0 := len(e.fs.BlockActionCalls())
		e.clickEl(tc.bid, "go")
		if tc.want == "" {
			e.noNewCall(n0, 400*time.Millisecond, tc.name)
			if len(me.errs) != 0 {
				t.Errorf("%s: block errors %q, want none", tc.name, me.errs)
			}
			continue
		}
		cs := e.calls(n0 + 1)
		c := cs[len(cs)-1]
		if got := c.Form.Get("service_id"); got != tc.want {
			t.Errorf("%s: service_id %q, want %q", tc.name, got, tc.want)
		}
		if c.Container["type"] != "message" || c.Container["message_ts"] != ts {
			t.Errorf("%s: container %v", tc.name, c.Container)
		}
		e.idle(tc.bid)
	}
}

// cardButtons is a card block's buttons, its left group then its right
// (red branches stub it: nil).
func cardButtons(b richtext.Block) []richtext.Button {
	if b.Kind != richtext.CardBlock || b.Card == nil {
		return nil
	}
	return append(append([]richtext.Button(nil), b.Card.Left...), b.Card.Right...)
}

// testCardButtonsOneRow: a card's buttons in a message are Card's one
// flex row (7Xkb: .actionsRight has an 8px column gap, its buttons flex
// 0 auto with min-width 0): every action shows and they shrink rather
// than wrap, with no "+ N more" (that's the Actions block's) and no
// status icons (the Card passes no loading state).
func testCardButtonsOneRow(t *testing.T) {
	h, app := visibleHost()
	msgsMu.Lock()
	msgs, cur, revs = map[string]*Message{}, map[string]string{}, map[string][]string{}
	msgsMu.Unlock()
	var acts []any
	for _, id := range []string{"c0", "c1", "c2", "c3", "c4", "c5", "c6"} {
		acts = append(acts, visBtn(id))
	}
	raw, _ := json.Marshal([]any{map[string]any{"type": "card", "block_id": "k", "title": map[string]any{"type": "plain_text", "text": "Seven"},
		"actions": acts}})
	sm := slack.Message{TS: "1762520000.000902", User: "U2", Blocks: raw}
	m := core.Message{TS: sm.TS, Channel: "C0CARDROW", User: "U2", Blocks: raw, Doc: richtext.FromMessage(app.S, &sm)}
	me := MessageElements(h, &m)
	if me == nil || len(m.Doc.Blocks) != 1 || m.Doc.Blocks[0].Card == nil {
		t.Fatalf("no interactive card: %+v", m.Doc.Blocks)
	}
	right := m.Doc.Blocks[0].Card.Right
	if len(right) != 7 {
		t.Fatalf("%d actions in the right group, want 7", len(right))
	}
	gtx := visGtx(720)
	one, _ := me.ElementsSize(right[:1], 720, false, gtx.Metric)
	sz, _ := me.ElementsSize(right, 300, false, gtx.Metric)
	if sz.Y != one.Y || sz.X > 300 {
		t.Errorf("seven buttons in 300px: %v, want one row (%dpx tall) no wider than 300", sz, one.Y)
	}
	me.LayoutElements(fixed(gtx, sz), right, false)
	n := 0
	for _, bt := range right {
		if w := me.ws["k\x00"+bt.ActionID]; w != nil && w.main.sz != (image.Point{}) {
			n++
			if w.slot.Y != 0 {
				t.Errorf("%s on a second row (%v)", bt.ActionID, w.slot)
			}
		}
	}
	if n != 7 {
		t.Errorf("%d of 7 buttons drawn, want every one (no \"+ N more\")", n)
	}
	if rs := me.RunRects("k"); len(rs) != 0 {
		t.Errorf("an actions-block run %v (with its \"+ N more\" and status icons) for a card", rs)
	}
}

// Synthetic fixtures only.

// A carousel's cards' buttons are the message's element widgets, drawn
// through richview's Elements host in each card's view: blockkit nests a
// carousel's cards, as Slack's CarouselBlock renders each with
// renderBlocks, so a press sends the card's block_id, action_id and value
// with the message, as Slack's card actions do.
func testCarouselCardElements(t *testing.T) {
	e := newBKEnv(t, false, false)
	base, ok := e.msgs["nested"]
	if !ok {
		t.Fatal("no nested gallery message to borrow")
	}
	raw, _ := json.Marshal([]any{map[string]any{"type": "carousel", "block_id": "cr", "elements": []any{
		map[string]any{"type": "card", "block_id": "card0", "title": pt("Pick 0"), "actions": []any{visBtn("open0")}},
		map[string]any{"type": "card", "block_id": "card1", "title": pt("Pick 1"), "actions": []any{visBtn("open1")}},
	}}})
	sm := slack.Message{TS: base.TS, User: base.User, BotID: base.BotID, Blocks: raw}
	m := base
	m.Blocks, m.Doc = raw, richtext.FromMessage(nilResolver{}, &sm)
	me := MessageElements(e.h, &m)
	if me == nil {
		t.Fatal("the carousel's message isn't interactive")
	}
	v := richview.New(m.Doc, richview.Options{Elements: me})
	for range 2 {
		v.Layout(e.context(), styleFor(e.h.th, e.h.img), &surfHandler{h: e.h})
	}
	for _, k := range []string{"card0\x00open0", "card1\x00open1"} {
		if w := me.ws[k]; w == nil || w.main.sz == (image.Point{}) {
			t.Fatalf("%q isn't a drawn element widget", k)
		}
	}
	me.ws["card1\x00open1"].press()
	got := e.calls(1)[0]
	if len(got.Actions) != 1 || got.Actions[0]["block_id"] != "card1" || got.Actions[0]["action_id"] != "open1" || got.Actions[0]["type"] != "button" {
		t.Errorf("actions %v, want the second card's button", got.Actions)
	}
	if got.Container["type"] != "message" || got.Container["message_ts"] != base.TS {
		t.Errorf("container %v, want the message %s", got.Container, base.TS)
	}
}

// A container's toggle in a modal or App Home survives the view changing.
// ViewBlocks and AppHomeBlocks (WSwB) render one SUIRenderer whose items
// keep their React key (Q5CE: block_id, else type-index), and
// ContainerBlock's state is a useState reset only by its useEffect on
// is_collapsible / default_collapsed (yWQF): a views.update or an App
// Home publish leaves a container the viewer collapsed collapsed, as a
// message's update does (richview TestCollapseSurvivesUpdates).

func testSurfaceCollapseSurvivesUpdate(t *testing.T) {
	h, _ := visibleHost()
	blocks := func(title string) json.RawMessage {
		raw, _ := json.Marshal([]any{
			map[string]any{"type": "container", "block_id": "c1", "title": map[string]any{"type": "plain_text", "text": title},
				"is_collapsible": true, "child_blocks": []any{
					map[string]any{"type": "section", "block_id": "s1", "text": map[string]any{"type": "mrkdwn", "text": "Child line one"}},
					map[string]any{"type": "section", "block_id": "s2", "text": map[string]any{"type": "mrkdwn", "text": "Child line two"}}}},
			map[string]any{"type": "section", "block_id": "after", "text": map[string]any{"type": "mrkdwn", "text": "After the container"}},
		})
		return raw
	}
	for _, typ := range []string{"modal", "home"} {
		s := newSurface(h, &core.View{Type: typ, Blocks: blocks("Deploy")})
		var r input.Router
		frame := func() int {
			gtx := visGtx(480)
			gtx.Source = r.Source()
			d := s.Layout(gtx)
			r.Frame(gtx.Ops)
			return d.Size.Y
		}
		open := frame()
		frame()
		// the header: the first block, under the container's 16px top
		// margin (inside the surface); its whole row toggles
		pt := f32.Pt(40, float32(16+12))
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt},
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt})
		frame()
		closed := frame()
		if closed >= open {
			t.Fatalf("%s: the header click didn't collapse the container (height %d, open %d)", typ, closed, open)
		}
		// the app updates the view: the same blocks, a new title
		s.set(&core.View{Type: typ, Blocks: blocks("Deploy (2 of 3)")}, true)
		frame()
		if got := frame(); got != closed {
			t.Errorf("%s: after the update the surface is %dpx, want %d (still collapsed; %d open)", typ, got, closed, open)
		}
		// a new view (views.push / a different view) starts open again
		s.set(&core.View{Type: typ, Blocks: blocks("Deploy")}, false)
		frame()
		if got := frame(); got != open {
			t.Errorf("%s: a new view is %dpx, want %d (open)", typ, got, open)
		}
	}
}

// testSurfaceNestedActionError: in a modal and in App Home, a failed
// action from a container's actions child draws the Actions renderable's
// error line under its buttons (/jJF renderBlock: isError and
// actionError from the inherited interactive state), as a top-level
// actions block does: 4px under the buttons, 20px tall.
func testSurfaceNestedActionError(t *testing.T) {
	h, _ := visibleHost()
	raw, _ := json.Marshal([]any{
		map[string]any{"type": "container", "block_id": "c1", "title": map[string]any{"type": "plain_text", "text": "Deploy"},
			"child_blocks": []any{map[string]any{"type": "actions", "block_id": "a1", "elements": []any{visBtn("go")}}}},
		map[string]any{"type": "section", "block_id": "after", "text": map[string]any{"type": "mrkdwn", "text": "After"}},
	})
	for _, typ := range []string{"modal", "home"} {
		s := newSurface(h, &core.View{Type: typ, Blocks: raw})
		height := func() int {
			s.Layout(visGtx(480))
			return s.Layout(visGtx(480)).Size.Y
		}
		ok := height()
		s.blkErr["a1"] = "Something went wrong"
		s.gen++ // as fire's answer does
		if got := height(); got != ok+24 {
			t.Errorf("%s: with the nested action's error the surface is %dpx, want %d (the error line under the buttons)", typ, got, ok+24)
		}
	}
}

// viewFills is whether v lays out as a view's blocks (FillBlocks; red
// branches stub it: false).
func viewFills(v *richview.View) bool { return v.Options().FillBlocks }

const lateEmojiURL = "https://emoji.example/late-fixture.png"

func hasLateEmoji(d richtext.Doc) bool {
	for _, b := range d.Blocks {
		for _, s := range b.Spans {
			if s.Kind == richtext.Emoji && s.URL == lateEmojiURL {
				return true
			}
		}
	}
	return false
}

// A modal opened before emoji.list landed draws its custom emoji once it
// has, in a section's text and in a block richview draws whole.
func testSurfaceLateEmoji(t *testing.T) {
	h, app := visibleHost()
	s, _ := modalSurface(t, h,
		map[string]any{"type": "section", "block_id": "s", "text": map[string]any{"type": "mrkdwn", "text": "go :late-fixture:"}},
		map[string]any{"type": "context", "block_id": "c", "elements": []any{map[string]any{"type": "mrkdwn", "text": "x"}}},
	)
	tv := newTextView(h, Text{Type: "mrkdwn", Text: "go :late-fixture:"})
	app.S.CustomEmoji.Put("late-fixture", lateEmojiURL)
	s.Layout(visGtx(480))
	tv.height(visGtx(480), 400)
	found := false
	for _, v := range s.texts {
		found = found || hasLateEmoji(v.Doc())
	}
	if !found || !hasLateEmoji(tv.v.Doc()) {
		t.Errorf("late emoji: surface %v, text view %v", found, hasLateEmoji(tv.v.Doc()))
	}
}

// plain_text with a character mrkdwn reads ("Q&A") still draws its emoji,
// and emoji: false draws none.
func testPlainTextEmoji(t *testing.T) {
	h, app := visibleHost()
	app.S.CustomEmoji.Put("late-fixture", lateEmojiURL)
	d := docOfText(h, Text{Type: "plain_text", Text: "Q&amp;A *now* :late-fixture:"})
	if !hasLateEmoji(d) || !strings.HasPrefix(richtext.PlainText(d), "Q&A *now*") {
		t.Errorf("%+v", d)
	}
	off := false
	if hasLateEmoji(docOfText(h, Text{Type: "plain_text", Text: "a :late-fixture:", Emoji: &off})) || textOf(&Text{Text: ":tada:", Emoji: &off}) != ":tada:" {
		t.Error("emoji: false drew an emoji")
	}
}

// A long input label and a long error take the lines they need instead of
// drawing over the control and the next block.
func testInputBlockWraps(t *testing.T) {
	h, _ := visibleHost()
	input := func(label string) map[string]any {
		return map[string]any{"type": "input", "block_id": "i", "label": rhythmText(label),
			"element": map[string]any{"type": "plain_text_input", "action_id": "a"}}
	}
	s, short := modalSurface(t, h, input("Name"))
	if _, long := modalSurface(t, h, input(strings.Repeat("a long synthetic label ", 10))); long < short+22 {
		t.Errorf("a wrapping label's block is %d high, a short one's %d", long, short)
	}
	s.errs["i"] = "No."
	one := s.Layout(visGtx(480)).Size.Y
	s.errs["i"] = strings.Repeat("a long synthetic error ", 12)
	if two := s.Layout(visGtx(480)).Size.Y; two < one+18 {
		t.Errorf("a wrapping error's block is %d high, a one-line one's %d", two, one)
	}
}

// Picking a row of a multi external select clears the search, which
// empties the list: the frame of the click draws no row that is gone.
func testMultiSelectPickClearsRows(t *testing.T) {
	h, _ := visibleHost()
	s, _ := modalSurface(t, h, map[string]any{"type": "input", "block_id": "i", "label": rhythmText("Pick"),
		"element": map[string]any{"type": "multi_external_select", "action_id": "a"}})
	b := &s.blocks[0]
	m := &selectMenu{w: s.widget(b, b.Element), query: "abc"}
	for _, v := range []string{"a", "b"} {
		m.items = append(m.items, item{opt: &Option{Text: Text{Type: "plain_text", Text: v}, Value: v}, label: v})
	}
	m.rows = make([]tap, 2)
	var r input.Router
	frame := func() {
		gtx := visGtx(480)
		gtx.Source = r.Source()
		m.Layout(gtx)
		r.Frame(gtx.Ops)
	}
	frame()
	pt := f32.Pt(100, 62) // the first row: a 28px field, 4 and 12px, half of 36
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt})
	frame()
	if got := m.w.value().SelectedOptions; len(got) != 1 || got[0].Value != "a" || len(m.items) != 0 {
		t.Errorf("picked %+v, %d rows left", got, len(m.items))
	}
}

// .p-section_block__fields sits 12px under the section's text
// (:not(:first-child){margin-top:12px}), 0 in a modal view. Synthetic.
func testSectionFieldsMarginLikeSlack(t *testing.T) {
	h, _ := visibleHost()
	text := map[string]any{"type": "mrkdwn", "text": "A section"}
	fields := []any{map[string]any{"type": "mrkdwn", "text": "a field"}}
	// what the fields add under the text
	added := func(typ string) int {
		_, with := kindSurface(t, h, typ, map[string]any{"type": "section", "text": text, "fields": fields})
		_, without := kindSurface(t, h, typ, map[string]any{"type": "section", "text": text})
		return with - without
	}
	if got := added("home") - added("modal"); got != 12 {
		t.Errorf("App Home's fields sit %dpx further under the text than a modal's, want 12", got)
	}
}

// A video block's spacing is VideoBlock's own (.p-video_block__body{padding:
// 8px 0}), which richview's VideoBlock draws (TestVideoBlockLikeSlack): a
// modal, App Home or a message's surface adds none of its own around it, so
// the player sits 8dp from its neighbours, not 16 (review of expand-more).

// A modal's body is Slack's ViewBlocks with its props: the view (as Slack's
// client keeps it: id, type, appId, botId, blocks…), containerContext
// "modal". OwlMode reads view.appId and view.blocks to add Save in Taut.
func testViewBlocksProps(t *testing.T) {
	v := &core.View{ID: "V0OWL", Type: "modal", AppID: "A0C5L27PB9P", BotID: "B0OWL", TeamID: "T0266FRGM",
		AppInstalledTeamID: "T0266FRGM", CallbackID: "confess", Blocks: json.RawMessage(`[{"type":"section","text":{"type":"mrkdwn","text":"hi"}}]`)}
	p := modalView{v: v}.props()
	if p["containerContext"] != "modal" || p["containerId"] != "V0OWL" || p["viewContextTeamId"] != "T0266FRGM" {
		t.Errorf("props %v", p)
	}
	view := p.Map("view")
	if view.StrOr("appId", "") != "A0C5L27PB9P" || view.StrOr("id", "") != "V0OWL" || view.StrOr("botId", "") != "B0OWL" || view.StrOr("type", "") != "modal" {
		t.Errorf("view %v", view)
	}
	b, _ := json.Marshal(p)
	var back struct {
		View struct {
			Blocks []map[string]any `json:"blocks"`
		} `json:"view"`
	}
	if err := json.Unmarshal(b, &back); err != nil || len(back.View.Blocks) != 1 || back.View.Blocks[0]["type"] != "section" {
		t.Errorf("view.blocks don't reach JS as Slack's blocks: %s (%v)", b, err)
	}
	if empty := (modalView{v: &core.View{ID: "V2"}}).props().Map("view"); empty["blocks"] == nil {
		t.Error("a view with no blocks has no blocks array")
	}
}

// visible_to_user_ids on every surface. Only the Actions block reads it
// (boot-shared /jJF maybeRenderActionsElement): a button or checkboxes
// whose list leaves out the viewer isn't drawn, but it still counts for
// "+ N more" (seven or more elements) and takes one of the first five
// places. A section's accessory and an input's element draw for everyone
// (Section bzDH, InputBlock h/Gw).

// visibleHost is a host whose viewer is USELF.
func visibleHost() (*agentHost, *core.App) {
	app := core.New(slack.New(slack.Creds{Token: "xoxc-test", UserID: "USELF", Team: "T1"}), store.New(""))
	return &agentHost{app: app, th: theme.New(false)}, app
}

func visBtn(id string, vis ...string) map[string]any {
	b := map[string]any{"type": "button", "action_id": id, "text": map[string]any{"type": "plain_text", "text": id}}
	if len(vis) > 0 {
		b["visible_to_user_ids"] = vis
	}
	return b
}

func visGtx(w int) layout.Context {
	return layout.Context{Ops: new(op.Ops), Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(w, 1<<20)}}
}

// testMessageVisibleTo: in a message, an actions block of seven with
// two hidden among the first five draws the three visible ones of those
// five and "+ 2 more"; a section's accessory listing someone else draws.
func testMessageVisibleTo(t *testing.T) {
	h, app := visibleHost()
	msgsMu.Lock()
	msgs, cur, revs = map[string]*Message{}, map[string]string{}, map[string][]string{}
	msgsMu.Unlock()
	blocks := []any{
		map[string]any{"type": "actions", "block_id": "a", "elements": []any{
			visBtn("b0", "U2"), visBtn("b1"), visBtn("b2", "U2"), visBtn("b3"), visBtn("b4"), visBtn("b5"), visBtn("b6")}},
		map[string]any{"type": "section", "block_id": "s", "text": map[string]any{"type": "mrkdwn", "text": "Approve?"},
			"accessory": visBtn("acc", "U2")},
	}
	raw, _ := json.Marshal(blocks)
	sm := slack.Message{TS: "1762520000.000901", User: "U2", Blocks: raw}
	m := core.Message{TS: sm.TS, Channel: "C0VISIBLE", User: "U2", Blocks: raw, Doc: richtext.FromMessage(app.S, &sm)}
	me := MessageElements(h, &m)
	if me == nil {
		t.Fatal("not interactive")
	}
	if len(m.Doc.Blocks) != 2 {
		t.Fatalf("%d blocks, want the actions and the section", len(m.Doc.Blocks))
	}
	acts, sec := m.Doc.Blocks[0], m.Doc.Blocks[1]
	gtx := visGtx(720)
	sz, _ := me.ElementsSize(acts.Buttons, 720, false, gtx.Metric)
	me.LayoutElements(fixed(gtx, sz), acts.Buttons, false)
	var drawn []string
	for _, id := range []string{"b0", "b1", "b2", "b3", "b4", "b5", "b6"} {
		if w := me.ws["a\x00"+id]; w != nil && w.main.sz != (image.Point{}) {
			drawn = append(drawn, id)
		}
	}
	if want := []string{"b1", "b3", "b4"}; !slices.Equal(drawn, want) {
		t.Errorf("drawn %v, want %v", drawn, want)
	}
	rs := me.RunRects("a")
	moreW := measure(gtx, h.th, 13, theme.Bold, "+ 2 more") + 2*dp(gtx, 12)
	if len(rs) != 4 || rs[3].Dx() != moreW {
		t.Errorf("run %v, want three buttons and a %dpx \"+ 2 more\"", rs, moreW)
	}
	if len(sec.Buttons) != 1 || sec.Buttons[0].ActionID != "acc" {
		t.Fatalf("section accessory %+v, want acc", sec.Buttons)
	}
	asz, _ := me.ElementsSize(sec.Buttons, 720, true, gtx.Metric)
	me.LayoutElements(fixed(gtx, asz), sec.Buttons, true)
	if w := me.ws["s\x00acc"]; w == nil || w.main.sz == (image.Point{}) {
		t.Error("the section's accessory isn't drawn")
	}
}

// testSurfaceVisibleTo: in a modal and in App Home, an actions block's
// hidden button gets no widget; a section's accessory and an input's
// checkboxes listing someone else draw.
func testSurfaceVisibleTo(t *testing.T) {
	h, _ := visibleHost()
	cbs := map[string]any{"type": "checkboxes", "action_id": "in", "visible_to_user_ids": []string{"U2"},
		"options": []any{map[string]any{"text": map[string]any{"type": "plain_text", "text": "x"}, "value": "x"}}}
	blocks := []any{
		map[string]any{"type": "actions", "block_id": "a", "elements": []any{visBtn("mine", "USELF"), visBtn("theirs", "U2")}},
		map[string]any{"type": "section", "block_id": "s", "text": map[string]any{"type": "mrkdwn", "text": "Approve?"},
			"accessory": visBtn("acc", "U2")},
		map[string]any{"type": "input", "block_id": "i", "label": map[string]any{"type": "plain_text", "text": "Pick"}, "element": cbs},
	}
	raw, _ := json.Marshal(blocks)
	for _, typ := range []string{"modal", "home"} {
		s := newSurface(h, &core.View{Type: typ, Blocks: raw})
		s.Layout(visGtx(480))
		var got []string
		for _, k := range []string{"a\x00mine\x00button", "a\x00theirs\x00button", "s\x00acc\x00button", "i\x00in\x00checkboxes"} {
			if s.ws[k] != nil {
				got = append(got, k[2:])
			}
		}
		if want := []string{"mine\x00button", "acc\x00button", "in\x00checkboxes"}; !slices.Equal(got, want) {
			t.Errorf("%s: widgets %q, want %q", typ, got, want)
		}
	}
}
