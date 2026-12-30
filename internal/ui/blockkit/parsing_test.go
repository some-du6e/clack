package blockkit

import (
	"encoding/json"
	"fmt"
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/theme"
)

func TestParsedBlocks(t *testing.T) {
	t.Run("ParseAndFind", testParseAndFind)
	t.Run("Validate", testValidate)
	t.Run("DialogBlocks", testDialogBlocks)
	t.Run("StripMrkdwn", testStripMrkdwn)
	t.Run("MergeRichText", testMergeRichText)
	t.Run("FileInputState", testFileInputState)
	t.Run("SpeedbumpDirty", testSpeedbumpDirty)
	t.Run("ConditionElements", testConditionElements)
	t.Run("NestedBlockElements", testNestedBlockElements)
	t.Run("CardElements", testCardElements)
	t.Run("SurfaceNestedElements", testSurfaceNestedElements)
	t.Run("NestedElementsRichview", testNestedElementsRichview)
	t.Run("SurfaceNestedClick", testSurfaceNestedClick)
	t.Run("ParseBlocksPartByPart", testParseBlocksPartByPart)
	t.Run("ParseBlocksNestingCap", testParseBlocksNestingCap)
	t.Run("RichEdgesParsedOnce", testRichEdgesParsedOnce)
}

// Synthetic fixtures only (scraping policy).

const testBlocks = `[
 {"type":"section","block_id":"s1","text":{"type":"mrkdwn","text":"Hi"},"accessory":{"type":"button","action_id":"b1","text":{"type":"plain_text","text":"Click"},"value":"v1","style":"primary"}},
 {"type":"actions","block_id":"a1","elements":[
   {"type":"static_select","action_id":"sel","placeholder":{"type":"plain_text","text":"Pick"},"options":[{"text":{"type":"plain_text","text":"A"},"value":"a"},{"text":{"type":"plain_text","text":"B"},"value":"b","description":{"type":"plain_text","text":"bee"}}]},
   {"type":"overflow","action_id":"ov","options":[{"text":{"type":"plain_text","text":"Edit"},"value":"e"}]},
   {"type":"datepicker","action_id":"dp","initial_date":"2026-11-07"},
   {"type":"checkboxes","action_id":"cb","options":[{"text":{"type":"mrkdwn","text":"*One*"},"value":"1"}]}
 ]},
 {"type":"input","block_id":"i1","label":{"type":"plain_text","text":"Name"},"element":{"type":"plain_text_input","action_id":"t","initial_value":"Ada"}},
 {"type":"input","block_id":"i2","optional":true,"label":{"type":"plain_text","text":"Who"},"element":{"type":"multi_users_select","action_id":"u"}}
]`

func testParseAndFind(t *testing.T) {
	bs := ParseBlocks(json.RawMessage(testBlocks))
	if len(bs) != 4 || len(bs[1].Elements) != 4 {
		t.Fatalf("parse: %d blocks, %d elements", len(bs), len(bs[1].Elements))
	}
	r, ok := find(bs, "a1", "sel")
	if !ok || r.el.Type != "static_select" || len(r.el.Options) != 2 || r.el.Options[1].Description.Text != "bee" {
		t.Fatalf("find: %+v", r)
	}
	if len(r.el.Options[0].Raw) == 0 {
		t.Error("option raw kept")
	}
	if _, ok := find(bs, "s1", "b1"); !ok {
		t.Error("accessory")
	}
	if _, ok := find(bs, "i1", "t"); !ok {
		t.Error("input element")
	}
}

func TestActionPayloads(t *testing.T) {
	bs := ParseBlocks(json.RawMessage(testBlocks))
	btn, _ := find(bs, "s1", "b1")
	got := string(actionPayload("s1", btn.el, nil))
	want := `{"action_id":"b1","block_id":"s1","style":"primary","text":{"type":"plain_text","text":"Click"},"type":"button","value":"v1"}`
	if got != want {
		t.Errorf("button:\n got %s\nwant %s", got, want)
	}
	sel, _ := find(bs, "a1", "sel")
	v := initialValue(sel.el)
	o := sel.el.Options[1]
	v.SelectedOption = &o
	got = string(actionPayload("a1", sel.el, v))
	if !strings.Contains(got, `"selected_option":{"text":{"type":"plain_text","text":"B"},"value":"b","description":{"type":"plain_text","text":"bee"}}`) ||
		!strings.Contains(got, `"placeholder":{"type":"plain_text","text":"Pick"}`) || !strings.Contains(got, `"type":"static_select"`) {
		t.Errorf("select: %s", got)
	}
	ov, _ := find(bs, "a1", "ov")
	got = string(overflowPayload("a1", ov.el, &ov.el.Options[0]))
	if got != `{"action_id":"ov","block_id":"a1","selected_option":{"text":{"type":"plain_text","text":"Edit"},"value":"e"},"type":"overflow"}` {
		t.Errorf("overflow: %s", got)
	}
	dp, _ := find(bs, "a1", "dp")
	got = string(actionPayload("a1", dp.el, initialValue(dp.el)))
	if !strings.Contains(got, `"selected_date":"2026-11-07"`) || !strings.Contains(got, `"initial_date":"2026-11-07"`) {
		t.Errorf("datepicker: %s", got)
	}
}

func TestValuesJSON(t *testing.T) {
	bs := ParseBlocks(json.RawMessage(testBlocks))
	vs := Values{}
	initValues(vs, bs)
	// message state: only set values, plus checkboxes (Slack always
	// reports them)
	var msg map[string]map[string]map[string]any
	_ = json.Unmarshal(vs.JSON(true), &msg)
	if _, ok := msg["a1"]["sel"]; ok {
		t.Error("unset select in message state")
	}
	if cb, ok := msg["a1"]["cb"]; !ok || cb["type"] != "checkboxes" {
		t.Errorf("checkboxes: %v", msg)
	}
	if msg["a1"]["dp"]["selected_date"] != "2026-11-07" {
		t.Errorf("date: %v", msg["a1"]["dp"])
	}
	// modal state: every input, in view.state.values shape
	var all map[string]map[string]map[string]any
	_ = json.Unmarshal(vs.JSON(false), &all)
	if all["i1"]["t"]["value"] != "Ada" || all["i1"]["t"]["type"] != "plain_text_input" {
		t.Errorf("text: %v", all["i1"])
	}
	if us, ok := all["i2"]["u"]["selected_users"].([]any); !ok || len(us) != 0 {
		t.Errorf("multi users: %v", all["i2"])
	}
	if all["a1"]["sel"]["selected_option"] != nil {
		t.Errorf("empty select: %v", all["a1"]["sel"])
	}
}

func testValidate(t *testing.T) {
	bs := ParseBlocks(json.RawMessage(`[{"type":"input","block_id":"i","label":{"type":"plain_text","text":"L"},"element":{"type":"plain_text_input","action_id":"t"}},
	 {"type":"input","block_id":"e","optional":true,"label":{"type":"plain_text","text":"E"},"element":{"type":"email_text_input","action_id":"m"}}]`))
	s := &Surface{blocks: bs, vals: Values{}, errs: map[string]string{}, h: nil}
	initValues(s.vals, bs)
	s.vals.get("e", "m").Text = "not-an-email"
	ok := s.validate()
	if ok || s.errs["i"] == "" || s.errs["e"] == "" {
		t.Errorf("validate: ok=%v errs=%v", ok, s.errs)
	}
}

func testDialogBlocks(t *testing.T) {
	out := dialogBlocks(json.RawMessage(`[{"type":"text","label":"Title","name":"title","value":"x","max_length":20},
		{"type":"textarea","label":"Body","name":"body","optional":true},
		{"type":"select","label":"Kind","name":"kind","value":"b","options":[{"label":"A","value":"a"},{"label":"B","value":"b"}]},
		{"type":"select","label":"Who","name":"who","data_source":"users"}]`))
	bs := ParseBlocks(out)
	if len(bs) != 4 || bs[0].Element.Type != "plain_text_input" || bs[0].Element.initialText() != "x" || bs[0].Element.MaxLength != 20 {
		t.Fatalf("text: %s", out)
	}
	if !bs[1].Element.Multiline || !bs[1].Optional {
		t.Errorf("textarea: %+v", bs[1])
	}
	if bs[2].Element.Type != "static_select" || bs[2].Element.InitialOption == nil || bs[2].Element.InitialOption.Value != "b" {
		t.Errorf("select: %+v", bs[2].Element)
	}
	if bs[3].Element.Type != "users_select" {
		t.Errorf("users: %+v", bs[3].Element)
	}
}

func testStripMrkdwn(t *testing.T) {
	if got := stripMrkdwn("*bold* _it_ <https://x.y|link> `c`"); got != "bold it link c" {
		t.Errorf("got %q", got)
	}
	if timeLabel("15:30") != "3:30 PM" || timeLabel("00:05") != "12:05 AM" || dateLabel("2026-11-07") != "Nov 7, 2026" {
		t.Error("labels")
	}
}

func testMergeRichText(t *testing.T) {
	in := `[{"type":"rich_text","block_id":"a","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"hi"}]}]},
	 {"type":"header","text":{"type":"plain_text","text":"Head"}},{"type":"divider"},
	 {"type":"rich_text","block_id":"b","elements":[{"type":"rich_text_list","style":"bullet","elements":[]}]}]`
	out := string(mergeRichText(json.RawMessage(in)))
	if !strings.HasPrefix(out, `{"elements":[{"type":"rich_text_section"`) || !strings.Contains(out, `"text":"Head"`) ||
		!strings.Contains(out, `rich_text_list`) || !strings.HasSuffix(out, `"type":"rich_text"}`) {
		t.Errorf("merge: %s", out)
	}
}

func testFileInputState(t *testing.T) {
	v := &Value{Type: "file_input"}
	if !v.empty() || string(mustJSON(v.stateJSON())) != `{"files":[],"type":"file_input"}` {
		t.Errorf("empty: %s", mustJSON(v.stateJSON()))
	}
	v.Files = []json.RawMessage{json.RawMessage(`{"id":"F1"}`)}
	if v.empty() || string(mustJSON(v.stateJSON())) != `{"files":[{"id":"F1"}],"type":"file_input"}` {
		t.Errorf("files: %s", mustJSON(v.stateJSON()))
	}
}

func testSpeedbumpDirty(t *testing.T) {
	bs := `[{"type":"input","block_id":"i","label":{"type":"plain_text","text":"L"},"element":{"type":"plain_text_input","action_id":"t","initial_value":"a"}}]`
	s := &Surface{}
	s.set(&core.View{ID: "V", Type: "modal", Blocks: json.RawMessage(bs)}, false)
	if s.dirty() {
		t.Fatal("fresh view dirty")
	}
	s.vals.get("i", "t").Text = "b"
	if !s.dirty() {
		t.Fatal("edit not dirty")
	}
	s.vals.get("i", "t").Text = "a"
	if s.dirty() {
		t.Fatal("reverted edit dirty")
	}
}

// testConditionElements: every surface expands condition blocks before it
// looks its elements up (CRur useExpandedConditionBlocks in VoyB, +Yyz
// and WSwB), so the desktop case's actions button is a drawn element
// widget in a message, a modal and App Home.
func testConditionElements(t *testing.T) {
	h, app := visibleHost()
	msgsMu.Lock()
	msgs, cur, revs = map[string]*Message{}, map[string]string{}, map[string][]string{}
	msgsMu.Unlock()
	when := func(client string, bid, aid string) map[string]any {
		return map[string]any{"conditions": []any{map[string]any{"type": "client", "op": "=", "value": client}},
			"blocks": []any{map[string]any{"type": "actions", "block_id": bid, "elements": []any{visBtn(aid)}}}}
	}
	raw, _ := json.Marshal([]any{map[string]any{"type": "condition", "cases": []any{when("ios", "a0", "ios"), when("desktop", "a1", "go")}}})
	sm := slack.Message{TS: "1762520000.000902", User: "U2", Blocks: raw}
	m := core.Message{TS: sm.TS, Channel: "C0COND", User: "U2", Blocks: raw, Doc: richtext.FromMessage(app.S, &sm)}
	me := MessageElements(h, &m)
	if me == nil || len(m.Doc.Blocks) != 1 || m.Doc.Blocks[0].Kind != richtext.Actions {
		t.Fatalf("host %v, blocks %+v", me != nil, m.Doc.Blocks)
	}
	gtx := visGtx(720)
	bs := m.Doc.Blocks[0].Buttons
	sz, _ := me.ElementsSize(bs, 720, false, gtx.Metric)
	me.LayoutElements(fixed(gtx, sz), bs, false)
	if w := me.ws["a1\x00go"]; w == nil || w.main.sz == (image.Point{}) {
		t.Error("message: the desktop case's button isn't a drawn widget")
	}
	for _, typ := range []string{"modal", "home"} {
		s := newSurface(h, &core.View{Type: typ, Blocks: raw})
		s.Layout(visGtx(480))
		if w := s.ws["a1\x00go\x00button"]; w == nil || w.main.sz == (image.Point{}) {
			t.Errorf("%s: the desktop case's button isn't a drawn widget", typ)
		}
		if s.ws["a0\x00ios\x00button"] != nil {
			t.Errorf("%s: the ios case drew", typ)
		}
	}
}

// Karim (2026-11-18): an app's "Inspect message" modal drew "Here's the
// raw JSON from that message: ```{ …" with its backticks and no code
// block. A section's text, a field and an input's hint are Slack's
// MrkdwnElement (boot-shared WoLU), which hands a mrkdwn text to Mrkdwn
// (JOT5) and TSF as it is, whatever its verbatim (an app showing raw JSON
// sets it): verbatim only tells Slack's server not to link the names and
// URLs in it. So the ``` block is a code block, verbatim or not, in a
// modal and in App Home alike (both are Surfaces).
func TestModalMrkdwnVerbatim(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	h := &bkHost{a: core.New(slack.New(fs.Creds()), store.New("")), th: theme.New(false)}
	const text = "Here's the raw JSON from that message: ```{\n  \"type\": \"message\",\n  \"text\": \"*hi*\"\n}```"
	for _, verbatim := range []bool{false, true} {
		d := docOfText(h, Text{Type: "mrkdwn", Text: text, Verbatim: verbatim})
		var kinds []richtext.BlockKind
		for _, b := range d.Blocks {
			kinds = append(kinds, b.Kind)
		}
		if len(d.Blocks) != 2 || d.Blocks[0].Kind != richtext.Paragraph || d.Blocks[1].Kind != richtext.Preformatted {
			t.Errorf("verbatim %v: blocks %v (%q), want the line and a code block", verbatim, kinds, richtext.PlainText(d))
			continue
		}
		if s := richtext.PlainText(richtext.Doc{Blocks: d.Blocks[:1]}); strings.Contains(s, "`") {
			t.Errorf("verbatim %v: the line %q has backticks", verbatim, s)
		}
		code := richtext.PlainText(richtext.Doc{Blocks: d.Blocks[1:]})
		if !strings.Contains(code, `"text": "*hi*"`) || strings.Contains(code, "`") {
			t.Errorf("verbatim %v: the code block %q, want the JSON as it is (no bold inside)", verbatim, code)
		}
	}
	// plain_text stays plain: its backticks are text
	if d := docOfText(h, Text{Type: "plain_text", Text: "a ```b``` c"}); len(d.Blocks) != 1 || !strings.Contains(richtext.PlainText(d), "```b```") {
		t.Errorf("plain_text: %q", richtext.PlainText(d))
	}
}

// Elements inside other blocks are live. Slack renders a container's and
// a callout's child_blocks and a fallback's payload through the surface's
// renderables with its onAction (Container yWQF's childBlocks slot,
// Callout's createRenderBlocks a+Oj, Q5CE resolveFallback), so their
// buttons send block_actions with the child block's id.

// testNestedBlockElements: in a message, a container's actions buttons,
// a callout's section accessory and a fallback payload's section
// accessory each draw, and a click sends block_actions with the child
// block's id and the message container.
func testNestedBlockElements(t *testing.T) {
	e := newBKEnv(t, false, false)
	ts := e.fs.GalleryElementsTS()
	e.show("nested")
	n := 0
	for _, c := range []struct{ bid, aid, text, value string }{
		{"bk_nested_actions", "nested_go", "Ship it", "go"},
		{"bk_nested_actions", "nested_wait", "Wait", "wait"},
		{"bk_nested_callout_sec", "nested_callout", "Approve", "yes"},
		{"bk_nested_fallback", "nested_fallback", "Retry", "retry"},
	} {
		e.idle(c.bid)
		e.clickEl(c.bid, c.aid)
		n++
		got := e.calls(n)[n-1]
		sameJSON(t, c.aid, got.Actions, []any{map[string]any{"type": "button", "block_id": c.bid, "action_id": c.aid,
			"text": pt(c.text), "value": c.value}})
		sameJSON(t, c.aid+" container", got.Container, map[string]any{"type": "message", "message_ts": ts["nested"],
			"channel_id": fakeslack.GalleryChannelID, "is_ephemeral": false})
	}
	// nested in an attachment's container: the attachment's container
	// (AttachmentBlocks' containerActionsPayload: message_attachment with
	// its attachment_id, for every action from its renderer)
	e.idle("bk_nested_att_actions")
	e.clickEl("bk_nested_att_actions", "nested_att_go")
	n++
	got := e.calls(n)[n-1]
	sameJSON(t, "attachment's nested action", got.Actions, []any{map[string]any{"type": "button", "block_id": "bk_nested_att_actions",
		"action_id": "nested_att_go", "text": pt("Deploy"), "value": "deploy"}})
	sameJSON(t, "attachment's nested container", got.Container, map[string]any{"type": "message_attachment", "message_ts": ts["nested"],
		"attachment_id": 1, "channel_id": fakeslack.GalleryChannelID, "is_ephemeral": false})
}

// testCardElements: a card's action is a live element (Card's actions
// render through the SUI renderer with the block's onAction): it draws,
// and a click sends block_actions with the card's block id.
func testCardElements(t *testing.T) {
	e := newBKEnv(t, false, false)
	ts := e.fs.GalleryElementsTS()
	e.show("nested")
	e.clickEl("bk_nested_card", "nested_card")
	got := e.calls(1)[0]
	sameJSON(t, "card action", got.Actions, []any{map[string]any{"type": "button", "block_id": "bk_nested_card", "action_id": "nested_card",
		"text": pt("Open"), "value": "open"}})
	sameJSON(t, "card container", got.Container, map[string]any{"type": "message", "message_ts": ts["nested"],
		"channel_id": fakeslack.GalleryChannelID, "is_ephemeral": false})
}

// testSurfaceNestedElements: in a modal and in App Home, a container's
// actions child, a callout's section accessory and a card's action are the surface's own
// element widgets (drawn through richview's Elements host), not
// richview's static buttons, which only open links.
func testSurfaceNestedElements(t *testing.T) {
	h, _ := visibleHost()
	blocks := []any{
		map[string]any{"type": "container", "block_id": "c1", "title": map[string]any{"type": "plain_text", "text": "Deploy"},
			"child_blocks": []any{map[string]any{"type": "actions", "block_id": "a1", "elements": []any{visBtn("go")}}}},
		map[string]any{"type": "callout", "block_id": "c2", "background_color": "blue",
			"child_blocks": []any{map[string]any{"type": "section", "block_id": "s1",
				"text": map[string]any{"type": "mrkdwn", "text": "Approve?"}, "accessory": visBtn("ok")}}},
		map[string]any{"type": "card", "block_id": "k1", "title": map[string]any{"type": "plain_text", "text": "A card"},
			"actions": []any{visBtn("cardgo")}},
	}
	raw, _ := json.Marshal(blocks)
	for _, typ := range []string{"modal", "home"} {
		s := newSurface(h, &core.View{Type: typ, Blocks: raw})
		s.Layout(visGtx(480))
		for _, k := range []string{"a1\x00go\x00button", "s1\x00ok\x00button", "k1\x00cardgo\x00button"} {
			if w := s.ws[k]; w == nil || w.main.sz == (image.Point{}) {
				t.Errorf("%s: %q isn't a drawn element widget", typ, k)
			}
		}
	}
}

// testNestedElementsRichview: richview's own container, callout and
// fallback layout, with the message as its Elements host, gives every
// nested button a drawn widget.
func testNestedElementsRichview(t *testing.T) {
	e := newBKEnv(t, false, false)
	m := e.msgs["nested"]
	me := MessageElements(e.h, &m)
	v := richview.New(m.Doc, richview.Options{Elements: me})
	for range 2 {
		v.Layout(e.context(), styleFor(e.h.th, e.h.img), &surfHandler{h: e.h})
	}
	for _, k := range []string{"bk_nested_actions\x00nested_go", "bk_nested_actions\x00nested_wait",
		"bk_nested_callout_sec\x00nested_callout", "bk_nested_fallback\x00nested_fallback", "bk_nested_card\x00nested_card"} {
		if w := me.ws[k]; w == nil || w.main.sz == (image.Point{}) {
			t.Errorf("%q isn't drawn", k)
		}
	}
}

// testSurfaceNestedClick: in a modal a fallback payload's button and a
// container child's button are the surface's own elements: Q5CE's
// resolveFallback renders the payload, and Container its child_blocks,
// with the view's onAction, so a press sends block_actions with the child
// block's id and the view's container.
func testSurfaceNestedClick(t *testing.T) {
	e := newBKEnv(t, false, false)
	raw, _ := json.Marshal([]any{
		map[string]any{"type": "container", "block_id": "c1", "title": map[string]any{"type": "plain_text", "text": "Deploy"},
			"child_blocks": []any{map[string]any{"type": "actions", "block_id": "a1", "elements": []any{visBtn("go")}}}},
		map[string]any{"type": "fallback_canary", "block_id": "f1", "fallback": []any{map[string]any{"type": "section", "block_id": "s1",
			"text": map[string]any{"type": "mrkdwn", "text": "Approve?"}, "accessory": visBtn("ok")}}},
	})
	// a view's actions go out with its app's bot as the service
	// (ViewContainer: bot_id, else invalid_service_id before any request)
	v := &core.View{ID: "V0FAKENEST", RootViewID: "V0FAKENEST", Type: "modal", BotID: "B0FAKENEST", AppID: "A0FAKENEST",
		Title: mustJSON(Text{Type: "plain_text", Text: "Nested"}), Close: mustJSON(Text{Type: "plain_text", Text: "Cancel"}), Blocks: raw}
	st := newStack(e.h, v)
	e.h.ShowOverlay(st)
	for range 3 {
		e.frame()
	}
	s := st.views[len(st.views)-1]
	n := len(e.fs.BlockActionCalls())
	for _, c := range []struct{ bid, aid string }{{"s1", "ok"}, {"a1", "go"}} {
		w := s.ws[c.bid+"\x00"+c.aid+"\x00button"]
		if w == nil || w.main.sz == (image.Point{}) {
			t.Fatalf("%s/%s isn't a drawn element of the modal (widget %v)", c.bid, c.aid, w)
		}
		w.press()
		n++
		got := e.calls(n)[n-1]
		if len(got.Actions) != 1 || got.Actions[0]["block_id"] != c.bid || got.Actions[0]["action_id"] != c.aid || got.Actions[0]["type"] != "button" {
			t.Errorf("%s: actions %v, want the button with block_id %s", c.aid, got.Actions, c.bid)
		}
		if got.Container["type"] != "view" || got.Container["view_id"] != "V0FAKENEST" {
			t.Errorf("%s's container %v, want the view V0FAKENEST", c.aid, got.Container)
		}
		e.until(c.bid+"'s action answered", 10*time.Second, func() bool { e.frame(); return !s.loading(c.bid) })
	}
}

// testParseBlocksPartByPart: a block that doesn't decode (a section whose
// text is a string) drops only itself, and a container's callout keeps its
// button among the nested blocks.
func testParseBlocksPartByPart(t *testing.T) {
	bs := ParseBlocks(json.RawMessage(`[
		{"type":"section","block_id":"a","text":{"type":"mrkdwn","text":"one"}},
		{"type":"section","block_id":"bad","text":"not an object"},
		{"type":"container","block_id":"c","child_blocks":[
			{"type":"callout","block_id":"co","child_blocks":[
				{"type":"actions","block_id":"act","elements":[{"type":"button","action_id":"go","text":{"type":"plain_text","text":"Go"}}]}]}]}]`))
	var ids []string
	for _, b := range bs {
		ids = append(ids, b.BlockID)
	}
	if strings.Join(ids, ",") != "a,c" {
		t.Fatalf("top-level blocks %v, want a and c", ids)
	}
	if _, ok := find(bs, "act", "go"); !ok {
		t.Errorf("the callout's button inside the container wasn't found")
	}
}

// testParseBlocksNestingCap: blocks inside blocks are followed maxNesting
// levels down, as richtext follows fallbacks; deeper ones are dropped.
func testParseBlocksNestingCap(t *testing.T) {
	inner := `{"type":"actions","block_id":"act","elements":[{"type":"button","action_id":"go","text":{"type":"plain_text","text":"Go"}}]}`
	for _, c := range []struct {
		levels int
		found  bool
	}{{maxNesting, true}, {maxNesting + 1, false}} {
		raw := inner
		for range c.levels {
			raw = `{"type":"container","child_blocks":[` + raw + `]}`
		}
		bs := ParseBlocks(json.RawMessage("[" + raw + "]"))
		if _, ok := find(bs, "act", "go"); ok != c.found {
			t.Errorf("%d containers deep: button found %v, want %v", c.levels, ok, c.found)
		}
	}
}

// A rich_text block's edge elements, whose margins collapse through it
// (blockMargins), are read when the block decodes, not from its JSON on
// every Layout (review of bk-modal-spacing, 2026-11-22: twice a frame).
// Synthetic blocks.

func testRichEdgesParsedOnce(t *testing.T) {
	h, _ := visibleHost()
	r := rhythmBlocks()
	raw, err := json.Marshal([]any{r.para, r.pre})
	if err != nil {
		t.Fatal(err)
	}
	bs := ParseBlocks(raw)
	if len(bs) != 2 {
		t.Fatalf("%d blocks, want 2", len(bs))
	}
	if b := bs[1]; b.richFirst != "rich_text_preformatted" || b.richLast != "rich_text_preformatted" {
		t.Errorf("the code block's edges: %q, %q, want rich_text_preformatted both", b.richFirst, b.richLast)
	}
	b := bs[1]
	b.Raw = nil // the margins come from what decoding kept
	s := newSurface(h, &core.View{Type: "modal"})
	if top, bottom, _, _ := s.blockMargins(&b, false); top != 4 || bottom != 4 {
		t.Errorf("a code block's rich_text margins without its JSON: %d, %d, want 4, 4 (.c-mrkdwn__pre)", top, bottom)
	}
}

// surfLinkHost records Slack's Link clicks (the ui root's FollowLink),
// which keeps permalinks and slack: links in the client.
type surfLinkHost struct {
	Host
	follows, jumps []string
}

func (h *surfLinkHost) JumpToMessage(ch, ts, thread string) {
	h.jumps = append(h.jumps, ch+" "+ts+" "+thread)
}

func (h *surfLinkHost) FollowLink(u string, openRoot bool) bool {
	h.follows = append(h.follows, fmt.Sprintf("%s openRoot=%v", u, openRoot))
	return strings.HasPrefix(u, "slack://") || strings.Contains(u, ".slack.com/archives/")
}

// TestSurfaceLinksFollowSlackLinks: a link in a surface's text (a
// modal, an app's Home tab) is Slack's Link click: a permalink goes
// through openPermalink (a mrkdwn link's with openThreadForRootMessage,
// so a thread's parent opens its thread), a slack: link to
// handleDeepLink, anything else to the browser. Clack opened permalinks
// in the browser and dropped slack: links.
func TestSurfaceLinksFollowSlackLinks(t *testing.T) {
	var opened []string
	prev := openURL
	openURL = func(u string) { opened = append(opened, u) }
	t.Cleanup(func() { openURL = prev })
	h := &surfLinkHost{}
	s := &surfHandler{h: h}
	perma := "https://fakeclub.slack.com/archives/C0THPUBLIC1/p1762516000000100"
	deep := "slack://channel?team=T0FAKE&id=C0THPUBLIC1"
	other := "https://example.com/synthetic-docs"
	s.OpenURL(perma)
	s.OpenURL(deep)
	s.OpenURL(other)
	if m, ok := any(s).(interface{ OpenMrkdwnLink(url, text string) }); ok {
		m.OpenMrkdwnLink(perma, "the launch thread")
	} else {
		t.Errorf("a surface's mrkdwn link has no click of its own: a thread's parent wouldn't open its thread")
	}
	want := []string{perma + " openRoot=false", deep + " openRoot=false", other + " openRoot=false", perma + " openRoot=true"}
	if !slices.Equal(h.follows, want) {
		t.Errorf("Link clicks %q\nwant %q", h.follows, want)
	}
	if !slices.Equal(opened, []string{other}) {
		t.Errorf("opened in the browser: %q, want only the link outside Slack", opened)
	}
	// a message_mention pill in a surface is MessageMention: its own ids,
	// never its url
	p, ok := any(s).(interface {
		OpenMessageMention(ch, ts, thread, url string)
	})
	if !ok {
		t.Fatalf("a surface's message_mention pill has no click of its own: it follows its url")
	}
	p.OpenMessageMention("C0THPUBLIC1", "1762516060.000100", "1762516000.000100", other)
	if want := []string{"C0THPUBLIC1 1762516060.000100 1762516000.000100"}; !slices.Equal(h.jumps, want) {
		t.Errorf("the pill's jumps %q, want %q", h.jumps, want)
	}
	if !slices.Equal(opened, []string{other}) || len(h.follows) != 4 {
		t.Errorf("the pill followed its url: opened %q, Link clicks %q", opened, h.follows)
	}
}
