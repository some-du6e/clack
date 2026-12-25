package popups

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/refocus"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// Slack's modal keyboard model through Gio's router (modal_focus.go):
// what has the focus on open, Enter and Space on the focused button,
// Escape, Tab / Shift+Tab cycling inside the dialog with the ring, and the
// focus going back to the field that had it.

// mdField stands in for the composer: a focusable widget that takes the
// focus back through refocus, as composer.Editor does.
type mdField struct{ tag int }

func (f *mdField) layout(gtx layout.Context) {
	if refocus.Take(gtx, &f.tag) {
		gtx.Execute(key.FocusCmd{Tag: &f.tag})
	}
	for {
		if _, ok := gtx.Event(key.FocusFilter{Target: &f.tag}); !ok {
			break
		}
	}
	st := clip.Rect{Max: image.Pt(400, 40)}.Push(gtx.Ops)
	event.Op(gtx.Ops, &f.tag)
	st.Pop()
	refocus.Note(gtx, &f.tag)
}

type mdEnv struct {
	t     *testing.T
	h     *tzHost
	r     input.Router
	ops   op.Ops
	now   time.Time
	field mdField
}

// newMdEnv starts with the field focused, like a composer being typed in.
func newMdEnv(t *testing.T, h *tzHost) *mdEnv {
	refocus.Reset()
	t.Cleanup(refocus.Reset)
	e := &mdEnv{t: t, h: h, now: time.Now()}
	e.frame()
	e.r.Source().Execute(key.FocusCmd{Tag: &e.field.tag})
	e.frame()
	e.frame()
	if !e.fieldFocused() {
		t.Fatal("the stand-in composer didn't take the focus")
	}
	return e
}

func (e *mdEnv) frame() {
	e.ops.Reset()
	gtx := layout.Context{Ops: &e.ops, Source: e.r.Source(), Now: e.now,
		Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1200, 800))}
	e.field.layout(gtx)
	e.h.mu.Lock()
	shown := append([]Overlay(nil), e.h.shown...)
	e.h.mu.Unlock()
	for _, o := range shown {
		if o.Dismissed() {
			continue
		}
		g := gtx
		g.Constraints = layout.Constraints{Max: gtx.Constraints.Max}
		o.Layout(g)
	}
	e.r.Frame(&e.ops)
	e.now = e.now.Add(16 * time.Millisecond)
}

func (e *mdEnv) settle() {
	for range 3 {
		e.frame()
	}
}

func (e *mdEnv) press(n key.Name, mods key.Modifiers) {
	e.r.Queue(key.Event{Name: n, Modifiers: mods, State: key.Press})
	e.frame()
	e.r.Queue(key.Event{Name: n, Modifiers: mods, State: key.Release})
	e.frame()
	e.frame()
}

func (e *mdEnv) gtx() layout.Context { return layout.Context{Source: e.r.Source()} }

func (e *mdEnv) fieldFocused() bool { return e.r.Source().Focused(&e.field.tag) }

// top is the open modal on top.
func (e *mdEnv) top() *Modal {
	e.h.mu.Lock()
	defer e.h.mu.Unlock()
	for i := len(e.h.shown) - 1; i >= 0; i-- {
		if m, ok := e.h.shown[i].(*Modal); ok && !m.Dismissed() {
			return m
		}
	}
	return nil
}

// focus checks the top modal's focused button and its ring.
func (e *mdEnv) focus(want string, ring bool) {
	e.t.Helper()
	m := e.top()
	if m == nil {
		e.t.Fatalf("focus %q: no modal open", want)
	}
	got, r := m.FocusedButton(e.gtx())
	if got != want || (want != "" && r != ring) {
		e.t.Fatalf("focused %q (ring %v), want %q (ring %v)", got, r, want, ring)
	}
}

// open runs show (which opens a modal) and the frames that focus it.
func (e *mdEnv) open(show func()) *Modal {
	e.t.Helper()
	show()
	e.settle()
	m := e.top()
	if m == nil {
		e.t.Fatal("no modal opened")
	}
	if e.fieldFocused() {
		e.t.Fatal("the composer kept the focus under the modal")
	}
	return m
}

// cycle presses Tab (back: Shift+Tab) and checks each focus in turn.
func (e *mdEnv) cycle(back bool, want ...string) {
	e.t.Helper()
	mods := key.Modifiers(0)
	if back {
		mods = key.ModShift
	}
	for _, w := range want {
		e.press(key.NameTab, mods)
		e.focus(w, true)
	}
}

// closedRefocused checks that the modal closed and the composer has the
// focus again.
func (e *mdEnv) closedRefocused(m *Modal) {
	e.t.Helper()
	e.settle()
	if !m.Dismissed() {
		e.t.Fatal("the modal is still open")
	}
	if !e.fieldFocused() {
		e.t.Fatal("the focus didn't go back to the composer")
	}
}

func mdConfirm(e *mdEnv, n *int) *Modal {
	return e.open(func() {
		Confirm(e.h, "Delete this?", "Are you sure?", "Delete", true, nil, func() { *n++ })
	})
}

func TestModalDialogs(t *testing.T) {
	t.Run("modalConfirmKeys", testModalConfirmKeys)
	t.Run("modalFocusTrapped", testModalFocusTrapped)
	t.Run("modalRingHidesOnPointer", testModalRingHidesOnPointer)
	t.Run("modalOpeningEnterDoesNotPress", testModalOpeningEnterDoesNotPress)
}

// ConfirmationModal: the action has the focus and the ring on open; Enter
// and Space press it; Escape closes; the composer gets the focus back.
func testModalConfirmKeys(t *testing.T) {
	h := hcEnv(t)
	e := newMdEnv(t, h)
	ok := 0

	m := mdConfirm(e, &ok)
	e.focus("Delete", true)
	e.press(key.NameReturn, 0)
	if ok != 1 {
		t.Fatalf("Enter on Delete: confirmed %d times", ok)
	}
	e.closedRefocused(m)

	m = mdConfirm(e, &ok)
	e.press(key.NameSpace, 0)
	if ok != 2 {
		t.Fatalf("Space on Delete: confirmed %d times", ok-1)
	}
	e.closedRefocused(m)

	m = mdConfirm(e, &ok)
	e.press(key.NameEscape, 0)
	if ok != 2 {
		t.Fatal("Escape confirmed")
	}
	e.closedRefocused(m)

	// c-sk-modal tab order: Cancel, Delete, then the close button (it
	// comes after the footer); wrapping both ways
	m = mdConfirm(e, &ok)
	e.cycle(false, "Close", "Cancel", "Delete", "Close")
	e.cycle(true, "Delete", "Cancel")
	e.press(key.NameReturn, 0) // Enter presses the focused Cancel
	if ok != 2 {
		t.Fatal("Enter on Cancel confirmed")
	}
	e.closedRefocused(m)

	m = mdConfirm(e, &ok)
	e.cycle(false, "Close")
	e.press(key.NameSpace, 0) // Space on ×
	if ok != 2 {
		t.Fatal("Space on the close button confirmed")
	}
	e.closedRefocused(m)
}

// Tab stays inside the modal: it never reaches the composer behind it.
func testModalFocusTrapped(t *testing.T) {
	h := hcEnv(t)
	e := newMdEnv(t, h)
	ok := 0
	m := mdConfirm(e, &ok)
	for i := range 7 {
		e.press(key.NameTab, 0)
		if e.fieldFocused() {
			t.Fatalf("Tab %d moved the focus out of the modal", i+1)
		}
		if got, _ := m.FocusedButton(e.gtx()); got == "" {
			t.Fatalf("Tab %d: nothing in the modal has the focus", i+1)
		}
	}
	e.press(key.NameEscape, 0)
	e.closedRefocused(m)
}

// A mouse press hides the ring (Slack's keyboard-focus tracking); Tab
// brings it back.
func testModalRingHidesOnPointer(t *testing.T) {
	h := hcEnv(t)
	e := newMdEnv(t, h)
	ok := 0
	m := mdConfirm(e, &ok)
	e.focus("Delete", true)
	p := m.rect.Min.Add(image.Pt(40, 90)) // the body text
	e.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32pt(p)})
	e.frame()
	e.r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32pt(p)})
	e.settle()
	e.focus("Delete", false)
	e.cycle(false, "Close")
	if ok != 0 || m.Dismissed() {
		t.Fatal("clicking the body pressed something")
	}
}

// "Delete message" (BaseDeleteMessageDialog, a DeprecatedBaseDialog with
// focusOnPrimaryButton): Delete is focused with the ring; the header's
// close button comes first in the tab order.
func TestDeleteMessageKeys(t *testing.T) {
	h := mkHost(t)
	e := newMdEnv(t, h)
	m := e.open(func() { ConfirmDelete(h, mkMsg(true)) })
	if m.o.Title != "Delete message" {
		t.Fatalf("title %q", m.o.Title)
	}
	e.focus("Delete", true)
	e.cycle(false, "Close", "Cancel", "Delete", "Close")
	e.cycle(true, "Delete", "Cancel", "Close")
	e.press(key.NameEscape, 0)
	e.closedRefocused(m)

	m = e.open(func() { ConfirmDelete(h, mkMsg(true)) })
	e.press(key.NameReturn, 0)
	e.closedRefocused(m)
}

// "Delete file" (DeleteFileDialog: focusOnPrimaryButton, header close).
func TestDeleteFileKeys(t *testing.T) {
	h := mkHost(t)
	e := newMdEnv(t, h)
	m := e.open(func() {
		ConfirmDeleteFile(h, &richtext.File{ID: "F0FAKE00001", Name: "synthetic.txt", Title: "synthetic.txt"})
	})
	e.focus("Yes, Delete This File", true)
	e.cycle(false, "Close", "Cancel", "Yes, Delete This File")
	e.cycle(true, "Cancel")
	e.press(key.NameSpace, 0)
	e.closedRefocused(m)
}

// "Delete this section?" (ConfirmationModal, danger submit): Delete has
// the focus; Enter deletes.
func TestDeleteSectionKeys(t *testing.T) {
	h := hcEnv(t)
	e := newMdEnv(t, h)
	deleted := 0
	m := e.open(func() { h.ShowOverlay(NewDeleteSectionModal(h, "Synthetic", func() { deleted++ })) })
	e.focus("Delete", true)
	e.cycle(false, "Close", "Cancel", "Delete")
	e.press(key.NameReturn, 0)
	if deleted != 1 {
		t.Fatalf("Enter: deleted %d times", deleted)
	}
	e.closedRefocused(m)

	m = e.open(func() { h.ShowOverlay(NewDeleteSectionModal(h, "Synthetic", func() { deleted++ })) })
	e.press(key.NameEscape, 0)
	if deleted != 1 {
		t.Fatal("Escape deleted the section")
	}
	e.closedRefocused(m)
}

// Leaving a private channel (LeaveChannel: autoFocus on "Leave Channel").
func TestLeavePrivateChannelKeys(t *testing.T) {
	h := hcEnv(t)
	e := newMdEnv(t, h)
	m := e.open(func() { leaveChannel(h, "C0FAKE00009", "private", "plans", false) })
	if m.o.Title+m.o.TitleAfter != "Leave plans" {
		t.Fatalf("title %q %q", m.o.Title, m.o.TitleAfter)
	}
	e.focus("Leave Channel", true)
	e.cycle(true, "Cancel", "Close", "Leave Channel")
	e.press(key.NameEscape, 0)
	e.closedRefocused(m)
}

// "Rename this section": the name field has the focus (no ring on a
// button); Tab moves between the field, Save (once there is a change)
// and the close button; Enter in the field saves.
func TestRenameSectionTab(t *testing.T) {
	h := hcEnv(t)
	e := newMdEnv(t, h)
	var rs *RenameSectionModal
	e.open(func() {
		rs = NewRenameSectionModal(h, "S0FAKE", "Synthetic", "")
		h.ShowOverlay(rs.modal)
	})
	if !e.r.Source().Focused(&rs.ed) {
		t.Fatal("the name field doesn't have the focus")
	}
	e.focus("", false)
	e.cycle(false, "Close") // Save is disabled until the name changes
	e.press(key.NameTab, 0)
	if !e.r.Source().Focused(&rs.ed) {
		t.Fatal("Tab from the close button didn't wrap to the name field")
	}
	rs.SetName("Synthetic two")
	e.settle()
	e.cycle(false, "Save", "Close")
	e.press(key.NameEscape, 0)
	e.closedRefocused(rs.modal)
}

// A modal over a modal: closing the top one gives the focus back to the
// one under it, not to the composer.
func TestNestedModalFocus(t *testing.T) {
	h := hcEnv(t)
	e := newMdEnv(t, h)
	ok := 0
	a := mdConfirm(e, &ok)
	e.cycle(false, "Close", "Cancel")
	b := e.open(func() { Confirm(h, "Second", "", "OK", false, nil, nil) })
	e.focus("OK", true)
	e.press(key.NameEscape, 0)
	e.settle()
	if !b.Dismissed() || a.Dismissed() {
		t.Fatalf("Escape closed the wrong modal (top %v, under %v)", b.Dismissed(), a.Dismissed())
	}
	if e.fieldFocused() {
		t.Fatal("the composer took the focus while a modal is still open")
	}
	e.focus("Cancel", true)
	e.press(key.NameEscape, 0)
	e.closedRefocused(a)
}

// A Clickable's key click needs press and release while focused: the
// Enter that opened a dialog (released after it took the focus) presses
// nothing in it.
func testModalOpeningEnterDoesNotPress(t *testing.T) {
	h := hcEnv(t)
	e := newMdEnv(t, h)
	ok := 0
	e.r.Queue(key.Event{Name: key.NameReturn, State: key.Press})
	e.frame()
	Confirm(h, "Delete this?", "", "Delete", true, nil, func() { ok++ })
	e.settle()
	e.r.Queue(key.Event{Name: key.NameReturn, State: key.Release})
	e.settle()
	if ok != 0 || e.top() == nil {
		t.Fatal("the opening Enter's release confirmed the dialog")
	}
}

func f32pt(p image.Point) f32.Point { return f32.Pt(float32(p.X), float32(p.Y)) }

var _ = core.Message{}

func mtLines(m *Modal) []string         { return m.TitleLines() }
func mtClose(m *Modal) image.Rectangle  { return m.CloseRect() }
func mtTruncated(o ModalOpts) ModalOpts { o.TruncateTitle = true; return o }

// mtCDialog is a DeprecatedDialog that doesn't truncate its title.
func mtCDialog(o ModalOpts) ModalOpts { o.CDialog, o.CloseFirst = true, true; return o }

// TestModalTitleShots saves long-titled modals, light and dark, under
// DIALOG_KEYS_SHOTS_DIR (dialog-keys.yml): Make Channel Manager with its
// channel entity wrapped (the icon kept), Remove from Channel Managers
// wrapped to whole lines, and RemoveMemberDialog's DeprecatedDialog title
// cut with an ellipsis, as Slack leaves it.
func TestModalTitleShots(t *testing.T) {
	dir := os.Getenv("DIALOG_KEYS_SHOTS_DIR")
	if dir == "" {
		t.Skip("DIALOG_KEYS_SHOTS_DIR unset (dialog-keys.yml sets it)")
	}
	const w, hgt = 900, 640
	member, ch := "Avery Admin-Hargreaves", "agents-lab-release-coordination"
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		h := &tzHost{th: theme.New(dark)}
		shots := []struct {
			name string
			m    *Modal
		}{
			{"modal-title-make-manager", OpenMakeChannelManagerModal(h, ch, member).Modal},
			{"modal-title-remove-manager", OpenRemoveManagerModal(h, ch, member).Modal},
			{"modal-title-remove-member", OpenRemoveMemberDialog(h, ch, member, nil).Modal},
			{"modal-title-membership", mtShown(h, func() { MaybeLeaveChannel(h, ch+"-announcements-for-everyone", "channel", true, nil) })},
			{"modal-title-leave", mtShown(h, func() { MaybeLeaveChannel(h, ch, "private", false, func() {}) })},
		}
		for _, s := range shots {
			var ops op.Ops
			gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, hgt))}
			fill(gtx, image.Rect(0, 0, w, hgt), colorsOf(h.th).Bg)
			s.m.Layout(gtx)
			t.Logf("%s-%s: title lines %q, header %v", s.name, mode, s.m.TitleLines(), s.m.TitleBar())
			img := pixeltest.Render(t, w, hgt, &ops)
			f, err := os.Create(filepath.Join(dir, s.name+"-"+mode+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			f.Close()
		}
	}
}

// TestModalTitleLinePixels: each wrapped line is drawn in its own 30px
// line box, as Chrome lays out the h1 (line-height 1.36365 × 22px),
// not at Gio's 1.2× paragraph pitch (36px): the ink of line i is
// centred in [top+i·30, top+(i+1)·30), and nothing is drawn in the
// bar's bottom padding under the last line. Needs a GPU
// (CLACK_PIXEL_TESTS: dialog-keys' screenshot step).
func TestModalTitleLinePixels(t *testing.T) {
	pixeltest.Need(t)
	m := mtModal(ModalOpts{Title: mtLong})
	const w, hgt = 1200, 800
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, hgt))}
	m.Layout(gtx)
	lines := m.TitleLines()
	if len(lines) < 2 {
		t.Fatalf("the title didn't wrap: %q", lines)
	}
	img := pixeltest.Render(t, w, hgt, &ops)
	x0, x1 := m.rect.Min.X+28, m.rect.Min.X+520-76
	top := m.rect.Min.Y + 20 // padding-top 20px
	dark := func(y int) (n int) {
		for x := x0; x < x1; x++ {
			if c := img.RGBAAt(x, y); int(c.R)+int(c.G)+int(c.B) < 3*110 {
				n++
			}
		}
		return n
	}
	for i := range lines {
		var sum, n int
		for y := top + i*30; y < top+(i+1)*30; y++ {
			k := dark(y)
			sum, n = sum+k*y, n+k
		}
		if n < 40 {
			t.Errorf("line %d %q: %d ink pixels in its 30px box, want the line there", i, lines[i], n)
			continue
		}
		if c, mid := sum/n, top+i*30+15; c < mid-5 || c > mid+5 {
			t.Errorf("line %d %q: its ink is centred at y %d, want %d±5 (its own 30px line box)", i, lines[i], c, mid)
		}
	}
	for y := top + len(lines)*30; y < top+len(lines)*30+18; y++ {
		if k := dark(y); k > 0 {
			t.Errorf("y %d, under the last line in the bar's padding: %d ink pixels", y, k)
			break
		}
	}
}

// mtShown runs open and returns the modal it showed last.
func mtShown(h *tzHost, open func()) *Modal {
	open()
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.shown[len(h.shown)-1].(*Modal)
}

// A modal's title wraps as Slack's .c-sk-modal_title_bar__text does
// (modal_title.go): Karim's alpha.157 dialogs cut long titles to one line
// with an ellipsis ("Are you sure you want to add the..."). The bar
// (min-height 70px, padding 20px 28px) grows by whole 30px lines, the
// close button stays at c-sk-modal__close_button's top 20px, right 20px,
// and a channel entity wraps with its icon.

// mtFrame lays m out once in a 1200×800 window at 1px per dp and returns
// its header's height: the body's top less the card's.
func mtFrame(t *testing.T, m *Modal) int {
	t.Helper()
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1200, 800))}
	m.Layout(gtx)
	if m.rect.Empty() {
		t.Fatal("the modal drew no card")
	}
	return m.bodyOrg.Y - m.rect.Min.Y
}

// mtModal is a 520px modal titled title with a one-line body and Cancel.
func mtModal(o ModalOpts) *Modal {
	o.Body = func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{Size: image.Pt(100, 22)} }
	o.Buttons = []*ModalButton{{Label: "Cancel", Kind: BtnOutline}}
	return NewModal(&tzHost{th: theme.New(false)}, o)
}

const mtLong = "Remove Avery Admin from Channel Managers of #agents-lab-release-coordination?"

func TestModalTitleWraps(t *testing.T) {
	short := mtModal(ModalOpts{Title: "Delete file"})
	shortHead := mtFrame(t, short)
	if shortHead != 70 {
		t.Fatalf("a one-line title's header is %dpx, want Slack's 70px", shortHead)
	}
	m := mtModal(ModalOpts{Title: mtLong})
	head := mtFrame(t, m)
	if head < 100 || (head-70)%30 != 0 {
		t.Fatalf("the long title's header is %dpx, want it to wrap: 70px and 30px for each line past the first", head)
	}
	lines := mtLines(m)
	if want := 40 + 30*len(lines); head != want {
		t.Errorf("%d lines %q in a %dpx header, want %dpx (padding 20px 28px, 30px lines)", len(lines), lines, head, want)
	}
	if got := mtJoin(lines); got != mtLong {
		t.Errorf("the lines read %q, want the whole title %q (no ellipsis)", got, mtLong)
	}
	// each line fits beside the close button: padding-right 76px
	th := theme.New(false)
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	for _, ln := range lines {
		_, d := record(loose(gtx, image.Pt(1<<20, 1<<20)), func(gtx layout.Context) layout.Dimensions {
			return para(gtx, th, 22, 30, theme.Black, colorsOf(th).Fg, ln, 1)
		})
		if d.Size.X > 520-28-76 {
			t.Errorf("line %q is %dpx, wider than the title's 416px", ln, d.Size.X)
		}
	}
	if cr := mtClose(m); cr.Min.Y != 20 || cr.Max.X != 520-20 || cr.Dx() != 36 {
		t.Errorf("the close button is at %v in the card, want 36px at top 20px, right 20px", cr)
	}
	// nothing else moves: the card grows by the extra lines only
	if dy := m.rect.Dy() - short.rect.Dy(); dy != head-70 {
		t.Errorf("the card grew %dpx for %dpx of title lines", dy, head-70)
	}
	if m.rect.Dx() != 520 {
		t.Errorf("the card is %dpx wide, want 520px", m.rect.Dx())
	}
}

// TestModalTitleWrapsChannelEntity: "Make {memberName} a Channel Manager of
// {channelName}?" with a private channel's InlineChannelEntity wraps with
// the lock kept beside the name (.c-base_inline_entity is white-space:
// pre); Clack drew such a title as plain text, without the icon.
func TestModalTitleWrapsChannelEntity(t *testing.T) {
	pre, after := "Make Avery Admin a Channel Manager of ", "agents-lab-release-coordination?"
	m := mtModal(ModalOpts{Title: pre, TitleIcon: "lock", TitleAfter: after})
	head := mtFrame(t, m)
	if head < 100 || (head-70)%30 != 0 {
		t.Fatalf("the entity title's header is %dpx, want it to wrap by whole 30px lines", head)
	}
	lines := mtLines(m)
	if want := 40 + 30*len(lines); head != want {
		t.Errorf("%d lines %q in a %dpx header, want %dpx", len(lines), lines, head, want)
	}
	icons := 0
	for _, ln := range lines {
		icons += strings.Count(ln, "[lock]")
		if i := strings.Index(ln, "[lock]"); i >= 0 && !strings.HasPrefix(ln[i+len("[lock]"):], "agents-") {
			t.Errorf("line %q: the lock isn't right before the channel's name", ln)
		}
	}
	if icons != 1 {
		t.Errorf("lines %q draw the lock %d times, want once, beside the name", lines, icons)
	}
	if got := strings.ReplaceAll(mtJoin(lines), "[lock]", ""); got != pre+after {
		t.Errorf("the lines read %q, want %q", got, pre+after)
	}
	if cr := mtClose(m); cr.Min.Y != 20 {
		t.Errorf("the close button is at %v, want top 20px", cr)
	}
}

// TestModalTitleTruncates: Slack's DeprecatedDialog cuts its title with
// an ellipsis (truncateTitle, true by default: .overflow_ellipsis), as
// AttachmentActionConfirmDialog and RemoveMemberDialog leave it; so do
// OldDialog's ports. Their header stays 70px.
func TestModalTitleTruncates(t *testing.T) {
	m := mtModal(mtTruncated(ModalOpts{Title: mtLong}))
	if head := mtFrame(t, m); head != 70 {
		t.Errorf("a truncated title's header is %dpx, want 70px", head)
	}
	if !m.TitleCut() {
		t.Errorf("a truncated long title wasn't cut with an ellipsis (lines %q)", mtLines(m))
	}
	o := mtModal(ModalOpts{Title: mtLong}).OldDialog()
	if head := mtFrame(t, o); head != 68 || !o.TitleCut() {
		t.Errorf("an OldDialog's header is %dpx, cut %v; want c-dialog's 68px, one line cut", head, o.TitleCut())
	}
	// a wrapped title is never cut, a short one fits
	w := mtModal(ModalOpts{Title: mtLong})
	if mtFrame(t, w); w.TitleCut() {
		t.Error("a wrapped title reports a cut")
	}
	sh := mtModal(mtTruncated(ModalOpts{Title: "Delete file"}))
	if mtFrame(t, sh); sh.TitleCut() {
		t.Error("a short truncating title reports a cut")
	}
}

// mtJoin puts a wrapped title's lines back together: a line broken at a
// space lost that space (TitleLines trims it), one broken after a hyphen
// (UAX #14: "release-|coordination") lost nothing.
func mtJoin(lines []string) string {
	var b strings.Builder
	for i, ln := range lines {
		if i > 0 && !strings.HasSuffix(lines[i-1], "-") {
			b.WriteByte(' ')
		}
		b.WriteString(ln)
	}
	return b.String()
}

// TestModalCloseButtonPlace: c-sk-modal__close_button is absolutely
// placed, top 20px, right 20px, with a one-line title too (Clack centred
// it in the 70px bar, at 17px); c-dialog__close is a flex item at the
// header's padding-top 16px, right 24px less its -8px margin (16px).
func TestModalCloseButtonPlace(t *testing.T) {
	m := mtModal(ModalOpts{Title: "Delete file"})
	if head := mtFrame(t, m); head != 70 {
		t.Fatalf("header %dpx, want 70px", head)
	}
	if cr := mtClose(m); cr.Min.Y != 20 || cr.Max.X != 520-20 || cr.Dx() != 36 || cr.Dy() != 36 {
		t.Errorf("c-sk-modal: the close button is at %v, want 36px at top 20px, right 20px", cr)
	}
	d := mtModal(mtCDialog(ModalOpts{Title: "Delete file"}))
	if head := mtFrame(t, d); head != 68 {
		t.Errorf("c-dialog: header %dpx, want 68px (16px + the 36px close button + 16px)", head)
	}
	if cr := mtClose(d); cr.Min.Y != 16 || cr.Max.X != 520-16 || cr.Dx() != 36 {
		t.Errorf("c-dialog: the close button is at %v, want 36px at top 16px, right 16px", cr)
	}
}

// TestCDialogTitleWraps: a DeprecatedDialog with truncateTitle false
// ("Membership is required in {channelName}") wraps in .c-dialog__header:
// 16px + its lines + 16px, the close button still at the top, each line
// in the title's width (520 − 24 − 24 − the 6px gap − the close button's
// 28px margin box = 438px).
func TestCDialogTitleWraps(t *testing.T) {
	m := mtModal(mtCDialog(ModalOpts{Title: mtLong}))
	head := mtFrame(t, m)
	lines := mtLines(m)
	if len(lines) < 2 {
		t.Fatalf("the c-dialog title didn't wrap (%dpx header, lines %q)", head, lines)
	}
	if want := 32 + 30*len(lines); head != want {
		t.Errorf("%d lines in a %dpx header, want %dpx", len(lines), head, want)
	}
	if cr := mtClose(m); cr.Min.Y != 16 || cr.Max.X != 520-16 {
		t.Errorf("the close button is at %v, want top 16px, right 16px", cr)
	}
	th := theme.New(false)
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	for _, ln := range lines {
		_, d := record(loose(gtx, image.Pt(1<<20, 1<<20)), func(gtx layout.Context) layout.Dimensions {
			return para(gtx, th, 22, 30, theme.Black, colorsOf(th).Fg, ln, 1)
		})
		if d.Size.X > 438 {
			t.Errorf("line %q is %dpx, wider than the c-dialog title's 438px", ln, d.Size.X)
		}
	}
}

// TestLeaveDialogsTitles: "Membership is required in {channelName}" is
// LeaveChannelError's renderAlert, a DeprecatedDialog with truncateTitle
// false (c-dialog metrics, the close button first, the title wrapping),
// its channel an InlineChannelEntity (the hash icon); "Leave {group}" is
// LeaveChannel's c-sk-modal, its private channel's lock beside the name,
// Leave Channel focused.
func TestLeaveDialogsTitles(t *testing.T) {
	h := &tzHost{th: theme.New(false)}
	m := mtShown(h, func() { MaybeLeaveChannel(h, "general", "channel", true, nil) })
	if !m.o.CDialog || !m.o.CloseFirst || m.o.TruncateTitle || m.o.TitleIcon != "hash" || m.o.Title+m.o.TitleAfter != "Membership is required in general" {
		t.Errorf("membership alert: cdialog %v closeFirst %v truncate %v, title %q [%s] %q", m.o.CDialog, m.o.CloseFirst, m.o.TruncateTitle, m.o.Title, m.o.TitleIcon, m.o.TitleAfter)
	}
	l := mtShown(h, func() { MaybeLeaveChannel(h, "plans", "private", false, func() {}) })
	if l.o.CDialog || l.o.TruncateTitle || l.o.TitleIcon != "lock" || l.o.Title+l.o.TitleAfter != "Leave plans" {
		t.Errorf("leave: cdialog %v truncate %v, title %q [%s] %q", l.o.CDialog, l.o.TruncateTitle, l.o.Title, l.o.TitleIcon, l.o.TitleAfter)
	}
	if l.o.AutoFocus == nil || l.o.AutoFocus.Label != "Leave Channel" || l.o.AutoFocus.Kind != BtnDanger {
		t.Errorf("leave: autofocus %+v, want the danger Leave Channel", l.o.AutoFocus)
	}
}
