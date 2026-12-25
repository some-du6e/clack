package ui

import (
	"encoding/json"
	"fmt"
	"image"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/op"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/blockkit"
	"github.com/some-du6e/clack/internal/ui/inspect"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/views"
)

// The inspect tool inside popups (Karim, 2026-11-18, α.108 on Windows:
// "you cant select the popup smh, the dev tool thing is half-assed"). His
// capture had an app's Block Kit modal open: the report said "overlays
// blockkit.Stack" and "region primary", and nothing inside the modal could
// be outlined or picked. In a session the picker outlines the element under
// the pointer in the topmost layer (a Block Kit modal's parts, a menu's
// rows, the emoji picker's emoji, a profile card, a tooltip), a Shift+click
// reports that element (its component, element, the elements around it and
// the popup as its region), and the popup never sees the click. The freeze
// holds a tooltip that would go when the pointer leaves its trigger.

// hoverAt moves the pointer to p and returns what the session outlines.
func (e *perfEnv) hoverAt(p image.Point) (string, image.Rectangle, bool) {
	e.move(f32.Pt(float32(p.X), float32(p.Y)))
	e.frame()
	return e.a.insp.Hovered()
}

// pickReport Shift+clicks p (the report copied at once) and returns the
// saved report's rows.
func (e *inspectEnv) pickReport(t *testing.T, p image.Point) map[string]string {
	t.Helper()
	e.pickAndCopy(t, p)
	txt, _ := e.readReport(t)
	return reportRows(txt)
}

// TestInspectPicksBlockKitModal: over the fake app's settings modal (Note
// settings: a context line, a divider, a context line, a text input; Edit
// and Cancel), the picker outlines the modal's parts as Slack's
// BlockKitModal draws them (a WizardModal over DeprecatedBaseDialog): the
// title, a block of the body, the footer's next button. A Shift+click on
// that button reports it: component BlockKitModal, the button's element,
// the footer around it, the modal as its region. The modal stays open with
// nothing submitted.
func TestInspectPicksBlockKitModal(t *testing.T) {
	fakeShots(t)
	t.Setenv("CLACK_INSPECT", "1")
	fs, err := fakeslack.Start(fakeslack.Gallery)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	var mu sync.Mutex
	var submits int
	fs.SetHook(func(method string, _ url.Values) (any, bool) {
		if method == "views.submit" {
			mu.Lock()
			submits++
			mu.Unlock()
		}
		return nil, false
	})
	pe := startEnv(t, fs, t.TempDir())
	fs.Emit = func(ev map[string]any) {
		b, _ := json.Marshal(ev)
		typ, _ := ev["type"].(string)
		pe.a.data.core.Inject(slack.Event{Type: typ, Raw: b})
	}
	e := &inspectEnv{perfEnv: pe}
	e.waitReady()
	e.openChannel(fakeslack.BlockKitGalleryID)
	e.until("the gallery", 20*time.Second, func() bool { return e.loadedMessages(fakeslack.BlockKitGalleryID) >= 7 })
	e.settle(500 * time.Millisecond)
	blockkit.RunShortcut(e.a, core.AppShortcut{ActionID: "SURFA3", AppID: fakeslack.AppAppID, AppName: "Deploy Bot", Type: "global_action"},
		fakeslack.BlockKitGalleryID, "")
	e.until("the settings modal", 15*time.Second, func() bool {
		m, ok := blockkit.OpenModal(e.a)
		fields := blockkit.ModalFields(e.a)
		return ok && m.ViewID == fakeslack.SurfNoteView && len(fields) > 0 && !fields[0].Body.Empty()
	})
	e.settle(300 * time.Millisecond)
	body := blockkit.ModalFields(e.a)[0].Body // the card's width, under its 68dp header

	e.hyperD()
	e.frame()
	if !e.a.insp.Active() {
		t.Fatal("the shortcut started no session over the modal")
	}
	// the footer's next button: 80dp wide ("Edit"), 24dp in from the card's
	// right, centred in the 76dp footer under the body
	next := image.Pt(body.Max.X-24-40, body.Max.Y+38)
	// (a label shows three classes: the data-qa names the button)
	if label, r, ok := e.hoverAt(next); !ok || !strings.HasPrefix(label, "button.c-button.c-button--primary") || !strings.Contains(label, "wizard_modal_next") || !next.In(r) {
		t.Errorf("over the modal's Edit button: outline %q %v (%v), want Slack's button.c-button.c-button--primary…[data-qa=wizard_modal_next] around %v", label, r, ok, next)
	}
	title := image.Pt(body.Min.X+100, body.Min.Y-34)
	if label, r, ok := e.hoverAt(title); !ok || !strings.Contains(label, "p-block_kit_modal__title") || !title.In(r) {
		t.Errorf("over the modal's title: outline %q %v (%v), want its p-block_kit_modal__title", label, r, ok)
	}
	// ↑ from the title's text: the title, a div (BlockKitModal.renderTitle)
	e.key(key.NameUpArrow, 0)
	e.frame()
	if label, r, ok := e.a.insp.Hovered(); !ok || !strings.HasPrefix(label, "div.p-block_kit_modal__title") || !title.In(r) {
		t.Errorf("↑ from the modal's title text: outline %q %v (%v), want the title's div.p-block_kit_modal__title", label, r, ok)
	}
	e.key(key.NameDownArrow, 0)
	e.frame()
	block := image.Pt(body.Min.X+44, body.Min.Y+18)
	if label, r, ok := e.hoverAt(block); !ok || !strings.Contains(label, "p-block_kit_renderer__block_wrapper") || !block.In(r) {
		t.Errorf("over the modal's first block: outline %q %v (%v), want a p-block_kit_renderer__block_wrapper", label, r, ok)
	}

	rows := e.pickReport(t, next)
	if rows["component"] != "BlockKitModal" {
		t.Errorf("report component %q, want BlockKitModal", rows["component"])
	}
	if el := rows["element"]; !strings.Contains(el, "c-wizard_modal__next") {
		t.Errorf("report element %q, want the footer's next button", el)
	}
	if !strings.HasPrefix(rows["region"], "modal") {
		t.Errorf("report region %q, want the modal", rows["region"])
	}
	if !strings.Contains(rows["classes"], "c-dialog__footer") {
		t.Errorf("report classes %q, want the dialog's footer around the button", rows["classes"])
	}
	if m, ok := blockkit.OpenModal(e.a); !ok || m.ViewID != fakeslack.SurfNoteView {
		t.Errorf("after the pick: the modal open %v (%q), want it still open", ok, m.ViewID)
	}
	mu.Lock()
	n := submits
	mu.Unlock()
	if n != 0 {
		t.Errorf("the pick submitted the modal %d times", n)
	}
}

// pillMessage is the message the inspect env posted (its sender the fake's
// second user).
func (e *inspectEnv) pillMessage() core.Message {
	return core.Message{Channel: e.ch, TS: e.ts, User: e.fs.UserIDs()[1], Text: "the launch moved to friday, keep it quiet"}
}

// TestInspectPicksMenu: a message's menu opened in a session, the picker
// outlines its rows (li.c-menu_item__li in Slack's Menu), not the window
// under the menu, and a Shift+click on Copy link reports that row: the
// Menu component, the row's element, the menu card around it, the menu as
// its region. The menu stays open and runs nothing.
func TestInspectPicksMenu(t *testing.T) {
	fakeShots(t)
	e := newInspectEnv(t)
	e.startSession(t)
	pc := e.pillCenter()
	e.a.OpenMessageMenu(image.Pt(int(pc.X), int(pc.Y)), e.pillMessage())
	e.frame()
	e.frame()
	m, ok := topOverlay[*popups.Menu](e.a)
	if !ok {
		t.Fatalf("no menu after OpenMessageMenu (overlays %v)", e.overlayTypes())
	}
	rr := m.RowRect("Copy link")
	if rr.Empty() {
		t.Fatalf("the message menu has no Copy link row (%q)", m.Labels())
	}
	row := image.Pt(rr.Min.X+rr.Dx()/2, rr.Min.Y+rr.Dy()/2)
	label, r, ok := e.hoverAt(row)
	if !ok || !strings.HasPrefix(label, "li.c-menu_item__li") || !nearRect(r, rr, 2) {
		t.Errorf("over the menu's Copy link: outline %q %v (%v), want its li.c-menu_item__li around %v", label, r, ok, rr)
	}
	card := image.Pt(m.Rect().Min.X+m.Rect().Dx()/2, m.Rect().Min.Y+3) // the card's top padding
	if label, r, ok := e.hoverAt(card); !ok || !strings.HasPrefix(label, "div.c-menu") || !nearRect(r, m.Rect(), 2) {
		t.Errorf("over the menu card's padding: outline %q %v (%v), want the c-menu card %v", label, r, ok, m.Rect())
	}
	rows := e.pickReport(t, row)
	if rows["component"] != "Menu" {
		t.Errorf("report component %q, want Menu", rows["component"])
	}
	if !strings.HasPrefix(rows["element"], "li.c-menu_item__li") {
		t.Errorf("report element %q, want the row's li.c-menu_item__li", rows["element"])
	}
	if !strings.HasPrefix(rows["region"], "menu") {
		t.Errorf("report region %q, want the menu", rows["region"])
	}
	if !strings.Contains(rows["classes"], "c-menu") {
		t.Errorf("report classes %q, want the menu card around the row", rows["classes"])
	}
	if m.Dismissed() || strings.Contains(e.a.toast.text, "Link copied") {
		t.Errorf("the pick reached the menu: dismissed %v, toast %q", m.Dismissed(), e.a.toast.text)
	}
}

// TestInspectPicksPopover: the emoji picker (Slack's EmojiPickerPopover)
// opened in a session: the picker outlines an emoji (EmojiListEmojiButton's
// button.c-link--button.p-emoji_picker__list_item, with Slack's data-qa and
// no class Slack doesn't have), and a Shift+click reports it with the
// picker as its region, picking no emoji.
func TestInspectPicksPopover(t *testing.T) {
	fakeShots(t)
	e := newInspectEnv(t)
	e.startSession(t)
	pc := e.pillCenter()
	picked := ""
	e.a.OpenEmojiPicker(image.Pt(int(pc.X), int(pc.Y)), func(name string) { picked = name })
	e.settle(500 * time.Millisecond)
	ep, ok := topOverlay[*popups.EmojiPicker](e.a)
	if !ok {
		t.Fatalf("no emoji picker after OpenEmojiPicker (overlays %v)", e.overlayTypes())
	}
	pr := ep.Rect()
	if pr.Empty() {
		t.Fatal("the emoji picker drew no card")
	}
	// an emoji in the list (the card's middle band, past the search field)
	var at image.Point
	found := ""
	for y := pr.Min.Y + pr.Dy()*2/5; y < pr.Max.Y-pr.Dy()/6 && found == ""; y += 9 {
		for x := pr.Min.X + 20; x < pr.Max.X-20; x += 11 {
			if label, _, ok := e.hoverAt(image.Pt(x, y)); ok && strings.Contains(label, "p-emoji_picker__list_item") {
				at, found = image.Pt(x, y), label
				break
			}
		}
	}
	if found == "" {
		label, r, _ := e.hoverAt(image.Pt(pr.Min.X+pr.Dx()/2, pr.Min.Y+pr.Dy()/2))
		t.Fatalf("no emoji outlined in the picker %v (its middle outlines %q %v)", pr, label, r)
	}
	rows := e.pickReport(t, at)
	el := rows["element"]
	if !strings.Contains(el, "p-emoji_picker__list_item") {
		t.Errorf("report element %q, want the emoji's button", el)
	}
	// Slack's class list: clsx(…, "p-emoji_picker__list_item",
	// {"--a11y-not-selected": !selected, key_selection}), data-qa
	// emoji_list_item; it has no --a11y-selected
	if strings.Contains(el, "list_item--a11y-selected") || !strings.Contains(el, "[data-qa=emoji_list_item]") {
		t.Errorf("report element %q, want Slack's EmojiListEmojiButton classes and its data-qa", el)
	}
	if !strings.HasPrefix(rows["component"], "EmojiList") {
		t.Errorf("report component %q, want Slack's EmojiListEmojiButton", rows["component"])
	}
	if !strings.HasPrefix(rows["region"], "emoji picker") {
		t.Errorf("report region %q, want the emoji picker", rows["region"])
	}
	if picked != "" {
		t.Errorf("the pick reached the picker: it picked %q", picked)
	}
}

// TestInspectPicksProfileCard: a profile card (the card a click on a name
// opens) in a session. ProfileCard and every popups.Popover lay their
// content out before they draw the card around it, and the card alone
// came out on top everywhere (review of a8fa243c): the picker outlines
// the card's parts as Slack's MemberProfileHoverCard draws them: the name
// line is MemberProfileBaseEntity's, the presence dot BasePresence's
// (Presence around it). A Shift+click on the name reports
// MemberProfileBaseEntity, the card around it, the card as its region.
func TestInspectPicksProfileCard(t *testing.T) {
	fakeShots(t)
	e := newInspectEnv(t)
	e.startSession(t)
	pc := e.pillCenter()
	e.a.ShowOverlay(popups.NewProfileCard(e.a, image.Pt(int(pc.X), int(pc.Y)), e.fs.UserIDs()[1]))
	e.settle(500 * time.Millisecond)
	card, ok := topOverlay[*popups.ProfileCard](e.a)
	if !ok || card.Rect().Empty() || card.NameRect().Empty() {
		t.Fatalf("no profile card with a name on screen (overlays %v)", e.overlayTypes())
	}
	cr, nr, dr := card.Rect(), card.NameRect(), card.PresenceRect()
	name := image.Pt(nr.Min.X+min(12, nr.Dx()/4), nr.Min.Y+nr.Dy()/2) // the name's first letters
	if label, r, ok := e.hoverAt(name); !ok || !strings.HasPrefix(label, "MemberProfileBaseEntity") || !name.In(r) || !r.In(cr) || r == cr {
		t.Errorf("over the card's name %v: outline %q %v (%v), want MemberProfileBaseEntity's header inside the card %v", nr, label, r, ok, cr)
	}
	if dr.Empty() {
		t.Fatalf("the card drew no presence dot (name line %v)", nr)
	}
	dot := dr.Min.Add(dr.Size().Div(2))
	if label, r, ok := e.hoverAt(dot); !ok || !strings.HasPrefix(label, "BasePresence") && !strings.HasPrefix(label, "Presence") || !dot.In(r) || r.Dx() > 2*dr.Dx() || r.Dy() > 2*dr.Dy() {
		t.Errorf("over the presence dot %v: outline %q %v (%v), want BasePresence's dot", dr, label, r, ok)
	}
	rows := e.pickReport(t, name)
	if rows["component"] != "MemberProfileBaseEntity" {
		t.Errorf("report component %q, want MemberProfileBaseEntity", rows["component"])
	}
	if !strings.Contains(rows["classes"], "p-member_profile_hover_card") {
		t.Errorf("report classes %q, want the card around the name", rows["classes"])
	}
	if !strings.HasPrefix(rows["region"], "profile card") {
		t.Errorf("report region %q, want the profile card", rows["region"])
	}
	if card.Dismissed() {
		t.Error("the pick closed the card")
	}
}

// TestInspectPicksPeek: the rail's DMs peek (a hover popups.Popover) in a
// session: the picker outlines a DM's row (Slack's DmsChannel), not only
// the peek's card, and a Shift+click reports DmsChannel with the popover
// as its region, leaving the peek open and the DM unopened.
func TestInspectPicksPeek(t *testing.T) {
	fakeShots(t)
	t.Setenv("CLACK_INSPECT", "1")
	pe := pagePeekEnv(t)
	if pe.a.insp == nil {
		t.Fatal("CLACK_INSPECT=1 but the window has no inspect tool")
	}
	e := &inspectEnv{perfEnv: pe}
	away := image.Pt(e.size.X-20, e.size.Y-20)
	p := openTabPeekByHover(pe, "dms", away)
	d := pageView[*views.DMs](pe, "dms")
	if d == nil {
		t.Fatal("the peek didn't use the DMs tab's view")
	}
	e.until("the DMs on the card", 5*time.Second, func() bool { return d.PeekCount() > 0 })
	e.settle(300 * time.Millisecond)
	card := p.pop.Rect()
	row := image.Pt(card.Min.X+120, card.Min.Y+44+34) // the first DM (TestRailPeekDMs)
	e.movePtr(row)
	e.hyperD()
	e.frame()
	if !e.a.insp.Active() || !e.a.tabPeekOpen("dms") {
		t.Fatalf("the session %v, the peek open %v", e.a.insp.Active(), e.a.tabPeekOpen("dms"))
	}
	if label, r, ok := e.hoverAt(row); !ok || !strings.HasPrefix(label, "DmsChannel") || !row.In(r) || !r.In(card) || r == card {
		t.Errorf("over the peek's first DM: outline %q %v (%v), want the row's DmsChannel inside the card %v", label, r, ok, card)
	}
	rows := e.pickReport(t, row)
	if rows["component"] != "DmsChannel" {
		t.Errorf("report component %q, want DmsChannel", rows["component"])
	}
	if !strings.HasPrefix(rows["region"], "popover") {
		t.Errorf("report region %q, want the peek's popover", rows["region"])
	}
	if !e.a.tabPeekOpen("dms") || e.a.router.Current().Page() == "dms" {
		t.Errorf("the pick reached the peek: open %v, route %s", e.a.tabPeekOpen("dms"), e.a.router.Current())
	}
}

// TestInspectPicksSwitcher: the conversation jumper (popups.SearchPopover)
// in a session: its input row is SearchInputBox's, and the padding under it
// (as its footer and an empty list) outlines the switcher's card under
// the switcher's region, not the window column under it (review of
// a8fa243c: an overlay with neither a card box nor a Rect).
func TestInspectPicksSwitcher(t *testing.T) {
	fakeShots(t)
	e := newInspectEnv(t)
	e.a.openSwitcher()
	e.frame()
	e.frame()
	sp, ok := topOverlay[*popups.SearchPopover](e.a)
	if !ok {
		t.Fatalf("no conversation jumper (overlays %v)", e.overlayTypes())
	}
	e.settle(300 * time.Millisecond)
	e.startSession(t)
	// the input row, down the window's middle
	var in image.Rectangle
	for y := 2; y < 160 && in.Empty(); y += 4 {
		if label, r, ok := e.hoverAt(image.Pt(e.size.X/2, y)); ok && (strings.HasPrefix(label, "SearchInputBox") || strings.HasPrefix(label, "BaseSearch")) {
			in = r
		}
	}
	if in.Empty() {
		label, r, _ := e.hoverAt(image.Pt(e.size.X/2, 30))
		t.Fatalf("no switcher input row outlined down the window's middle (at 30: %q %v)", label, r)
	}
	pad := image.Pt(in.Min.X+in.Dx()/2, in.Max.Y+3) // the list's 8dp top padding
	label, r, ok := e.hoverAt(pad)
	if !ok || !strings.HasPrefix(label, "popover") || abs(r.Min.X-in.Min.X) > 1 || abs(r.Min.Y-in.Min.Y) > 1 || abs(r.Dx()-in.Dx()) > 1 || r.Dy() <= in.Dy() {
		t.Errorf("over the switcher's padding under its input row %v: outline %q %v (%v), want the switcher's card under it", in, label, r, ok)
	}
	rows := e.pickReport(t, pad)
	if !strings.HasPrefix(rows["region"], "popover") {
		t.Errorf("report region %q, want the switcher's popover", rows["region"])
	}
	if sp.Dismissed() {
		t.Error("the pick closed the switcher")
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// TestInspectPicksSelectMenu: a Block Kit static select's dropdown in an
// app's modal (the ticket form's Priority, the kind of modal Karim's report
// had open), opened, then a session: the picker outlines an option
// (Slack's c-select_options_list__option), not the modal under the
// dropdown, and a Shift+click reports it with the dropdown as its region,
// picking nothing.
func TestInspectPicksSelectMenu(t *testing.T) {
	fakeShots(t)
	t.Setenv("CLACK_INSPECT", "1")
	fs, err := fakeslack.Start(fakeslack.Gallery)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	pe := startEnv(t, fs, t.TempDir())
	fs.Emit = func(ev map[string]any) {
		b, _ := json.Marshal(ev)
		typ, _ := ev["type"].(string)
		pe.a.data.core.Inject(slack.Event{Type: typ, Raw: b})
	}
	e := &inspectEnv{perfEnv: pe}
	e.waitReady()
	e.openChannel(fakeslack.BlockKitGalleryID)
	e.until("the gallery", 20*time.Second, func() bool { return e.loadedMessages(fakeslack.BlockKitGalleryID) >= 7 })
	e.settle(500 * time.Millisecond)
	blockkit.RunShortcut(e.a, core.AppShortcut{ActionID: "SURFA1", AppID: fakeslack.AppAppID, AppName: "Deploy Bot", Type: "global_action"},
		fakeslack.BlockKitGalleryID, "")
	e.until("the ticket form's select", 15*time.Second, func() bool {
		m, ok := blockkit.OpenModal(e.a)
		sels := blockkit.ModalSelects(e.a)
		return ok && m.ViewID == fakeslack.SurfTicketView && len(sels) > 0 && !sels[0].R.Empty()
	})
	e.settle(300 * time.Millisecond)
	sel := blockkit.ModalSelects(e.a)[0].R
	e.click(sel.Min.Add(sel.Size().Div(2)))
	e.frame()
	e.frame()
	open := func() bool {
		for _, o := range e.a.overlays {
			if fmt.Sprintf("%T", o) == "*blockkit.selectMenu" && !o.Dismissed() {
				return true
			}
		}
		return false
	}
	if !open() {
		t.Fatalf("no dropdown after a click on the select %v (overlays %v)", sel, e.overlayTypes())
	}
	e.settle(200 * time.Millisecond)
	e.hyperD()
	e.frame()
	if !e.a.insp.Active() {
		t.Fatal("the shortcut started no session over the dropdown")
	}
	// the first option: 36dp rows, 12dp into the card, 4dp under the field
	opt := image.Pt(sel.Min.X+60, sel.Min.Y+max(sel.Dy(), 28)+4+12+18)
	if label, r, ok := e.hoverAt(opt); !ok || !strings.HasPrefix(label, "div.c-select_options_list__option") || !opt.In(r) || r.Dy() > 40 {
		t.Errorf("over the dropdown's first option: outline %q %v (%v), want its c-select_options_list__option", label, r, ok)
	}
	rows := e.pickReport(t, opt)
	if !strings.HasPrefix(rows["region"], "menu") {
		t.Errorf("report region %q, want the dropdown", rows["region"])
	}
	if !strings.Contains(rows["element"], "c-select_options_list__option") {
		t.Errorf("report element %q, want the option", rows["element"])
	}
	if !open() {
		t.Error("the pick closed the dropdown (or picked the option)")
	}
}

// TestInspectPicksPickers: a date picker and a time picker over an app's
// Block Kit modal, shown as Block Kit's pickers are (wrapped to hear them
// close), and the composer's Schedule message time list (unwrapped): a
// pick on a day or a time row reports the picker as its region and
// outlines its card, not the modal or the window column under it (review
// of 3a75558d: these drew no card box and had no Rect, and the wrapper
// hid any Rect).
func TestInspectPicksPickers(t *testing.T) {
	fakeShots(t)
	t.Setenv("CLACK_INSPECT", "1")
	fs, err := fakeslack.Start(fakeslack.Gallery)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	pe := startEnv(t, fs, t.TempDir())
	fs.Emit = func(ev map[string]any) {
		b, _ := json.Marshal(ev)
		typ, _ := ev["type"].(string)
		pe.a.data.core.Inject(slack.Event{Type: typ, Raw: b})
	}
	e := &inspectEnv{perfEnv: pe}
	e.waitReady()
	e.openChannel(fakeslack.BlockKitGalleryID)
	e.until("the gallery", 20*time.Second, func() bool { return e.loadedMessages(fakeslack.BlockKitGalleryID) >= 7 })
	e.settle(500 * time.Millisecond)
	blockkit.RunShortcut(e.a, core.AppShortcut{ActionID: "SURFA3", AppID: fakeslack.AppAppID, AppName: "Deploy Bot", Type: "global_action"},
		fakeslack.BlockKitGalleryID, "")
	e.until("the settings modal", 15*time.Second, func() bool {
		m, ok := blockkit.OpenModal(e.a)
		fields := blockkit.ModalFields(e.a)
		return ok && m.ViewID == fakeslack.SurfNoteView && len(fields) > 0 && !fields[0].R.Empty()
	})
	e.settle(300 * time.Millisecond)
	field := blockkit.ModalFields(e.a)[0].R // the anchor: the modal's field
	day := time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local)
	for _, c := range []struct {
		name, role string
		show       func()
		at         image.Point // a day or a row, where the picker draws it
	}{
		{"Block Kit's date picker", "date picker", func() {
			blockkit.ShowWatched(e.a, popups.NewDatePicker(e.a, field, day, time.Time{}, func(time.Time) {}))
		}, image.Pt(field.Max.X-60, field.Max.Y+110)},
		{"Block Kit's time picker", "time picker", func() {
			blockkit.ShowWatched(e.a, popups.NewTimePicker(e.a, field, 13*60, 0, 15, func(int) {}))
		}, image.Pt(field.Min.X+40, field.Max.Y+40)},
		{"Schedule message's time list", "time picker", func() {
			e.a.ShowOverlay(popups.NewTimePickerRange(e.a, field, 13*60, 9*60, 17*60, 15, func(int) {}))
		}, image.Pt(field.Min.X+40, field.Max.Y+40)},
	} {
		n := len(e.a.overlays)
		c.show()
		e.settle(200 * time.Millisecond)
		if len(e.a.overlays) != n+1 {
			t.Fatalf("%s: %d overlays, want one more (%v)", c.name, len(e.a.overlays), e.overlayTypes())
		}
		top := e.a.overlays[len(e.a.overlays)-1]
		at := c.at
		if rr, ok := top.(interface{ Rect() image.Rectangle }); ok && !rr.Rect().Empty() {
			r := rr.Rect()
			at = image.Pt(r.Min.X+r.Dx()/2, r.Min.Y+r.Dy()*2/3) // a day, a row
		}
		e.startSession(t)
		label, r, ok := e.hoverAt(at)
		if !ok || strings.HasPrefix(label, "modal") || strings.HasPrefix(label, "primary") || !at.In(r) {
			t.Errorf("%s: over it at %v, outline %q %v (%v), want the %s's card", c.name, at, label, r, ok, c.role)
		}
		rows := e.pickReport(t, at)
		if !strings.HasPrefix(rows["region"], c.role) {
			t.Errorf("%s: report region %q, want the %s", c.name, rows["region"], c.role)
		}
		if d, ok := top.(interface{ Dismiss() }); ok {
			d.Dismiss()
		}
		e.frame()
		e.frame()
	}
}

// TestInspectFreezeHoldsPopups: the reaction pill's who-reacted tooltip
// shows while the pointer rests on the pill and goes when it leaves.
// Frozen (F), the tooltip stays in the frozen frame with the pointer on
// it, the picker outlines it (div.c-tooltip__tip), and a Shift+click
// reports the tooltip with the tooltip as its region.
func TestInspectFreezeHoldsPopups(t *testing.T) {
	fakeShots(t)
	e := newInspectEnv(t)
	e.startSession(t) // the pointer on the pill
	// its tooltip up: ReactionTip's "reacted with" drawn (word by word:
	// flowTip)
	dl := time.Now().Add(5 * time.Second)
	for !drawnContains(frameStrings(e.perfEnv), "reacted") {
		if time.Now().After(dl) {
			t.Fatal("the pill's who-reacted tooltip never showed in the session")
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.key(inspect.FreezeKey, 0)
	e.frame()
	if !e.a.insp.Frozen() {
		t.Fatal("F didn't freeze")
	}
	pill := e.pill.R
	var at image.Point
	found := ""
	var seen []string
	for dy := 10; dy <= 160 && found == ""; dy += 5 {
		p := image.Pt(pill.Min.X+pill.Dx()/2, pill.Min.Y-dy)
		label, r, ok := e.hoverAt(p)
		if ok && strings.Contains(label, "c-tooltip__tip") {
			at, found = p, label
		} else if dy%20 == 10 {
			seen = append(seen, fmt.Sprintf("%dpx: %q %v", dy, label, r))
		}
	}
	if found == "" {
		// where the tooltip is outlined at all, if anywhere
		where := "nowhere"
		for y := pill.Min.Y - 260; y < pill.Max.Y+100 && where == "nowhere"; y += 12 {
			for x := pill.Min.X - 260; x < pill.Max.X+260; x += 12 {
				if label, r, ok := e.hoverAt(image.Pt(x, y)); ok && strings.Contains(label, "c-tooltip__tip") {
					where = fmt.Sprintf("at %v (%v)", image.Pt(x, y), r)
					break
				}
			}
		}
		t.Fatalf("frozen with the pill's tooltip up: no tooltip outlined above the pill %v; outlined above it: %s; the record's layers: %q; the tooltip outlined %s", pill, strings.Join(seen, "; "), e.a.insp.RecordedLayers(), where)
	}
	if !e.a.insp.Frozen() {
		t.Fatal("the freeze ended while the pointer moved")
	}
	rows := e.pickReport(t, at)
	if !strings.Contains(rows["element"], "c-tooltip__tip") {
		t.Errorf("report element %q, want the tooltip's c-tooltip__tip", rows["element"])
	}
	if !strings.HasPrefix(rows["region"], "tooltip") {
		t.Errorf("report region %q, want the tooltip", rows["region"])
	}
}

// The inspect tool reaches the chrome Clack draws without a Slack
// component around it (slackc ClassDef.Inspect), the way a browser's
// inspector reaches any element: the channel header and its title and
// name, the tab bar, a tab and its title, the tab rail's Activity button
// with its icon and label, and the Activity view's tabs. ↑ walks out
// through them to the component they're in, and a pick reports the
// element, the elements around it and that component, never the
// channel's name.

// hoverLabel points the session at p and returns what it outlines.
func (e *inspectEnv) hoverLabel(t *testing.T, what string, p image.Point) (string, image.Rectangle) {
	t.Helper()
	e.move(f32.Pt(float32(p.X), float32(p.Y)))
	e.frame()
	label, r, ok := e.a.insp.Hovered()
	if !ok {
		t.Errorf("%s at %v: nothing outlined", what, p)
	}
	return label, r
}

func TestInspectPicksChrome(t *testing.T) {
	shots, _ := fakeShots(t)
	e := newInspectEnv(t)
	e.a.railRects = map[string]image.Rectangle{}
	e.frame()
	o := e.a.primaryOrigin
	// where they are, found as a user finds them (hover states)
	title, ok := e.scanHover(e.a.clicks.get("hdr.title"), image.Pt(o.X+20, o.Y+24), image.Pt(o.X+400, o.Y+24))
	if !ok {
		t.Fatal("no channel title in the header")
	}
	msgs, ok := e.scanHover(e.a.clicks.get("tab."+e.ch+".messages"), image.Pt(o.X+40, o.Y), image.Pt(o.X+40, o.Y+200))
	if !ok {
		t.Fatal("no Messages tab under the header")
	}
	act, ok := e.a.railRects["activity"]
	if !ok {
		t.Fatalf("no Activity button in the rail: %v", e.a.railRects)
	}
	e.move(f32.Pt(float32(e.size.X/2), float32(e.size.Y/2)))

	e.hyperD()
	e.frame()
	if !e.a.insp.Active() {
		t.Fatal("the shortcut started no inspect session")
	}
	name := title.Add(image.Pt(30, 0)) // the button's 4px padding and the 18px icon (+2) come first
	for _, c := range []struct {
		what string
		at   image.Point
		want []string // in the label
	}{
		{"the channel's name", name, []string{"span.p-view_header__channel_title"}},
		{"the title button", title, []string{"button.c-button-unstyled.p-view_header__big_button"}},
		{"the header left of the star", image.Pt(o.X+12, o.Y+24), []string{"div.p-view_header.p-view_header--tiles"}},
		{"the Messages tab", image.Pt(o.X+16+2, msgs.Y), []string{"button.c-button-unstyled.c-tabs__tab", "[role=tab]"}},
		{"the Messages tab's title", image.Pt(o.X+16+28+6, msgs.Y), []string{"span.c-tabs__tab_content"}},
		{"the tab bar left of the tabs", image.Pt(o.X+10, msgs.Y), []string{"div.c-tabs__tab_menu[role=tablist]"}},
		{"the Activity button", act.Min.Add(image.Pt(2, 2)), []string{"button.c-button-unstyled.c-tabs__tab.p-tab_rail__button", "[data-qa=tab_rail_activity_button]"}},
		{"the Activity button's icon", act.Min.Add(image.Pt(26, 26)), []string{"div.p-tab_rail__button__icon"}},
		{"the Activity button's label", image.Pt(act.Min.X+26, act.Min.Y+53), []string{"div.p-tab_rail__button__label"}},
	} {
		label, r := e.hoverLabel(t, c.what, c.at)
		for _, w := range c.want {
			if !strings.Contains(label, w) {
				t.Errorf("%s at %v: outlined %q %v, want %q", c.what, c.at, label, r, w)
			}
		}
		if !c.at.In(r.Inset(-1)) {
			t.Errorf("%s at %v: the outline %v isn't around the pointer", c.what, c.at, r)
		}
	}

	// ↑ from the name: the title button, the header, then the component
	// they're in (ClientPrimaryView draws the view through it)
	e.hoverLabel(t, "the channel's name", name)
	for _, want := range []string{"button.c-button-unstyled.p-view_header__big_button", "div.p-view_header", "RenderedViewContents"} {
		e.key(key.NameUpArrow, 0)
		e.frame()
		if label, _, _ := e.a.insp.Hovered(); !strings.HasPrefix(label, want) {
			t.Errorf("↑ from the name: outline %q, want %s…", label, want)
		}
	}
	e.key(key.NameDownArrow, 0)
	e.key(key.NameDownArrow, 0)
	e.key(key.NameDownArrow, 0)
	e.frame()
	if label, _, _ := e.a.insp.Hovered(); !strings.HasPrefix(label, "span.p-view_header__channel_title") {
		t.Errorf("↓ back: outline %q, want the name", label)
	}

	// the pick: the element, the elements around it, the component
	e.pickAndCopy(t, name)
	if *shots != 1 {
		t.Fatalf("%d shots after the pick", *shots)
	}
	txt, _ := e.readReport(t)
	rows := reportRows(txt)
	for _, w := range []struct{ key, want string }{
		{"component", "RenderedViewContents"},
		{"within", "*ClientPrimaryView"},
		{"element", "span.p-view_header__channel_title"},
		{"classes", "button.c-button-unstyled.p-view_header__big_button.p-view_header__big_button--channel < div.p-view_header.p-view_header--tiles*"},
		{"region", "primary"},
	} {
		if got := rows[w.key]; !globMatch(w.want, got) {
			t.Errorf("report row %s = %q, want %q\n%s", w.key, got, w.want, txt)
		}
	}
	if c := e.a.model().conv(e.ch); c != nil && len(c.Name) > 2 && strings.Contains(txt, c.Name) {
		t.Errorf("the report holds the channel's name %q:\n%s", c.Name, txt)
	}

	// the Activity view's tabs
	e.a.Navigate("activity")
	e.settle(500 * time.Millisecond)
	e.hyperD()
	e.frame()
	if !e.a.insp.Active() {
		t.Fatal("no second session")
	}
	o = e.a.primaryOrigin
	var tab, tabTitle bool
	var seen []string
	for y := o.Y + 40; y < o.Y+120 && !(tab && tabTitle); y += 6 {
		for x := o.X + 8; x < o.X+200 && !(tab && tabTitle); x += 8 {
			e.move(f32.Pt(float32(x), float32(y)))
			label, _, _ := e.a.insp.Hovered()
			tab = tab || strings.HasPrefix(label, "button.c-button-unstyled.c-tabs__tab")
			tabTitle = tabTitle || strings.HasPrefix(label, "span.c-tabs__tab_content")
			if len(seen) == 0 || seen[len(seen)-1] != label {
				seen = append(seen, label)
			}
		}
	}
	if !tab || !tabTitle {
		t.Errorf("the Activity view's tabs: a tab %v, a tab's title %v; outlined %q", tab, tabTitle, seen)
	}

	// the filter bar under them (Karim, α.85: the Unreads filter button
	// wasn't pickable): Slack's component names, the bar around them
	var unreads, bulk bool
	seen = seen[:0]
	for y := o.Y + 60; y < o.Y+280 && !(unreads && bulk); y += 6 {
		for x := o.X + 18; x < o.X+260 && !(unreads && bulk); x += 10 {
			e.move(f32.Pt(float32(x), float32(y)))
			label, _, _ := e.a.insp.Hovered()
			unreads = unreads || strings.HasPrefix(label, "ActivityFilterUnreadsButton")
			bulk = bulk || strings.HasPrefix(label, "ActivityFilterBulkAction")
			if len(seen) == 0 || seen[len(seen)-1] != label {
				seen = append(seen, label)
			}
			if strings.HasPrefix(label, "ActivityFilterUnreadsButton") {
				e.key(key.NameUpArrow, 0)
				e.frame()
				if up, _, _ := e.a.insp.Hovered(); !strings.HasPrefix(up, "ActivityFilterBar") {
					t.Errorf("↑ from the Unreads button: outline %q, want ActivityFilterBar", up)
				}
				e.key(key.NameDownArrow, 0)
				e.frame()
			}
		}
	}
	if !unreads || !bulk {
		t.Errorf("the Activity filter bar: the Unreads button %v, the select group %v; outlined %q", unreads, bulk, seen)
	}
}

// Round 4 of inspect-blur-fast (review of a614d3b3): a dragged region is
// copied only once its review has been on screen a while, and the banner
// says Enter copies only then; a toast is a layer of the tool's record.

// TestInspectRegionArming: a dragged region's review offers Enter only
// once it has been on screen a while, and an Enter before that copies
// nothing (review of a614d3b3: Enter while the review's first frame was
// still on its way to the screen copied the region unseen).
func TestInspectRegionArming(t *testing.T) {
	_, copied := fakeShots(t)
	e := newInspectEnv(t)
	e.startSession(t)
	from := image.Pt(e.size.X/4, e.size.Y/4)
	to := from.Add(image.Pt(300, 200))
	e.drag(from, from.Add(image.Pt(3, 2)), to)
	e.release(to)
	e.frame()
	e.a.inspectAfterFrame(&e.ops, e.size)
	if !e.a.insp.Reviewing() {
		t.Fatal("no review after the region")
	}
	if drawn := frameStrings(e.perfEnv); drawnContains(drawn, "Enter copy") {
		t.Errorf("the region's review offers Enter before it has been on screen a while")
	}
	e.key(key.NameReturn, 0)
	e.frame()
	e.a.insp.Wait()
	e.frame()
	if *copied != nil || !e.a.insp.Reviewing() {
		t.Fatalf("Enter as the region's review came up: copied %v, reviewing %v; want nothing copied, the review up", *copied != nil, e.a.insp.Reviewing())
	}
	e.settle(450 * time.Millisecond)
	if drawn := frameStrings(e.perfEnv); !drawnContains(drawn, "Enter copy") {
		t.Errorf("the region's review, on screen a while, doesn't offer Enter")
	}
	e.key(key.NameReturn, 0)
	e.frame()
	e.a.insp.Wait()
	e.frame()
	if *copied == nil || e.a.insp.Active() {
		t.Errorf("Enter in the region's review on screen a while: copied %v, session %v", *copied != nil, e.a.insp.Active())
	}
}

// TestInspectPicksToast: a toast in a session is a layer of the record:
// a pick on it outlines the toast and reports it as the region (review of
// a614d3b3: toasts recorded nothing, so a pick on one reported the
// message or the column under it).
func TestInspectPicksToast(t *testing.T) {
	fakeShots(t)
	e := newInspectEnv(t)
	e.a.Toast("Link copied to clipboard")
	e.frame()
	e.startSession(t)
	at := image.Pt(e.size.X/2, e.size.Y-28-22) // the toast: centred, 44 dp tall, 28 dp up
	label, r, ok := e.hoverAt(at)
	if !ok || !strings.HasPrefix(label, "toast") || !at.In(r) || r.Dy() > 60 {
		t.Errorf("over the toast at %v: outline %q %v (%v), want the toast's", at, label, r, ok)
	}
	rows := e.pickReport(t, at)
	if !strings.HasPrefix(rows["region"], "toast") {
		t.Errorf("report region %q, want the toast", rows["region"])
	}
}

// TestInspectSubWindowsGate: huddleui's windows run tools of their own
// while the main window's is on (InspectOn follows it off and on again),
// and a freeze in any window holds the animated images until the last
// one lets go, the main window's freeze through the same count
// (InspectHold; Karim, 2026-11-20: the tool never opened in the huddle
// window).
func TestInspectSubWindowsGate(t *testing.T) {
	fakeShots(t)
	e := newInspectEnv(t)
	if !e.a.InspectOn() {
		t.Fatal("the tool on: InspectOn reports it off")
	}
	e.a.setInspectTool(false)
	if e.a.InspectOn() {
		t.Error("the tool turned off: InspectOn reports it on")
	}
	e.a.setInspectTool(true)
	if !e.a.InspectOn() {
		t.Fatal("the tool turned on again: InspectOn reports it off")
	}
	held := func() int {
		e.a.liveHolds.Lock()
		defer e.a.liveHolds.Unlock()
		return e.a.liveHolds.n
	}
	e.a.InspectHold(true) // the huddle window frozen
	e.startSession(t)
	e.key(inspect.FreezeKey, 0)
	e.frame()
	if !e.a.insp.Frozen() || held() != 2 {
		t.Fatalf("the main window frozen too: frozen %v, %d holds; want two", e.a.insp.Frozen(), held())
	}
	e.key(inspect.FreezeKey, 0)
	e.frame()
	if e.a.insp.Frozen() || held() != 1 {
		t.Errorf("the main window unfrozen: frozen %v, %d holds; want the huddle window's one", e.a.insp.Frozen(), held())
	}
	e.a.InspectHold(false)
	e.a.InspectHold(false) // one too many: nothing to let go of
	if held() != 0 {
		t.Errorf("both let go: %d holds, want none", held())
	}
}

// The pick-to-review path on the whole client (Karim, 2026-11-18, α.108 on
// Windows, a 1918x1080 window at 1x: "this shit takes to long between a
// selection and the blur page"; the banner "Blur: preparing the shot…" up
// long after the pick). At 1918x1080 dp, at 1x and 2x, a plain click on
// the reaction pill, a click on a component widened with ↑ to most of the
// message pane, a region dragged over most of the window, and a click on a
// frozen frame each draw their review's shot in the frame after the pick's
// (frames as App.Run runs them: the frame, then AfterFrame). Each
// capture's stage times are logged (inspect: capture …), Enter's delivery
// included. With CLACK_PIXEL_TESTS=1 the shots are the headless GPU's
// (Mesa's llvmpipe on Linux, WARP on Windows); without, noise as big.

// frameShot is a frame as App.Run's: laid out (or drawn frozen), then the
// pick's shot (inspectAfterFrame).
func (e *perfEnv) frameShot() {
	e.frame()
	ops := &e.ops
	if e.frozen != nil {
		ops = e.frozen
	}
	e.a.inspectAfterFrame(ops, e.size)
}

// noiseShots replaces the headless capture with noise as big as its shot
// (no GPU): every pixel differs from its neighbours, as a shot of text does
// at that density.
func noiseShots(t *testing.T) {
	prev := inspect.Shoot
	inspect.Shoot = func(_ op.CallOp, region image.Rectangle, k float32) (*image.RGBA, error) {
		img := image.NewRGBA(image.Rectangle{Max: inspect.ShotSize(region, k)})
		for i := range img.Pix {
			if i%4 == 3 {
				img.Pix[i] = 0xff
			} else {
				img.Pix[i] = uint8(i*37 + i/4099*11)
			}
		}
		return img, nil
	}
	t.Cleanup(func() { inspect.Shoot = prev })
}

func TestInspectReviewTiming(t *testing.T) {
	gpu := os.Getenv("CLACK_PIXEL_TESTS") != ""
	for _, sc := range []float32{1, 2} {
		t.Run(fmt.Sprintf("%gx", sc), func(t *testing.T) {
			if !gpu {
				noiseShots(t)
			}
			prevWrite := inspect.WriteImage
			inspect.WriteImage = func(image.Image) error { return nil } // no clipboard on CI
			t.Cleanup(func() { inspect.WriteImage = prevWrite })
			e := newInspectEnv(t)
			e.scale = sc
			e.size = image.Pt(int(1918*sc), int(1080*sc))
			e.settle(500 * time.Millisecond)

			capture := func(name string) {
				t.Helper()
				t0 := time.Now()
				e.frameShot() // the pick's frame, then its shot
				if !e.a.insp.Reviewing() {
					t.Errorf("%s: no review after the pick", name)
					return
				}
				n := 0
				for i := 1; i <= 2 && n == 0; i++ {
					e.frameShot()
					if e.a.insp.ShotDrawn() {
						n = i
					}
				}
				if n == 0 {
					// how long the review took after all
					for dl := time.Now().Add(60 * time.Second); !e.a.insp.ShotDrawn() && time.Now().Before(dl); {
						time.Sleep(2 * time.Millisecond)
						e.frameShot()
					}
					t.Errorf("%s at %gx: the review's shot isn't drawn within 2 frames of the pick (drawn %v after it)", name, sc, time.Since(t0).Round(time.Millisecond))
				}
				wall := time.Since(t0)
				e.settle(450 * time.Millisecond) // a region's review takes Enter once on screen a while
				e.key(key.NameReturn, 0)
				e.frameShot()
				e.a.insp.Wait()
				e.frame()
				line := inspect.LastTimes()
				t.Logf("%s at %gx: review drawn in frame %d after the pick's, %v after it; %s", name, sc, n, wall.Round(100*time.Microsecond), line)
				if n > 1 {
					t.Errorf("%s at %gx: the review's shot drawn in frame %d after the pick's, want the first", name, sc, n)
				}
				// the session's GPU, made as it started, did the shot: a
				// context made for the shot (seconds, the first on llvmpipe)
				// says "gpu context"
				if gpu && !strings.Contains(line, "gpu ready") {
					t.Errorf("%s at %gx: the shot didn't use the session's GPU: %s", name, sc, line)
				}
			}

			// the reaction pill
			e.startSession(t)
			pc := e.pillCenter()
			pill := image.Pt(int(pc.X), int(pc.Y))
			e.click(pill)
			capture("the reaction pill")

			// a component widened with ↑ from the pill as far as it goes, or
			// to a quarter of the window (an ancestor as big as the one
			// inside it is a step too)
			e.startSession(t)
			label, r, _ := e.a.insp.Hovered()
			for range 24 {
				if r.Dx()*r.Dy()*4 >= e.size.X*e.size.Y {
					break
				}
				e.key(key.NameUpArrow, 0)
				e.frame()
				nl, nr, ok := e.a.insp.Hovered()
				if !ok || nl == label && nr == r {
					break // the outermost
				}
				label, r = nl, nr
			}
			t.Logf("widened to %q %v", label, r)
			e.click(pill)
			capture("a component (" + label + ")")

			// a region dragged over most of the window
			e.startSession(t)
			d := func(v int) int { return int(float32(v) * sc) }
			from, to := image.Pt(d(40), d(60)), image.Pt(e.size.X-d(40), e.size.Y-d(40))
			e.drag(from, image.Pt((from.X+to.X)/2, (from.Y+to.Y)/2), to)
			e.release(to)
			capture("a region")

			// a click on a frozen frame
			e.startSession(t)
			e.key(inspect.FreezeKey, 0)
			e.frame()
			if !e.a.insp.Frozen() {
				t.Fatal("F didn't freeze")
			}
			e.click(pill)
			capture("the pill, frozen")
		})
	}
}
