package popups

import (
	"encoding/json"
	"image"
	"image/color"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// The emoji picker's emoji pack call to action (Slack's EmojiPackCta,
// boot-shared +y5+; core EmojiPickerPackCTA) against internal/fakeslack:
// shown for a pack the viewer may add within 14 days, hidden otherwise,
// dismissed for good (the pref, at the server), a click opening the Add
// emoji dialog on its Emoji packs tab, the Halloween one only in October
// with slack_seasonal_delight on. Hack Club's "new" window ended
// 2026-11-20, so the fake's packs carry a recent date_create. Synthetic.

// ctaPack is a pack created at created, its emoji three made-up names.
func ctaPack(id, name string, created time.Time) fakeslack.EmojiPack {
	return fakeslack.EmojiPack{ID: id, Name: name, Author: "Slack", DateCreate: created.Unix(),
		Emoji: []string{"synthetic-a", "synthetic-b", "synthetic-c"}}
}

// ctaEnv boots core over a fake whose packs are packs (installed: their
// ids) and whose viewer may add custom emoji when canAdd; then waits for
// the pack read and the prefs it writes.
func ctaEnv(t *testing.T, packs []fakeslack.EmojiPack, installed []string, canAdd bool, prefs map[string]any) *tzHost {
	h, _ := ctaEnvFS(t, packs, installed, canAdd, prefs)
	return h
}

func ctaEnvFS(t *testing.T, packs []fakeslack.EmojiPack, installed []string, canAdd bool, prefs map[string]any) (*tzHost, *fakeslack.Server) {
	t.Helper()
	var fake *fakeslack.Server
	h := epShotEnvWith(t, false, func(fs *fakeslack.Server) {
		fake = fs
		fs.SetEmojiPacks(packs, installed...)
		if canAdd {
			fs.Permissions = map[string][]string{"": {core.PermAddCustomEmoji}}
		} else {
			fs.Permissions = map[string][]string{"": {}}
		}
		if prefs != nil {
			fs.SetPrefs(prefs)
		}
	})
	h.a.FetchEmojiPacks()
	for dl := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		Pump()
		ps, fetched := h.a.EmojiPacks()
		if fetched && len(ps) == len(packs) && (!canAdd || h.a.EmojiPackCanAdd()) {
			break
		}
		if time.Now().After(dl) {
			t.Fatal("the pack read never landed")
		}
	}
	// potentialNewPack's prefs write after the read, when it makes one (the
	// newest pack newer than the last available time, and the viewer may
	// add it or has it): waited for in the local prefs, which merge its
	// answer
	since := float64(ctaFakeAvailableTime)
	if v, ok := prefs[core.PrefEmojiPacksAvailableTime].(float64); ok {
		since = v
	}
	var newest fakeslack.EmojiPack
	for _, pk := range packs {
		if pk.DateCreate > newest.DateCreate {
			newest = pk
		}
	}
	if float64(newest.DateCreate) > since && (canAdd || slices.Contains(installed, newest.ID)) {
		for dl := time.Now().Add(15 * time.Second); ctaAvailableTime(h) < float64(newest.DateCreate); time.Sleep(20 * time.Millisecond) {
			Pump()
			if time.Now().After(dl) {
				t.Fatalf("potentialNewPack's write never landed (available time %v, the pack %d)", ctaAvailableTime(h), newest.DateCreate)
			}
		}
	}
	Pump()
	return h, fake
}

// ctaFakeAvailableTime is the fake's emoji_packs_most_recent_available_time
// (fakeslack.go's prefs, Hack Club's on 2026-11-22).
const ctaFakeAvailableTime = 1793987493

// ctaAvailableTime is the local emoji_packs_most_recent_available_time.
func ctaAvailableTime(h *tzHost) float64 {
	var v float64
	if raw, ok := h.a.Pref(core.PrefEmojiPacksAvailableTime); ok {
		_ = json.Unmarshal(raw, &v)
	}
	return v
}

// ctaFrame lays the picker out once at scale and returns the strings it
// drew.
func ctaFrame(p *EmojiPicker, h *tzHost, ops *op.Ops, scale float32) []string {
	win := image.Pt(int(420*scale), int(560*scale))
	ops.Reset()
	paint.FillShape(ops, colorsOf(h.th).EmojiFoot, clip.Rect{Max: win}.Op())
	gtx := layout.Context{Ops: ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale}, Constraints: layout.Exact(win)}
	var mu sync.Mutex
	var drawn []string
	theme.DrawHook = func(s string) { mu.Lock(); drawn = append(drawn, s); mu.Unlock() }
	p.Layout(gtx)
	theme.DrawHook = nil
	Pump()
	return drawn
}

func ctaPicker(h *tzHost, scale float32) *EmojiPicker {
	p := NewEmojiPicker(h, nil)
	p.SetAnchorRect(image.Rect(int(20*scale), int(548*scale), int(60*scale), int(556*scale)))
	return p
}

func TestEmojiPacks(t *testing.T) {
	t.Run("emojiPackCTAShown", testEmojiPackCTAShown)
	t.Run("emojiPackCTAHidden", testEmojiPackCTAHidden)
	t.Run("emojiPackCTADismissed", testEmojiPackCTADismissed)
	t.Run("emojiPackCTAOpensPack", testEmojiPackCTAOpensPack)
	t.Run("emojiPackCTAHalloween", testEmojiPackCTAHalloween)
	t.Run("emojiPackCTAFirstFrame", testEmojiPackCTAFirstFrame)
	t.Run("emojiPackCTAClickArea", testEmojiPackCTAClickArea)
}

// A pack created yesterday that the viewer may add: "{pack} emoji for
// your team" under the search, the list below it.
func testEmojiPackCTAShown(t *testing.T) {
	h := ctaEnv(t, []fakeslack.EmojiPack{ctaPack("Ec0CTA00001", "Fall Foliage", time.Now().Add(-24*time.Hour))}, nil, true, nil)
	p := ctaPicker(h, 1)
	var ops op.Ops
	drawn := ctaFrame(p, h, &ops, 1)
	name, kind, r := p.PackCTA()
	if kind != core.PackCTAInstall || name != "Fall Foliage" {
		t.Fatalf("call to action %q %v, want Fall Foliage's install", name, kind)
	}
	if !slices.Contains(drawn, "Fall Foliage emoji for your team") {
		t.Errorf("drawn %q: no \"Fall Foliage emoji for your team\"", drawn)
	}
	// the inner box: 17.5 in, 7 under the input container, 46 tall
	b := r.Sub(p.rect.Min)
	if b.Min.Y != epListY+7 || b.Dy() != packCTAInnerH || b.Min.X < 17 || b.Min.X > 18 || epW-b.Max.X < 17 || epW-b.Max.X > 18 {
		t.Errorf("box %v in the picker, want 17.5 in at y %d, %d tall", b, epListY+7, packCTAInnerH)
	}
}

// Hidden: a viewer who may not add emoji, a window that ended (the pack
// older than the last available time, 15 days ago), while searching, in
// the huddle's embedded picker, and the Halloween pack out of season.
func testEmojiPackCTAHidden(t *testing.T) {
	old := time.Now().Add(-20 * 24 * time.Hour)
	recent := ctaPack("Ec0CTA00001", "Fall Foliage", time.Now().Add(-24*time.Hour))
	cases := []struct {
		name    string
		packs   []fakeslack.EmojiPack
		canAdd  bool
		prefs   map[string]any
		prepare func(p *EmojiPicker, h *tzHost)
	}{
		{"not an emoji adder", []fakeslack.EmojiPack{recent}, false, nil, nil},
		{"the 14 days are over", []fakeslack.EmojiPack{ctaPack("Ec0CTA00002", "Old Pack", old)}, true,
			map[string]any{core.PrefEmojiPacksAvailableTime: float64(time.Now().Add(-15 * 24 * time.Hour).Unix())}, nil},
		{"searching", []fakeslack.EmojiPack{recent}, true, nil, func(p *EmojiPicker, h *tzHost) { p.searching, p.query = true, "tada" }},
		{"the huddle's picker", []fakeslack.EmojiPack{recent}, true, nil, func(p *EmojiPicker, h *tzHost) { p.embedded = true }},
		{"Halloween in November", []fakeslack.EmojiPack{ctaPack("Ec0CTA00003", core.HalloweenEmojiPack, time.Now().Add(-24*time.Hour))}, true, nil,
			func(p *EmojiPicker, h *tzHost) {
				h.a.SetExperimentGroup("slack_seasonal_delight", "on")
				h.a.SetEmojiPackClock(func() time.Time { return time.Date(2026, 11, 22, 12, 0, 0, 0, time.Local) })
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := ctaEnv(t, c.packs, nil, c.canAdd, c.prefs)
			p := ctaPicker(h, 1)
			if c.prepare != nil {
				c.prepare(p, h)
			}
			var ops op.Ops
			ctaFrame(p, h, &ops, 1)
			if name, kind, _ := p.PackCTA(); kind != core.PackCTANone {
				t.Errorf("call to action %q %v, want none", name, kind)
			}
		})
	}
}

// The dismiss button: emoji_packs_clicked_picker_cta at the server, and no
// call to action in this picker or the next.
func testEmojiPackCTADismissed(t *testing.T) {
	h, fs := ctaEnvFS(t, []fakeslack.EmojiPack{ctaPack("Ec0CTA00001", "Fall Foliage", time.Now().Add(-24*time.Hour))}, nil, true, nil)
	p := ctaPicker(h, 1)
	var ops op.Ops
	ctaFrame(p, h, &ops, 1)
	p.DismissPackCTA()
	ctaFrame(p, h, &ops, 1)
	ctaFrame(p, h, &ops, 1)
	if _, kind, _ := p.PackCTA(); kind != core.PackCTANone {
		t.Errorf("still drawn after dismissing: %v", kind)
	}
	if p.Dismissed() {
		t.Error("dismissing the call to action closed the picker")
	}
	for dl := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if v, ok := fs.Pref(core.PrefEmojiPacksPickerCTA); ok && (v == true || v == "true") {
			break
		}
		if time.Now().After(dl) {
			v, _ := fs.Pref(core.PrefEmojiPacksPickerCTA)
			t.Fatalf("emoji_packs_clicked_picker_cta at the server: %v, want true", v)
		}
	}
	q := ctaPicker(h, 1)
	ctaFrame(q, h, &ops, 1)
	if _, kind, _ := q.PackCTA(); kind != core.PackCTANone {
		t.Errorf("the next picker shows it: %v", kind)
	}
}

// A click before the install: the pref, the picker closes, the Add emoji
// dialog opens on Emoji packs (initialTab PACKS). After it: "{pack} emoji
// added!", and a click jumps to the pack's group.
func testEmojiPackCTAOpensPack(t *testing.T) {
	h := ctaEnv(t, []fakeslack.EmojiPack{ctaPack("Ec0CTA00001", "Fall Foliage", time.Now().Add(-24*time.Hour))}, nil, true, nil)
	p := ctaPicker(h, 1)
	h.ShowOverlay(p)
	var ops op.Ops
	ctaFrame(p, h, &ops, 1)
	p.ClickPackCTA()
	ctaFrame(p, h, &ops, 1)
	if !p.Dismissed() {
		t.Error("the picker stayed open")
	}
	h.mu.Lock()
	shown := append([]Overlay(nil), h.shown...)
	h.mu.Unlock()
	var dlg *Modal
	for _, o := range shown {
		if m, ok := o.(*Modal); ok && !m.Dismissed() {
			dlg = m
		}
	}
	if dlg == nil {
		t.Fatal("no Add emoji dialog")
	}
	// on Emoji packs: the pack's card is drawn (the Custom tab has none)
	var dops op.Ops
	gtx := layout.Context{Ops: &dops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1000, 900))}
	var mu sync.Mutex
	var dd []string
	theme.DrawHook = func(s string) { mu.Lock(); dd = append(dd, s); mu.Unlock() }
	dlg.Layout(gtx)
	dlg.Layout(gtx)
	theme.DrawHook = nil
	if !slices.Contains(dd, "Fall Foliage") {
		t.Errorf("the dialog drew %q: not the Emoji packs tab with Fall Foliage's card", dd)
	}
	if !h.a.PrefBool(core.PrefEmojiPacksPickerCTA, false) {
		t.Error("the click didn't record emoji_packs_clicked_picker_cta")
	}

	// installed (with its emoji in the picker): emoji added, a jump to it
	h2 := ctaEnv(t, []fakeslack.EmojiPack{ctaPack("Ec0CTA00004", "Fall Foliage", time.Now().Add(-24*time.Hour))}, []string{"Ec0CTA00004"}, true, nil)
	for dl := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		Pump()
		if _, full := epIndexFor(h2); full {
			break
		}
		if time.Now().After(dl) {
			t.Fatal("the custom emoji index never landed")
		}
	}
	q := ctaPicker(h2, 1)
	drawn := ctaFrame(q, h2, &ops, 1)
	name, kind, _ := q.PackCTA()
	if kind != core.PackCTAPostInstall || name != "Fall Foliage" {
		t.Fatalf("after the install: %q %v, want Fall Foliage's post-install (pack groups %v)", name, kind, q.packNames)
	}
	if !slices.Contains(drawn, "Fall Foliage emoji added!") {
		t.Errorf("drawn %q: no \"Fall Foliage emoji added!\"", drawn)
	}
	q.ClickPackCTA()
	ctaFrame(q, h2, &ops, 1)
	if q.Dismissed() {
		t.Error("the post-install click closed the picker")
	}
	first := -1
	for i, r := range q.rows {
		if int(r.list) == epGroupSearch+1 {
			first = i
			break
		}
	}
	if first < 0 || q.list.Position.First != first {
		t.Errorf("the list at row %d, want the pack's group at %d", q.list.Position.First, first)
	}
}

// The Halloween pack in October with slack_seasonal_delight on: its own
// banner, "Get the Halloween emoji pack".
func testEmojiPackCTAHalloween(t *testing.T) {
	h := ctaEnv(t, []fakeslack.EmojiPack{ctaPack("Ec0CTA00003", core.HalloweenEmojiPack, time.Now().Add(-24*time.Hour))}, nil, true, nil)
	h.a.SetExperimentGroup("slack_seasonal_delight", "on")
	h.a.SetEmojiPackClock(func() time.Time { return time.Date(2026, 10, 20, 12, 0, 0, 0, time.Local) })
	p := ctaPicker(h, 1)
	var ops op.Ops
	drawn := ctaFrame(p, h, &ops, 1)
	if _, kind, _ := p.PackCTA(); kind != core.PackCTAInstall {
		t.Fatalf("call to action %v, want the install", kind)
	}
	if !slices.Contains(drawn, "Get the Halloween emoji pack") {
		t.Errorf("drawn %q: no \"Get the Halloween emoji pack\"", drawn)
	}
}

// TestEmojiPackCTAPixels draws the picker with the call to action at 2x
// (EMOJI_SHOTS_DIR keeps it): the inner box in foreground_min_solid on
// the white wrapper, the label's ink 40 px in, the dismiss icon at the
// right, the list starting under it.
func TestEmojiPackCTAPixels(t *testing.T) {
	const scale = 2
	h := ctaEnv(t, []fakeslack.EmojiPack{ctaPack("Ec0CTA00001", "Fall Foliage", time.Now().Add(-24*time.Hour))}, nil, true, nil)
	p := ctaPicker(h, scale)
	var ops op.Ops
	ctaFrame(p, h, &ops, scale)
	_, kind, r := p.PackCTA()
	if kind != core.PackCTAInstall {
		t.Fatalf("no call to action (%v)", kind)
	}
	ctaFrame(p, h, &ops, scale)
	img := pixeltest.Render(t, 420*scale, 560*scale, &ops)
	epSaveShot(t, os.Getenv("EMOJI_SHOTS_DIR"), "emoji-picker-pack-cta-light", img.SubImage(p.rect).(*image.RGBA))
	near := func(a, b color.RGBA, d int) bool {
		ab := func(x, y uint8) int {
			if x > y {
				return int(x - y)
			}
			return int(y - x)
		}
		return ab(a.R, b.R) <= d && ab(a.G, b.G) <= d && ab(a.B, b.B) <= d
	}
	box := color.RGBA{0xf8, 0xf8, 0xf8, 0xff}
	white := color.RGBA{0xff, 0xff, 0xff, 0xff}
	if c := img.RGBAAt(r.Min.X+6*scale, r.Min.Y+r.Dy()/2); !near(c, box, 3) {
		t.Errorf("the box's left at %v is %v, want #f8f8f8", image.Pt(r.Min.X+6*scale, r.Min.Y+r.Dy()/2), c)
	}
	if c := img.RGBAAt(r.Min.X+r.Dx()/2, r.Min.Y-3*scale); !near(c, white, 3) {
		t.Errorf("the wrapper above the box is %v, want white", c)
	}
	ink := func(rr image.Rectangle) int {
		n := 0
		for y := rr.Min.Y; y < rr.Max.Y; y++ {
			for x := rr.Min.X; x < rr.Max.X; x++ {
				if c := img.RGBAAt(x, y); c.R < 0x90 && c.G < 0x90 && c.B < 0x90 {
					n++
				}
			}
		}
		return n
	}
	text := image.Rect(r.Min.X+52*scale, r.Min.Y+12*scale, r.Min.X+250*scale, r.Max.Y-12*scale)
	if n := ink(text); n < 200 {
		t.Errorf("%d dark pixels in the label's line %v, want the bold label", n, text)
	}
	dismiss := image.Rect(r.Max.X-30*scale, r.Min.Y+12*scale, r.Max.X-8*scale, r.Max.Y-12*scale)
	if n := ink(dismiss); n < 10 {
		t.Errorf("%d dark pixels where the dismiss button is (%v)", n, dismiss)
	}
}

// The first picker of a session while the pack read is still out: the
// call to action is there from its first frame, because boot learned
// ADD_CUSTOM_EMOJI (AcSl maybeFetchClientPermissions; Slack's eyHx sets
// hasFetched before the read), its pack's name filling in when the read
// lands, and the box (with the list under it) doesn't move. Learned only
// after the read, the list jumped 67dp under a pointer about to click.
func testEmojiPackCTAFirstFrame(t *testing.T) {
	h := epShotEnvWith(t, false, func(fs *fakeslack.Server) {
		fs.SetEmojiPacks([]fakeslack.EmojiPack{ctaPack("Ec0CTA00001", "Fall Foliage", time.Now().Add(-24*time.Hour))})
		fs.Permissions = map[string][]string{"": {core.PermAddCustomEmoji}}
		// the window open since yesterday (an earlier session's read
		// reset it)
		fs.SetPrefs(map[string]any{core.PrefEmojiPacksAvailableTime: float64(time.Now().Add(-23 * time.Hour).Unix())})
		fs.SetFault("emoji.collections.list", fakeslack.Fault{Delay: 1500 * time.Millisecond, Times: 1})
	})
	for dl := time.Now().Add(10 * time.Second); !h.a.EmojiPackCanAdd(); time.Sleep(20 * time.Millisecond) {
		Pump()
		if time.Now().After(dl) {
			t.Fatal("boot never learned ADD_CUSTOM_EMOJI: the first picker would draw without the call to action")
		}
	}
	if _, fetched := h.a.EmojiPacks(); fetched {
		t.Fatal("the packs were read before the picker opened")
	}
	p := ctaPicker(h, 1) // its mount starts the pack read, held
	var ops op.Ops
	ctaFrame(p, h, &ops, 1)
	_, kind, first := p.PackCTA()
	if kind != core.PackCTAInstall {
		t.Fatalf("the first frame: call to action %v, want the install's box", kind)
	}
	if ps, _ := h.a.EmojiPacks(); len(ps) != 0 {
		t.Fatal("the pack read landed before the first frame: nothing tested")
	}
	for dl := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		Pump()
		if ps, _ := h.a.EmojiPacks(); len(ps) == 1 {
			break
		}
		if time.Now().After(dl) {
			t.Fatal("the pack read never landed")
		}
	}
	drawn := ctaFrame(p, h, &ops, 1)
	name, kind, after := p.PackCTA()
	if kind != core.PackCTAInstall || name != "Fall Foliage" || !slices.Contains(drawn, "Fall Foliage emoji for your team") {
		t.Errorf("after the read: %q %v, drawn %q", name, kind, drawn)
	}
	if after != first {
		t.Errorf("the box moved when the read landed: %v → %v", first, after)
	}
}

// ctaRT lays the picker out through a router, for real clicks.
type ctaRT struct {
	t   *testing.T
	p   *EmojiPicker
	h   *tzHost
	r   input.Router
	ops op.Ops
	at  time.Duration
}

func (e *ctaRT) frame() {
	win := image.Pt(420, 560)
	e.ops.Reset()
	gtx := layout.Context{Ops: &e.ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(win), Source: e.r.Source()}
	paint.FillShape(&e.ops, colorsOf(e.h.th).EmojiFoot, clip.Rect{Max: win}.Op())
	e.p.Layout(gtx)
	e.r.Frame(&e.ops)
	Pump()
}

func (e *ctaRT) click(pt image.Point) {
	p := f32.Pt(float32(pt.X)+.5, float32(pt.Y)+.5)
	e.at += time.Second
	e.r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: e.at},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p, Time: e.at + time.Millisecond},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p, Time: e.at + 2*time.Millisecond},
	)
	e.frame()
	e.frame()
}

// The call to action's click target is Slack's content-sized unstyled
// button: the 22px label line from the inner box's 12px padding to the
// arrow's end (and its art). A click in the box's padding above it, or in
// the box right of it, does nothing; on the label it opens the Add emoji
// dialog.
func testEmojiPackCTAClickArea(t *testing.T) {
	h := ctaEnv(t, []fakeslack.EmojiPack{ctaPack("Ec0CTA00001", "Fall Foliage", time.Now().Add(-24*time.Hour))}, nil, true, nil)
	e := &ctaRT{t: t, h: h, p: ctaPicker(h, 1)}
	h.ShowOverlay(e.p)
	e.frame()
	e.frame()
	_, kind, box := e.p.PackCTA()
	btn := e.p.PackCTAButton()
	if kind != core.PackCTAInstall || btn.Empty() {
		t.Fatalf("call to action %v, button %v", kind, btn)
	}
	// the label's line: 12 in, 12 down, 22 tall
	if btn.Min.X-box.Min.X != 12 || btn.Min.Y-box.Min.Y != 12 || btn.Dy() != 22 {
		t.Errorf("button %v in the box %v, want 12px in and down, 22 tall", btn.Sub(box.Min), box.Size())
	}
	dismissX := box.Max.X - 8 - 22
	if btn.Max.X+8 >= dismissX {
		t.Fatalf("button %v runs into the dismiss button at x %d: no space right of it to click", btn, dismissX)
	}
	misses := map[string]image.Point{
		"the box's top padding":    image.Pt((btn.Min.X+btn.Max.X)/2, box.Min.Y+4),
		"the box's bottom padding": image.Pt((btn.Min.X+btn.Max.X)/2, box.Max.Y-4),
		"right of the button":      image.Pt((btn.Max.X+dismissX)/2, (btn.Min.Y+btn.Max.Y)/2),
		"the box's left padding":   image.Pt(box.Min.X+5, (btn.Min.Y+btn.Max.Y)/2),
	}
	for what, pt := range misses {
		e.click(pt)
		if e.p.Dismissed() || h.a.PrefBool(core.PrefEmojiPacksPickerCTA, false) {
			t.Fatalf("a click on %s (%v) took the call to action", what, pt)
		}
	}
	e.click(image.Pt((btn.Min.X+btn.Max.X)/2, (btn.Min.Y+btn.Max.Y)/2))
	if !e.p.Dismissed() || !h.a.PrefBool(core.PrefEmojiPacksPickerCTA, false) {
		t.Errorf("a click on the label: picker dismissed %v, pref %v", e.p.Dismissed(), h.a.PrefBool(core.PrefEmojiPacksPickerCTA, false))
	}
}

// epkDialog is the Add emoji dialog under test.
type epkDialog struct{ s *emojiAddModal }

func epkOpen(h Host, tab int) (*epkDialog, *Modal) {
	s := newEmojiAdd(h, tab)
	return &epkDialog{s}, s.modal
}

// tabRect is tab i in the window: the header under the title bar.
func (d *epkDialog) tabRect(i int) image.Rectangle {
	return d.s.tabR[i].Add(d.s.modal.rect.Min).Add(image.Pt(28, 70))
}

func (d *epkDialog) tab() int    { return d.s.tab }
func (d *epkDialog) cards() int  { return len(d.s.packs.cards) }
func (d *epkDialog) height() int { return d.s.modal.rect.Dy() }

// card is pack id's card in body coordinates and in the window.
func (d *epkDialog) card(id string) (body, win image.Rectangle, ok bool) {
	c := d.s.packs.cards[id]
	if c == nil {
		return image.Rectangle{}, image.Rectangle{}, false
	}
	return c.r, c.r.Add(d.s.modal.bodyOrg), true
}

func (d *epkDialog) soon() image.Rectangle { return d.s.packs.soonR }

// detail is the open pack's id and whether it was installed.
func (d *epkDialog) detail() (id string, installed, ok bool) {
	if p := d.s.packs.detail; p != nil {
		return p.pack.ID, p.installed, true
	}
	return "", false, false
}

// emojiRects are the details' emoji in body coordinates.
func (d *epkDialog) emojiRects() []image.Rectangle {
	p := d.s.packs.detail
	if p == nil {
		return nil
	}
	out := make([]image.Rectangle, len(p.btns))
	for i, b := range p.btns {
		out[i] = b.r
	}
	return out
}

func (d *epkDialog) addRect() image.Rectangle    { return d.s.packs.add.Rect() }
func (d *epkDialog) removeRect() image.Rectangle { return d.s.packs.remove.Rect() }

// epkPack is a pack as the store holds it.
type epkPack struct {
	ID        string
	Installed bool
	Local     []string // its local emoji's names, in order
}

func epkPacks(a *core.App) ([]epkPack, bool) {
	packs, fetched := a.EmojiPacks()
	out := make([]epkPack, 0, len(packs))
	for _, p := range packs {
		q := epkPack{ID: p.ID, Installed: p.Installed}
		for _, e := range p.LocalEmoji {
			q.Local = append(q.Local, e.Name)
		}
		out = append(out, q)
	}
	return out, fetched
}

func epkBadge(a *core.App) bool { return a.EmojiPackInputBadge() }
func epkClearBadge(a *core.App) { a.ClearEmojiPackInputBadge() }

// epkPicker is what a picker shows of the packs.
type epkPicker struct {
	Groups       []string // the packs' groups' headings
	First        []string // the first pack group's emoji
	CustomShares bool     // Custom holds one of them too
	BeforeCustom bool     // the first pack group's heading comes right before Custom's
	// CustomTab is the heading the Custom tab goes to ("" for none), and
	// CustomClick the heading a click on it scrolled the list to
	CustomTab, CustomClick string
}

// epkPickerOf opens a picker and reads it once its index and pack groups
// have landed (ok false while they haven't).
func epkPickerOf(h Host) func() (epkPicker, bool) {
	p := NewEmojiPicker(h, nil)
	return func() (epkPicker, bool) {
		drain()
		p.refreshIndex()
		if !p.full || len(p.packNames) == 0 {
			return epkPicker{}, false
		}
		var out epkPicker
		for i := range p.packNames {
			out.Groups = append(out.Groups, p.groupLabel(epGroupSearch+1+i))
		}
		ids := p.lists[epGroupSearch+1]
		for _, id := range ids {
			out.First = append(out.First, p.idx.names[id])
		}
		for _, id := range p.lists[epGroupCustom] {
			if slices.Contains(ids, id) {
				out.CustomShares = true
				break
			}
		}
		rows, heads, _ := epLayoutRows(nil, p.lists, false, 27, 1, 33, 10)
		label := func(i int) string {
			if i < 0 || i >= len(rows) || rows[i].n != 0 {
				return ""
			}
			return p.groupLabel(int(rows[i].list))
		}
		out.CustomTab = label(int(heads[epGroupCustom]))
		p.rowsDirty = true // clickTab works the headings out afresh
		p.clickTab(epGroupCustom)
		out.CustomClick = label(p.list.Position.First)
		if p.list.Position.First == 0 && heads[epGroupCustom] != 0 {
			out.CustomClick = "" // left at the top: the tab found no heading
		}
		for i, r := range rows {
			if r.n == 0 && int(r.list) == epGroupSearch+1 {
				// the pack group's rows run up to Custom's heading
				next := i + 1
				for next < len(rows) && rows[next].n > 0 {
					next++
				}
				out.BeforeCustom = next < len(rows) && rows[next].n == 0 && int(rows[next].list) == epGroupCustom
			}
		}
		return out, true
	}
}

// The Add emoji dialog's Emoji packs tab, ported from Slack's 8DMj
// (AddEmojiDialog, AddEmojiPackDialogContent, EmojiPackCard,
// EmojiPackDetails) and its store (5BgF, eyHx, wv1J). It said "Emoji
// packs aren't available in Clack yet." (Karim's standing order: no
// stubs). Synthetic: the in-repo fake's packs, shaped as Hack Club's
// emoji.collections.list (read-only, 2026-11-22).

// epkHost is the test host with Slack's Toast: the parts each toast had,
// and its onCloseComplete for the test to run.
type epkHost struct {
	*tzHost
	tmu   sync.Mutex
	parts [][]i18n.Part
	gone  []func()
}

func (h *epkHost) ToastParts(p []i18n.Part, _ string, _ color.NRGBA, _ time.Duration) {
	h.tmu.Lock()
	h.parts = append(h.parts, p)
	h.tmu.Unlock()
}

func (h *epkHost) ToastPartsThen(p []i18n.Part, _ time.Duration, gone func()) {
	h.tmu.Lock()
	h.parts = append(h.parts, p)
	h.gone = append(h.gone, gone)
	h.tmu.Unlock()
}

func (h *epkHost) toastsSeen() ([][]i18n.Part, []func()) {
	h.tmu.Lock()
	defer h.tmu.Unlock()
	return append([][]i18n.Part(nil), h.parts...), append([]func(){}, h.gone...)
}

// epkRT drives the dialog through a Gio router in a 1000×900 window, the
// fake's realtime events straight into core, every call recorded.
type epkRT struct {
	t     *testing.T
	h     *epkHost
	fs    *fakeslack.Server
	d     *epkDialog
	m     *Modal
	r     input.Router
	ops   op.Ops
	calls pfCalls
	at    time.Duration
	win   image.Point
	texts []string
}

func newEPK(t *testing.T, setup func(fs *fakeslack.Server)) *epkRT {
	t.Helper()
	th, fs := pfEnv(t)
	if setup != nil {
		setup(fs)
	}
	e := &epkRT{t: t, h: &epkHost{tzHost: th}, fs: fs, win: image.Pt(1000, 900)}
	fs.Emit = func(ev map[string]any) {
		b, _ := json.Marshal(ev)
		typ, _ := ev["type"].(string)
		th.a.Inject(slack.Event{Type: typ, Raw: b})
	}
	fs.SetHook(func(m string, f url.Values) (any, bool) {
		e.calls.add(m, epkFields(f))
		return nil, false
	})
	return e
}

// epkFields is a call's fields without the client's token.
func epkFields(f url.Values) url.Values {
	g := url.Values{}
	for k, v := range f {
		if k != "token" {
			g[k] = v
		}
	}
	return g
}

// open shows the dialog on tab.
func (e *epkRT) open(tab int) {
	e.d, e.m = epkOpen(e.h, tab)
	e.h.ShowOverlay(e.m)
}

func (e *epkRT) frame() {
	e.ops.Reset()
	gtx := layout.Context{Ops: &e.ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(e.win), Source: e.r.Source()}
	paint.Fill(&e.ops, colorsOf(e.h.th).Bg)
	stop := theme.StartTofuScan()
	e.h.mu.Lock()
	shown := append([]Overlay(nil), e.h.shown...)
	e.h.mu.Unlock()
	for _, o := range shown {
		if !o.Dismissed() {
			o.Layout(gtx)
		}
	}
	st := stop()
	if st.Notdef > 0 {
		e.t.Errorf("%d .notdef glyphs in %q", st.Notdef, st.Texts)
	}
	e.texts = st.Texts
	e.r.Frame(&e.ops)
	drain()
}

func (e *epkRT) until(what string, cond func() bool) {
	e.t.Helper()
	for dl := time.Now().Add(10 * time.Second); ; {
		e.frame()
		if cond() {
			return
		}
		if time.Now().After(dl) {
			e.t.Fatalf("timed out waiting for %s (drawn: %q)", what, e.texts)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (e *epkRT) click(r image.Rectangle) {
	e.t.Helper()
	if r.Empty() {
		e.t.Fatal("clicking an empty rect")
	}
	p := f32.Pt(float32(r.Min.X+r.Max.X)/2, float32(r.Min.Y+r.Max.Y)/2)
	e.at += time.Second
	e.r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: e.at},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p, Time: e.at + time.Millisecond},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p, Time: e.at + 2*time.Millisecond},
	)
	e.frame()
	e.frame()
}

// clickCard clicks pack id's card.
func (e *epkRT) clickCard(id string) {
	e.t.Helper()
	_, win, ok := e.d.card(id)
	if !ok {
		e.t.Fatalf("no card for %s", id)
	}
	e.click(win)
}

func (e *epkRT) drew(s string) bool { return slices.Contains(e.texts, s) }

// The tab through the dialog: Slack's list read, the packs newest first
// two to a row as 224 × 200 cards, the help line, no stub, within the
// dialog's 700px.
func TestEmojiPacksTabLikeSlack(t *testing.T) {
	e := newEPK(t, nil)
	e.open(0)
	e.frame()
	if n := len(e.calls.get("emoji.collections.list")); n != 0 {
		t.Fatalf("the Custom emoji tab asked for the packs %d times; Slack asks when the packs tab mounts", n)
	}
	e.click(e.d.tabRect(1))
	if e.d.tab() != 1 {
		t.Fatal("a click on Emoji packs didn't open the tab")
	}
	e.until("the cards", func() bool { return e.d.cards() == 5 })
	e.frame()
	for _, s := range e.texts {
		if strings.Contains(s, "available in") {
			t.Errorf("the stub is still drawn: %q", s)
		}
	}
	calls := e.calls.get("emoji.collections.list")
	if len(calls) != 1 || calls[0].Get("installed_only") != "false" {
		t.Errorf("emoji.collections.list asked %v; Slack's fetchEmojiCollections asks once, installed_only=false", calls)
	}
	for _, n := range []string{"Remote Work", "Alphabet", "Hybrid Work", "Gratitude", "Slackbot"} {
		if !e.drew(n) {
			t.Errorf("no %q card (drawn: %q)", n, e.texts)
		}
	}
	if e.drew("Halloween") {
		t.Error("drew Halloween, a pack only in installed: Slack's store keeps the available ones")
	}
	if e.drew("Added") {
		t.Error("drew \"Added\" with no pack installed")
	}
	// newest first, two to a row: Slackbot, Gratitude / Hybrid Work,
	// Alphabet / Remote Work and a spacer
	want := []struct {
		id       string
		row, col int
	}{
		{fakeslack.PackSlackbotID, 0, 0}, {fakeslack.PackGratitudeID, 0, 1},
		{fakeslack.PackHybridWorkID, 1, 0}, {fakeslack.PackAlphabetID, 1, 1},
		{fakeslack.PackRemoteWorkID, 2, 0},
	}
	for _, w := range want {
		r, _, _ := e.d.card(w.id)
		if r.Dx() != 224 || r.Dy() != 200 {
			t.Errorf("%s: a %v card; Slack's are 224 × 200 in the 464px body", w.id, r.Size())
		}
		if r.Min != image.Pt(w.col*240, w.row*216) {
			t.Errorf("%s at %v, want row %d column %d (%v)", w.id, r.Min, w.row, w.col, image.Pt(w.col*240, w.row*216))
		}
	}
	if h := e.d.height(); h > 700 {
		t.Errorf("the dialog is %d tall; .p-add_emoji_dialog's max-height is 700", h)
	}
	if !e.drew("Emoji") || !e.drew("picker") {
		t.Errorf("no help line (drawn: %q)", e.texts)
	}
	if !e.d.soon().Empty() {
		t.Error("drew Stay tuned with five packs; Slack shows it under two")
	}
}

// A pack's details from its card, then Add Pack: emoji.addCollection
// with the pack's id alone, the dialog closed, the InstallToast, the pack
// installed in the store, its emoji the workspace's, and the picker's
// Custom tab with the pack as its own group, Custom without its emoji.
func TestEmojiPackAddLikeSlack(t *testing.T) {
	e := newEPK(t, nil)
	// one custom emoji of the workspace's own, so Custom has a heading
	b, _ := json.Marshal(map[string]any{"type": "emoji_changed", "subtype": "add", "name": "own-parrot", "value": e.fs.URL + "img/64x64/" + fakeslack.TeamID + "/own-parrot/00000000000000ab.png"})
	e.h.a.Inject(slack.Event{Type: "emoji_changed", Raw: b})
	e.open(1)
	e.until("the cards", func() bool { return e.d.cards() == 5 })
	e.clickCard(fakeslack.PackGratitudeID)
	e.until("the details", func() bool { _, _, ok := e.d.detail(); return ok && e.drew("13 emoji") })
	if id, inst, _ := e.d.detail(); id != fakeslack.PackGratitudeID || inst {
		t.Fatalf("the details are %s (installed %v), want Gratitude, not installed", id, inst)
	}
	for _, s := range []string{"Gratitude", "by Slack", "|", "Add Pack"} {
		if !e.drew(s) {
			t.Errorf("the details drew no %q (drawn: %q)", s, e.texts)
		}
	}
	if e.drew("Remove Pack") || e.drew("Click an emoji to copy to clipboard") {
		t.Errorf("an uninstalled pack's details drew Remove Pack or the copy tip: %q", e.texts)
	}
	rs := e.d.emojiRects()
	if len(rs) != 13 {
		t.Fatalf("%d emoji, want the pack's 13", len(rs))
	}
	// five to a row, 56px, 28 between rows, space-between in 464
	for i, r := range rs {
		row, col := i/5, i%5
		if r.Dx() != 56 || r.Min.Y != row*84 {
			t.Errorf("emoji %d at %v, want 56px in row %d (y %d)", i, r, row, row*84)
		}
		if col == 0 && r.Min.X != 0 || col == 4 && r.Max.X != 464 {
			t.Errorf("emoji %d at x %d..%d: rows are space-between across 464", i, r.Min.X, r.Max.X)
		}
	}
	e.click(e.d.addRect())
	e.until("the dialog to close", func() bool { return e.m.Dismissed() })
	adds := e.calls.get("emoji.addCollection")
	if len(adds) != 1 || len(adds[0]) != 1 || adds[0].Get("collection_id") != fakeslack.PackGratitudeID {
		t.Fatalf("emoji.addCollection %v; Slack's addEmojiCollection sends collection_id=%s alone", adds, fakeslack.PackGratitudeID)
	}
	if !e.fs.EmojiPackInstalled(fakeslack.PackGratitudeID) {
		t.Fatal("the fake didn't install the pack")
	}
	parts, gone := e.h.toastsSeen()
	if len(parts) != 1 || i18n.Plain(parts[0]) != "The Gratitude emoji pack has been added to your workspace." {
		t.Fatalf("toasts %v, want the InstallToast", parts)
	}
	bold := false
	for _, p := range parts[0] {
		bold = bold || p.Text == "Gratitude" && p.Tag == "b"
	}
	if !bold {
		t.Errorf("the toast's pack name isn't bold: %+v", parts[0])
	}
	a := e.h.a
	packs, _ := epkPacks(a)
	var local []string
	for _, p := range packs {
		if p.ID == fakeslack.PackGratitudeID {
			if !p.Installed || len(p.Local) != 13 {
				t.Errorf("the store has Gratitude installed=%v with %d local emoji; emoji_collection_added installs it with 13", p.Installed, len(p.Local))
			}
			local = p.Local
		}
	}
	custom := a.CustomEmoji()
	for _, n := range local {
		if custom[n] == "" {
			t.Errorf("%s isn't a custom emoji after the add (emoji_changed)", n)
		}
	}
	// the badge waits for the toast to have gone (onCloseComplete)
	if epkBadge(a) {
		t.Error("the composer's badge showed before the toast closed")
	}
	if len(gone) != 1 || gone[0] == nil {
		t.Fatal("the InstallToast has no onCloseComplete")
	}
	gone[0]()
	if !epkBadge(a) {
		t.Error("no composer badge after the InstallToast closed (badgeEmojiCollection)")
	}
	epkClearBadge(a)
	if epkBadge(a) {
		t.Error("the badge stayed after removeEmojiCollectionInputBadge")
	}
	// the picker: the pack's group, under its name, before Custom
	read := epkPickerOf(e.h)
	var pk epkPicker
	for dl := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var ok bool
		if pk, ok = read(); ok {
			break
		}
		if time.Now().After(dl) {
			t.Fatal("the picker has no pack group")
		}
	}
	if !slices.Equal(pk.Groups, []string{"Gratitude"}) {
		t.Errorf("the pack groups are %q; Slack's is one group named after the pack", pk.Groups)
	}
	if !slices.Equal(pk.First, local) {
		t.Errorf("the pack group holds %q, want the pack's local emoji in its order %q", pk.First, local)
	}
	if pk.CustomShares {
		t.Error("Custom still holds the pack's emoji; Slack's leaves them to the pack's group")
	}
	if !pk.BeforeCustom {
		t.Error("the pack's group isn't right before Custom")
	}
	// opened again: "Added" with its count
	e.open(1)
	e.until("Added", func() bool { return e.drew("Added") && e.drew("1") })
}

// The same add with no custom emoji of the workspace's own: every custom
// emoji is the pack's, Custom holds none, and the Custom tab still goes
// to the pack's group (Slack's Custom tab is the packs' groups and Custom,
// and Custom stays whenever a pack does). Review of 013bdc44: the tab sat
// at Frequently Used and the Tab key skipped Custom.
func TestEmojiPackOnlyCustomTabLikeSlack(t *testing.T) {
	e := newEPK(t, nil)
	if n := len(e.h.a.CustomEmoji()); n != 0 {
		t.Fatalf("the workspace has %d custom emoji of its own: the case tests nothing", n)
	}
	e.open(1)
	e.until("the cards", func() bool { return e.d.cards() == 5 })
	e.clickCard(fakeslack.PackGratitudeID)
	e.until("the details", func() bool { _, _, ok := e.d.detail(); return ok && e.drew("Add Pack") })
	e.click(e.d.addRect())
	e.until("the dialog to close", func() bool { return e.m.Dismissed() })
	read := epkPickerOf(e.h)
	var pk epkPicker
	for dl := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var ok bool
		if pk, ok = read(); ok {
			break
		}
		if time.Now().After(dl) {
			t.Fatal("the picker has no pack group")
		}
	}
	if !slices.Equal(pk.Groups, []string{"Gratitude"}) {
		t.Fatalf("the pack groups are %q, want Gratitude's", pk.Groups)
	}
	if pk.CustomTab != "Gratitude" {
		t.Errorf("the Custom tab goes to %q; with every custom emoji a pack's, Slack's Custom tab shows the pack's group", pk.CustomTab)
	}
	if pk.CustomClick != "Gratitude" {
		t.Errorf("a click on the Custom tab scrolled to %q, want the pack's group", pk.CustomClick)
	}
}

// An installed pack's details for a workspace admin: the local emoji as
// copy buttons with the tip, Remove Pack, which empties the store first
// and closes with the removed toast; the next open reads the packs again.
func TestEmojiPackRemoveLikeSlack(t *testing.T) {
	e := newEPK(t, func(fs *fakeslack.Server) {
		fs.SetEmojiPacks(fakeslack.DefaultEmojiPacks(), fakeslack.PackGratitudeID)
	})
	if u, ok := e.h.a.S.User(fakeslack.SelfID); ok {
		su := *u
		su.IsAdmin = true
		e.h.a.S.PutUsers([]slack.User{su})
	}
	e.open(1)
	e.until("the cards", func() bool { return e.d.cards() == 5 && e.drew("Added") })
	e.clickCard(fakeslack.PackGratitudeID)
	e.until("the details", func() bool { _, _, ok := e.d.detail(); return ok && e.drew("Remove Pack") })
	if !e.drew("Click an emoji to copy to clipboard") {
		t.Errorf("an installed pack's details have no copy tip (drawn: %q)", e.texts)
	}
	if _, inst, _ := e.d.detail(); !inst || e.d.emojiRects()[0].Dx() != 72 {
		t.Errorf("installed %v, emoji button %v: installed emoji are 72px buttons (56 + padding 8)", inst, e.d.emojiRects()[0])
	}
	e.click(e.d.removeRect())
	e.until("the dialog to close", func() bool { return e.m.Dismissed() })
	rm := e.calls.get("emoji.removeCollection")
	if len(rm) != 1 || rm[0].Get("collection_id") != fakeslack.PackGratitudeID {
		t.Fatalf("emoji.removeCollection %v, want collection_id=%s", rm, fakeslack.PackGratitudeID)
	}
	parts, _ := e.h.toastsSeen()
	if len(parts) != 1 || i18n.Plain(parts[0]) != "The Gratitude emoji pack has been removed from your workspace." {
		t.Errorf("toasts %v, want the removed InstallToast", parts)
	}
	if _, fetched := epkPacks(e.h.a); fetched {
		t.Error("the store kept hasFetched after the removal; uninstallEmojiCollection resets it")
	}
	before := len(e.calls.get("emoji.collections.list"))
	e.open(1)
	e.until("the packs again", func() bool { return len(e.calls.get("emoji.collections.list")) > before && e.d.cards() == 5 })
	if e.drew("Added") {
		t.Error("drew Added after the only installed pack went")
	}
}

// Under two packs Slack adds its "Stay tuned" card; a failed read draws
// nothing and is tried again on the next open.
func TestEmojiPacksSoonAndFailedRead(t *testing.T) {
	e := newEPK(t, func(fs *fakeslack.Server) {
		fs.SetEmojiPacks(fakeslack.DefaultEmojiPacks()[:1])
	})
	var mu sync.Mutex
	fail := true
	e.fs.SetHook(func(m string, f url.Values) (any, bool) {
		e.calls.add(m, epkFields(f))
		mu.Lock()
		defer mu.Unlock()
		if m == "emoji.collections.list" && fail {
			return map[string]any{"ok": false, "error": "fatal_error"}, true
		}
		return nil, false
	})
	e.open(1)
	e.until("the failed read", func() bool { return len(e.calls.get("emoji.collections.list")) == 1 })
	for i := 0; i < 20; i++ {
		e.frame()
	}
	if e.d.cards() != 0 || e.drew("Added") || e.drew("Stay tuned") {
		t.Errorf("drew packs after a failed read (drawn: %q)", e.texts)
	}
	if n := len(e.calls.get("emoji.collections.list")); n != 1 {
		t.Errorf("%d reads while the tab stayed open; Slack's content asks when it mounts, not every frame", n)
	}
	if _, fetched := epkPacks(e.h.a); fetched {
		t.Fatal("hasFetched stayed after the read failed")
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	e.m.Close()
	e.open(1)
	e.until("the one pack", func() bool { return e.d.cards() == 1 })
	e.until("Stay tuned", func() bool {
		return e.drew("Stay tuned") && slices.ContainsFunc(e.texts, func(s string) bool { return strings.Contains(s, "More emoji packs") })
	})
	if r := e.d.soon(); r.Min != image.Pt(240, 0) || r.Dx() != 224 || r.Dy() != 200 {
		t.Errorf("Stay tuned at %v, want the first row's second 224 × 200 card", r)
	}
}
