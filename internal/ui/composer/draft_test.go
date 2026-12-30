package composer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"log"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// The drafts button's and the hint bar's parts the tests reach
// (TestDraftManagementButton, TestHintBarLikeSlack).

// dmStash saves text as a draft ch's composer saved ("Save as draft": a
// composer draft, stashed now).
func dmStash(ctx context.Context, a *core.App, ch, text string) (core.Draft, error) {
	return a.SaveDraft(ctx, core.DraftOpts{Channel: ch, Text: text, DateStashed: time.Now().UnixMilli()})
}

// dmButton is the drafts button's and the send button's rects
// (composer-local) and the count the drafts button has.
func dmButton(c *Composer) (drafts, send image.Rectangle, n int) {
	return c.ui.rect[crDrafts], c.ui.rect[crSend], c.ui.cur.Drafts
}

// dmTip is the drafts button's tooltip.
func dmTip(c *Composer) string {
	st := &c.ui.cur
	return draftsTip(st.Drafts, st.IsDM, st.DraftsBusy)
}

// dmMenu is the drafts button's menu; dmOpenMenu opens it at anchor
// (window coordinates).
func dmMenu(c *Composer) []popups.MenuItem { return c.draftsMenuItems() }

func dmOpenMenu(c *Composer, anchor image.Rectangle) { c.draftsMenu(anchor) }

// dmStashed reports a fake's draft saved as a composer draft, stashed.
func dmStashed(d fakeslack.Draft) bool { return d.IsFromComposer && d.DateStashed > 0 }

// hintOpacity is the formatting tip's opacity at now.
func hintOpacity(c *Composer, now time.Time) float32 {
	a, _ := c.ui.hint.at(now)
	return a
}

// hintRect is the formatting tip's ButtonLink (composer-local; empty
// while it takes no pointer).
func hintRect(c *Composer) image.Rectangle { return c.ui.hint.rect }

// setOnline makes the hint bar read wasRecentlyOnline from on.
func setOnline(t *testing.T, on func() (bool, time.Time)) {
	prev := recentlyOnline
	recentlyOnline = func(Host) (bool, time.Time) { return on() }
	t.Cleanup(func() { recentlyOnline = prev })
}

// hookIcons sends the name of each icon drawn to f until restore.
func hookIcons(f func(name string)) (restore func()) {
	prev := icons.DrawHook
	icons.DrawHook = f
	return func() { icons.DrawHook = prev }
}

// drawRec is what the composer drew while it records: text and icons.
type drawRec struct {
	mu           sync.Mutex
	texts, icons []string
}

func recordDrawn(t *testing.T) *drawRec {
	t.Helper()
	r := &drawRec{}
	pt := theme.DrawHook
	theme.DrawHook = func(s string) { r.mu.Lock(); r.texts = append(r.texts, s); r.mu.Unlock() }
	restore := hookIcons(func(n string) { r.mu.Lock(); r.icons = append(r.icons, n); r.mu.Unlock() })
	t.Cleanup(func() { theme.DrawHook = pt; restore() })
	return r
}

func (r *drawRec) reset() { r.mu.Lock(); r.texts, r.icons = nil, nil; r.mu.Unlock() }

// text reports a drawn string containing sub.
func (r *drawRec) text(sub string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.texts {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func (r *drawRec) icon(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.icons {
		if s == name {
			return true
		}
	}
	return false
}

// TestDraftManagementButton (Karim, α.112 on Windows, 2026-11-19, a
// capture of the composer's send button and hint: "this is maybe missing
// smth"): under draft_management_in_composer (treatment, the account's
// group) Slack draws a drafts button left of the send button while the
// conversation has a draft, the one being typed included
// (DraftManagementButton, boot-shared /vRM). Against internal/fakeslack,
// synthetic drafts, through a real input.Router: the button's place,
// size and count, its tooltip, its menu opened by a click (the newest 4,
// the composer's own checked, "View 2 more drafts", "Save as draft"),
// "Save as draft" keeping the composer's text as a stashed composer draft
// and emptying the composer, and picking a draft into the composer.
func TestDraftManagementButton(t *testing.T) {
	app, fs := fakeslackApp(t)
	old := draftSyncDelay
	draftSyncDelay = 30 * time.Millisecond
	t.Cleanup(func() { draftSyncDelay = old })
	ch := tChGen
	forget := func() { forgetDraft(ch); serverDraftIDs.Delete(draftKey(ch, "")) }
	forget()
	t.Cleanup(forget)
	app.SetExperimentGroup("draft_management_in_composer", "treatment")
	ctx := context.Background()
	for i := 1; i <= 5; i++ { // saved from this channel's composer before, oldest first
		if _, err := dmStash(ctx, app, ch, fmt.Sprintf("synthetic stashed draft %d", i)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Millisecond) // last_updated_ts is in ms
	}
	// a reply's draft isn't the channel's
	if _, err := app.SaveDraft(ctx, core.DraftOpts{Channel: ch, ThreadTS: "1700000000.000100", Text: "a synthetic reply"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Drafts(ctx); err != nil {
		t.Fatal(err)
	}
	g := newFmtRigOn(t, 900, true, &ovHost{slickHost: &slickHost{app: app, th: theme.New(false)}})
	c := g.c
	drawn := recordDrawn(t)
	until := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s (drafts %+v)", what, fs.LiveDrafts())
			}
			g.frame()
			time.Sleep(5 * time.Millisecond)
		}
	}
	g.settle()

	// an empty composer: the five drafts, none restored into it
	if txt := c.ed.Doc().Text(); txt != "" {
		t.Errorf("the composer restored %q: a draft saved from the composer isn't the channel's attached draft", txt)
		c.ed.SetDoc(NewDoc())
		g.settle()
	}
	r, send, n := dmButton(c)
	if n != 5 || r.Empty() {
		t.Fatalf("an empty composer in a channel with 5 drafts: the drafts button %v counts %d; want it showing 5", r, n)
	}
	// 4px left of the send button, its height, 8px padding around the
	// 18px glyph, 4px and the count
	if r.Max.X+4 != send.Min.X || r.Dy() != 28 || r.Max.Y != send.Max.Y {
		t.Errorf("the drafts button at %v, the send button at %v: want 4px left of it, 28 high, bottom-aligned", r, send)
	}
	if r.Dx() < 8+18+4+5+8 || r.Dx() > 8+18+4+9+8 {
		t.Errorf("the drafts button is %dpx wide: want 8 + 18 + 4 + the count + 8", r.Dx())
	}

	// typing: the composer's own draft is the sixth
	for _, s := range []string{"h", "e", "y"} {
		g.typeRune(s)
	}
	drawn.reset()
	g.settle()
	if _, _, n = dmButton(c); n != 6 {
		t.Errorf("typing in the composer: the drafts button counts %d, want 6 (the one being typed too)", n)
	}
	if !drawn.icon("edit") || !drawn.text("6") {
		t.Errorf("the drafts button drew icons %v, texts %v: want the edit glyph and the count", drawn.icons, drawn.texts)
	}
	if tip := dmTip(c); tip != "6 drafts in this channel" {
		t.Errorf("the drafts button's tooltip %q, want \"6 drafts in this channel\"", tip)
	}

	// a click opens the menu
	r, _, _ = dmButton(c)
	p := r.Min.Add(r.Size().Div(2)).Add(image.Pt(0, c.top))
	g.mouseMove(p)
	g.mouseDown(p)
	g.mouseUp(p)
	m, ok := g.h.last().(*popups.Menu)
	if !ok {
		t.Fatalf("a click on the drafts button opened %T, want its menu", g.h.last())
	}
	want := []string{"[Drafts in this channel]", "hey", "synthetic stashed draft 5", "synthetic stashed draft 4",
		"synthetic stashed draft 3", "---", "View 2 more drafts", "Save as draft"}
	if got := m.Labels(); !reflect.DeepEqual(got, want) {
		t.Errorf("the drafts menu %q, want %q", got, want)
	}
	items := dmMenu(c)
	byLabel := func(label string) (popups.MenuItem, bool) {
		for _, it := range items {
			if it.Label == label {
				return it, true
			}
		}
		return popups.MenuItem{}, false
	}
	for _, it := range items {
		own := it.Label == "hey"
		if it.Label != "" && (it.Radio != own || it.Checked != own) {
			t.Errorf("menu row %q: radio %v checked %v; want only the composer's own draft checked", it.Label, it.Radio, it.Checked)
		}
	}
	save, ok := byLabel("Save as draft")
	if !ok || save.Disabled || save.Do == nil {
		t.Fatalf("Save as draft: %+v", save)
	}

	// Save as draft: the text is a stashed composer draft, the composer empty
	until("the typed draft saved", func() bool { return c.serverDraftID() != "" })
	own := c.serverDraftID()
	save.Do()
	g.settle()
	// it empties once Slack has the draft (nothing typed is dropped if
	// Slack doesn't answer: TestSaveAsDraftKeepsTextWhenTheSaveFails)
	until("the composer empty after Save as draft", func() bool { return c.ed.Doc().Text() == "" })
	stashed := func() (fakeslack.Draft, bool) {
		for _, d := range fs.LiveDrafts() {
			if strings.Contains(string(d.Blocks), `"hey"`) {
				return d, true
			}
		}
		return fakeslack.Draft{}, false
	}
	until("the typed draft stashed", func() bool { d, ok := stashed(); return ok && dmStashed(d) })
	if d, _ := stashed(); d.ID != own {
		t.Errorf("Save as draft made draft %s; want the composer's own %s kept (Slack re-keys it)", d.ID, own)
	}
	if id := c.serverDraftID(); id != "" {
		t.Errorf("after Save as draft the composer still holds draft %s", id)
	}
	for range 10 { // the emptied composer deletes nothing
		g.frame()
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok := stashed(); !ok {
		t.Fatal("the stashed draft was deleted when the composer emptied")
	}
	until("the button's count", func() bool { _, _, n := dmButton(c); return n == 6 })

	// picking a draft: it takes the composer, focused, the caret at its end
	items = dmMenu(c)
	pick, ok := byLabel("synthetic stashed draft 4")
	if !ok || pick.Do == nil {
		t.Fatalf("no row for draft 4 in %q", m.Labels())
	}
	if it, _ := byLabel("Save as draft"); !it.Disabled {
		t.Error("Save as draft is enabled with nothing in the composer")
	}
	pick.Do()
	g.settle()
	if txt := c.ed.Doc().Text(); txt != "synthetic stashed draft 4" {
		t.Fatalf("after picking draft 4 the composer holds %q", txt)
	}
	if a, b := c.ed.Selection(); a != b || b != c.ed.Doc().Len() {
		t.Errorf("after picking a draft the selection is [%d,%d), want the caret at its end", a, b)
	}
	until("the picked draft checked in the menu", func() bool {
		items = dmMenu(c)
		it, _ := byLabel("synthetic stashed draft 4")
		return it.Checked
	})
}

// TestHintBarLikeSlack: NotificationBar's formatting tip shows once the
// message is past two characters as Slack counts them
// (hasMoreThanTwoCharacters), fading in and out over .2s ease-in-out; a
// click on it opens Preferences on Advanced. Not recently online, the
// bar says "Slack is trying to connect." (", so messages can’t be sent
// yet." past two characters) with the cloud-offline-filled icon, and no
// tip. Synthetic data, a real input.Router, the rig's 16ms frames.
func TestHintBarLikeSlack(t *testing.T) {
	online := true
	setOnline(t, func() (bool, time.Time) { return online, time.Time{} })
	g := newFmtRig(t, 900, true)
	c := g.c
	drawn := recordDrawn(t)
	const tip = "to add a new line"

	g.typeRune("h")
	g.typeRune("i")
	drawn.reset()
	g.settle()
	if drawn.text(tip) {
		t.Errorf("the hint shows with 2 characters typed; Slack's waits for a third (texts %q)", drawn.texts)
	}
	g.r.Queue(key.EditEvent{Range: key.Range{Start: 2, End: 2}, Text: "!"}, key.SelectionEvent{Start: 3, End: 3})
	t0 := g.now
	for range 5 { // the edit's frame, then 80ms into the fade
		g.frame()
	}
	if a := hintOpacity(c, g.now); a <= 0.05 || a >= 0.8 {
		t.Errorf("80ms into the fade-in the hint's opacity is %.2f, want on its way (ease-in-out over 200ms)", a)
	}
	for g.now.Sub(t0) < 260*time.Millisecond {
		g.frame()
	}
	drawn.reset()
	g.frame()
	if a := hintOpacity(c, g.now); a != 1 || !drawn.text(tip) {
		t.Fatalf("the hint after its fade-in: opacity %.2f, texts %q", a, drawn.texts)
	}

	// a click on it opens Preferences > Advanced (input options)
	var opened []string
	prev := popups.OpenPreferencesSection
	popups.OpenPreferencesSection = func(sec string) { opened = append(opened, sec) }
	t.Cleanup(func() { popups.OpenPreferencesSection = prev })
	if r := hintRect(c); r.Empty() {
		t.Error("the visible hint takes no pointer (Slack's is a ButtonLink)")
	} else {
		p := r.Min.Add(r.Size().Div(2)).Add(image.Pt(0, c.top))
		g.mouseMove(p)
		g.mouseDown(p)
		g.mouseUp(p)
		if !reflect.DeepEqual(opened, []string{"advanced"}) {
			t.Errorf("a click on the hint opened Preferences on %q, want [advanced]", opened)
		}
	}

	// back to two characters: it fades out
	g.r.Queue(key.EditEvent{Range: key.Range{Start: 2, End: 3}, Text: ""}, key.SelectionEvent{Start: 2, End: 2})
	t1 := g.now
	for g.now.Sub(t1) < 260*time.Millisecond {
		g.frame()
	}
	drawn.reset()
	g.frame()
	if a := hintOpacity(c, g.now); a != 0 || drawn.text(tip) {
		t.Errorf("200ms after going back to 2 characters: opacity %.2f, texts %q", a, drawn.texts)
	}

	// offline: the notice, no tip
	online = false
	drawn.reset()
	g.settle()
	if !drawn.text("Slack is trying to connect.") || !drawn.icon("cloud-offline-filled") || drawn.text(tip) {
		t.Errorf("offline with 2 characters: texts %q icons %q; want \"Slack is trying to connect.\" and cloud-offline-filled", drawn.texts, drawn.icons)
	}
	g.typeRune("!")
	drawn.reset()
	g.settle()
	if !drawn.text("Slack is trying to connect, so messages can’t be sent yet.") || drawn.text(tip) {
		t.Errorf("offline with 3 characters: texts %q", drawn.texts)
	}
}

// draftRefusal makes fakeslack refuse drafts.create and drafts.update
// while on (Slack unreachable, as offline), counting what it refused.
type draftRefusal struct {
	on      atomic.Bool
	refused atomic.Int64
}

func refuseDrafts(fs *fakeslack.Server) *draftRefusal {
	r := &draftRefusal{}
	fs.SetHook(func(method string, _ url.Values) (any, bool) {
		if r.on.Load() && (method == "drafts.create" || method == "drafts.update") {
			r.refused.Add(1)
			return map[string]any{"ok": false, "error": "fatal_error"}, true
		}
		return nil, false
	})
	return r
}

// liveDraftWith reports a fake's draft holding text.
func liveDraftWith(fs *fakeslack.Server, text string) (fakeslack.Draft, bool) {
	for _, d := range fs.LiveDrafts() {
		if strings.Contains(string(d.Blocks), text) {
			return d, true
		}
	}
	return fakeslack.Draft{}, false
}

func menuItem(items []popups.MenuItem, label string) (popups.MenuItem, bool) {
	for _, it := range items {
		if it.Label == label {
			return it, true
		}
	}
	return popups.MenuItem{}, false
}

// TestSaveAsDraftKeepsTextWhenTheSaveFails (karim-1118's review, the
// blocker): "Save as draft" with Slack unreachable, as when the hint bar
// says messages can't be sent. Slack's drafts store is local first, so
// nothing typed is ever dropped; Clack keeps the text in the composer
// until Slack has the draft, says the save failed, and saves it when
// asked again once Slack answers.
func TestSaveAsDraftKeepsTextWhenTheSaveFails(t *testing.T) {
	app, fs := fakeslackApp(t)
	old := draftSyncDelay
	draftSyncDelay = 30 * time.Millisecond
	t.Cleanup(func() { draftSyncDelay = old })
	ch := tChGen
	forget := func() { forgetDraft(ch); serverDraftIDs.Delete(draftKey(ch, "")) }
	forget()
	t.Cleanup(forget)
	app.SetExperimentGroup("draft_management_in_composer", "treatment")
	ctx := context.Background()
	if _, err := dmStash(ctx, app, ch, "an older synthetic draft"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Drafts(ctx); err != nil {
		t.Fatal(err)
	}
	refusal := refuseDrafts(fs)
	g := newFmtRigOn(t, 900, true, &ovHost{slickHost: &slickHost{app: app, th: theme.New(false)}})
	c := g.c
	until := func(what string, d time.Duration, cond func() bool) bool {
		t.Helper()
		for deadline := time.Now().Add(d); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			g.frame()
			if cond() {
				return true
			}
		}
		return false
	}
	g.settle()
	refusal.on.Store(true) // Slack unreachable from here
	for _, s := range strings.Split("hello there", "") {
		g.typeRune(s)
	}
	if !until("the typed text's sync", 5*time.Second, func() bool { return refusal.refused.Load() > 0 }) {
		t.Fatal("the typed text was never synced")
	}
	n := refusal.refused.Load()
	save, ok := menuItem(dmMenu(c), "Save as draft")
	if !ok || save.Disabled || save.Do == nil {
		t.Fatalf("Save as draft: %+v", save)
	}
	save.Do()
	until("the save's answer", 3*time.Second, func() bool { return refusal.refused.Load() > n && len(g.h.toasts) > 0 })
	g.settle()
	if txt := c.ed.Doc().Text(); txt != "hello there" {
		t.Fatalf("after a Save as draft Slack refused the composer holds %q; want the typed text kept (toasts %q)", txt, g.h.toasts)
	}
	if len(g.h.toasts) == 0 {
		t.Error("a Save as draft that failed said nothing")
	}
	if _, ok := liveDraftWith(fs, "hello there"); ok {
		t.Error("the refused save made a draft")
	}

	// Slack answers again: the same click keeps it as a draft of its own
	refusal.on.Store(false)
	save, _ = menuItem(dmMenu(c), "Save as draft")
	save.Do()
	if !until("the draft saved and the composer empty", 10*time.Second, func() bool {
		d, ok := liveDraftWith(fs, "hello there")
		return ok && d.IsFromComposer && c.ed.Doc().Text() == ""
	}) {
		d, _ := liveDraftWith(fs, "hello there")
		t.Fatalf("Save as draft once Slack answers: composer %q, draft %+v", c.ed.Doc().Text(), d)
	}
}

// TestPickDraftSavesTheTextFirst (the blocker's second path): picking a
// draft from the drafts menu while the composer holds text Slack doesn't
// have (its sync was refused) keeps that text: the pick waits for it to
// be saved, and with Slack unreachable it doesn't happen. Once Slack
// answers, the text is saved as a draft and the picked one takes the box.
func TestPickDraftSavesTheTextFirst(t *testing.T) {
	app, fs := fakeslackApp(t)
	old := draftSyncDelay
	draftSyncDelay = 30 * time.Millisecond
	t.Cleanup(func() { draftSyncDelay = old })
	ch := tChGen
	forget := func() { forgetDraft(ch); serverDraftIDs.Delete(draftKey(ch, "")) }
	forget()
	t.Cleanup(forget)
	app.SetExperimentGroup("draft_management_in_composer", "treatment")
	ctx := context.Background()
	if _, err := dmStash(ctx, app, ch, "the synthetic draft to pick"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Drafts(ctx); err != nil {
		t.Fatal(err)
	}
	refusal := refuseDrafts(fs)
	g := newFmtRigOn(t, 900, true, &ovHost{slickHost: &slickHost{app: app, th: theme.New(false)}})
	c := g.c
	until := func(d time.Duration, cond func() bool) bool {
		for deadline := time.Now().Add(d); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			g.frame()
			if cond() {
				return true
			}
		}
		return false
	}
	g.settle()
	refusal.on.Store(true)
	for _, s := range strings.Split("unsynced words", "") {
		g.typeRune(s)
	}
	if !until(5*time.Second, func() bool { return refusal.refused.Load() > 0 }) {
		t.Fatal("the typed text was never synced")
	}
	pick, ok := menuItem(dmMenu(c), "the synthetic draft to pick")
	if !ok || pick.Do == nil {
		t.Fatalf("no row for the draft to pick in %+v", dmMenu(c))
	}
	pick.Do()
	until(3*time.Second, func() bool { return len(g.h.toasts) > 0 || c.ed.Doc().Text() != "unsynced words" })
	g.settle()
	if txt := c.ed.Doc().Text(); txt != "unsynced words" {
		t.Fatalf("picking a draft over text Slack doesn't have left the composer holding %q; want that text kept", txt)
	}

	refusal.on.Store(false)
	pick, _ = menuItem(dmMenu(c), "the synthetic draft to pick")
	pick.Do()
	if !until(10*time.Second, func() bool { return c.ed.Doc().Text() == "the synthetic draft to pick" }) {
		t.Fatalf("the pick once Slack answers: the composer holds %q", c.ed.Doc().Text())
	}
	if _, ok := liveDraftWith(fs, "unsynced words"); !ok {
		t.Errorf("the text the pick replaced isn't a draft on Slack: %+v", fs.LiveDrafts())
	}
}

// TestPickThreadDraftTakesItsBroadcast (the review's MAJOR): a thread
// draft picked from the drafts menu brings its own "Also send to
// #channel", as Slack's selectStashedDraft puts the draft's broadcast in
// the composer: a draft saved without it unticks the box, one saved with
// it ticks it.
func TestPickThreadDraftTakesItsBroadcast(t *testing.T) {
	app, _ := fakeslackApp(t)
	ch, ts := tChGen, "1700000000.000100"
	key := draftKey(ch, ts)
	forget := func() { clearDraft(ch, ts); serverDraftIDs.Delete(key) }
	forget()
	t.Cleanup(forget)
	app.SetExperimentGroup("draft_management_in_composer", "treatment")
	ctx := context.Background()
	for _, d := range []core.DraftOpts{
		{Channel: ch, ThreadTS: ts, Text: "a synthetic reply, channel too", Broadcast: true, DateStashed: time.Now().UnixMilli()},
		{Channel: ch, ThreadTS: ts, Text: "a synthetic reply, thread only", DateStashed: time.Now().UnixMilli() + 1},
	} {
		if _, err := app.SaveDraft(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := app.Drafts(ctx); err != nil {
		t.Fatal(err)
	}
	h := &ovHost{slickHost: &slickHost{app: app, th: theme.New(false)}}
	c := New(h, ch, ts)
	t.Cleanup(c.Close)
	ops := new(op.Ops)
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(600, 400)}, Now: time.Now()}
		slackc.Frame(gtx)
		c.Layout(gtx)
	}
	settle := func(want string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			frame()
			if c.ed.Doc().Text() == want {
				return
			}
		}
		t.Fatalf("the thread composer holds %q, want %q", c.ed.Doc().Text(), want)
	}
	frame()
	for _, tc := range []struct {
		pick      string
		before    bool
		broadcast bool
	}{
		{"a synthetic reply, thread only", true, false},
		{"a synthetic reply, channel too", false, true},
	} {
		c.broadcast = tc.before
		it, ok := menuItem(dmMenu(c), tc.pick)
		if !ok || it.Do == nil {
			t.Fatalf("no row %q in the thread's drafts menu", tc.pick)
		}
		it.Do()
		settle(tc.pick)
		if c.broadcast != tc.broadcast {
			t.Errorf("picked %q with the box %v: Also send to #channel is %v, want the draft's %v", tc.pick, tc.before, c.broadcast, tc.broadcast)
		}
	}
}

// The draft file tests' reads of what the change adds.

// attChipState is what an attachment card draws.
type attChipState struct {
	name, title, label string
	loading, gone      bool
}

func chipState(c *attChip) attChipState {
	return attChipState{name: c.name, title: c.title, label: c.kind.Label, loading: c.loading, gone: c.gone}
}

// hashedFileID is the id the log names a file by.
func hashedFileID(id string) string { return attLogID(id) }

// shortMetaTimeout makes each files.info attempt time out after d.
func shortMetaTimeout(d time.Duration) func() {
	old, oldB := attMetaTimeout, attMetaBackoff
	attMetaTimeout, attMetaBackoff = d, 10*time.Millisecond
	return func() { attMetaTimeout, attMetaBackoff = old, oldB }
}

// recordDraws sends what the composer draws to box (each rounded box it
// fills, and its colour) and icon (each icon's name) until stop.
func recordDraws(box func(r image.Rectangle, col color.NRGBA), icon func(name string)) (stop func()) {
	oldF, oldI := fillHook, icons.DrawHook
	fillHook = func(r image.Rectangle, _ int, col color.NRGBA) { box(r, col) }
	icons.DrawHook = icon
	return func() { fillHook, icons.DrawHook = oldF, oldI }
}

// lockedBuf is a log sink for a test.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// draftMetaEnv is an empty composer on a channel of its own, whose server
// draft comes from another device (a draft_create event) naming fileID by
// id alone: drafts.list's files has no object for it.
type draftMetaEnv struct {
	t     *testing.T
	c     *Composer
	frame func()
}

func newDraftMetaEnv(t *testing.T, fs *fakeslack.Server, ch, fileID string) *draftMetaEnv {
	t.Helper()
	key := draftKey(ch, "")
	forget := func() {
		clearDraft(ch, "")
		serverDraftIDs.Delete(key)
		attStore.Lock()
		delete(attStore.m, key)
		attStore.Unlock()
	}
	forget()
	t.Cleanup(forget)
	app := core.New(slack.New(fs.Creds()), store.New(""))
	app.ServeOffline()
	h := &slickHost{app: app, th: theme.New(false)}
	c := New(h, ch, "")
	t.Cleanup(c.Close)
	ops := new(op.Ops)
	e := &draftMetaEnv{t: t, c: c, frame: func() {
		ops.Reset()
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(900, 600)}, Now: time.Now()}
		c.Layout(gtx)
	}}
	e.frame()
	raw, _ := json.Marshal(map[string]any{"type": "draft_create", "draft": map[string]any{
		"id": "Dr0META" + fileID[len(fileID)-4:], "last_updated_ts": "1700000000000", "file_ids": []string{fileID},
		"files": []any{}, "destinations": []any{map[string]any{"channel_id": ch}}, "blocks": []any{}}})
	app.Inject(slack.Event{Type: "draft_create", Raw: raw})
	e.until("the draft's file in the composer", func() bool { return c.att.Len() == 1 })
	return e
}

func (e *draftMetaEnv) until(what string, cond func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		e.frame()
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatalf("timed out waiting for %s (chip %+v)", what, chipOf(e.c))
}

// cardDrawn is what a frame of the composer drew: every string, every
// rounded box filled (in the coordinates it was drawn at) and every icon.
type cardDrawn struct {
	texts []string
	boxes []drawnBox
	icons []string
}

type drawnBox struct {
	r   image.Rectangle
	col color.NRGBA
}

// drawn draws a frame and returns what it drew.
func (e *draftMetaEnv) drawn() cardDrawn {
	var d cardDrawn
	prev := theme.DrawHook
	theme.DrawHook = func(s string) { d.texts = append(d.texts, s) }
	stop := recordDraws(func(r image.Rectangle, col color.NRGBA) { d.boxes = append(d.boxes, drawnBox{r, col}) },
		func(n string) { d.icons = append(d.icons, n) })
	e.frame()
	stop()
	theme.DrawHook = prev
	return d
}

// pills counts the boxes w by h.
func (d cardDrawn) pills(w, h int) int {
	n := 0
	for _, b := range d.boxes {
		if b.r.Dx() == w && b.r.Dy() == h {
			n++
		}
	}
	return n
}

// tiles counts the boxes w by h in col.
func (d cardDrawn) tiles(w, h int, col color.NRGBA) int {
	n := 0
	for _, b := range d.boxes {
		if b.r.Dx() == w && b.r.Dy() == h && b.col == col {
			n++
		}
	}
	return n
}

// drew reports whether a string drawn contains s.
func (d cardDrawn) drew(s string) bool {
	for _, t := range d.texts {
		if strings.Contains(t, s) {
			return true
		}
	}
	return false
}

// drewText reports whether s was drawn as a string of its own.
func (d cardDrawn) drewText(s string) bool {
	for _, t := range d.texts {
		if t == s {
			return true
		}
	}
	return false
}

// drewIcon reports whether icon name was drawn.
func (d cardDrawn) drewIcon(name string) bool {
	for _, n := range d.icons {
		if n == name {
			return true
		}
	}
	return false
}

// chipOf is the composer's first attachment as its card draws it.
func chipOf(c *Composer) attChipState {
	c.att.mu.Lock()
	defer c.att.mu.Unlock()
	if len(c.att.chips) == 0 {
		return attChipState{}
	}
	return chipState(c.att.chips[0])
}

// Karim (2026-11-17, #clack 1794887336.751199): a draft restored with its
// file named by id alone drew "F0CJB175J10" over "File". Slack's
// composer asks for the file it doesn't have (getFileById's unknown fetch,
// files.info) and draws it unknown meanwhile, two MissingText bars, never
// the id; once files.info answers, the card has the file's name, its type
// (pretty_type) and its tile.
func TestDraftFileArrivesLate(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	const id = "F0LATE0001"
	var asked atomic.Int64
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method != "files.info" || f.Get("file") != id {
			return nil, false
		}
		asked.Add(1)
		<-release // the file arrives late
		return map[string]any{"ok": true, "comments": []any{}, "file": map[string]any{"id": id, "name": "q3-report.pdf",
			"title": "Q3 report", "filetype": "pdf", "pretty_type": "PDF", "mimetype": "application/pdf", "size": 48213, "mode": "hosted"}}, true
	})
	e := newDraftMetaEnv(t, fs, fs.ChannelIDs()[4], id)
	// held: the card draws MissingText's two 120x8 pills beside the empty
	// exception tile (FileEntityThumbnailIcon's 36px), and no text of its
	// own
	d := e.drawn()
	if d.drew(id) || d.drewText("File") {
		t.Errorf("before its file came the card drew %q; want neither the id nor \"File\"", d.texts)
	}
	if n := d.pills(120, 8); n != 2 {
		t.Errorf("before its file came the card drew %d 120x8 pills, want 2 (MissingText); boxes %v", n, d.boxes)
	}
	if n := d.tiles(attIconPx, attIconPx, color.NRGBA{R: 0xdd, G: 0xdd, B: 0xdd, A: 0xff}); n != 1 {
		t.Errorf("before its file came the card drew %d empty exception tiles (%dpx, sk_foreground_low_solid), want 1; boxes %v", n, attIconPx, d.boxes)
	}
	e.until("files.info for the draft's file", func() bool { return asked.Load() > 0 })
	once.Do(func() { close(release) })
	e.until("the file's name and type", func() bool {
		d := e.drawn()
		return d.drew("Q3 report") && d.drew("PDF")
	})
	d = e.drawn()
	if n := d.pills(120, 8); n != 0 || d.drew(id) {
		t.Errorf("after files.info the card drew %d pills and %q", n, d.texts)
	}
	if st := chipOf(e.c); st.gone || st.loading || st.name != "q3-report.pdf" {
		t.Errorf("after files.info: %+v", st)
	}
	// the file object's filetype picks its svgicon (PendingFile has the
	// file now), not its name's MIME type
	e.c.att.mu.Lock()
	v := attView{c: e.c.att.chips[0], typ: e.c.att.chips[0].ftype, server: e.c.att.chips[0].server}
	e.c.att.mu.Unlock()
	if art := attIconArt(v); art != "fileicon-file-pdf" {
		t.Errorf("after files.info the card's icon is %q, want the pdf svgicon", art)
	}
}

// files.info refuses the draft's file (file_not_found): fetchWithRetries
// doesn't try again for an answer, the file becomes non-existent ("This
// file was deleted." over the trash tile), and the log says which method
// failed, how, and which file, by its hashed id only.
func TestDraftFileInfoFails(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	const id = "F0GONE0001"
	var asked atomic.Int64
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method == "files.info" && f.Get("file") == id {
			asked.Add(1)
			return map[string]any{"ok": false, "error": "file_not_found"}, true
		}
		return nil, false
	})
	var buf lockedBuf
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	e := newDraftMetaEnv(t, fs, fs.ChannelIDs()[5], id)
	e.until("the card drawing the file deleted", func() bool { return e.drawn().drew("This file was deleted.") })
	if d := e.drawn(); !d.drewIcon("trash") || d.drew(id) || d.pills(120, 8) != 0 {
		t.Errorf("the deleted file's card drew icons %q, texts %q, %d pills; want the trash glyph, no id, no pills", d.icons, d.texts, d.pills(120, 8))
	}
	time.Sleep(200 * time.Millisecond)
	if n := asked.Load(); n != 1 {
		t.Errorf("files.info asked %d times, want once (an answer isn't retried)", n)
	}
	out := buf.String()
	if !strings.Contains(out, "files.info") || !strings.Contains(out, "file_not_found") || !strings.Contains(out, hashedFileID(id)) {
		t.Errorf("the log doesn't name the method, the error and the hashed id %s:\n%s", hashedFileID(id), out)
	}
	if strings.Contains(out, id) {
		t.Errorf("the log has the file's id:\n%s", out)
	}
}

// A files.info that times out is tried again, three attempts in all
// (fetchWithRetries): two timeouts, then the file.
func TestDraftFileRetriesTimeouts(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	restore := shortMetaTimeout(300 * time.Millisecond)
	t.Cleanup(restore)
	const id = "F0SLOW0001"
	var asked atomic.Int64
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method != "files.info" || f.Get("file") != id {
			return nil, false
		}
		if asked.Add(1) <= 2 {
			time.Sleep(time.Second) // past the attempt's timeout
		}
		return map[string]any{"ok": true, "comments": []any{}, "file": map[string]any{"id": id, "name": "notes.txt",
			"title": "notes.txt", "filetype": "text", "pretty_type": "Plain Text", "mimetype": "text/plain", "size": 12, "mode": "hosted"}}, true
	})
	e := newDraftMetaEnv(t, fs, fs.ChannelIDs()[6], id)
	e.until("the file after two timeouts", func() bool { st := chipOf(e.c); return st.title == "notes.txt" && !st.loading })
	if n := asked.Load(); n != 3 {
		t.Errorf("files.info asked %d times, want 3 (two timeouts, then the answer)", n)
	}
	if st := chipOf(e.c); st.label != "Plain Text" || st.gone {
		t.Errorf("after the retries: %+v", st)
	}
}
