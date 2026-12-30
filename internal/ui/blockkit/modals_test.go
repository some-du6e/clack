package blockkit

import (
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/shortcut"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

func TestDialogBehaviour(t *testing.T) {
	t.Run("AppHomeRhythmLikeSlack", testAppHomeRhythmLikeSlack)
}

// TestBumpDoubleClickKeepsSubmit: the speed bump's continue button sits
// exactly on the footer's Submit (the sheet covers the footer, as Slack's
// does), so a double click on OK answered the confirm with its first click
// and submitted the modal with its second. The second click of that double
// click doesn't reach Submit; a click on Submit later does. Submit is seen
// by the required field it flags (validate), so nothing goes out.
func TestBumpDoubleClickKeepsSubmit(t *testing.T) {
	h := &confirmHost{th: theme.New(false)}
	blocks, _ := json.Marshal([]any{map[string]any{"type": "input", "block_id": "n", "label": map[string]any{"type": "plain_text", "text": "Name"},
		"element": map[string]any{"type": "plain_text_input", "action_id": "name"}}})
	v := &core.View{ID: "V1", RootViewID: "V1", Type: "modal", Blocks: blocks,
		Title:  mustJSON(Text{Type: "plain_text", Text: "Builds"}),
		Submit: mustJSON(Text{Type: "plain_text", Text: "Done"})}
	s := newStack(h, v)
	var r input.Router
	var ops op.Ops
	now := time.Unix(1_700_000_000, 0)
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1200, 800))}
		s.Layout(gtx)
		r.Frame(&ops)
	}
	frames := func() {
		for range 3 {
			frame()
		}
	}
	click := func(p f32.Point, after time.Duration) {
		now = now.Add(after)
		at := time.Duration(now.UnixNano())
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: at},
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p, Time: at},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p, Time: at + 60*time.Millisecond})
		frames()
	}
	frames()
	sf := s.top()
	oks := 0
	mcConfirmIn(sf, &Confirm{Title: &Text{Type: "plain_text", Text: "Sure?"}}, func() { oks++ }, nil)
	frames()
	if _, up := mcBump(s); !up {
		t.Fatal("no speed bump")
	}
	// OK and Submit: both end 24px in from the card's right and sit 20px
	// above its bottom, 36px tall
	c := s.Rect()
	p := f32.Pt(float32(c.Max.X-24-20), float32(c.Max.Y-20-18))
	click(p, 0)
	if _, up := mcBump(s); up || oks != 1 {
		t.Fatalf("the click on OK: bump up %v, acted %d times; want it answered once (is %v on OK?)", up, oks, p)
	}
	click(p, 150*time.Millisecond) // the double click's second
	if len(sf.errs) != 0 {
		t.Errorf("the second click of a double click on OK reached Submit (errors %v)", sf.errs)
	}
	click(p, 2*time.Second)
	if len(sf.errs) == 0 {
		t.Errorf("a click on Submit 2s later didn't submit (is %v on Submit?)", p)
	}
}

// confirmHost keeps the dialogs showConfirm opens.
type confirmHost struct {
	Host
	th    *theme.Theme
	shown []popups.Overlay
}

func (h *confirmHost) Theme() *theme.Theme          { return h.th }
func (h *confirmHost) Core() *core.App              { return nil }
func (h *confirmHost) Images() *imgcache.Cache      { return nil }
func (h *confirmHost) Invalidate()                  {}
func (h *confirmHost) ShowOverlay(o popups.Overlay) { h.shown = append(h.shown, o) }

// TestConfirmObjectTitle: a confirm object's dialog (a Slackbot prompt's
// "Add" in Karim's private channel, alpha.157) is Slack's
// AttachmentActionConfirmDialog, a DeprecatedDialog: 520px wide
// (.c-dialog__content 32.5rem), a 68px header (padding 16px 24px), and,
// with no truncateTitle, a long title kept on one line and cut with an
// ellipsis. Its buttons are the confirm's deny and confirm texts; a
// confirm with no title has none ("Are you sure?" is the body's default).
func TestConfirmObjectTitle(t *testing.T) {
	h := &confirmHost{th: theme.New(false)}
	var labels []string
	old := modalShown
	modalShown = func(_ popups.Overlay, bs []*popups.ModalButton) {
		for _, b := range bs {
			labels = append(labels, b.Label)
		}
	}
	t.Cleanup(func() { modalShown = old })
	long := "Are you sure you want to add these people to #a-very-long-private-channel-name?"
	showConfirm(h, &Confirm{
		Title:   &Text{Type: "plain_text", Text: long},
		Text:    &Text{Type: "mrkdwn", Text: "New members will be able to see all of the channel’s history, including any files that have been shared in the channel."},
		Confirm: &Text{Type: "plain_text", Text: "Add"},
		Deny:    &Text{Type: "plain_text", Text: "Cancel"},
	}, func() {}, nil)
	if len(h.shown) != 1 {
		t.Fatalf("showConfirm showed %d overlays, want 1", len(h.shown))
	}
	m := h.shown[0].(*popups.Modal)
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1200, 800))}
	m.Layout(gtx)
	if w := m.Rect().Dx(); w != 520 {
		t.Errorf("the dialog is %dpx wide, want .c-dialog__content's 520px", w)
	}
	if bar := m.TitleBar().Dy(); bar != 68 {
		t.Errorf("the header is %dpx, want .c-dialog__header's 68px (16px + the 36px close button + 16px)", bar)
	}
	if lines := m.TitleLines(); len(lines) != 1 || !m.TitleCut() {
		t.Errorf("the title drew %q (cut %v), want it on one line cut with an ellipsis", lines, m.TitleCut())
	}
	if len(labels) != 2 || labels[0] != "Cancel" || labels[1] != "Add" {
		t.Errorf("buttons %q, want the deny then the confirm text: [Cancel Add]", labels)
	}

	labels = nil
	showConfirm(h, &Confirm{Text: &Text{Type: "mrkdwn", Text: "Sure?"}}, func() {}, nil)
	m = h.shown[1].(*popups.Modal)
	if m.Title() != "" {
		t.Errorf("a confirm with no title is titled %q; AttachmentActionConfirmDialog's title has no default", m.Title())
	}
	if len(labels) != 2 || labels[0] != "Cancel" || labels[1] != "OK" {
		t.Errorf("default buttons %q, want openConfirm's [Cancel OK]", labels)
	}
}

// TestConfirmObjectTitleShots saves the confirm dialog Karim hit
// (alpha.157: a private channel's add prompt), light and dark, under
// DIALOG_KEYS_SHOTS_DIR (dialog-keys.yml): 520px, its long title on one
// line with an ellipsis, as Slack's AttachmentActionConfirmDialog draws it.
func TestConfirmObjectTitleShots(t *testing.T) {
	dir := os.Getenv("DIALOG_KEYS_SHOTS_DIR")
	if dir == "" {
		t.Skip("DIALOG_KEYS_SHOTS_DIR unset (dialog-keys.yml sets it)")
	}
	const w, hgt = 900, 560
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		h := &confirmHost{th: theme.New(dark)}
		showConfirm(h, &Confirm{
			Title:   &Text{Type: "plain_text", Text: "Are you sure you want to add these people to #a-very-long-private-channel-name?"},
			Text:    &Text{Type: "mrkdwn", Text: "New members will be able to see all of the channel’s history, including any files that have been shared in the channel."},
			Confirm: &Text{Type: "plain_text", Text: "Add"},
			Deny:    &Text{Type: "plain_text", Text: "Cancel"},
		}, func() {}, nil)
		m := h.shown[len(h.shown)-1].(*popups.Modal)
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, hgt))}
		bg := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
		if dark {
			bg = color.NRGBA{R: 0x1a, G: 0x1d, B: 0x21, A: 255}
		}
		theme.Fill(gtx, image.Rect(0, 0, w, hgt), bg)
		m.Layout(gtx)
		img := pixeltest.Render(t, w, hgt, &ops)
		f, err := os.Create(filepath.Join(dir, "confirm-object-title-"+mode+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
}

// TestLeaveBumpIsWizardSpeedBump: closing a Block Kit modal that would
// lose what's entered shows BlockKitModal's WizardSpeedBump (boot-render
// D5xX), a sheet over the card, not a dialog of its own: Keep Editing has
// the focus, Escape cancels it and the modal stays, Tab moves to Leave,
// and Enter there leaves. Clack opened it as a separate confirm dialog.
func TestLeaveBumpIsWizardSpeedBump(t *testing.T) {
	h := &confirmHost{th: theme.New(false)}
	v := &core.View{ID: "V1", RootViewID: "V1", Type: "modal",
		Title:  mustJSON(Text{Type: "plain_text", Text: "Request time off"}),
		Submit: mustJSON(Text{Type: "plain_text", Text: "Submit"})}
	s := newStack(h, v)
	var r input.Router
	var ops op.Ops
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1200, 800))}
		s.Layout(gtx)
		r.Frame(&ops)
	}
	frame()
	left := 0
	s.showLeave(false, func() { left++ })
	for i := 0; i < 3; i++ {
		frame()
	}
	if len(h.shown) != 0 {
		t.Fatalf("the leave prompt opened %d overlays, want none (a sheet in the card)", len(h.shown))
	}
	if !s.leaveUp() {
		t.Fatal("the leave prompt isn't up")
	}
	if !r.Source().Focused(&s.bump.keep) {
		t.Error("Keep Editing doesn't have the focus (WizardSpeedBump focuses its cancel button)")
	}
	press := func(n key.Name, mods key.Modifiers) {
		r.Queue(key.Event{Name: n, Modifiers: mods, State: key.Press}, key.Event{Name: n, Modifiers: mods, State: key.Release})
		for i := 0; i < 3; i++ {
			frame()
		}
	}
	press(key.NameEscape, 0)
	if s.leaveUp() || left != 0 || s.done {
		t.Fatalf("Escape on the prompt: up %v, left %d, modal closed %v; want it gone and the modal kept", s.leaveUp(), left, s.done)
	}
	s.showLeave(true, func() { left++ })
	for i := 0; i < 3; i++ {
		frame()
	}
	if s.bump.cont != "Continue" {
		t.Errorf("a pushed view's prompt says %q, want Continue", s.bump.cont)
	}
	press(key.NameTab, 0)
	if !r.Source().Focused(&s.bump.leave) {
		t.Fatal("Tab didn't move to the continue button")
	}
	press(key.NameTab, 0)
	if !r.Source().Focused(&s.bump.keep) {
		t.Fatal("Tab didn't wrap back to Keep Editing")
	}
	press(key.NameTab, key.ModShift)
	press(key.NameReturn, 0)
	if left != 1 || s.leaveUp() {
		t.Errorf("Enter on Continue: left %d times, prompt up %v; want left once", left, s.leaveUp())
	}
}

// The modal confirm test's window on the speed bump
// (modal_confirm_bump_test.go); a red run on the old code swaps this
// file for one written against its API.

type mcInfo struct {
	header, body, keepTxt, cont, style string
	mrkdwn                             bool
}

func mcBump(s *Stack) (mcInfo, bool) {
	b := s.bump
	if b == nil {
		return mcInfo{}, false
	}
	return mcInfo{b.header, b.body, b.keepTxt, b.cont, b.style, b.bodyView != nil}, true
}

func mcKeep(s *Stack) event.Tag {
	if s.bump == nil {
		return nil
	}
	return &s.bump.keep
}

func mcConfirmIn(sf *Surface, c *Confirm, ok, deny func()) { sf.confirmIn(c, ok, deny) }

// TestModalConfirmIsSpeedBump: an element's confirm object inside a Block
// Kit modal comes up as BlockKitModal's in-card speed bump
// (showConfirmDialog → maybeRenderConfirm: WizardSpeedBump), not a dialog
// of its own: the header its title, the body its text (mrkdwn as
// Mrkdwn), the buttons its deny and confirm, the continue type its
// style. Without them: "Are you sure?", Cancel, OK, primary. Cancel and
// Escape only close it; continue closes it, then acts. Clack opened
// AttachmentActionConfirmDialog over the modal.
func TestModalConfirmIsSpeedBump(t *testing.T) {
	h := &confirmHost{th: theme.New(false)}
	blocks, _ := json.Marshal([]any{map[string]any{"type": "actions", "block_id": "b1", "elements": []any{map[string]any{
		"type": "button", "action_id": "del", "text": map[string]any{"type": "plain_text", "text": "Delete"}, "style": "danger",
		"confirm": map[string]any{
			"title":   map[string]any{"type": "plain_text", "text": "Delete the build?"},
			"text":    map[string]any{"type": "mrkdwn", "text": "This *can't* be undone."},
			"confirm": map[string]any{"type": "plain_text", "text": "Delete"},
			"deny":    map[string]any{"type": "plain_text", "text": "Keep it"},
			"style":   "danger",
		}}}}})
	v := &core.View{ID: "V1", RootViewID: "V1", Type: "modal", Blocks: blocks,
		Title:  mustJSON(Text{Type: "plain_text", Text: "Builds"}),
		Submit: mustJSON(Text{Type: "plain_text", Text: "Done"})}
	s := newStack(h, v)
	var r input.Router
	var ops op.Ops
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1200, 800))}
		s.Layout(gtx)
		r.Frame(&ops)
	}
	frames := func() {
		for i := 0; i < 3; i++ {
			frame()
		}
	}
	press := func(n key.Name) {
		r.Queue(key.Event{Name: n, State: key.Press}, key.Event{Name: n, State: key.Release})
		frames()
	}
	frame()
	sf := s.top()
	var b *Block
	for i := range sf.blocks {
		if sf.blocks[i].BlockID == "b1" {
			b = &sf.blocks[i]
		}
	}
	if b == nil || len(b.Elements) != 1 {
		t.Fatalf("no actions block b1 in the modal (%d blocks)", len(sf.blocks))
	}
	sf.widget(b, &b.Elements[0]).press()
	frames()
	if len(h.shown) != 0 {
		t.Fatalf("the confirm opened %d overlays over the modal, want none (the in-card speed bump)", len(h.shown))
	}
	bp, up := mcBump(s)
	if !up {
		t.Fatal("no speed bump in the modal")
	}
	if bp.header != "Delete the build?" || bp.keepTxt != "Keep it" || bp.cont != "Delete" || bp.style != "danger" || !bp.mrkdwn {
		t.Errorf("bump: %+v; want Delete the build?, Keep it, Delete (danger), the mrkdwn body", bp)
	}
	if !r.Source().Focused(mcKeep(s)) {
		t.Error("the cancel button doesn't have the focus")
	}
	press(key.NameEscape)
	if _, up := mcBump(s); up || s.done {
		t.Fatalf("Escape: bump up %v, modal closed %v; want the bump gone and the modal kept", up, s.done)
	}

	// the defaults; continue acts once, cancel runs the deny
	oks, denies := 0, 0
	mcConfirmIn(sf, &Confirm{Title: &Text{Type: "plain_text", Text: "Sure?"}}, func() { oks++ }, func() { denies++ })
	frames()
	if bp, up := mcBump(s); !up || bp.body != "Are you sure?" || bp.keepTxt != "Cancel" || bp.cont != "OK" || bp.style != "primary" {
		t.Fatalf("defaults: up %v %+v", up, bp)
	}
	press(key.NameTab)
	press(key.NameReturn)
	if _, up := mcBump(s); oks != 1 || denies != 0 || up {
		t.Errorf("Enter on OK: acted %d, denied %d, bump up %v; want acted once", oks, denies, up)
	}
	mcConfirmIn(sf, &Confirm{Title: &Text{Type: "plain_text", Text: "Sure?"}}, func() { oks++ }, func() { denies++ })
	frames()
	press(key.NameReturn) // on Cancel, which has the focus
	if _, up := mcBump(s); oks != 1 || denies != 1 || up {
		t.Errorf("Enter on Cancel: acted %d, denied %d, bump up %v; want denied once", oks, denies, up)
	}
}

// Karim, 2026-11-10: "u cant delete the modal editable field?" (an app's
// settings modal: one multiline plain_text_input with an initial_value).
// Every text element of a modal, clicked and edited with the keys a person
// uses, as Slack's browser fields take them: Backspace, Delete, Mod+End,
// Home, Mod+Backspace (a word on Linux and Windows; the line on macOS,
// with Option for a word), select all and delete, typing. Each step
// shows in the field and in the state views.submit sends. The view_updated
// Slack sends after view_opened, and a later views.update of the same
// view, keep the focused field and what was typed (Slack's input stays
// mounted). fakeslack's SurfNote and SurfInputs fixtures, synthetic.
func TestModalTextInputsEdit(t *testing.T) {
	e := newBKEnv(t, false, false)
	onMac := key.ModShortcut != key.ModShortcutAlt
	open := func(raw map[string]any) (*Stack, *core.View) {
		t.Helper()
		v, err := core.ParseView(mustJSON(raw))
		if err != nil {
			t.Fatal(err)
		}
		s := newStack(e.h, v)
		e.h.ShowOverlay(s)
		e.frame()
		e.frame()
		s.update(v) // Slack's view_updated right after view_opened
		e.frame()
		e.frame()
		return s, v
	}
	field := func(s *Stack, bid string) FieldInfo {
		t.Helper()
		for _, f := range s.fields() {
			if f.BlockID == bid {
				return f
			}
		}
		t.Fatalf("no field %s (fields %+v)", bid, s.fields())
		return FieldInfo{}
	}
	check := func(s *Stack, bid, step, want string) {
		t.Helper()
		f := field(s, bid)
		if !f.Focused {
			t.Errorf("%s, %s: the field lost the focus", bid, step)
		}
		if strings.TrimRight(f.Text, "\n") != want {
			t.Errorf("%s, %s: the field holds %q, want %q", bid, step, f.Text, want)
		}
		if strings.TrimSpace(f.Value) != strings.TrimSpace(want) {
			t.Errorf("%s, %s: state value %q, want %q", bid, step, f.Value, strings.TrimSpace(want))
		}
	}
	focus := func(s *Stack, bid string) {
		t.Helper()
		reveal(e, func() FieldInfo { return field(s, bid) })
		f := field(s, bid)
		if f.R.Empty() {
			t.Fatalf("%s wasn't drawn: %+v", bid, f)
		}
		e.click(center(f.R))
		e.frame()
		e.frame()
		if !field(s, bid).Focused {
			t.Fatalf("%s: a click at %v (box %v) didn't focus it", bid, center(f.R), f.R)
		}
	}
	mod := key.ModShortcut

	// the settings modal Karim couldn't edit
	s, v := open(fakeslack.SurfNote(e.fs))
	f := field(s, "note")
	if f.Text != fakeslack.SurfNoteInitial || f.Value != fakeslack.SurfNoteInitial {
		t.Fatalf("note field %+v, want the initial value %q", f, fakeslack.SurfNoteInitial)
	}
	focus(s, "note")
	e.keyMods(key.NameEnd, mod)
	check(s, "note", "Mod+End", "pinned test")
	e.keyMods(key.NameDeleteBackward, 0)
	check(s, "note", "Backspace", "pinned tes")
	e.keyMods(key.NameDeleteBackward, mod)
	if onMac {
		check(s, "note", "Cmd+Backspace", "")
		typeIn(e, "pinned tes")
		e.keyMods(key.NameDeleteBackward, key.ModShortcutAlt)
		check(s, "note", "Option+Backspace", "pinned ")
	} else {
		check(s, "note", "Ctrl+Backspace", "pinned ")
	}
	typeIn(e, "abc")
	check(s, "note", "typing", "pinned abc")
	e.keyMods(key.NameHome, 0)
	e.keyMods(key.NameDeleteForward, 0)
	check(s, "note", "Home, Delete", "inned abc")
	e.keyMods(key.NameDeleteForward, mod)
	if onMac {
		check(s, "note", "Cmd+Delete", "")
	} else {
		check(s, "note", "Ctrl+Delete", " abc")
	}
	typeIn(e, "x")
	e.keyMods("A", mod)
	e.keyMods(key.NameDeleteBackward, 0)
	check(s, "note", "select all, Backspace", "")
	typeIn(e, "new note")
	check(s, "note", "typing", "new note")
	// the app's views.update of the same view: same block, same field
	s.update(v)
	e.frame()
	e.frame()
	check(s, "note", "after views.update", "new note")
	e.keyMods(key.NameDeleteBackward, 0)
	check(s, "note", "Backspace after views.update", "new not")
	n := len(submittedState(e))
	s.doSubmit()
	e.until("views.submit", 10*time.Second, func() bool { return len(submittedState(e)) > n })
	if st := submittedState(e)[n]; !strings.Contains(st, `"note":{"v":{"type":"plain_text_input","value":"new not"}}`) {
		t.Errorf("views.submit state %s, want note.v = \"new not\"", st)
	}
	e.closeOverlays()

	// every text element, each with an initial value
	s, _ = open(fakeslack.SurfInputs())
	for _, c := range []struct {
		bid, initial, typed string
	}{
		{"single", "one line", "x"},
		{"multi", "two\nlines", "x"},
		{"number", "4242", "7"},
		{"email", "ada@example.com", "x"},
		{"url", "https://example.com/path", "x"},
		{"rich", "rich start", "x"},
	} {
		f := field(s, c.bid)
		if strings.TrimRight(f.Text, "\n") != c.initial {
			t.Errorf("%s: the field opened with %q, want %q", c.bid, f.Text, c.initial)
		}
		focus(s, c.bid)
		e.keyMods(key.NameEnd, mod)
		e.keyMods(key.NameDeleteBackward, 0)
		want := c.initial[:len(c.initial)-1]
		check(s, c.bid, "Backspace at the end", want)
		e.keyMods("A", mod)
		e.keyMods(key.NameDeleteBackward, 0)
		check(s, c.bid, "select all, Backspace", "")
		typeIn(e, c.typed)
		check(s, c.bid, "typing", c.typed)
	}
	e.closeOverlays()
}

// typeIn types s the way the platform's input method does (Gio's
// Window.EditorInsert): the edit at the selection, then the caret after
// the inserted text. bkEnv.typeText sends the edit alone, which leaves
// Gio's caret before the text.
func typeIn(e *bkEnv, s string) {
	sel := e.r.EditorState().Selection.Range
	start := min(sel.Start, sel.End)
	pos := start + utf8.RuneCountInString(s)
	e.r.Queue(key.EditEvent{Range: sel, Text: s}, key.SelectionEvent{Start: pos, End: pos})
	e.frame()
	e.frame()
}

// reveal scrolls the modal's body until the field is inside it (a modal
// is at most 640px tall: the every-field view scrolls).
func reveal(e *bkEnv, field func() FieldInfo) {
	for range 12 {
		f := field()
		dy := 0
		switch {
		case f.R.Max.Y > f.Body.Max.Y:
			dy = f.R.Max.Y - f.Body.Max.Y + 8
		case f.R.Min.Y < f.Body.Min.Y:
			dy = f.R.Min.Y - f.Body.Min.Y - 8
		}
		if dy == 0 || f.Body.Empty() {
			return
		}
		c := center(f.Body)
		pt := f32.Pt(float32(c.X), float32(c.Y))
		e.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt},
			pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: pt, Scroll: f32.Pt(0, float32(dy))})
		e.frame()
		e.frame()
	}
}

// submittedState is the state param of every views.submit the fake app got.
func submittedState(e *bkEnv) []string {
	_, _, sub, _ := e.fs.SurfaceApp().Snapshot()
	out := make([]string, len(sub))
	for i, f := range sub {
		out[i] = f.Get("state")
	}
	return out
}

func (e *bkEnv) keyMods(n key.Name, m key.Modifiers) {
	e.r.Queue(key.Event{Name: n, Modifiers: m, State: key.Press})
	e.frame()
	e.r.Queue(key.Event{Name: n, Modifiers: m, State: key.Release})
	e.frame()
	e.frame()
}

func (e *bkEnv) gtx() layout.Context { return layout.Context{Source: e.r.Source()} }

// A confirm object (AttachmentActionConfirmDialog, a DeprecatedBaseDialog
// without focusOnPrimaryButton): nothing is focused on open, so Enter and
// Space do nothing; Tab goes close button, deny, confirm, wrapping; Enter
// on the confirm button sends the action, Space on deny doesn't.
func TestConfirmObjectKeys(t *testing.T) {
	e := newBKEnv(t, false, false)
	e.show("buttons")
	e.settle(300 * time.Millisecond)
	var shown *popups.Modal
	old := modalShown
	modalShown = func(o popups.Overlay, bs []*popups.ModalButton) {
		shown, _ = o.(*popups.Modal)
		old(o, bs)
	}
	t.Cleanup(func() { modalShown = old })
	n := len(e.fs.BlockActionCalls())
	open := func() *popups.Modal {
		t.Helper()
		shown = nil
		e.idle("bk_buttons")
		e.settle(1100 * time.Millisecond) // as TestGalleryElementPayloads waits between clicks on a block
		e.clickEl("bk_buttons", "btn_confirm")
		e.frame()
		e.frame()
		if shown == nil {
			t.Fatalf("the confirm dialog didn't open (%d blocks.actions calls, %d before)", len(e.fs.BlockActionCalls()), n)
		}
		if shown.Dismissed() {
			t.Fatal("the confirm dialog closed as it opened")
		}
		return shown
	}
	focus := func(m *popups.Modal, want string, ring bool) {
		t.Helper()
		got, r := m.FocusedButton(e.gtx())
		if got != want || (want != "" && r != ring) {
			t.Fatalf("focused %q (ring %v), want %q (ring %v)", got, r, want, ring)
		}
	}

	m := open()
	focus(m, "", false)
	e.key(key.NameReturn)
	e.key(key.NameSpace)
	if m.Dismissed() {
		t.Fatal("Enter or Space closed a dialog with nothing focused")
	}
	e.noNewCall(n, 100*time.Millisecond, "Enter with nothing focused")
	for _, want := range []string{"Close", "Keep it", "Delete", "Close"} {
		e.key(key.NameTab)
		focus(m, want, true)
	}
	e.keyMods(key.NameTab, key.ModShift)
	focus(m, "Delete", true)
	e.key(key.NameReturn)
	if !m.Dismissed() {
		t.Fatal("Enter on Delete didn't close the dialog")
	}
	e.calls(n + 1)
	n++

	m = open()
	e.key(key.NameTab)
	e.key(key.NameTab)
	focus(m, "Keep it", true)
	e.key(key.NameSpace)
	if !m.Dismissed() {
		t.Fatal("Space on Keep it didn't close the dialog")
	}
	e.noNewCall(n, 150*time.Millisecond, "Keep it")
}

// A Block Kit modal: the footer's submit button has the focus (no ring)
// with no form element in the body; Tab cycles the header's close button,
// the footer's Close and Submit; Enter on Close backs out; ⌘Enter (the
// meta key elsewhere) submits.
func TestBlockKitModalKeys(t *testing.T) {
	e := newBKEnv(t, false, false)
	pt := func(s string) []byte { return mustJSON(Text{Type: "plain_text", Text: s}) }
	view := func() *core.View {
		return &core.View{ID: "V0FAKEKEYS", RootViewID: "V0FAKEKEYS", Type: "modal", Title: pt("Synthetic"),
			Submit: pt("Save"), Close: pt("Cancel"), Blocks: []byte(`[{"type":"section","text":{"type":"plain_text","text":"Nothing to fill in."}}]`)}
	}
	open := func() *Stack {
		t.Helper()
		s := newStack(e.h, view())
		e.h.ShowOverlay(s)
		e.frame()
		e.frame()
		e.frame()
		return s
	}
	focus := func(s *Stack, want string, ring bool) {
		t.Helper()
		got, r := s.FocusedButton(e.gtx())
		if got != want || (want != "" && r != ring) {
			t.Fatalf("focused %q (ring %v), want %q (ring %v)", got, r, want, ring)
		}
	}

	s := open()
	focus(s, "submit", false)
	for _, want := range []string{"close", "cancel", "submit", "close"} {
		e.key(key.NameTab)
		focus(s, want, true)
	}
	e.keyMods(key.NameTab, key.ModShift)
	focus(s, "submit", true)
	e.keyMods(key.NameTab, key.ModShift)
	focus(s, "cancel", true)
	e.key(key.NameReturn)
	if !s.done {
		t.Fatal("Enter on Close didn't close the modal")
	}

	s = open()
	cmd := key.ModSuper
	if shortcut.GOOS == "darwin" {
		cmd = key.ModCommand
	}
	e.keyMods(key.NameReturn, cmd)
	if !s.busy && !s.done {
		t.Fatal("⌘Enter didn't submit")
	}
}

// A modal's blocks are spaced as Slack's modal CSS spaces them (Karim,
// #clack 2026-11-22: "is the spacing intended?", on a stretchy emoji
// app's modal): block wrappers 12px apart (.p-block_kit_modal
// .p-block_wrapper--modal_view:not(:first-of-type){margin:12px 0 0})
// whose margins collapse with the blocks' own; an actions block's elements
// 8px down inside it (each action's margin-top in its flex row) with its
// 8px margin-bottom under them; checkboxes and radio buttons a row of
// their own (p-actions_block__action--full_width); a code block's 4px
// (.c-mrkdwn__pre) collapsing into the 12. Clack put every block 8px from
// the next, an actions block's elements at its very top, and checkboxes
// beside a select. The newer blocks' own margins collapse into the 12
// too (.alertBlock and .card 8px 0, .containerBlock 16px 0 8px,
// UnsupportedBlockFallback's 8px 0), where Clack added them on top; a
// header keeps its 1em above it when it comes first (a view has no
// p-block_kit_renderer for the 4px rule). App Home's blocks keep their
// own margins, collapsing (no wrapper margins, its actions wrapper a flex
// box), and a code channel view's draw as a message's do: margins adding
// up, the first block's top taken off. Measured from the surface's height
// alone, so the old layout draws through the same calls. Synthetic blocks.

func rhythmText(s string) map[string]any { return map[string]any{"type": "plain_text", "text": s} }

// modalSurface lays the blocks out as a modal's view 480px wide.
func modalSurface(t *testing.T, h Host, blocks ...any) (*Surface, int) {
	t.Helper()
	return kindSurface(t, h, "modal", blocks...)
}

// kindSurface lays the blocks out 480px wide as a view of type typ:
// "modal", "home", or "code_channel_view" (NewCodeChannelSurface's).
func kindSurface(t *testing.T, h Host, typ string, blocks ...any) (*Surface, int) {
	t.Helper()
	raw, err := json.Marshal(blocks)
	if err != nil {
		t.Fatal(err)
	}
	var s *Surface
	if typ == "code_channel_view" {
		s = NewCodeChannelSurface(h, raw, "C1", "V1", "S1", "A1")
	} else {
		s = newSurface(h, &core.View{Type: typ, Blocks: raw})
	}
	return s, s.Layout(visGtx(480)).Size.Y
}

// rhythm is the blocks the rhythm tests lay out.
type rhythm struct {
	input, sel, boxes, copyBtn, para, pre, header, section, divider, context, alert, card, container, callout, table, unknown any
	actions                                                                                                                   func(id string, els ...any) map[string]any
	button                                                                                                                    func(id string) map[string]any
}

func rhythmBlocks() rhythm {
	opt := func(t, v string) map[string]any { return map[string]any{"text": rhythmText(t), "value": v} }
	mrkdwn := func(s string) map[string]any { return map[string]any{"type": "mrkdwn", "text": s} }
	section := func(s string) map[string]any { return map[string]any{"type": "section", "text": mrkdwn(s)} }
	r := rhythm{
		input: map[string]any{"type": "input", "block_id": "say", "label": rhythmText("What should it say?"),
			"element": map[string]any{"type": "plain_text_input", "action_id": "v", "multiline": true}},
		sel:   map[string]any{"type": "static_select", "action_id": "style", "options": []any{opt("stretchy", "s"), opt("blocky", "b")}},
		boxes: map[string]any{"type": "checkboxes", "action_id": "flags", "options": []any{opt("Give every tile a face", "f"), opt("Tight spacing", "t")}},
		para: map[string]any{"type": "rich_text", "block_id": "preview", "elements": []any{
			map[string]any{"type": "rich_text_section", "elements": []any{map[string]any{"type": "text", "text": "a preview"}}}}},
		pre: map[string]any{"type": "rich_text", "block_id": "code", "elements": []any{
			map[string]any{"type": "rich_text_preformatted", "elements": []any{map[string]any{"type": "text", "text": ":tile::tile:"}}}}},
		header:    map[string]any{"type": "header", "text": rhythmText("A header")},
		section:   section("A section"),
		divider:   map[string]any{"type": "divider"},
		context:   map[string]any{"type": "context", "elements": []any{mrkdwn("A context")}},
		alert:     map[string]any{"type": "alert", "block_id": "al", "level": "info", "text": mrkdwn("Heads up")},
		card:      map[string]any{"type": "card", "block_id": "cd", "title": rhythmText("A card"), "body": mrkdwn("Its body")},
		container: map[string]any{"type": "container", "block_id": "ct", "title": rhythmText("A container"), "child_blocks": []any{section("inside")}},
		callout:   map[string]any{"type": "callout", "block_id": "co", "child_blocks": []any{section("tinted")}},
		table: map[string]any{"type": "table", "block_id": "tb", "rows": []any{
			[]any{map[string]any{"type": "raw_text", "text": "a"}, map[string]any{"type": "raw_text", "text": "b"}}}},
		unknown: map[string]any{"type": "zz_no_such_block", "block_id": "uk"},
	}
	r.actions = func(id string, els ...any) map[string]any {
		return map[string]any{"type": "actions", "block_id": id, "elements": els}
	}
	r.button = func(id string) map[string]any {
		return map[string]any{"type": "button", "action_id": id, "text": rhythmText(id)}
	}
	r.copyBtn = r.actions("copy", map[string]any{"type": "button", "action_id": "copy", "style": "primary", "text": rhythmText("Copy")})
	return r
}

// rhythmCase is two blocks and what laying them out together adds over
// each alone: the collapsed margin between them less a's bottom and b's
// top (each alone keeps its own margins on the surface).
type rhythmCase struct {
	name string
	a, b any
	want int
}

func checkRhythm(t *testing.T, h Host, typ, rule string, cases []rhythmCase) {
	t.Helper()
	height := func(bs ...any) int {
		_, y := kindSurface(t, h, typ, bs...)
		return y
	}
	for _, c := range cases {
		if got := height(c.a, c.b) - height(c.a) - height(c.b); got != c.want {
			t.Errorf("%s, %s: %dpx between them over each alone, want %d (%s)", typ, c.name, got, c.want, rule)
		}
	}
}

func TestModalRhythmLikeSlack(t *testing.T) {
	h, _ := visibleHost()
	r := rhythmBlocks()
	height := func(bs ...any) int {
		_, y := modalSurface(t, h, bs...)
		return y
	}

	// an actions block: its button 8px down inside it, 8px under it
	s, got := modalSurface(t, h, r.copyBtn)
	b := &s.blocks[0]
	btnH := s.widget(b, &b.Elements[0]).size(visGtx(480), 480, false).Y
	if want := 8 + btnH + 8; got != want {
		t.Errorf("an actions block alone is %dpx, want %d: its %dpx button 8px down inside it, 8px under it", got, want, btnH)
	}
	// what two blocks add between them over each alone: Slack's collapsed
	// wrapper margin, max(a's bottom, 12, b's top), less a's bottom and b's top
	checkRhythm(t, h, "modal", "wrappers 12px apart, margins collapsing", []rhythmCase{
		{"input, then actions", r.input, r.copyBtn, 12},
		{"actions, then rich_text", r.copyBtn, r.para, 12 - 8},
		{"rich_text, then rich_text", r.para, r.para, 12},
		{"rich_text, then actions", r.para, r.copyBtn, 12},
		{"actions, then a code block", r.copyBtn, r.pre, 12 - 8 - 4},
		// the newer blocks' own margins collapse into the 12
		{"input, then an alert", r.input, r.alert, 12 - 8},
		{"an alert, then an alert", r.alert, r.alert, 12 - 8 - 8},
		{"an alert, then rich_text", r.alert, r.para, 12 - 8},
		{"rich_text, then a card", r.para, r.card, 12 - 8},
		{"a card, then a container", r.card, r.container, 16 - 8 - 16},
		{"a container, then rich_text", r.container, r.para, 12 - 8},
		{"rich_text, then a container", r.para, r.container, 16 - 16},
		{"a callout, then rich_text", r.callout, r.para, 12},
		{"rich_text, then a table", r.para, r.table, 12}, // .tableMargin's 4px is padding: inside
		{"rich_text, then an unknown block", r.para, r.unknown, 12 - 8},
		{"rich_text, then a header", r.para, r.header, 15 - 15},
	})
	// a header's 1em above it is the same when it comes first
	if first, after := height(r.header), height(r.para, r.header)-height(r.para); first != after {
		t.Errorf("a header first is %dpx, after rich_text it adds %dpx: want its 15px top margin both times (a view's blocks have no p-block_kit_renderer, the 4px first-child rule's)", first, after)
	}
	// the select and the checkboxes: two rows, the checkboxes' a whole
	// row 8px under the select's, not side by side
	if both, one, other := height(r.actions("opts", r.sel, r.boxes)), height(r.actions("sel", r.sel)), height(r.actions("cb", r.boxes)); both != one+other-8 {
		t.Errorf("a select and checkboxes in one actions block: %dpx, want %d (the select's row, 8px, then the checkboxes' row: %d + %d - 8)", both, one+other-8, one, other)
	}
}

// testAppHomeRhythmLikeSlack: App Home's block wrappers have no margins,
// so the blocks' own collapse with each other's (.p-section_block 8px 0
// 4px, .p-header_block 1em 0 4px, .p-divider_block 8px 0, .p-context_block
// 4px 0, an input wrapper's 12px 0), except across its actions wrapper, a
// flex box that keeps the block's 8px margin-bottom and its actions' 8px
// tops inside. Clack put every block 8px from the next, an actions block's
// elements at its top, and checkboxes beside a button.
func testAppHomeRhythmLikeSlack(t *testing.T) {
	h, _ := visibleHost()
	r := rhythmBlocks()
	height := func(bs ...any) int {
		_, y := kindSurface(t, h, "home", bs...)
		return y
	}
	checkRhythm(t, h, "home", "margins collapsing, no wrapper margins", []rhythmCase{
		{"a section, then a section", r.section, r.section, 8 - 4 - 8},
		{"a header, then a section", r.header, r.section, 8 - 4 - 8},
		{"a section, then a divider", r.section, r.divider, 8 - 4 - 8},
		{"a divider, then a context", r.divider, r.context, 8 - 8 - 4},
		{"a context, then a context", r.context, r.context, 4 - 4 - 4},
		{"an input, then a section", r.input, r.section, 12 - 12 - 8},
		{"a section, then actions", r.section, r.copyBtn, 4 - 4},      // the flex wrapper's own margins: none
		{"actions, then a section", r.copyBtn, r.section, 8 - 8},      // its 8px bottom stays inside it
		{"a section, then an alert", r.section, r.alert, 8 - 4 - 8},   // the newer blocks' too
		{"rich_text, then a container", r.para, r.container, 16 - 16}, // .containerBlock's 16px
		{"rich_text, then a code block", r.para, r.pre, 4 - 4},        // .c-mrkdwn__pre's 4px
		{"rich_text, then rich_text", r.para, r.para, 0},              // no margins of their own here
		{"rich_text, then a header", r.para, r.header, 15 - 15},       // its 1em, first or not
	})
	// an actions block: its button 8px down inside it, its 8px margin
	// under it
	s, got := kindSurface(t, h, "home", r.copyBtn)
	b := &s.blocks[0]
	btnH := s.widget(b, &b.Elements[0]).size(visGtx(480), 480, false).Y
	if want := 8 + btnH + 8; got != want {
		t.Errorf("an App Home actions block alone is %dpx, want %d: its %dpx button 8px down inside it, 8px under it", got, want, btnH)
	}
	// a header first keeps its 1em above it
	if first, after := height(r.header), height(r.para, r.header)-height(r.para); first != after {
		t.Errorf("an App Home header first is %dpx, after rich_text it adds %dpx: want its 15px top margin both times", first, after)
	}
	// checkboxes take a whole row (p-actions_block__action--full_width),
	// a button beside a button doesn't
	if both, one, other := height(r.actions("o", r.button("go"), r.boxes)), height(r.actions("a", r.button("go"))), height(r.actions("b", r.boxes)); both != one+other-8 {
		t.Errorf("a button and checkboxes in one App Home actions block: %dpx, want %d (the button's row, 8px, then the checkboxes': %d + %d - 8)", both, one+other-8, one, other)
	}
	if three, one := height(r.actions("t", r.button("one"), r.button("two"), r.button("three"))), height(r.actions("a", r.button("one"))); three != one {
		t.Errorf("three buttons in one App Home actions block: %dpx, want one row (%dpx): actions are their elements' width there", three, one)
	}
}

// TestCodeChannelViewRhythmLikeMessage: a code channel view draws its
// blocks as a message's (InteractiveBlocks with getMessageOverrides):
// each in a flex wrapper, so margins add up, the first block's top
// margin taken off a section (p-block_kit_renderer__block_wrapper--first)
// and a header's down to 4px, and actions their elements' width. Clack
// laid it out as a modal: collapsing 12px gaps, two actions to a row.
func TestCodeChannelViewRhythmLikeMessage(t *testing.T) {
	h, _ := visibleHost()
	r := rhythmBlocks()
	height := func(bs ...any) int {
		_, y := kindSurface(t, h, "code_channel_view", bs...)
		return y
	}
	checkRhythm(t, h, "code_channel_view", "flex wrappers: margins add up, the first block's top off", []rhythmCase{
		{"a section, then a section", r.section, r.section, 8},    // 4 + 8 between, the first one's 0 on top
		{"a section, then a header", r.section, r.header, 15 - 4}, // 4 + 15, the first header's 4
		{"a section, then a divider", r.section, r.divider, 0},    // 4 + 8: the divider keeps its 8 first too
		{"a divider, then a context", r.divider, r.context, 0},    // 8 + 4, nothing collapsing
		{"a section, then an alert", r.section, r.alert, 0},       // 4 + 8
		{"an alert, then a container", r.alert, r.container, 0},   // 8 + 16
	})
	if three, one := height(r.actions("t", r.button("one"), r.button("two"), r.button("three"))), height(r.actions("a", r.button("one"))); three != one {
		t.Errorf("three buttons in one code channel view actions block: %dpx, want one row (%dpx): a message's actions are their elements' width", three, one)
	}
}
