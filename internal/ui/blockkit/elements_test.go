package blockkit

import (
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

func TestElements(t *testing.T) {
	t.Run("SelectQueryResetAndDismiss", testSelectQueryResetAndDismiss)
	t.Run("ButtonLabelLikeSlack", testButtonLabelLikeSlack)
	t.Run("PasswordElement", testPasswordElement)
	t.Run("SplitButtonPrimary", testSplitButtonPrimary)
	t.Run("SplitButtonMenu", testSplitButtonMenu)
	t.Run("SplitButtonDisabledLoading", testSplitButtonDisabledLoading)
}

func TestModalSubmissionLifecycle(t *testing.T) {
	e := newBKEnv(t, false, false)
	s := newStack(e.h, &core.View{ID: "root"})
	root := s.beginSubmit()
	s.update(nil)
	if !s.busy {
		t.Fatal("empty update interrupted submission")
	}
	s.push(&core.View{ID: "child"})
	if s.finishSubmit(root) {
		t.Fatal("accepted root reply after push")
	}
	first := s.beginSubmit()
	s.update(&core.View{ID: "child", Hash: "new"})
	second := s.beginSubmit()
	if s.finishSubmit(first) || !s.busy {
		t.Fatal("old reply interrupted resubmission")
	}
	s.update(&core.View{ID: "root", Hash: "background"})
	if !s.finishSubmit(second) {
		t.Fatal("background update interrupted child submission")
	}
	pending := s.beginSubmit()
	s.close()
	if s.finishSubmit(pending) {
		t.Fatal("accepted reply after close")
	}
}

func testSelectQueryResetAndDismiss(t *testing.T) {
	m := &selectMenu{w: &ew{o: &Surface{}, e: &Element{Type: "external_select"}, open: true}, busy: true, errMsg: "previous query failed", items: []item{{label: "old"}}}
	m.refresh()
	if m.busy || m.errMsg != "" || len(m.items) != 0 {
		t.Fatal("short query retained previous search state")
	}
	gen := m.gen.Load()
	m.Dismiss()
	if m.gen.Load() == gen || m.w.open {
		t.Fatal("dismiss left search active")
	}
}

// ButtonElement's label is PlainText (boot-shared iY3m) through the
// formatter with emoji on unless the text says emoji: false: one space for
// any run of white space (c-button's white-space: nowrap), a standard
// :shortcode: as its emoji, a workspace one as its 16px image, at most 40
// characters then "…"; the button is at least c-button--small's 56px.
// Karim's vote buttons (":upvote:  Upvote", 2026-11-10) showed the
// shortcode as text.
func testButtonLabelLikeSlack(t *testing.T) {
	e := newBKEnv(t, false, false)
	up := e.fs.URL + "img/16x16/upvote.png"
	e.h.a.S.CustomEmoji.Put("upvote", up)
	no := false
	cases := []struct {
		name string
		text *Text
		want []btnRun
	}{
		{"workspace emoji", &Text{Type: "plain_text", Text: ":upvote:  Upvote"}, []btnRun{{url: up}, {text: " Upvote"}}},
		{"standard emoji", &Text{Type: "plain_text", Text: ":tada:   Party  time"}, []btnRun{{text: "🎉 Party time"}}},
		{"unknown shortcode", &Text{Type: "plain_text", Text: ":nope: x"}, []btnRun{{text: ":nope: x"}}},
		{"emoji false", &Text{Type: "plain_text", Text: ":upvote: Upvote", Emoji: &no}, []btnRun{{text: ":upvote: Upvote"}}},
		{"40 characters", &Text{Type: "plain_text", Text: strings.Repeat("a", 45)}, []btnRun{{text: strings.Repeat("a", 40) + "…"}}},
	}
	for _, c := range cases {
		got := buttonRuns(e.h, c.text)
		if len(got) != len(c.want) {
			t.Errorf("%s: runs %+v, want %+v", c.name, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: run %d %+v, want %+v", c.name, i, got[i], c.want[i])
			}
		}
	}
	// widths: the emoji is 16px, not its shortcode; a short label is 56
	me := e.show("buttons")
	gtx := e.context()
	w := newEW(me, &Block{Type: "actions", BlockID: "b"}, &Element{Type: "button", ActionID: "a", Text: &Text{Type: "plain_text", Text: ":upvote:  Upvote"}}, false)
	got := w.size(gtx, 600, false).X
	want := dp(gtx, 16) + measure(gtx, e.h.th, 13, theme.Bold, " Upvote") + 2*dp(gtx, 8)
	if got != want {
		t.Errorf(":upvote: Upvote button %dpx wide, want %d (16px emoji + text + padding)", got, want)
	}
	w = newEW(me, &Block{Type: "actions", BlockID: "b"}, &Element{Type: "button", ActionID: "a", Text: &Text{Type: "plain_text", Text: "OK"}}, false)
	if got := w.size(gtx, 600, false).X; got != dp(gtx, 56) {
		t.Errorf("OK button %dpx wide, want c-button--small's 56", got)
	}
}

// ctaLoaded reports whether the app actions list has come
// (CachedShortcuts, which asks for it the first time).
func ctaLoaded(a *core.App) bool {
	_, ok := a.Interactive().CachedShortcuts()
	return ok
}

// The message menu's Connect to apps: the account's message shortcuts in
// the frecency store's order (the "frecency" pref, which every device
// writes), the first three of them, then the browse row (JuvA e8 over
// 2LNc and qGxq; shortcuts.go).

// ctaActions are the team's app actions: five message shortcuts of two
// synthetic apps, and a global one.
var ctaActions = []any{
	map[string]any{"app_id": "A0CTAONE1", "app_name": "Synthetic Tracker", "team_id": fakeslack.TeamID, "actions": []any{
		map[string]any{"action_id": "X1", "app_id": "A0CTAONE1", "name": "File a bug", "type": "message_action", "callback_id": "x1"},
		map[string]any{"action_id": "X2", "app_id": "A0CTAONE1", "name": "Link to a bug", "type": "message_action", "callback_id": "x2"},
		map[string]any{"action_id": "G1", "app_id": "A0CTAONE1", "name": "New project", "type": "global_action", "callback_id": "g1"},
	}},
	map[string]any{"app_id": "A0CTATWO1", "app_name": "Synthetic Notes", "team_id": fakeslack.TeamID, "actions": []any{
		map[string]any{"action_id": "X3", "app_id": "A0CTATWO1", "name": "Save as a note", "type": "message_action", "callback_id": "x3"},
		map[string]any{"action_id": "X4", "app_id": "A0CTATWO1", "name": "Summarize", "type": "message_action", "callback_id": "x4"},
		map[string]any{"action_id": "X5", "app_id": "A0CTATWO1", "name": "Translate", "type": "message_action", "callback_id": "x5"},
	}},
}

// ctaFrecency is a frecency pref where the listed message actions were
// used count times each, the last a minute ago: the first listed scores
// highest.
func ctaFrecency(ids ...string) string {
	now := time.Now().UnixMilli()
	m := map[string]any{}
	for i, id := range ids {
		n := 9 - 2*i
		visits := make([]int64, 0, n)
		for k := 0; k < n && k < 10; k++ {
			visits = append(visits, now-int64(60000*(k+1)))
		}
		m[id] = map[string]any{"id": id, "count": n, "visits": visits}
	}
	b, _ := json.Marshal(m)
	return string(b)
}

type ctaEnv struct {
	app   *core.App
	fs    *fakeslack.Server
	h     *agentHost
	ch    string
	mu    sync.Mutex
	calls map[string][]url.Values
}

func (e *ctaEnv) called(method string) []url.Values {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]url.Values(nil), e.calls[method]...)
}

func newCTAEnv(t *testing.T, actions []any, frecency string, setup ...func(fs *fakeslack.Server)) *ctaEnv {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	for _, f := range setup {
		f(fs)
	}
	e := &ctaEnv{fs: fs, calls: map[string][]url.Values{}}
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		e.mu.Lock()
		e.calls[method] = append(e.calls[method], f)
		e.mu.Unlock()
		if method == "apps.actions.v2.list" {
			return map[string]any{"ok": true, "app_actions": actions}, true
		}
		return nil, false
	})
	if frecency != "" {
		fs.SetPrefs(map[string]any{"frecency": frecency})
	}
	app := core.New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(app.Shutdown)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := app.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.LoadFrecencyPrefs(ctx); err != nil {
		t.Fatal(err)
	}
	app.S.Lock()
	for id, c := range app.S.Convs {
		if c.IsChannel && !c.IsPrivate && !c.IsIM && !c.IsMPIM && !c.IsArchived && c.IsMember && (e.ch == "" || id < e.ch) {
			e.ch = id
		}
	}
	app.S.Unlock()
	if e.ch == "" {
		t.Fatal("no channel the viewer is in")
	}
	e.app, e.h = app, &agentHost{app: app, th: theme.New(false)}
	return e
}

// rows is the submenu for a message in the env's channel once the list
// is loaded: "label|right|qa" per row.
func (e *ctaEnv) rows(t *testing.T) []string {
	t.Helper()
	m := core.Message{Channel: e.ch, TS: "1762600000.000100", User: "U0FAKE00001", Text: "a synthetic message"}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if ctaLoaded(e.app) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the shortcuts list never loaded")
		}
		time.Sleep(50 * time.Millisecond)
	}
	var out []string
	for _, it := range MessageShortcutItems(e.h, m) {
		out = append(out, it.Label+"|"+it.Right+"|"+it.QA)
	}
	return out
}

// The submenu lists the message shortcuts the frecency pref ranks first,
// in its order, then the rest in the list's order, three in all; with
// more than three the browse row opens the dialog.
func TestConnectToAppsOrderLikeSlack(t *testing.T) {
	e := newCTAEnv(t, ctaActions, ctaFrecency("MAX4", "MAX2"))
	got := strings.Join(e.rows(t), "\n")
	want := strings.Join([]string{
		"Summarize|Synthetic Notes|app_action_X4",
		"Link to a bug|Synthetic Tracker|app_action_X2",
		"File a bug|Synthetic Tracker|app_action_X1",
		"More message shortcuts…||app_message_actions_dialog",
	}, "\n")
	if got != want {
		t.Errorf("Connect to apps:\n%s\nwant:\n%s", got, want)
	}
	if n := len(e.called("users.prefs.set")); n != 0 {
		t.Errorf("opening the submenu wrote the prefs %d times", n)
	}
}

// The browse row by how many message shortcuts there are: three or fewer
// link to the app directory ("More message shortcuts…"), none says "Add
// a message shortcut…".
func TestConnectToAppsBrowseRowLikeSlack(t *testing.T) {
	two := []any{map[string]any{"app_id": "A0CTAONE1", "app_name": "Synthetic Tracker", "team_id": fakeslack.TeamID, "actions": []any{
		map[string]any{"action_id": "X1", "app_id": "A0CTAONE1", "name": "File a bug", "type": "message_action", "callback_id": "x1"},
		map[string]any{"action_id": "X2", "app_id": "A0CTAONE1", "name": "Link to a bug", "type": "message_action", "callback_id": "x2"},
	}}}
	for _, c := range []struct {
		name    string
		actions []any
		want    []string
	}{
		{"two", two, []string{"File a bug|Synthetic Tracker|app_action_X1", "Link to a bug|Synthetic Tracker|app_action_X2", "More message shortcuts…||app_directory_link"}},
		{"none", []any{}, []string{"Add a message shortcut…||app_directory_link"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newCTAEnv(t, c.actions, "")
			if got := e.rows(t); strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Errorf("rows %q, want %q", got, c.want)
			}
		})
	}
}

// A change another device made reaches the order through Slack's sync
// path: the pref_change for "frecency", then the pref read again.
func TestConnectToAppsFollowsOtherDevices(t *testing.T) {
	e := newCTAEnv(t, ctaActions, ctaFrecency("MAX4", "MAX2"))
	if r := e.rows(t); len(r) == 0 || !strings.HasPrefix(r[0], "Summarize|") {
		t.Fatalf("before: %q", r)
	}
	v := ctaFrecency("MAX5", "MAX3")
	e.fs.SetPrefs(map[string]any{"frecency": v})
	raw, _ := json.Marshal(map[string]any{"type": "pref_change", "name": "frecency", "value": v})
	e.app.Inject(slack.Event{Type: "pref_change", Raw: raw})
	deadline := time.Now().Add(10 * time.Second)
	for {
		r := e.rows(t)
		if len(r) >= 2 && strings.HasPrefix(r[0], "Translate|") && strings.HasPrefix(r[1], "Save as a note|") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after the other device's change: %q, want Translate, then Save as a note", r)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// A viewer who can't run app actions (canUserRunAppAction, RS5d: a
// single-channel guest; a guest under commands_only_regular) gets no
// shortcut rows, but the browse row stays: JuvA e8 builds it outside
// RS5d's check, so the submenu is never Clack's disabled "No apps".
func TestConnectToAppsGuestsKeepBrowse(t *testing.T) {
	for _, c := range []struct {
		name  string
		prefs map[string]any
		guest func(u *slack.User)
	}{
		{"single-channel guest", nil, func(u *slack.User) { u.IsRestricted, u.IsUltraRestricted = true, true }},
		{"guest, commands_only_regular", map[string]any{"commands_only_regular": true}, func(u *slack.User) { u.IsRestricted = true }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newCTAEnv(t, ctaActions, ctaFrecency("MAX4", "MAX2"), func(fs *fakeslack.Server) { fs.TeamPrefs = c.prefs })
			u, ok := e.app.S.User(e.app.S.SelfID())
			if !ok || u == nil {
				t.Fatal("no self user")
			}
			e.app.S.Lock()
			c.guest(u)
			e.app.S.Unlock()
			want := "More message shortcuts…||app_message_actions_dialog"
			if got := strings.Join(e.rows(t), "\n"); got != want {
				t.Errorf("Connect to apps for a %s:\n%s\nwant:\n%s", c.name, got, want)
			}
		})
	}
}

// A data_table's action_cell buttons are the message's elements (the
// table's block id, the cell's action id): its live buttons draw them
// and send block_actions as any button's (DataTableBlockRow's
// renderCellContent). Synthetic fixture.
func TestDataTableActionCells(t *testing.T) {
	bs := ParseBlocks(json.RawMessage(`[{"type":"data_table","block_id":"dt1","rows":[
		[{"type":"raw_text","text":"Task"},{"type":"raw_text","text":"Action"}],
		[{"type":"raw_text","text":"a"},{"type":"action_cell","element":{"type":"button","action_id":"mark_done","text":{"type":"plain_text","text":"Mark done"},"value":"task_123"},"fallback":{"type":"raw_text","text":"Open"}}],
		[{"type":"raw_text","text":"b"},{"type":"action_cell","element":{"type":"button","action_id":"mark_done_b","text":{"type":"plain_text","text":"Mark done"},"value":"task_124","style":"primary"}}]]},
		{"type":"data_table","block_id":"dt2","rows":{"not":"rows"}}]`))
	if len(bs) != 2 || len(bs[0].Elements) != 2 || len(bs[1].Elements) != 0 {
		t.Fatalf("parse: %d blocks, %d / %d elements", len(bs), len(bs[0].Elements), len(bs[min(1, len(bs)-1)].Elements))
	}
	r, ok := find(bs, "dt1", "mark_done_b")
	if !ok || r.el.Type != "button" || r.el.Value != "task_124" || r.el.Style != "primary" || r.block.BlockID != "dt1" {
		t.Fatalf("find: %+v %v", r, ok)
	}
	if _, ok := find(bs, "dt1", "mark_done"); !ok {
		t.Errorf("the first action cell isn't an element")
	}
}

// Rows sharing one action_id are told apart by their buttons' values: a
// click on row 2 finds row 2's element (its value goes out), and each
// row gets its own widget key.
func TestDataTableSharedActionID(t *testing.T) {
	bs := ParseBlocks(json.RawMessage(`[{"type":"data_table","block_id":"dt1","rows":[
		[{"type":"raw_text","text":"Task"},{"type":"raw_text","text":"Action"}],
		[{"type":"raw_text","text":"a"},{"type":"action_cell","element":{"type":"button","action_id":"done","text":{"type":"plain_text","text":"Done"},"value":"row_1"}}],
		[{"type":"raw_text","text":"b"},{"type":"action_cell","element":{"type":"button","action_id":"done","text":{"type":"plain_text","text":"Done"},"value":"row_2"}}]]}]`))
	r, ok := findValue(bs, "dt1", "done", "row_2")
	if !ok || r.el.Value != "row_2" {
		t.Fatalf("row 2: %+v %v", r.el, ok)
	}
	if r, ok := findValue(bs, "dt1", "done", "row_1"); !ok || r.el.Value != "row_1" {
		t.Errorf("row 1: %+v %v", r.el, ok)
	}
	b := bs[0]
	if k1, k2 := surfKey(&b, &b.Elements[0]), surfKey(&b, &b.Elements[1]); k1 == k2 {
		t.Errorf("the rows share the widget key %q", k1)
	}
	// any other block keeps its key without the value
	sec := Block{Type: "actions", BlockID: "a1"}
	if k := surfKey(&sec, &Element{Type: "button", ActionID: "go", Value: "v"}); k != "a1\x00go\x00button" {
		t.Errorf("an actions block's button key %q", k)
	}
}

// Synthetic fixtures only.

// Slack's PasswordElement (mm++; CDN build 9f450b8ad3db) is an <input
// type="password">: its text draws as bullets, and its placeholder is the
// element's or "Write something". What it holds goes in the state as
// {type: password, value}, trimmed, and null when empty.
func testPasswordElement(t *testing.T) {
	e := newBKEnv(t, false, false)
	pt := func(s string) map[string]any { return map[string]any{"type": "plain_text", "text": s} }
	in := func(bid string, el map[string]any) map[string]any {
		el["type"], el["action_id"] = "password", "v"
		return map[string]any{"type": "input", "block_id": bid, "optional": true, "label": pt("Token"), "element": el}
	}
	v, err := core.ParseView(mustJSON(map[string]any{"id": "VSURF0PW01", "type": "modal", "callback_id": "pw", "hash": "p1",
		"title": pt("Connect"), "submit": pt("Save"), "close": pt("Cancel"), "state": map[string]any{"values": map[string]any{}},
		"blocks": []any{in("plain", map[string]any{}), in("hinted", map[string]any{"placeholder": pt("Paste your token")})}}))
	if err != nil {
		t.Fatal(err)
	}
	s := newStack(e.h, v)
	e.h.ShowOverlay(s)
	e.frame()
	e.frame()
	widget := func(bid string) *ew {
		t.Helper()
		sf := s.top()
		for _, b := range allBlocks(sf.blocks) {
			if b.BlockID == bid && b.Element != nil {
				if w := sf.ws[surfKey(b, b.Element)]; w != nil {
					return w
				}
			}
		}
		t.Fatalf("no widget for %s", bid)
		return nil
	}
	field := func(bid string) FieldInfo {
		t.Helper()
		for _, f := range s.fields() {
			if f.BlockID == bid {
				return f
			}
		}
		t.Fatalf("no field %s (fields %+v)", bid, s.fields())
		return FieldInfo{}
	}
	for _, c := range []struct{ bid, ph string }{{"plain", "Write something"}, {"hinted", "Paste your token"}} {
		w := widget(c.bid)
		if w.ed == nil {
			t.Fatalf("%s: no text editor", c.bid)
		}
		if w.ed.Mask != '•' || w.textPlaceholder() != c.ph {
			t.Errorf("%s: mask %q placeholder %q, want bullets and %q", c.bid, w.ed.Mask, w.textPlaceholder(), c.ph)
		}
	}

	f := field("plain")
	if f.R.Empty() {
		t.Fatalf("the password field wasn't drawn: %+v", f)
	}
	e.click(center(f.R))
	e.frame()
	e.frame()
	if !field("plain").Focused {
		t.Fatalf("a click at %v didn't focus the password field", center(f.R))
	}
	typeIn(e, "  hunter2 ")
	if f := field("plain"); f.Text != "  hunter2 " || f.Value != "hunter2" {
		t.Errorf("field holds %q with state value %q, want %q and the trimmed %q", f.Text, f.Value, "  hunter2 ", "hunter2")
	}
	n := len(submittedState(e))
	s.doSubmit()
	e.until("views.submit", 10*time.Second, func() bool { return len(submittedState(e)) > n })
	st := submittedState(e)[n]
	if !strings.Contains(st, `"plain":{"v":{"type":"password","value":"hunter2"}}`) {
		t.Errorf("views.submit state %s, want plain.v = {type: password, value: hunter2}", st)
	}
	if strings.Contains(st, `"hinted"`) && !strings.Contains(st, `"hinted":{"v":{"type":"password","value":null}}`) {
		t.Errorf("views.submit state %s, want the empty password's value null", st)
	}
	e.closeOverlays()
}

// Karim, 2026-11-13: an app's "Quick check" modal asked for a word
// struck through in a rich_text_input, and Clack drew a plain box with no
// way to format it. Slack's RichTextInputElement is the composer's
// WysiwygContainer (formatting bar, Aa and emoji buttons, the keyboard
// and markdown shortcuts). Typing "mango", selecting it and striking it
// (Mod+Shift+X) submits a rich_text_value whose text carries style strike,
// as Slack's view_submission state does.
func TestRichTextInputStrikeSubmits(t *testing.T) {
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		t.Run(mode, func(t *testing.T) { richStrikeSubmits(t, dark, mode) })
	}
}

func richStrikeSubmits(t *testing.T, dark bool, mode string) {
	e := newBKEnv(t, dark, true)
	v, err := core.ParseView(mustJSON(fakeslack.SurfQuickCheck()))
	if err != nil {
		t.Fatal(err)
	}
	s := newStack(e.h, v)
	e.h.ShowOverlay(s)
	e.frame()
	e.frame()
	field := func() FieldInfo {
		for _, f := range s.fields() {
			if f.BlockID == "check" {
				return f
			}
		}
		t.Fatalf("no check field (%+v)", s.fields())
		return FieldInfo{}
	}
	f := field()
	if f.Type != "rich_text_input" || f.R.Empty() {
		t.Fatalf("check field %+v", f)
	}
	e.click(center(f.R))
	e.frame()
	e.frame()
	if !field().Focused {
		t.Fatalf("a click in the box (%v) didn't focus the field", f.R)
	}
	typeIn(e, "mango")
	e.keyMods("A", key.ModShortcut)
	e.keyMods("X", key.ModShortcut|key.ModShift)
	e.frame()
	e.shot("rich-text-input-struck-" + mode) // the formatting bar, the struck word (BK_ELEMENTS_SHOTS_DIR)

	n := len(submittedState(e))
	s.doSubmit()
	e.until("views.submit", 10*time.Second, func() bool { return len(submittedState(e)) > n })
	raw := submittedState(e)[n]
	var st struct {
		Values map[string]map[string]struct {
			Type  string `json:"type"`
			Value *struct {
				Type     string `json:"type"`
				Elements []struct {
					Type     string `json:"type"`
					Elements []struct {
						Type  string          `json:"type"`
						Text  string          `json:"text"`
						Style map[string]bool `json:"style"`
					} `json:"elements"`
				} `json:"elements"`
			} `json:"rich_text_value"`
		} `json:"values"`
	}
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		// the state param is {"values": …} or the values map itself
		var vals map[string]map[string]json.RawMessage
		if json.Unmarshal([]byte(raw), &vals) != nil {
			t.Fatalf("state %s: %v", raw, err)
		}
	}
	if st.Values == nil {
		_ = json.Unmarshal([]byte(`{"values":`+raw+`}`), &st)
	}
	val := st.Values["check"]["v"]
	if val.Type != "rich_text_input" || val.Value == nil || val.Value.Type != "rich_text" {
		t.Fatalf("state %s: no rich_text_value for check.v", raw)
	}
	var struck []string
	for _, sec := range val.Value.Elements {
		for _, el := range sec.Elements {
			if el.Type == "text" && el.Style["strike"] {
				struck = append(struck, el.Text)
			}
		}
	}
	if strings.Join(struck, "") != "mango" {
		t.Errorf("state %s: struck text %q, want mango", raw, struck)
	}
	e.closeOverlays()
}

// Synthetic fixtures only.

// splitEnv shows a message whose one actions block holds split_button el,
// as a gallery message of the fake's app (its channel and ts).
func splitEnv(t *testing.T, el map[string]any) *bkEnv {
	t.Helper()
	e := newBKEnv(t, false, false)
	base, ok := e.msgs["overflow"]
	if !ok {
		t.Fatal("no overflow gallery message to borrow")
	}
	raw, _ := json.Marshal([]any{map[string]any{"type": "actions", "block_id": "bk_split", "elements": []any{el}}})
	sm := slack.Message{TS: base.TS, User: base.User, BotID: base.BotID, Blocks: raw}
	m := base
	m.Blocks, m.Doc = raw, richtext.FromMessage(nilResolver{}, &sm)
	e.msgs["split"] = m
	e.show("split")
	return e
}

func splitDeploy() map[string]any {
	pt := func(s string) map[string]any { return map[string]any{"type": "plain_text", "text": s} }
	return map[string]any{"type": "split_button", "action_id": "deploy", "style": "primary",
		"primary_action": map[string]any{"text": pt("Deploy"), "value": "deploy-prod"},
		"secondary_actions": []any{
			map[string]any{"text": pt("Deploy to staging"), "value": "deploy-staging"},
			map[string]any{"text": pt("Roll back"), "value": "rollback"},
		}}
}

// Slack's SplitButtonElementBase (wAPv) with bk_refresh_split_button off,
// as on the accounts Clack follows: the primary action's Button alone. A
// click sends {type: split_button, action_id, block_id, text, value}; a
// second within a second of it sends nothing; after that one sends.
func testSplitButtonPrimary(t *testing.T) {
	e := splitEnv(t, splitDeploy())
	// (no index past what decoded: a panic would end the package's tests)
	if bs := e.msgs["split"].Doc.Blocks; len(bs) != 1 || len(bs[0].Buttons) != 1 || bs[0].Buttons[0].Kind != "button" ||
		bs[0].Buttons[0].Text != "Deploy" || bs[0].Buttons[0].Style != "primary" {
		t.Errorf("richtext's blocks %+v, want one actions block with the primary's button", bs)
	}
	w, r := e.widget("bk_split", "deploy")
	if w.splitOn() {
		t.Fatal("bk_refresh_split_button is on in the fake: want the account's (off)")
	}
	if r.Dy() != 28 {
		t.Errorf("the Button is %dpx tall, want c-button--small's 28", r.Dy())
	}
	want := map[string]any{"type": "split_button", "block_id": "bk_split", "action_id": "deploy",
		"text": map[string]any{"type": "plain_text", "text": "Deploy"}, "value": "deploy-prod"}
	e.click(center(r))
	sameJSON(t, "the primary", e.calls(1)[0].Actions[0], want)
	e.click(center(r))
	e.noNewCall(1, 300*time.Millisecond, "a second click within a second")
	e.settle(800 * time.Millisecond)
	e.click(center(r))
	sameJSON(t, "the primary after a second", e.calls(2)[1].Actions[0], want)
}

// With bk_refresh_split_button on: the caret-down chevron beside the
// Button (one ButtonGroup, as wide as both) opens a Menu of the secondary
// actions; one picked sends its own text and value. The chevron's label is
// "More options for {primary_text}".
func testSplitButtonMenu(t *testing.T) {
	e := splitEnv(t, splitDeploy())
	_, off := e.widget("bk_split", "deploy")
	e.h.Core().SetExperimentGroup("bk_refresh_split_button", "on")
	e.frame()
	e.frame()
	w, r := e.widget("bk_split", "deploy")
	if !w.splitOn() {
		t.Fatal("bk_refresh_split_button didn't turn on")
	}
	// the chevron's square, as tall as the Button, at its right (a tap's
	// rect() is where it was at its last click: none yet)
	if w.more.sz != image.Pt(r.Dy(), r.Dy()) {
		t.Fatalf("chevron %v beside the Button %v: want a square as tall", w.more.sz, r)
	}
	chev := image.Rect(r.Max.X, r.Min.Y, r.Max.X+r.Dy(), r.Max.Y)
	if r.Dx() != off.Dx() {
		t.Errorf("the Button is %dpx wide with the chevron, %dpx without: want the same", r.Dx(), off.Dx())
	}
	if got := splitMoreLabel("Deploy"); got != "More options for Deploy" {
		t.Errorf("the chevron's label %q", got)
	}
	e.click(center(chev))
	menu, ok := topOverlay[*popups.Menu](e)
	if !ok {
		t.Fatal("the chevron opened no menu")
	}
	var labels []string
	for _, it := range menu.Items() {
		labels = append(labels, it.Label)
	}
	if strings.Join(labels, "|") != "Deploy to staging|Roll back" {
		t.Fatalf("menu items %v, want the secondary actions", labels)
	}
	menu.Items()[1].Do()
	sameJSON(t, "a secondary action", e.calls(1)[0].Actions[0], map[string]any{"type": "split_button", "block_id": "bk_split", "action_id": "deploy",
		"text": map[string]any{"type": "plain_text", "text": "Roll back"}, "value": "rollback"})
	e.closeOverlays()
}

// disabled is aria-disabled: no click sends; is_loading draws the group's
// box as one LoadingButton that takes no click either.
func testSplitButtonDisabledLoading(t *testing.T) {
	for _, k := range []string{"disabled", "is_loading"} {
		el := splitDeploy()
		el[k] = true
		e := splitEnv(t, el)
		_, r := e.widget("bk_split", "deploy")
		e.click(center(r))
		e.noNewCall(0, 300*time.Millisecond, k+": a click")
	}
}

// Workflow runs against internal/fakeslack's #workflows-gallery only
// (Size.Workflows): never a real workspace.

type wfEnv struct {
	t  *testing.T
	h  *bkHost
	fs *fakeslack.Server
	a  *core.App
}

func newWFEnv(t *testing.T, dark bool) *wfEnv {
	t.Helper()
	sz := fakeslack.Small
	sz.Workflows = true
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
	h := &bkHost{a: a, th: theme.New(dark)}
	h.img = imgcache.New(func(ctx context.Context, u string) ([]byte, error) {
		b, _, err := a.Fetch(ctx, u)
		return b, err
	}, "", nil)
	return &wfEnv{t: t, h: h, fs: fs, a: a}
}

// until runs the host's posts until cond holds.
func (e *wfEnv) until(what string, cond func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		e.h.runPosts()
		drain()
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatalf("timed out waiting for %s", what)
}

func (e *wfEnv) toast(want string) {
	e.t.Helper()
	e.until("toast "+want, func() bool {
		for _, s := range e.h.toasts {
			if s == want {
				return true
			}
		}
		return false
	})
}

func (e *wfEnv) trips(n int) []fakeslack.TripCall {
	e.t.Helper()
	e.until("trips", func() bool { return len(e.fs.TripCalls()) >= n })
	return e.fs.TripCalls()
}

// TestTripWorkflow: a workflow link in a message trips with Slack's
// message context and precheck, and Slack's toast answers.
func TestTripWorkflow(t *testing.T) {
	e := newWFEnv(t, false)
	ts := fakeslack.WorkflowsTS(0)
	if !OpenWorkflowLink(e.h, fakeslack.WorkflowLink(fakeslack.TriggerDeploy), fakeslack.WorkflowsChannelID, ts) {
		t.Fatal("not a workflow link")
	}
	e.toast("You successfully started a workflow")
	c := e.trips(1)[0]
	if c.Precheck != "true" || c.Context["location"] != "message" || c.Context["channel_id"] != fakeslack.WorkflowsChannelID ||
		c.Context["message_ts"] != ts || !strings.HasPrefix(c.ClientToken, "web-") {
		t.Errorf("trip %+v", c)
	}
	if OpenWorkflowLink(e.h, "https://example.com/shortcuts/Ft0FAKEWF01/x", "", "") {
		t.Error("not a workflow link")
	}

	// a workflow the viewer can't run here: Slack's error toast
	OpenWorkflowLink(e.h, fakeslack.WorkflowLink(fakeslack.TriggerBug), fakeslack.WorkflowsChannelID, ts)
	e.toast("Unfortunately you can’t run new workflows in private channels")

	// a workflow_button: location button with the element's ids, no
	// inputs on a message that isn't ephemeral
	tripWorkflowButton(e.h, fakeslack.WorkflowLink(fakeslack.TriggerDeploy), []byte(`[{"name":"env","value":"staging"}]`),
		"wf_deploy", "wf_actions", fakeslack.WorkflowsChannelID, fakeslack.WorkflowsTS(1))
	c = e.trips(3)[2]
	want := map[string]any{"location": "button", "action_id": "wf_deploy", "block_id": "wf_actions",
		"channel_id": fakeslack.WorkflowsChannelID, "message_ts": fakeslack.WorkflowsTS(1)}
	if len(c.Context) != len(want) {
		t.Errorf("button context %v", c.Context)
	}
	for k, v := range want {
		if c.Context[k] != v {
			t.Errorf("button context %s = %v, want %v", k, c.Context[k], v)
		}
	}
}

// TestWorkflowSpeedbump: a workflow with risky scopes answers the
// precheck with pre_trip_info; the "Review workflow access" speedbump
// lists them and Start Workflow trips again without run_precheck. The
// slow workflow's toast names it.
func TestWorkflowSpeedbump(t *testing.T) {
	e := newWFEnv(t, false)
	var sb *speedbump
	var start *popups.ModalButton
	speedbumpShown = func(s *speedbump, b *popups.ModalButton) { sb, start = s, b }
	t.Cleanup(func() { speedbumpShown = nil })
	TripWorkflow(e.h, fakeslack.WorkflowLink(fakeslack.TriggerTimeOff), core.MessageTripContext(fakeslack.WorkflowsChannelID, fakeslack.WorkflowsTS(0)), "")
	e.until("the speedbump", func() bool { return sb != nil })
	if len(sb.scopes) != 2 || sb.scopes[0].ActionType != "do" || sb.subtitle() != "What will the workflow be able to do?" {
		t.Errorf("scopes %+v %q", sb.scopes, sb.subtitle())
	}
	if start.Label != "Start Workflow" || start.Icon != "play" {
		t.Errorf("start button %+v", start)
	}
	e.until("the trigger for Copy workflow link", func() bool {
		tr, ok := e.a.Interactive().Trigger(fakeslack.TriggerTimeOff)
		return ok && tr.ShareURL == fakeslack.WorkflowShareURL(fakeslack.TriggerTimeOff)
	})
	if len(e.h.toasts) != 0 {
		t.Fatalf("toasts before Start: %v", e.h.toasts)
	}
	start.Do()
	e.toast("You started Request time off. This workflow might take a little longer to run.")
	cs := e.trips(2)
	if cs[0].Precheck != "true" || cs[1].Precheck != "" || cs[1].Context["location"] != "message" {
		t.Errorf("trips %+v", cs)
	}
}

// TestWorkflowPicker: the picker searches every link trigger the viewer
// may use (empty query first), drops excluded and automated ones, and
// hands the picked trigger to OnInsert.
func TestWorkflowPicker(t *testing.T) {
	e := newWFEnv(t, false)
	var p *workflowPicker
	pickerShown = func(wp *workflowPicker) { p = wp }
	t.Cleanup(func() { pickerShown = nil })
	var got core.WorkflowTrigger
	OpenWorkflowPicker(e.h, WorkflowPickerOpts{Source: PickerShortcutsMenu, ChannelID: fakeslack.WorkflowsChannelID,
		Excluded: []string{fakeslack.TriggerBug}, OnInsert: func(t core.WorkflowTrigger) { got = t }})
	if p == nil {
		t.Fatal("no picker")
	}
	e.until("results", func() bool { return !p.loading })
	var ids []string
	for _, r := range p.results {
		ids = append(ids, r.ID)
	}
	if strings.Join(ids, ",") != fakeslack.TriggerDeploy+","+fakeslack.TriggerTimeOff {
		t.Errorf("results %v (the bug report is excluded, the scheduled standup automated)", ids)
	}
	if p.primary.Label != "Insert" || p.primary.Enabled() {
		t.Errorf("primary %q enabled=%v before a pick", p.primary.Label, p.primary.Enabled())
	}
	p.picked = fakeslack.TriggerTimeOff
	if !p.primary.Enabled() || !p.primary.Do() || got.ID != fakeslack.TriggerTimeOff || got.Name != "Request time off" ||
		got.ShareURL != fakeslack.WorkflowShareURL(fakeslack.TriggerTimeOff) {
		t.Errorf("insert %+v", got)
	}

	// with automated triggers and a query
	p = nil
	OpenWorkflowPicker(e.h, WorkflowPickerOpts{Source: PickerChannelWorkflows, IncludeAutomated: true})
	e.until("results", func() bool { return p != nil && !p.loading })
	if len(p.results) != len(fakeslackTriggerIDs()) || p.primary.Label != "Add" {
		t.Errorf("automated: %d results, primary %q", len(p.results), p.primary.Label)
	}
	p.search("standup")
	e.until("standup", func() bool { return len(p.results) == 1 && p.results[0].ID == fakeslack.TriggerStandup })
}

func fakeslackTriggerIDs() []string {
	return []string{fakeslack.TriggerDeploy, fakeslack.TriggerTimeOff, fakeslack.TriggerBug, fakeslack.TriggerStandup}
}

// TestWorkflowShots saves the speedbump and the picker, light and dark,
// when WORKFLOWS_SHOTS_DIR is set (the workflows-shots workflow).
func TestWorkflowShots(t *testing.T) {
	dir := os.Getenv("WORKFLOWS_SHOTS_DIR")
	if dir == "" {
		t.Skip("WORKFLOWS_SHOTS_DIR not set")
	}
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		e := newWFEnv(t, dark)
		var sb *speedbump
		speedbumpShown = func(s *speedbump, _ *popups.ModalButton) { sb = s }
		TripWorkflow(e.h, fakeslack.WorkflowLink(fakeslack.TriggerTimeOff), core.MessageTripContext(fakeslack.WorkflowsChannelID, fakeslack.WorkflowsTS(0)), "")
		e.until("the speedbump", func() bool {
			_, ok := e.a.Interactive().Trigger(fakeslack.TriggerTimeOff)
			return sb != nil && ok
		})
		e.shot(dir, "workflow-speedbump-scopes-"+mode)
		e.h.overlays = nil
		var p *workflowPicker
		pickerShown = func(wp *workflowPicker) { p = wp }
		OpenWorkflowPicker(e.h, WorkflowPickerOpts{Source: PickerShortcutsMenu, ChannelID: fakeslack.WorkflowsChannelID})
		e.until("results", func() bool { return p != nil && !p.loading })
		p.picked = fakeslack.TriggerTimeOff
		e.shot(dir, "workflow-picker-attach-"+mode)
		e.h.overlays = nil
		speedbumpShown, pickerShown = nil, nil
	}
}

// shot lays the host's overlays out over the app background and saves
// them as name.png.
func (e *wfEnv) shot(dir, name string) {
	e.t.Helper()
	size := image.Pt(1000, 760)
	w, err := pixeltest.NewWindow(size.X, size.Y)
	if err != nil {
		e.t.Fatalf("headless window: %v", err)
	}
	defer w.Release()
	var ops op.Ops
	frame := func() {
		e.h.runPosts()
		drain()
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(size)}
		paint.FillShape(gtx.Ops, colorsOf(e.h.th).Bg, clip.Rect{Max: size}.Op())
		for _, o := range e.h.overlays {
			g := gtx
			g.Constraints = layout.Constraints{Max: size}
			o.Layout(g)
		}
	}
	// frames for up to 3 s: the app icons decode off the UI goroutine
	for i := 0; i < 100; i++ {
		frame()
		time.Sleep(30 * time.Millisecond)
	}
	if err := w.Frame(&ops); err != nil {
		e.t.Fatalf("frame: %v", err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := w.Screenshot(img); err != nil {
		e.t.Fatalf("screenshot: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		e.t.Fatal(err)
	}
}
