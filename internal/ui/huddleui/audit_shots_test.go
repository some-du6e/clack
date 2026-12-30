package huddleui

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/huddle"
	"github.com/some-du6e/clack/internal/huddle/avperm"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// The states docs/HUDDLES-AUDIT.md compares with Slack, against the fake
// Chime (nothing real is joined): the huddle window's title, toolbar,
// closed captions, ⋯ menu, informational banner and hidden self-view; the
// docked bar with the window closed and open; the sidebar row's huddle
// badge. The huddles-audit-shots workflow uploads them.
func TestHuddleShotsAudit(t *testing.T) {
	e := newShotEnv(t, false)
	s := e.join(nil, nil)
	// ⋯ › Show captions › Closed captions: startEventLog (the fake's
	// rooms.startTranscription), "Captions have been turned on.", then
	// the transcript
	e.c.ToggleClosedCaptions(s)
	st := waitState(t, s, "connected with a caption", func(st huddle.State) bool {
		return st.Phase == huddle.Connected && len(st.Captions) > 1 && st.Captions[0].Start && len(st.Participants) > 1
	})
	if title, sub := e.c.windowTitle(st); title != "Huddle in huddle-test" || sub != "2 people" {
		t.Fatalf("title %q / %q", title, sub)
	}

	withPictures(e) // the raise-hand half of the sticker pair is Slack's emoji image
	loadPictures(t, e, 620, 400, func(gtx C) { e.w.layout(gtx) })
	img := render(t, "audit-window", 620, 400, func(gtx C) { e.w.layout(gtx) })
	// the compact window: Leave ends the centred toolbar row, after ⋯
	right := image.Rect(e.w.moreBtn.Max.X, (400-winFooterH)*shotScale, e.w.moreBtn.Max.X+100*shotScale, (400-5)*shotScale)
	if n := pixeltest.Count(img, right, hudLeave, 12); n < 3000 {
		t.Fatalf("no Leave button after ⋯ (%d px)", n)
	}
	// the closed captions: a black box at the content's bottom left
	cc := image.Rect(8*shotScale, 200*shotScale, 310*shotScale, (400-56)*shotScale)
	if n := pixeltest.Count(img, cc, color.NRGBA{A: 0xff}, 8); n < 1500 {
		t.Fatalf("no caption box at the bottom left (%d px)", n)
	}

	// the ⋯ menu above its button
	e.w.toggleMore(s, s.State())
	if e.w.more == nil {
		t.Fatal("the ⋯ menu didn't open")
	}
	var labels []string
	for _, it := range e.c.moreMenu(s, s.State(), e.w) {
		if it.Label != "" {
			labels = append(labels, it.Label)
		}
	}
	want := []string{"Copy huddle link", "Go to #huddle-test", "Add topic", "Show captions", "Hide self-view", "Huddle preferences"}
	if len(labels) != len(want) {
		t.Fatalf("⋯ menu %q, want %q", labels, want)
	}
	for i := range want {
		if labels[i] != want[i] {
			t.Fatalf("⋯ menu %q, want %q", labels, want)
		}
	}
	render(t, "audit-window-more", 620, 400, func(gtx C) { e.w.layout(gtx) })
	e.w.more.Dismiss()
	e.w.more = nil

	// "Someone muted you." and Hide self-view's banner
	e.c.mu.Lock()
	e.c.win = e.w
	e.c.mu.Unlock()
	e.c.showBanner("Someone muted you.", "mic-off")
	render(t, "audit-window-banner", 620, 400, func(gtx C) { e.w.layout(gtx) })
	e.c.hideSelf.Store(true)
	e.c.showBannerLink("Self-view is hidden.", "eye-closed", "Undo", func() { e.c.hideSelf.Store(false) })
	render(t, "audit-window-hide-self", 620, 400, func(gtx C) { e.w.layout(gtx) })
	e.c.hideSelf.Store(false)

	// the dock: collapsed while the window is open, the full bar without it
	var ops op.Ops
	if h := e.c.DockHeight(shotCtx(&ops, 1000, 200)) / shotScale; h != dockCollapsed+dockPad {
		t.Fatalf("collapsed dock %d dp", h)
	}
	render(t, "audit-dock-collapsed", 1000, dockCollapsed+dockPad, func(gtx C) {
		theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
		e.c.LayoutDock(gtx, e.h.th)
	})
	e.c.mu.Lock()
	e.c.win = nil
	e.c.mu.Unlock()
	dock := render(t, "audit-dock", 1000, dockBar+dockPad, func(gtx C) {
		theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
		e.c.LayoutDock(gtx, e.h.th)
	})
	if n := pixeltest.Count(dock, image.Rect(800*shotScale, 0, 1000*shotScale, dockBar*shotScale), hudLeave, 12); n < 3000 {
		t.Fatalf("no Leave in the dock (%d px)", n)
	}

	// the sidebar row's badge, for a huddle you're in and one you aren't
	for _, dark := range []bool{false, true} {
		th := theme.New(dark)
		k := sbBadge[mode(th)]
		suffix := "light"
		if dark {
			suffix = "dark"
		}
		e.c.mu.Lock()
		e.c.live["C0OTHER"] = liveRoom{ID: "R2", Channel: "C0OTHER", Participants: []string{huddle.FakeRemoteUser, "U0THIRD"}}
		e.c.mu.Unlock()
		row := func(ch string) func(gtx C) {
			return func(gtx C) {
				theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, th.C.ChromeA)
				theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, th.C.SidebarBg)
				e.c.SidebarSuffix(gtx, th, ch, gtx.Constraints.Max.X-gtx.Dp(6), gtx.Constraints.Max.Y, false)
			}
		}
		img := render(t, "audit-sidebar-other-"+suffix, 220, 28, row("C0OTHER"))
		if n := pixeltest.Count(img, img.Bounds(), k.bg, 6); n < 400 {
			t.Fatalf("%s: no badge (%d px)", suffix, n)
		}
		render(t, "audit-sidebar-in-"+suffix, 220, 28, row(hcChannel))
	}
}

// Headless pictures of the huddle UI against the fake Chime: the pixel
// checks run where there is a GPU (CI: Mesa llvmpipe, CLACK_PIXEL_TESTS),
// and CLACK_SHOTS=<dir> also writes the PNGs (the huddle workflow uploads
// them).

type shotEnv struct {
	t  *testing.T
	c  *Controller
	w  *window
	h  *hcHost
	fk *huddle.Fake

	noShare bool // the fake's other person doesn't share their screen
}

func newShotEnv(t *testing.T, dark bool) *shotEnv {
	t.Helper()
	st := store.New("")
	st.PutUsers([]slack.User{
		{ID: huddle.FakeSelfUser, Name: "me", RealName: "Test Self"},
		{ID: huddle.FakeRemoteUser, Name: "remote", RealName: "Remote Example"},
	})
	st.PutConv(slack.Conversation{ID: hcChannel, Name: "huddle-test", IsChannel: true, IsMember: true, NumMembers: 2})
	app := core.New(slack.New(slack.Creds{}), st)
	if u, ok := st.User(huddle.FakeSelfUser); ok {
		app.S.Self = *u
	}
	e := &shotEnv{t: t, h: &hcHost{app: app, th: theme.New(dark)}}
	e.c = New(e.h)
	e.c.SelfID = huddle.FakeSelfUser
	w := &window{c: e.c, clicks: map[string]*widget.Clickable{}}
	w.th = theme.Bare(true)
	sh := theme.NewShaper()
	w.th.SetShapers(sh, sh)
	e.w = w
	return e
}

// join joins the fake meeting with the given microphone answer; nil
// access means a working tone microphone.
func (e *shotEnv) join(access func() <-chan avperm.Status, open func(func(string, ...any)) (huddle.Device, error)) *huddle.Session {
	e.t.Helper()
	clip, err := os.ReadFile(filepath.Join("..", "..", "huddle", "testdata", "testsrc-320x180.h264"))
	if err != nil {
		e.t.Fatal(err)
	}
	if e.noShare {
		clip = nil
	}
	e.fk = huddle.NewFake(clip, e.t.Errorf)
	e.t.Cleanup(e.fk.Close)
	o := huddle.Options{Client: e.fk.Caller(), SelfID: huddle.FakeSelfUser, Logf: e.t.Logf, OnChange: e.c.onSession}
	if access == nil {
		o.Device = huddle.NewToneDevice(440)
	} else {
		o.MicAccess, o.OpenAudio = access, open
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := huddle.Join(ctx, o, hcChannel)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(s.Leave)
	e.c.mu.Lock()
	e.c.s = s
	e.c.mu.Unlock()
	return s
}

const shotScale = 2

func shotCtx(ops *op.Ops, w, h int) layout.Context {
	return layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: shotScale, PxPerSp: shotScale},
		Constraints: layout.Exact(image.Pt(w*shotScale, h*shotScale)), Now: time.Now()}
}

// render draws f into a w×h dp picture (two frames: clicks and text
// measurement settle on the second).
func render(t *testing.T, name string, w, h int, f func(gtx C)) *image.RGBA {
	t.Helper()
	var ops op.Ops
	for i := 0; i < 2; i++ {
		ops.Reset()
		f(shotCtx(&ops, w, h))
	}
	img := pixeltest.Render(t, w*shotScale, h*shotScale, &ops)
	if dir := os.Getenv("CLACK_SHOTS"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		fp, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer fp.Close()
		if err := png.Encode(fp, img); err != nil {
			t.Fatal(err)
		}
	}
	return img
}

func waitState(t *testing.T, s *huddle.Session, what string, cond func(huddle.State) bool) huddle.State {
	t.Helper()
	deadline := time.Now().Add(25 * time.Second)
	for {
		st := s.State()
		if cond(st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s: %+v", what, st)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func deny() <-chan avperm.Status {
	ch := make(chan avperm.Status, 1)
	ch <- avperm.Denied
	return ch
}

func nullAudio(func(string, ...any)) (huddle.Device, error) { return huddle.NewToneDevice(0), nil }

func TestMicNoteFor(t *testing.T) {
	for _, m := range []huddle.MicStatus{huddle.MicDenied, huddle.MicRestricted, huddle.MicNoUsage, huddle.MicFailed, huddle.MicSilent} {
		n, ok := micNoteFor(huddle.State{Mic: m, MicErr: "boom"})
		if !ok || n.title == "" || n.body == "" || micShort(m) == "" {
			t.Fatalf("%v: no note", m)
		}
		if m == huddle.MicDenied && n.settings != avperm.SettingsURL(avperm.Mic) {
			t.Fatalf("denied: settings %q", n.settings)
		}
	}
	for _, m := range []huddle.MicStatus{huddle.MicOK, huddle.MicStarting} {
		if _, ok := micNoteFor(huddle.State{Mic: m}); ok {
			t.Fatalf("%v: a note", m)
		}
	}
	var b micBanner
	st := huddle.State{Mic: huddle.MicDenied}
	if _, ok := b.visible(st); !ok {
		t.Fatal("not visible")
	}
	b.dismissed = huddle.MicDenied
	if _, ok := b.visible(st); ok {
		t.Fatal("visible after dismissal")
	}
	if _, ok := b.visible(huddle.State{Mic: huddle.MicSilent}); !ok {
		t.Fatal("a new problem stays hidden")
	}
}

// The microphone was denied: the huddle window shows the banner over the
// stage, the sidebar bar a warning row, and the mic buttons a badge.
func TestHuddleShotsMicDenied(t *testing.T) {
	e := newShotEnv(t, false)
	s := e.join(deny, nullAudio)
	waitState(t, s, "connected, mic denied", func(st huddle.State) bool {
		return st.Phase == huddle.Connected && st.Mic == huddle.MicDenied
	})
	img := render(t, "window-mic-denied", 620, 400, func(gtx C) { e.w.layout(gtx) })
	// how it looks on a Mac: with the System Settings button
	goos, set := micGOOS, micSettings
	micGOOS = "darwin"
	micSettings = func(m avperm.Media) string {
		return "x-apple.systempreferences:com.apple.preference.security?Privacy_Microphone"
	}
	render(t, "window-mic-denied-macos", 620, 400, func(gtx C) { e.w.layout(gtx) })
	render(t, "dock-mic-denied-macos", 900, dockBar+barMicRow+4+dockPad, func(gtx C) {
		theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
		e.c.LayoutDock(gtx, e.h.th)
	})
	micGOOS, micSettings = goos, set
	top := image.Rect(0, 30*shotScale, 620*shotScale, 160*shotScale)
	if n := pixeltest.Count(img, top, hudWarn, 24); n < 20 {
		t.Fatalf("no warning icon in the window banner (%d px)", n)
	}
	if n := pixeltest.Count(img, top, hudWarnBg, 12); n < 2000 {
		t.Fatalf("no banner card (%d px)", n)
	}
	gtxH := func() int {
		var ops op.Ops
		return e.c.DockHeight(shotCtx(&ops, 900, 200)) / shotScale
	}()
	if gtxH != dockBar+barMicRow+4+dockPad {
		t.Fatalf("dock height %d dp", gtxH)
	}
	bar := render(t, "dock-mic-denied", 900, gtxH, func(gtx C) {
		theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
		e.c.LayoutDock(gtx, e.h.th)
	})
	if n := pixeltest.Count(bar, bar.Bounds(), hudWarn, 24); n < 20 {
		t.Fatalf("no warning over the dock (%d px)", n)
	}
}

// A working microphone: no banner.
func TestHuddleShotsMicOK(t *testing.T) {
	e := newShotEnv(t, false)
	s := e.join(nil, nil)
	waitState(t, s, "connected", func(st huddle.State) bool { return st.Phase == huddle.Connected })
	img := render(t, "window-mic-ok", 620, 400, func(gtx C) { e.w.layout(gtx) })
	// (the band stops short of the connection button: its bars are #1d1c1d too)
	if n := pixeltest.Count(img, image.Rect(0, 30*shotScale, 560*shotScale, 160*shotScale), hudWarnBg, 6); n > 200 {
		t.Fatalf("a banner with a working mic (%d px)", n)
	}
	var ops op.Ops
	if h := e.c.DockHeight(shotCtx(&ops, 900, 200)); h != (dockBar+dockPad)*shotScale {
		t.Fatalf("dock height %d", h)
	}
	if h := e.c.BarHeight(shotCtx(&ops, 260, 200)); h != 0 {
		t.Fatalf("a sidebar bar in a huddle (%d): the controls are the dock's", h)
	}
}

// The channel header's live huddle button: mint with faces, headphones and
// a bare count when you're not in it; solid jade with white headphones
// when you are. Never "Huddle N".
func TestHeaderShots(t *testing.T) {
	for _, dark := range []bool{false, true} {
		e := newShotEnv(t, dark)
		suffix := "light"
		page := color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
		if dark {
			suffix, page = "dark", color.NRGBA{R: 0x1a, G: 0x1d, B: 0x21, A: 0xff}
		}
		m := mode(e.h.th)
		draw := func(gtx C) {
			theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, page)
			off := op.Offset(image.Pt(gtx.Dp(8), gtx.Dp(6))).Push(gtx.Ops)
			e.c.HeaderPill(gtx, e.h.th, hcChannel, gtx.Dp(28))
			off.Pop()
		}

		// live, not in it: two people
		e.c.mu.Lock()
		e.c.live[hcChannel] = liveRoom{ID: "R1", Channel: hcChannel, Participants: []string{huddle.FakeRemoteUser, "U0THIRD"}}
		e.c.mu.Unlock()
		var ops op.Ops
		g := shotCtx(&ops, 160, 40)
		w := e.c.HeaderPillWidth(g, e.h.th, hcChannel) / shotScale
		// 2+8 faces(20+18.5) 8 icon 20, 4 + "2", 4, caret 20
		if w < 104 || w > 118 {
			t.Fatalf("live width %d dp", w)
		}
		img := render(t, "header-live-"+suffix, 160, 40, draw)
		pill := image.Rect(8*shotScale, 6*shotScale, (8+w)*shotScale, 34*shotScale)
		if n := pixeltest.Count(img, pill, hdrJade5[m], 3); n < pill.Dx()*pill.Dy()/4 {
			t.Fatalf("%s: live pill isn't jade-5 (%d px)", suffix, n)
		}
		if n := pixeltest.Count(img, pill, hdrJade100[m], 40); n < 30 {
			t.Fatalf("%s: no jade-100 ink (%d px)", suffix, n)
		}

		// in it: the fill, headphones only
		e.join(nil, nil)
		g = shotCtx(&ops, 160, 40)
		if w := e.c.HeaderPillWidth(g, e.h.th, hcChannel) / shotScale; w != 48 {
			t.Fatalf("in-huddle width %d dp, want 28+20", w)
		}
		img = render(t, "header-in-"+suffix, 160, 40, draw)
		pill = image.Rect(8*shotScale, 6*shotScale, 56*shotScale, 34*shotScale)
		if n := pixeltest.Count(img, pill, hdrJade50[m], 3); n < pill.Dx()*pill.Dy()/2 {
			t.Fatalf("%s: in-huddle button isn't jade-50 (%d px)", suffix, n)
		}
		if n := pixeltest.Count(img, pill, hdrJade5[m], 3); n > 10 {
			t.Fatalf("%s: mint left in the in-huddle button (%d px)", suffix, n)
		}
	}
}

func TestHeaderTip(t *testing.T) {
	e := newShotEnv(t, false)
	if got := e.c.headerTip(hcChannel, true, nil); got != "Leave huddle" {
		t.Fatal(got)
	}
	if got := e.c.headerTip(hcChannel, false, []string{"U1", "U2"}); got != "Join huddle in #huddle-test\n2 in the huddle" {
		t.Fatalf("%q", got)
	}
	if got := e.c.headerTip(hcChannel, false, []string{huddle.FakeSelfUser}); got != "Joined on another device\nJoin on this device" {
		t.Fatalf("%q", got)
	}
}

// gap-w23: the huddle window's leftovers against Slack's build
// 2cd9270e786c: HuddleStickerGrid (boot-shared Vw0B), HuddleLoungeMusicBanner
// (4ahz, fHBk) and the docked bar's useResponsiveHuddleToolbarButtons
// (render wjeI). Logic first; the pictures (huddles-audit-shots' w23-*)
// after, since pixeltest skips the rest of a test without a GPU.

func hasString(strs []string, want string) bool {
	for _, s := range strs {
		if s == want {
			return true
		}
	}
	return false
}

// ---- HuddleStickerGrid ----

func TestStickerGridLikeSlack(t *testing.T) {
	const W, H = 589, 351
	e, s := windowShotEnv(t, true, 2)
	e.w.tweak = nil
	var ops op.Ops
	e.w.layout(shotCtx(&ops, W, H))
	if e.w.stickBtn.Empty() {
		t.Fatal("no sticker caret in the toolbar")
	}
	e.w.click("stickers").Click()
	e.w.layout(shotCtx(&ops, W, H))
	g := e.w.stick
	if g == nil {
		t.Fatal("the caret didn't open the sticker grid")
	}
	// the grid's stickers: no On mobile, Audio-only or (without
	// huddles_music) DJ'ing
	var got []string
	for _, k := range e.c.gridStickers() {
		got = append(got, k.Emoji)
	}
	if want := "raised_hand coffee +1 -1 white_check_mark"; joinSp(got) != want {
		t.Fatalf("grid %q, want %q", joinSp(got), want)
	}
	e.h.app.SetExperimentGroup(ExpMusic, "on")
	if n := len(e.c.gridStickers()); n != 6 || e.c.gridStickers()[2].Emoji != "headphones" {
		t.Fatalf("huddles_music on: %d stickers, want DJ'ing third of 6", n)
	}
	if e.c.stickerLabel("headphones") != "DJ’ing" {
		t.Fatalf("headphones label %q", e.c.stickerLabel("headphones"))
	}
	e.h.app.SetExperimentGroup(ExpMusic, "off")
	// 360 wide; 12 + 18 + 4 of subtitle, three rows of 56 + 16, 8 below
	gtx := shotCtx(&ops, W, H)
	if sz, want := g.size(gtx, 5), image.Pt(360*shotScale, (34+3*72+8)*shotScale); sz != want {
		t.Fatalf("card %v, want %v", sz, want)
	}
	e.w.layout(shotCtx(&ops, W, H))
	if want := e.w.stickBtn.Min.Y + e.w.barTop - sgOffsetY*shotScale; g.card.Max.Y != want {
		t.Errorf("card %v ends at %d, want 5px above the caret (%d)", g.card, g.card.Max.Y, want)
	}
	strs := hudStrings(hudSurface{w: W, h: H, draw: func(gtx C) { e.w.layout(gtx) }})
	for _, want := range []string{"Stickers stay on until you remove them.", "Raise hand", "Be right back", "Yes", "No", "Done"} {
		if !hasString(strs, want) {
			t.Errorf("the grid didn't draw %q (drew %q)", want, strs)
		}
	}
	for _, not := range []string{"On mobile", "Audio-only", "DJ’ing"} {
		if hasString(strs, not) {
			t.Errorf("the grid drew %q", not)
		}
	}
	// a pick puts the sticker on and closes the grid
	g.pick("coffee").Click()
	e.w.layout(shotCtx(&ops, W, H))
	if e.w.stick != nil {
		t.Fatal("a pick left the grid open")
	}
	waitState(t, s, "the coffee sticker", func(st huddle.State) bool { return s.Sticker() == "coffee" })
	// the close button closes it
	e.w.toggleStickers()
	e.w.layout(shotCtx(&ops, W, H))
	e.w.stick.close.Click()
	e.w.layout(shotCtx(&ops, W, H))
	if e.w.stick != nil {
		t.Fatal("the close button left the grid open")
	}

	// the dock's caret opens the same grid over the main window, and
	// toggles it
	oh := &overlayHost{hcHost: *e.h}
	e.c.h = oh
	st := s.State()
	e.c.dockClick(shotCtx(&ops, 1000, 100), "stickers", s, st, image.Rect(500, 10, 528, 50))
	if len(oh.shown) != 1 {
		t.Fatalf("the dock's caret showed %d overlays", len(oh.shown))
	}
	dg, ok := oh.shown[0].(*stickerGrid)
	if !ok {
		t.Fatalf("dock overlay %T, want the sticker grid", oh.shown[0])
	}
	var caretOn bool
	for _, k := range e.c.dockCtls(st) {
		if k.id == "stickers" {
			caretOn = k.on
		}
	}
	if !caretOn {
		t.Error("the dock's caret isn't toggled on with the grid open")
	}
	e.c.dockClick(shotCtx(&ops, 1000, 100), "stickers", s, st, image.Rect(500, 10, 528, 50))
	if !dg.Dismissed() {
		t.Error("a second click on the dock's caret didn't close the grid")
	}

	// pictures: the window's grid (the window is dark in both modes), with
	// Be right back selected, and the dock's on the main window's theme
	e.c.h = e.h
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		e.h.th = theme.New(dark)
		withPictures(e)
		e.w.toggleStickers()
		settle(t, e, W, H)
		draw := func(gtx C) { e.w.layout(gtx) }
		loadPictures(t, e, W, H, draw)
		img := render(t, "w23-sticker-grid-window-"+mode, W, H, draw)
		g := e.w.stick
		// the selected tile (Be right back, second) is base-inv-hgl-2
		cell := image.Rect(g.card.Max.X-170*shotScale, g.card.Min.Y+44*shotScale, g.card.Max.X-12*shotScale, g.card.Min.Y+96*shotScale)
		if n := pixeltest.Count(img, cell, dtColor(e.w.th, "base-inv-hgl-2"), 8); n < cell.Dx()*cell.Dy()/3 {
			t.Errorf("%s: the selected sticker isn't base-inv-hgl-2 (%d px)", mode, n)
		}
		// an unselected tile (Raise hand, first) is ctr-sec
		cell0 := image.Rect(g.card.Min.X+12*shotScale, g.card.Min.Y+44*shotScale, g.card.Min.X+170*shotScale, g.card.Min.Y+96*shotScale)
		if n := pixeltest.Count(img, cell0, dtColor(e.w.th, "ctr-sec"), 8); n < cell0.Dx()*cell0.Dy()/3 {
			t.Errorf("%s: a sticker tile isn't ctr-sec (%d px)", mode, n)
		}
		e.w.closeMenus()

		const MW, MH = 1000, 520
		dock := newStickerGrid(e.c, &overlayHost{hcHost: *e.h}, image.Rect(560*shotScale, (MH-50)*shotScale, 588*shotScale, (MH-10)*shotScale))
		draw = func(gtx C) {
			theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, e.h.th.C.Bg)
			dock.Layout(gtx)
		}
		loadPictures(t, e, MW, MH, draw)
		img = render(t, "w23-sticker-grid-dock-"+mode, MW, MH, draw)
		in := image.Rect(dock.card.Min.X+4*shotScale, dock.card.Min.Y+4*shotScale, dock.card.Max.X-40*shotScale, dock.card.Min.Y+30*shotScale)
		if n := pixeltest.Count(img, in, popups.ColorsOf(e.h.th).EmojiBg, 6); n < in.Dx()*in.Dy()/2 {
			t.Errorf("%s: the dock's grid card isn't sk_primary_background (%d px)", mode, n)
		}
	}
}

func joinSp(s []string) string {
	out := ""
	for i, v := range s {
		if i > 0 {
			out += " "
		}
		out += v
	}
	return out
}

// ---- HuddleLoungeMusicBanner ----

// soloEnv is a shot env alone in the fake huddle with the lounge music on
// after 1 s.
func soloEnv(t *testing.T, dark bool) (*shotEnv, *huddle.Session, *avHooks) {
	t.Helper()
	hk := installAVHooks(t)
	e := newShotEnv(t, dark)
	withPictures(e)
	setPrefs(e.h.app, map[string]any{"huddles_play_music_when_last": true, "huddles_play_music_timeout": 1})
	e.fk = huddle.NewFake(nil, t.Errorf)
	t.Cleanup(e.fk.Close)
	e.fk.SoloRoom()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// no OnChange: rooms.join lists the other person even in a solo room,
	// so the session's own ticks would read "together"; the test drives
	// musicTick with the alone state, as TestHuddleLoungeMusic does
	s, err := huddle.Join(ctx, huddle.Options{Client: e.fk.Caller(), SelfID: huddle.FakeSelfUser, Device: huddle.NewToneDevice(440),
		Logf: t.Logf, OnChange: func() {}}, hcChannel)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Leave)
	e.c.mu.Lock()
	e.c.s = s
	e.c.mu.Unlock()
	waitState(t, s, "connected", func(st huddle.State) bool { return st.Phase == huddle.Connected })
	e.c.sessionStarted(s)
	e.c.av.mu.Lock()
	e.c.av.together, e.c.av.alone = false, false // as if just joined
	e.c.av.mu.Unlock()
	e.c.musicTick(s, huddle.State{Phase: huddle.Connected, Participants: []huddle.Participant{{UserID: huddle.FakeSelfUser, Self: true}}})
	avWaitFor(t, "the lounge music", func() bool { return e.c.MusicPlaying() && s.LocalPlaying() })
	return e, s, hk
}

type prefLog struct {
	mu  sync.Mutex
	got map[string]any
}

// stubPrefs records pref writes and applies them on top of base (the
// prefs the test set; setPrefs replaces the whole set).
func stubPrefs(t *testing.T, base map[string]any) *prefLog {
	l := &prefLog{got: map[string]any{}}
	old := prefWriter
	t.Cleanup(func() { prefWriter = old })
	prefWriter = func(app *core.App, name string, v any) error {
		l.mu.Lock()
		l.got[name] = v
		base[name] = v
		all := map[string]any{}
		for k, x := range base {
			all[k] = x
		}
		l.mu.Unlock()
		setPrefs(app, all)
		return nil
	}
	return l
}

func (l *prefLog) get(name string) (any, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	v, ok := l.got[name]
	return v, ok
}

func TestLoungeBannerLikeSlack(t *testing.T) {
	const W, H = 589, 351
	pl := stubPrefs(t, map[string]any{"huddles_play_music_when_last": true, "huddles_play_music_timeout": 1})
	e, s, hk := soloEnv(t, true)
	if !e.c.LoungeBanner() {
		t.Fatal("no banner with the music on")
	}
	var ops op.Ops
	now := time.Now()
	gtx := shotCtx(&ops, W, H)
	gtx.Now = now
	// the first 15 s: the info line, its divider, the player: 12 + 22 +
	// 8 + 1 + 8 + 22 + 12
	r := image.Rect(gtx.Dp(4), gtx.Dp(winTitleH+4), gtx.Dp(W-4), gtx.Dp(winTitleH+4))
	if h := e.w.layoutLounge(gtx, s, r); h != (12+22+8+1+8+22+12)*shotScale {
		t.Fatalf("banner %d px, want 85 dp", h)
	}
	strs := hudStrings(hudSurface{w: W, h: H, draw: func(gtx C) { e.w.layout(gtx) }})
	for _, want := range []string{"You’re the only one in this huddle. Enjoy the tranquility.", "Smooth Jazz"} {
		if !hasString(strs, want) {
			t.Errorf("the window didn't draw %q (drew %q)", want, strs)
		}
	}
	// after 15 s the info line is gone for this huddle: the player alone,
	// at c-banner's 48px
	ops.Reset()
	gtx = shotCtx(&ops, W, H)
	gtx.Now = now.Add(15*time.Second + time.Millisecond)
	if h := e.w.layoutLounge(gtx, s, r); h != 48*shotScale {
		t.Fatalf("after 15 s the banner is %d px, want 48 dp", h)
	}
	e.c.av.mu.Lock()
	gone := e.c.av.infoGone
	e.c.av.mu.Unlock()
	if !gone {
		t.Fatal("isLoungeMusicBannerDismissed not set after 15 s")
	}
	// an unmount cancels the timer (it never fired here): a new mount
	// starts it again
	e.c.av.mu.Lock()
	e.c.av.infoGone = false
	e.c.av.mu.Unlock()
	e.c.loungeUnmount(lmWindow)
	if ok, until := e.c.loungeInfo(lmDock, now); !ok || !until.Equal(now.Add(lmInfoFor)) {
		t.Fatalf("a new mount: info %v until %v", ok, until)
	}

	// the song menu: Choose a song, the nine songs (no Miles Davis without
	// the experiment, which core's defaults turn on as the account has
	// it), Settings ›
	e.h.app.SetExperimentGroup(ExpMilesDavis, "off")
	items := e.c.musicMenu()
	if items[0].Header != "Choose a song" || len(items) != 1+9+2 {
		t.Fatalf("menu %d rows, first %+v", len(items), items[0])
	}
	if !items[4].Checked || items[4].Label != "Smooth Jazz" {
		t.Errorf("Smooth Jazz (jazz, the default) isn't checked: %+v", items[4])
	}
	set := items[len(items)-1]
	if set.Label != "Settings" || len(set.Sub) != 7 || set.Sub[0].Header != "Play music when alone in a huddle…" ||
		!set.Sub[1].Checked || set.Sub[5].Label != "Never play music" || set.Sub[5].Checked || set.Sub[6].Header != "You can undo this later in preferences." {
		t.Fatalf("Settings › %+v", set.Sub)
	}
	e.h.app.SetExperimentGroup(ExpMilesDavis, "on")
	if items := e.c.musicMenu(); len(items) != 1+12+2 || items[1].Label != "So What by Miles Davis" {
		t.Fatalf("huddles_miles_davis: %d rows, then %q", len(items), items[1].Label)
	}
	e.h.app.SetExperimentGroup(ExpMilesDavis, "off")

	// Turn off music: the music and the banner go for the rest of the
	// huddle; the alone notice coming back doesn't restart it
	e.c.StopLoungeMusic()
	if e.c.MusicPlaying() || s.LocalPlaying() || e.c.LoungeBanner() {
		t.Fatal("music on after Turn off music")
	}
	e.c.startMusic(s)
	if e.c.MusicPlaying() {
		t.Fatal("the music came back after you turned it off")
	}
	// a song pick plays it, clears the stop and saves the pref
	e.c.PlaySong("subway")
	avWaitFor(t, "Subway Music", func() bool { return e.c.MusicPlaying() && s.LocalPlaying() })
	if got := hk.songs(); got[len(got)-1] != "subway_music-ff03dfb.mp3" {
		t.Fatalf("loaded %v", got)
	}
	avWaitFor(t, "the song pref", func() bool { v, ok := pl.get("huddles_music_player_song_key"); return ok && v == "subway" })
	if e.c.trackName() != "Subway Music" {
		t.Errorf("trigger reads %q", e.c.trackName())
	}
	// Never play music turns the pref off and stops it
	set = e.c.musicMenu()[len(e.c.musicMenu())-1]
	set.Sub[5].Do()
	avWaitFor(t, "the music stopping", func() bool { return !e.c.MusicPlaying() })
	if v, _ := pl.get("huddles_play_music_when_last"); v != false {
		t.Fatalf("huddles_play_music_when_last %v", v)
	}
	if err := prefWriter(e.h.app, "huddles_play_music_when_last", true); err != nil {
		t.Fatal(err)
	}
	e.c.PlaySong("jazz")
	// the song pref saves asynchronously and the trigger reads it
	avWaitFor(t, "jazz", func() bool { return e.c.MusicPlaying() && e.c.trackName() == "Smooth Jazz" })

	// the dock (window closed): the player alone above the card, and the
	// stop button there works too
	if e.c.WindowOpen() {
		t.Fatal("window open in the shot env")
	}
	gd := shotCtx(&ops, 1000, 200)
	if got, want := e.c.dockLoungeHeight(gd, e.h.th, gd.Dp(1000-2*dockPad)), (48+4)*shotScale; got != want {
		t.Fatalf("dock banner %d px, want 48 + 4 dp", got)
	}
	if got, want := e.c.DockHeight(gd), (dockBar+48+4+dockPad)*shotScale; got != want {
		t.Fatalf("dock %d px, want %d", got, want)
	}
	dstr := hudStrings(hudSurface{w: 1000, h: dockBar + 48 + 4 + dockPad, draw: func(gtx C) { e.c.LayoutDock(gtx, e.h.th) }})
	if hasString(dstr, "You’re the only one in this huddle. Enjoy the tranquility.") || !hasString(dstr, "Smooth Jazz") {
		t.Errorf("dock drew %q, want the player without the info line", dstr)
	}

	// pictures: the window with the info line and without, the dock, in
	// light and dark
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		e.h.th = theme.New(dark)
		withPictures(e)
		e.c.av.mu.Lock()
		e.c.av.infoGone, e.c.av.infoOwner, e.c.av.infoUntil = false, "", time.Time{}
		e.c.av.mu.Unlock()
		e.w.lounge.shown = false
		draw := func(gtx C) { e.w.layout(gtx) }
		loadPictures(t, e, W, H, draw)
		img := render(t, "w23-lounge-window-"+mode, W, H, draw)
		top := image.Rect(8*shotScale, (winTitleH+8)*shotScale, (W-8)*shotScale, (winTitleH+14)*shotScale)
		if n := pixeltest.Count(img, top, bannerBg, 6); n < top.Dx()*top.Dy()/2 {
			t.Errorf("%s: no base-inv-pry banner under the title (%d px)", mode, n)
		}
		render(t, "w23-lounge-window-later-"+mode, W, H, func(gtx C) {
			gtx.Now = time.Now().Add(16 * time.Second)
			e.w.layout(gtx)
		})
		dh := dockBar + 48 + 4 + dockPad
		dock := func(gtx C) {
			theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
			e.c.LayoutDock(gtx, e.h.th)
		}
		loadPictures(t, e, 1000, dh, dock)
		img = render(t, "w23-lounge-dock-"+mode, 1000, dh, dock)
		bb := image.Rect(20*shotScale, 4*shotScale, 300*shotScale, 8*shotScale)
		if n := pixeltest.Count(img, bb, loungeInks(lmDock).bg, 6); n < bb.Dx()*bb.Dy()/2 {
			t.Errorf("%s: no banner above the dock's card (%d px)", mode, n)
		}
	}
}

// ---- useResponsiveHuddleToolbarButtons ----

func TestDockResponsiveButtonsLikeSlack(t *testing.T) {
	var ops op.Ops
	gtx := shotCtx(&ops, 1000, 100)
	dp := func(v int) int { return v * shotScale }
	for _, c := range []struct {
		w, max, want int
		cam          bool
	}{
		{500, 7, 7, true}, {486, 7, 7, true}, {485, 7, 6, true}, {438, 7, 6, true}, {400, 7, 5, true},
		{300, 7, 4, true}, {250, 7, 3, true}, {200, 7, 2, true}, {100, 7, 1, true}, {50, 7, 1, true},
		{366, 6, 6, false}, {320, 6, 5, false}, {200, 6, 3, false}, {77, 6, 1, false},
	} {
		if got := respCount(gtx, dp(c.w), c.max, dockBreakpoints(c.cam)); got != c.want {
			t.Errorf("width %d (camera %v): %d buttons, want %d", c.w, c.cam, got, c.want)
		}
	}
	comps := [][]ctl{{{id: "mic", seg: segMain}, {id: "micmenu", seg: segCaret}}, {{id: "camera", seg: segMain}, {id: "videomenu", seg: segCaret}},
		{{id: "share"}}, {{id: "hand", seg: segMain}, {id: "stickers", seg: segCaret}}, {{id: "react"}}, {{id: "thread"}}, {{id: "more"}}}
	ids := func(cs [][]ctl) string {
		var out []string
		for _, k := range cs {
			out = append(out, k[0].id)
		}
		return joinSp(out)
	}
	if got := ids(sliceComps(comps, 4)); got != "mic camera share more" {
		t.Fatalf("slice 4: %q", got)
	}
	if got := ids(sliceComps(comps, 1)); got != "more" {
		t.Fatalf("slice 1: %q", got)
	}
	// all seven are 408dp: 3 segmented of 64 + 8, 4 of 40 + 8
	if w := compsWidth(gtx, comps); w != dp(3*72+4*48) {
		t.Fatalf("row %d px, want 408 dp", w)
	}
	// the hook: every button until the debounced observer has measured
	t0 := time.Now()
	var r dockResp
	frame := func(at time.Duration, w int) string {
		ops.Reset()
		g := shotCtx(&ops, 1000, 100)
		return ids(r.layout(g, t0.Add(at), dp(w), comps, dockBpsCamera))
	}
	all := "mic camera share hand react thread more"
	if got := frame(0, 400); got != all {
		t.Fatalf("first frame %q, want every button", got)
	}
	if got := frame(100*time.Millisecond, 400); got != all {
		t.Fatalf("inside the debounce %q", got)
	}
	if got := frame(260*time.Millisecond, 400); got != "mic camera share hand more" {
		t.Fatalf("400 dp after the debounce: %q, want 5", got)
	}
	// growing within the step shows them all again while they fit
	frame(time.Second, 420)
	if got := frame(time.Second+260*time.Millisecond, 420); got != all {
		t.Fatalf("grown to 420 dp: %q, want every button (408 dp fit)", got)
	}
	// shrinking below the row re-picks
	frame(2*time.Second, 404)
	if got := frame(2*time.Second+260*time.Millisecond, 404); got != "mic camera share hand more" {
		t.Fatalf("shrunk to 404 dp: %q", got)
	}
	frame(3*time.Second, 200)
	if got := frame(3*time.Second+260*time.Millisecond, 200); got != "mic more" {
		t.Fatalf("200 dp: %q", got)
	}
	// the grid: minmax(0,1fr) minmax(0,2fr) minmax(max-content,1fr), gap 16
	if c1, c2 := dockColumns(980, 168, 16); c1 != 237 || c2 != 474 {
		t.Fatalf("980 wide: %d / %d, want 1fr = 237", c1, c2)
	}
	if c1, c2 := dockColumns(600, 168, 16); c1 != (568-168)/3 || c2 != 2*((568-168)/3) {
		t.Fatalf("600 wide (right column at its content): %d / %d", c1, c2)
	}

	// the bar at three widths, light and dark: Leave stays; ⋯ stays last
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		e, s := windowShotEnv(t, dark, 2)
		withPictures(e) // the dock's raise-hand is Slack's emoji image
		e.c.mu.Lock()
		e.c.win = nil
		e.c.mu.Unlock()
		if !e.c.videoAllowed() {
			t.Fatal("the shot env has no camera button")
		}
		_ = s
		// the middle column at 1200, 1000, 760 and 560 dp: 570, 470, 350
		// and 242 dp (the right column's 136 dp: the window button and
		// Leave with their margins), so 7, 6, 5 and 3 buttons
		for _, w := range []int{1200, 1000, 760, 560} {
			dh := dockBar + dockPad
			at := time.Now()
			draw := func(gtx C) {
				gtx.Now = at
				theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
				e.c.LayoutDock(gtx, e.h.th)
			}
			loadPictures(t, e, w, dh, draw)
			at = at.Add(time.Second) // past the debounce
			var ops op.Ops
			g := shotCtx(&ops, w, dh)
			g.Now = at
			e.c.LayoutDock(g, e.h.th)
			r := e.c.dock.resp
			n := r.max
			if !r.showAll {
				n = r.visible
			}
			want := map[int]int{1200: 7, 1000: 6, 760: 5, 560: 3}[w]
			if n != want {
				t.Errorf("%s %d dp: %d buttons, want %d", mode, w, n, want)
			}
			render(t, "w23-dock-"+mode+"-"+itoa(w), w, dh, draw)
		}
	}
}

// gap-w9's pictures (huddles-audit-shots), light and dark: the compact
// window with Video settings open, with Leave options open (an external
// guest in the huddle, you its host), and with the quick picker's
// Reactions tab; the docked bar with the segmented camera and Leave, and
// its quick picker over the main window.
func TestHuddleShotsW9(t *testing.T) {
	const W, H = 589, 351
	old := listCameras
	listCameras = func() []huddle.VideoDevice { return []huddle.VideoDevice{{ID: "cam-1", Name: "FaceTime HD Camera"}} }
	t.Cleanup(func() { listCameras = old })
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		e, s := windowShotEnv(t, dark, 2)
		e.h.th.Images = e.h.imgs // the dock draws with the main theme
		app := e.h.app
		app.SetExperimentGroup(extHuddles, "on")
		remote, _ := app.S.User(huddle.FakeRemoteUser)
		g := *remote
		g.IsRestricted, g.RestrictedUserType = true, "external_guest"
		app.S.PutUsers([]slack.User{g})
		app.S.PutConv(slack.Conversation{ID: hcChannel, Name: "huddle-test", IsChannel: true, IsMember: true, NumMembers: 2, Creator: huddle.FakeSelfUser})
		settle(t, e, W, H)
		var ops op.Ops
		e.w.layout(shotCtx(&ops, W, H))

		// Video settings above the camera's caret
		e.w.toggleVideo(s, s.State())
		img := render(t, "w9-window-video-"+mode, W, H, func(gtx C) { e.w.layout(gtx) })
		if e.w.videoBtn.Empty() || e.w.video == nil {
			t.Fatalf("%s: no Video settings caret or menu", mode)
		}
		// the caret is toggled on while its menu is open (hudBtnOn)
		vb := e.w.videoBtn.Add(image.Pt(0, e.w.barTop))
		if n := pixeltest.Count(img, vb, hudBtnOn, 12); n < vb.Dx()*vb.Dy()/3 {
			t.Errorf("%s: the Video settings caret isn't toggled on (%d px)", mode, n)
		}
		e.w.closeMenus()

		// Leave options: the segmented Leave and its menu
		e.w.layout(shotCtx(&ops, W, H))
		if e.w.leaveBtn.Empty() {
			t.Fatalf("%s: Leave isn't segmented with an external guest in the huddle", mode)
		}
		e.w.toggleLeaveOptions(s)
		img = render(t, "w9-window-leave-"+mode, W, H, func(gtx C) { e.w.layout(gtx) })
		lb := e.w.leaveBtn.Add(image.Pt(0, e.w.barTop))
		if n := pixeltest.Count(img, lb, hudLeave, 12); n < lb.Dx()*lb.Dy()/3 {
			t.Errorf("%s: the Leave options caret isn't red (%d px)", mode, n)
		}
		e.w.closeMenus()

		// the quick picker's Reactions tab
		e.w.toggleQuick(s)
		settle(t, e, W, H) // the picker's emoji pictures
		img = render(t, "w9-window-quick-"+mode, W, H, func(gtx C) { e.w.layout(gtx) })
		q := e.w.quick
		if q == nil {
			t.Fatalf("%s: the quick picker closed", mode)
		}
		bg := popups.ColorsOf(e.w.th).EmojiBg
		in := q.card.Inset(8 * shotScale)
		if n := pixeltest.Count(img, in, bg, 6); n < in.Dx()*in.Dy()/4 {
			t.Errorf("%s: the quick picker card isn't sk_primary_background (%d px)", mode, n)
		}
		e.w.closeMenus()

		// the docked bar (window closed): segmented camera and Leave
		e.c.mu.Lock()
		e.c.win = nil
		e.c.mu.Unlock()
		oh := &overlayHost{hcHost: *e.h}
		e.c.h = oh
		dock := func(gtx C) {
			theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
			e.c.LayoutDock(gtx, e.h.th)
		}
		loadPictures(t, e, 1000, dockBar+dockPad, dock) // the faces and the raise-hand
		img = render(t, "w9-dock-"+mode, 1000, dockBar+dockPad, dock)
		right := image.Rect(820*shotScale, 0, 1000*shotScale, dockBar*shotScale)
		if n := pixeltest.Count(img, right, hudLeave, 12); n < 3000 {
			t.Errorf("%s: no Leave in the dock (%d px)", mode, n)
		}
		// its emoji button's quick picker over the main window
		const MH = 520
		e.c.dockClick(shotCtx(&ops, 1000, MH), "react", s, s.State(), image.Rect(560*shotScale, (MH-50)*shotScale, 600*shotScale, (MH-10)*shotScale))
		if len(oh.shown) == 0 {
			t.Fatalf("%s: the dock's emoji button opened nothing", mode)
		}
		ov := oh.shown[len(oh.shown)-1]
		render(t, "w9-dock-quick-"+mode, 1000, MH, func(gtx C) {
			theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, e.h.th.C.Bg)
			// the client's bottom row under the dock, as in the other dock shots
			theme.Fill(gtx, image.Rect(0, gtx.Dp(MH-dockBar-dockPad), gtx.Constraints.Max.X, gtx.Constraints.Max.Y), hudFrame)
			off := op.Offset(image.Pt(0, gtx.Dp(MH-dockBar-dockPad))).Push(gtx.Ops)
			g := gtx
			g.Constraints.Max.Y = gtx.Dp(dockBar + dockPad)
			e.c.LayoutDock(g, e.h.th)
			off.Pop()
			ov.Layout(gtx)
		})
		ov.(*quickPicker).Dismiss()
	}
}

// withPictures gives a shot env the shots' picture cache, on the hosts
// and the window's theme, as the real huddle window copies the main
// theme's images (window.go run): the toolbar's raise-hand and the
// stickers draw Slack's emoji images.
func withPictures(e *shotEnv) {
	e.h.imgs = imgcache.New(shotPictures, "", nil)
	e.w.th.Images = e.h.imgs
	e.h.th.Images = e.h.imgs
}

// loadPictures lays draw out until no picture is pending.
func loadPictures(t *testing.T, e *shotEnv, w, h int, draw func(gtx C)) {
	t.Helper()
	var ops op.Ops
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		ops.Reset()
		draw(shotCtx(&ops, w, h))
		if e.h.imgs.Pending() == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%d pictures still pending", e.h.imgs.Pending())
}

// gap-w9: the huddle toolbar's segmented camera button and its Video
// settings menu (LnqA, DU15), Leave options' End huddle for all (4tmx,
// OsUf, 8ksj, PdsW) and the emoji button's quick picker with its
// Reactions tab (Vw0B). Slack's modules from build d3de3a487b1c.

// menuShape is a menu's rows as text: [header], ---, label (* checked).
func menuShape(items []popups.MenuItem) string {
	var out []string
	for _, it := range items {
		switch {
		case it.Separator:
			out = append(out, "---")
		case it.Header != "":
			out = append(out, "["+it.Header+"]")
		default:
			l := it.Label
			if it.Checked {
				l += "*"
			}
			if it.Danger {
				l += " (danger)"
			}
			out = append(out, l)
		}
	}
	return strings.Join(out, " | ")
}

func ctlShape(cs []ctl) string {
	var out []string
	for _, c := range cs {
		s := c.id + ":" + c.icon
		if c.on {
			s += "+on"
		}
		switch c.seg {
		case segMain:
			s += "/main"
		case segCaret:
			s += "/caret"
		}
		out = append(out, s+" «"+c.tip+"»")
	}
	return strings.Join(out, " ")
}

// HuddleToolbarCameraButton: the camera half and the Video settings caret;
// I4aw's videoLabel is the tooltip; 7d+n's video-filled while on; the
// caret is on while its menu is open or the camera is on. 9d6D draws the
// button only when isHuddlesVideoEnabledForOrgWorkspaces holds.
func TestCameraButtonLikeSlack(t *testing.T) {
	e := newShotEnv(t, false)
	old := cameraSupported
	cameraSupported = func() bool { return true }
	t.Cleanup(func() { cameraSupported = old })
	cases := []struct {
		cam  huddle.CameraState
		open bool
		want string
	}{
		{huddle.CameraOff, false, "camera:video-off/main «Turn on video» videomenu:caret-up/caret «Video settings»"},
		{huddle.CameraOff, true, "camera:video-off/main «Turn on video» videomenu:caret-down+on/caret «Video settings»"},
		{huddle.CameraStarting, false, "camera:video/main «Turn off video» videomenu:caret-up/caret «Video settings»"},
		{huddle.CameraOn, false, "camera:video-filled+on/main «Turn off video» videomenu:caret-up+on/caret «Video settings»"},
	}
	for _, k := range cases {
		st := huddle.State{Camera: huddle.CameraStatus{State: k.cam}}
		if got := ctlShape(e.c.cameraCtls(st, k.open)); got != k.want {
			t.Errorf("%v open=%v:\n got %s\nwant %s", k.cam, k.open, got, k.want)
		}
	}
	// allow_huddles_video: off hides the button; a loaded set without it
	// keeps it (Clack can't tell a pref team.prefs.get leaves out)
	e.h.app.SetTeamPrefs(map[string]json.RawMessage{"allow_huddles_video": json.RawMessage(`false`)})
	if got := e.c.cameraCtls(huddle.State{}, false); len(got) != 0 {
		t.Errorf("allow_huddles_video false: %s", ctlShape(got))
	}
	// an external guest in an external huddle gets video anyway (cB5s U)
	e.h.app.SetExperimentGroup(extHuddles, "on")
	me, _ := e.h.app.S.User(huddle.FakeSelfUser)
	g := *me
	g.IsRestricted, g.RestrictedUserType = true, "external_guest"
	e.h.app.S.PutUsers([]slack.User{g})
	if got := e.c.cameraCtls(huddle.State{}, false); len(got) != 2 {
		t.Errorf("external guest: %s", ctlShape(got))
	}
	e.h.app.S.PutUsers([]slack.User{*me})
	e.h.app.SetExperimentGroup(extHuddles, "")
	e.h.app.SetTeamPrefs(map[string]json.RawMessage{"allow_huddles_video": json.RawMessage(`true`)})
	if got := e.c.cameraCtls(huddle.State{}, false); len(got) != 2 {
		t.Errorf("allow_huddles_video true: %s", ctlShape(got))
	}
	e.h.app.SetTeamPrefs(map[string]json.RawMessage{})
	if got := e.c.cameraCtls(huddle.State{}, false); len(got) != 2 {
		t.Errorf("prefs without allow_huddles_video: %s", ctlShape(got))
	}
}

// HuddleVideoDevicesMenu: the Video header and useCameraSettingsMenuItems'
// radio rows (or "No cameras found"), a separator, then
// useAVPreferencesSettingsMenuItem (not for an external guest).
func TestVideoMenuLikeSlack(t *testing.T) {
	e := newShotEnv(t, false)
	old := listCameras
	t.Cleanup(func() { listCameras = old })
	listCameras = func() []huddle.VideoDevice { return []huddle.VideoDevice{{ID: "cam-1", Name: "FaceTime HD Camera"}} }
	if got, want := menuShape(e.c.videoMenu(nil)), "[Video] | FaceTime HD Camera* | --- | Audio & video preferences"; got != want {
		t.Errorf("one camera:\n got %s\nwant %s", got, want)
	}
	listCameras = func() []huddle.VideoDevice { return nil }
	if got, want := menuShape(e.c.videoMenu(nil)), "[Video] | No cameras found | --- | Audio & video preferences"; got != want {
		t.Errorf("no camera:\n got %s\nwant %s", got, want)
	}
	for _, it := range e.c.videoMenu(nil) {
		if it.Label != "" && !it.Radio {
			t.Errorf("%q isn't a radio row (Slack's type: \"radio\")", it.Label)
		}
	}
	e.h.app.SetTeamPrefs(map[string]json.RawMessage{"allow_huddles_video": json.RawMessage(`false`)})
	if got, want := menuShape(e.c.videoMenu(nil)), "Audio & video preferences"; got != want {
		t.Errorf("video off:\n got %s\nwant %s", got, want)
	}
	// the preferences row opens Preferences › Audio & video
	e.h.app.SetTeamPrefs(map[string]json.RawMessage{})
	ph := &prefsHost{hcHost: *e.h}
	e.c.h = ph
	for _, it := range e.c.videoMenu(nil) {
		if it.Label == "Audio & video preferences" {
			it.Do()
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for ph.section() == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := ph.section(); got != "video_audio" {
		t.Errorf("Audio & video preferences opened %q", got)
	}
}

// prefsHost records OpenPreferences (and runs Post at once).
type prefsHost struct {
	hcHost
	mu sync.Mutex
	at string
}

func (h *prefsHost) Post(f func()) { f() }
func (h *prefsHost) OpenPreferences(section string) {
	h.mu.Lock()
	h.at = section
	h.mu.Unlock()
}
func (h *prefsHost) section() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.at
}

// canEndExternalHuddleForAll (8ksj j): external_huddles on, you aren't a
// guest, an external guest is in the huddle, and you're its host (the
// channel's creator: Clack has no calendar huddles' hostId).
func TestCanEndForAllLikeSlack(t *testing.T) {
	e := newShotEnv(t, false)
	app := e.h.app
	const guestID = "U0EXTGUEST1"
	app.S.PutUsers([]slack.User{{ID: guestID, Name: "guest", IsRestricted: true, RestrictedUserType: "external_guest"},
		{ID: "U0MEMBER01", Name: "member"}})
	app.S.PutConv(slack.Conversation{ID: hcChannel, Name: "huddle-test", IsChannel: true, IsMember: true, Creator: huddle.FakeSelfUser})
	st := func(others ...string) huddle.State {
		s := huddle.State{Channel: hcChannel, Participants: []huddle.Participant{{UserID: huddle.FakeSelfUser, Self: true}}}
		for _, o := range others {
			s.Participants = append(s.Participants, huddle.Participant{UserID: o})
		}
		return s
	}
	if e.c.canEndForAll(st(guestID)) {
		t.Error("without external_huddles")
	}
	app.SetExperimentGroup(extHuddles, "on")
	if !e.c.canEndForAll(st(guestID)) {
		t.Error("host with an external guest: no Leave options")
	}
	if e.c.canEndForAll(st("U0MEMBER01")) {
		t.Error("no external guest in the huddle")
	}
	app.S.PutConv(slack.Conversation{ID: hcChannel, Name: "huddle-test", IsChannel: true, IsMember: true, Creator: "U0MEMBER01"})
	if e.c.canEndForAll(st(guestID)) {
		t.Error("not the channel's creator")
	}
	app.S.PutConv(slack.Conversation{ID: hcChannel, Name: "huddle-test", IsChannel: true, IsMember: true, Creator: huddle.FakeSelfUser})
	me, _ := app.S.User(huddle.FakeSelfUser)
	g := *me
	g.IsRestricted = true
	app.S.PutUsers([]slack.User{g})
	if e.c.canEndForAll(st(guestID)) {
		t.Error("you're a guest (isCurrentUserRestricted)")
	}
}

// failOneCaller fails one method and passes the rest to the fake.
type failOneCaller struct {
	huddle.Caller
	method string
}

func (f failOneCaller) Call(ctx context.Context, method string, p url.Values, out any) error {
	if method == f.method {
		return errors.New("fake slack: " + method + " failed")
	}
	return f.Caller.Call(ctx, method, p, out)
}

// toastHost records toasts.
type toastHost struct {
	overlayHost
	toasts chan string
}

func (h *toastHost) Toast(s string) { h.toasts <- s }

// endHuddleEnv is the fake huddle with an external guest in it, you the
// channel's creator and external_huddles on.
func endHuddleEnv(t *testing.T) (*shotEnv, *huddle.Session, *toastHost) {
	t.Helper()
	e := newShotEnv(t, true)
	app := e.h.app
	app.SetExperimentGroup(extHuddles, "on")
	remote, _ := app.S.User(huddle.FakeRemoteUser)
	g := *remote
	g.IsRestricted, g.RestrictedUserType = true, "external_guest"
	app.S.PutUsers([]slack.User{g})
	app.S.PutConv(slack.Conversation{ID: hcChannel, Name: "huddle-test", IsChannel: true, IsMember: true, NumMembers: 2, Creator: huddle.FakeSelfUser})
	th := &toastHost{overlayHost: overlayHost{hcHost: *e.h}, toasts: make(chan string, 4)}
	e.c.h = th
	e.noShare = true
	s := e.join(nil, nil)
	waitState(t, s, "connected with the guest", func(st huddle.State) bool {
		return st.Phase == huddle.Connected && len(st.Participants) > 1
	})
	return e, s, th
}

// Leave options: the window's Leave is segmented, the caret opens
// HuddleLeaveOptionsMenu, End huddle for all calls huddles.external.end
// with the channel, then stopHuddle; a failure toasts and you stay.
func TestEndHuddleForAll(t *testing.T) {
	e, s, th := endHuddleEnv(t)
	var ops op.Ops
	e.w.layout(shotCtx(&ops, 620, 400))
	if e.w.leaveBtn.Dx() != leaveCaretW*shotScale {
		t.Fatalf("leave caret %v, want %d dp wide", e.w.leaveBtn, leaveCaretW)
	}
	e.w.click("leavemenu").Click()
	e.w.layout(shotCtx(&ops, 620, 400))
	if e.w.leaveMenu == nil {
		t.Fatal("the caret didn't open Leave options")
	}
	if got, want := menuShape(e.c.leaveOptionsMenu(s)), "End huddle for all (danger)"; got != want {
		t.Fatalf("Leave options %q, want %q", got, want)
	}

	// a failure: the toast, and you're still in the huddle
	e.c.Client = failOneCaller{Caller: e.fk.Caller(), method: "huddles.external.end"}
	e.c.EndForAll(s)
	select {
	case got := <-th.toasts:
		if got != "Can’t end the huddle for everyone. Try again." {
			t.Errorf("toast %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no toast after huddles.external.end failed")
	}
	if e.c.Session() == nil {
		t.Fatal("left the huddle after huddles.external.end failed")
	}

	e.c.Client = e.fk.Caller()
	e.c.EndForAll(s)
	var end *huddle.FakeCall
	for _, c := range e.fk.Calls() {
		if c.Method == "huddles.external.end" {
			c := c
			end = &c
		}
	}
	if end == nil || end.Params.Get("channel_id") != hcChannel {
		t.Fatalf("huddles.external.end %+v, want channel_id %s", end, hcChannel)
	}
	if e.c.Session() != nil {
		t.Fatal("still in the huddle after End huddle for all")
	}
}

// The emoji button opens HuddleQuickEmojiPicker above it: 360px wide, the
// Reactions tab over a 200px panel in the (compact) huddle window and
// 260px from the docked bar; a pick reacts; the close button closes it.
func TestQuickPickerLikeSlack(t *testing.T) {
	e, s := windowShotEnv(t, true, 2)
	var ops op.Ops
	e.w.layout(shotCtx(&ops, 589, 351))
	if e.w.reactBtn.Empty() {
		t.Fatal("no emoji button in the toolbar")
	}
	e.w.click("react").Click()
	e.w.layout(shotCtx(&ops, 589, 351))
	q := e.w.quick
	if q == nil || !q.compact {
		t.Fatalf("quick picker %+v, want it open in compact mode", q)
	}
	gtx := shotCtx(&ops, 589, 351)
	if got, want := q.size(gtx), image.Pt(360*shotScale, (qpTabMenuPad+qpTabH+qpPanelHC)*shotScale); got != want {
		t.Fatalf("card %v, want %v", got, want)
	}
	e.w.layout(shotCtx(&ops, 589, 351))
	// above the button, 5px off it (the popover's offsetY -5)
	if want := e.w.reactBtn.Min.Y + e.w.barTop - qpOffsetY*shotScale; q.card.Max.Y != want {
		t.Errorf("card %v ends at %d, want %d (button %v, bar at %d)", q.card, q.card.Max.Y, want, e.w.reactBtn, e.w.barTop)
	}
	strs := hudStrings(hudSurface{w: 589, h: 351, draw: func(gtx C) { e.w.layout(gtx) }})
	for _, want := range []string{"Reactions", "Search all emoji"} {
		found := false
		for _, s := range strs {
			found = found || s == want
		}
		if !found {
			t.Errorf("the quick picker didn't draw %q (drew %q)", want, strs)
		}
	}
	q.react("tada")
	waitState(t, s, "your reaction", func(st huddle.State) bool {
		for _, p := range st.Participants {
			if p.Self {
				return p.Reaction == "tada"
			}
		}
		return false
	})
	q.close.Click()
	e.w.layout(shotCtx(&ops, 589, 351))
	if e.w.quick != nil {
		t.Fatal("the close button didn't close the quick picker")
	}

	// the docked bar: the same card over the main window, 260px panel
	oh := &overlayHost{hcHost: *e.h}
	e.c.h = oh
	st := s.State()
	e.c.dockClick(shotCtx(&ops, 1000, 100), "react", s, st, image.Rect(500, 10, 540, 50))
	if len(oh.shown) != 1 {
		t.Fatalf("the dock's emoji button showed %d overlays", len(oh.shown))
	}
	dq, ok := oh.shown[0].(*quickPicker)
	if !ok || dq.compact {
		t.Fatalf("dock overlay %T compact=%v", oh.shown[0], ok && dq.compact)
	}
	if got := dq.size(gtx).Y; got != (qpTabMenuPad+qpTabH+qpPanelH)*shotScale {
		t.Errorf("dock card %d px tall, want the 260px panel", got)
	}
}
