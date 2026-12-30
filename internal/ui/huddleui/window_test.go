package huddleui

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"github.com/some-du6e/clack/internal/huddle"
	"github.com/some-du6e/clack/internal/huddle/avperm"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/idleprobe"
	"github.com/some-du6e/clack/internal/ui/inspect"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

func TestHuddleWindow(t *testing.T) {
	t.Run("WrapSpansCJK", testWrapSpansCJK)
	t.Run("CaptionsWrapCJK", testCaptionsWrapCJK)
}

// The huddle UI in Slack's es-ES and ja-JP bundles (docs/I18N.md): the
// window with captions, the dock (full and collapsed), the invite window
// and card, the menus and the dialogs' strings, drawn in en-US and in each
// locale against the fake Chime. A string drawn unchanged fails when
// Slack's bundle translates it (the internal/ui checks' rule). The
// bundles come from the CDN (CLACK_I18N_NET=1, cached in
// CLACK_I18N_CACHE); I18N_SHOTS_DIR also saves the surfaces' pictures.

var (
	hudBundleMu sync.Mutex
	hudBundles  = map[string]*i18n.Catalog{}
)

func hudBundle(t *testing.T, loc string) *i18n.Catalog {
	t.Helper()
	if os.Getenv("CLACK_I18N_NET") == "" {
		t.Skip("CLACK_I18N_NET not set (Slack's bundles come from the CDN)")
	}
	hudBundleMu.Lock()
	defer hudBundleMu.Unlock()
	if c := hudBundles[loc]; c != nil {
		return c
	}
	l := &i18n.Loader{CacheDir: os.Getenv("CLACK_I18N_CACHE")}
	c, err := l.Load(context.Background(), loc)
	if err != nil {
		t.Fatalf("%s bundle: %v", loc, err)
	}
	hudBundles[loc] = c
	return c
}

// hudUnkeyed are strings the huddle UI draws unchanged that are the fake
// huddle's data: words of its caption ("Hello from the fake huddle"), of
// the remote user's name ("Remote Example") and of the channel's
// ("#huddle-test", which breaks after its hyphen), which wrapped text draws
// a piece at a time.
var hudUnkeyed = map[string]bool{"huddle": true, "Example": true, "Remote": true, "test": true}

var hudWordRE = regexp.MustCompile(`[A-Za-z]{3,}`)

// hudLeft is the internal/ui checks' englishLeft for strings Slack
// translates: drawn alike in en-US and loc, and some namespace has a
// different text for them.
func hudLeft(cat *i18n.Catalog, en, loc []string) []string {
	in := map[string]bool{}
	for _, s := range loc {
		in[s] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, s := range en {
		if seen[s] || !in[s] || !hudWordRE.MatchString(s) || hudUnkeyed[s] || strings.Contains(s, AppName) {
			continue
		}
		seen[s] = true
		nss := cat.NamespacesOf(s)
		stands := len(nss) == 0
		for _, ns := range nss {
			if t, _ := cat.Lookup(ns, s); t == "" || t == s {
				stands = true
			}
		}
		if !stands {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// hudSurface is one surface: draw lays it out (two frames), and the
// labels of what it doesn't draw itself (its menu items).
type hudSurface struct {
	name   string
	w, h   int
	draw   func(gtx C)
	labels func() []string
}

// hudSurfaces sets the fake huddle up and lists the surfaces.
func hudSurfaces(t *testing.T) []hudSurface {
	e := newShotEnv(t, false)
	e.h.app.S.PutConv(slack.Conversation{ID: dmChannel, IsIM: true, User: huddle.FakeRemoteUser})
	s := e.join(nil, nil)
	e.c.ToggleClosedCaptions(s)
	waitState(t, s, "connected with a caption", func(st huddle.State) bool {
		return st.Phase == huddle.Connected && len(st.Captions) > 1 && len(st.Participants) > 1
	})
	c := e.c
	th := theme.New(false)
	var dec, soon, join widget.Clickable
	var card cardState
	dm := &incoming{Channel: dmChannel, Call: "R1", Sender: huddle.FakeRemoteUser, status: "pending", card: true}
	ch := &incoming{Channel: hcChannel, Call: "R1", Sender: huddle.FakeRemoteUser, status: "pending", card: true}
	return []hudSurface{
		{name: "window", w: 620, h: 400, draw: func(gtx C) {
			c.mu.Lock()
			c.win = e.w
			c.mu.Unlock()
			e.w.layout(gtx)
		}, labels: func() []string {
			var out []string
			for _, it := range c.moreMenu(s, s.State(), e.w) {
				out = append(out, it.Label, it.Header)
				for _, sub := range it.Sub {
					out = append(out, sub.Label, sub.Header)
				}
			}
			for _, it := range c.audioMenu(s, c.h.Theme(), false) {
				out = append(out, it.Label, it.Header)
			}
			// Video settings and Leave options (window_camera.go, leave_options.go)
			for _, it := range append(c.videoMenu(s), c.leaveOptionsMenu(s)...) {
				out = append(out, it.Label, it.Header)
			}
			return out
		}},
		{name: "window-quick-picker", w: 589, h: 351, draw: func(gtx C) {
			c.mu.Lock()
			c.win = e.w
			c.mu.Unlock()
			if e.w.quick == nil {
				e.w.quick = newQuickPicker(winHost{e.w}, image.Rect(300, 300, 340, 340), true, func(string) {})
			}
			e.w.layout(gtx)
		}},
		{name: "dock-collapsed", w: 1000, h: dockCollapsed + dockPad, draw: func(gtx C) {
			c.mu.Lock()
			c.win = e.w
			c.mu.Unlock()
			c.LayoutDock(gtx, e.h.th)
		}},
		{name: "dock", w: 1000, h: dockBar + dockPad, draw: func(gtx C) {
			c.mu.Lock()
			c.win = nil
			c.mu.Unlock()
			c.LayoutDock(gtx, e.h.th)
		}},
		{name: "invite-window-dm", w: 380, h: 280, draw: func(gtx C) {
			layoutInviteWindow(gtx, th, c, c.view(dm), &dec, &soon, &join)
		}},
		{name: "invite-window-channel", w: 380, h: 280, draw: func(gtx C) {
			layoutInviteWindow(gtx, th, c, c.view(ch), &dec, &soon, &join)
		}},
		{name: "invite-card", w: 260, h: 240, draw: func(gtx C) {
			layoutCard(gtx, th, c, c.view(ch), &card, gtx.Constraints.Max.X, false)
		}},
		{name: "share-picker", w: 900, h: 560, draw: func(gtx C) {
			// ScreenPickerModal's header, grid and footer, sources already listed
			p := &screenPicker{c: c, s: s, ph: winHost{e.w}, kind: huddle.ShareScreen, loaded: true, audioOK: true,
				screens: []*pickTile{{src: huddle.ShareSource{ID: "screen:1:0", Name: "Screen 1"}}},
				windows: []*pickTile{{src: huddle.ShareSource{ID: "window:9:0", Name: "zsh"}}}}
			hg := gtx
			hg.Constraints = layout.Exact(image.Pt(gtx.Constraints.Max.X, gtx.Dp(70)))
			p.header(hg)
			bg := gtx
			bg.Constraints = layout.Exact(image.Pt(gtx.Constraints.Max.X, gtx.Dp(400)))
			stk := op.Offset(image.Pt(0, gtx.Dp(70))).Push(gtx.Ops)
			p.body(bg)
			stk.Pop()
			fg := gtx
			fg.Constraints = layout.Exact(image.Pt(gtx.Constraints.Max.X/2, gtx.Dp(36)))
			stk = op.Offset(image.Pt(0, gtx.Dp(480))).Push(gtx.Ops)
			p.audioBox(fg)
			stk.Pop()
		}, labels: func() []string {
			out := []string{nsHuddles.T("Cancel"), nsHuddles.T("Share")}
			for _, a := range []string{alertNoScreenShare, alertShareBusy} {
				parts, _ := alertParts(a)
				for _, p := range parts {
					out = append(out, p.Text)
				}
			}
			for _, st := range []huddle.State{{}, {Share: huddle.ShareStatus{State: huddle.ShareOn}},
				{Participants: []huddle.Participant{{Sharing: true}, {Sharing: true}}}} {
				out = append(out, c.shareCtl(st).tip)
			}
			return out
		}},
		{name: "share-mini-panel", w: panelW, h: panelH, draw: func(gtx C) {
			(&miniPanel{c: c}).layout(gtx, th)
		}},
		{name: "dialogs", labels: func() []string {
			// the dialogs' and notices' text
			out := []string{stillHereText(30), stillHereText(1)}
			for _, err := range []error{huddle.ErrEnded, context.Canceled} {
				if m, ok := endedModal(err); ok {
					out = append(out, m.title, m.body, m.button)
				}
			}
			m := joinErrorModal(nil)
			out = append(out, m.title, m.body, m.button)
			n := c.inviteNotification(ch)
			out = append(out, n.Body, n.PlainBody)
			for _, a := range n.Actions {
				out = append(out, a.Label)
			}
			return out
		}},
	}
}

// hudStrings draws sf twice (clicks and text measurement settle on the
// second frame) and returns what theme.Text drew and the surface's labels.
func hudStrings(sf hudSurface) []string {
	set := map[string]bool{}
	var mu sync.Mutex
	theme.DrawHook = func(s string) { mu.Lock(); set[s] = true; mu.Unlock() }
	if sf.draw != nil {
		var ops op.Ops
		for i := 0; i < 2; i++ {
			ops.Reset()
			sf.draw(shotCtx(&ops, sf.w, sf.h))
		}
	}
	theme.DrawHook = nil
	if sf.labels != nil {
		for _, l := range sf.labels() {
			if l != "" {
				set[l] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// TestHuddleNoEnglishLeft: every huddle surface in es-ES and ja-JP.
func TestHuddleNoEnglishLeft(t *testing.T) {
	cats := map[string]*i18n.Catalog{"es-ES": hudBundle(t, "es-ES"), "ja-JP": hudBundle(t, "ja-JP")}
	t.Cleanup(func() { i18n.Use(i18n.EnUS, nil) })
	for _, sf := range hudSurfaces(t) {
		i18n.Use(i18n.EnUS, nil)
		en := hudStrings(sf)
		for _, loc := range []string{"es-ES", "ja-JP"} {
			i18n.Use(loc, cats[loc])
			if left := hudLeft(cats[loc], en, hudStrings(sf)); len(left) > 0 {
				t.Errorf("%s %s: %d strings Slack translates left in English:\n  %s", loc, sf.name, len(left), strings.Join(left, "\n  "))
			}
		}
	}
}

// TestHuddleLocaleShots: the drawn surfaces in es-ES and ja-JP
// (I18N_SHOTS_DIR, i18n-<loc>-huddle-<name>.png).
func TestHuddleLocaleShots(t *testing.T) {
	dir := os.Getenv("I18N_SHOTS_DIR")
	if dir == "" {
		t.Skip("I18N_SHOTS_DIR not set")
	}
	cats := map[string]*i18n.Catalog{"es-ES": hudBundle(t, "es-ES"), "ja-JP": hudBundle(t, "ja-JP")}
	t.Cleanup(func() { i18n.Use(i18n.EnUS, nil) })
	for _, loc := range []string{"es-ES", "ja-JP"} {
		i18n.Use(loc, cats[loc])
		for _, sf := range hudSurfaces(t) {
			if sf.draw == nil {
				continue
			}
			var ops op.Ops
			for i := 0; i < 2; i++ {
				ops.Reset()
				gtx := shotCtx(&ops, sf.w, sf.h)
				theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
				sf.draw(gtx)
			}
			img := pixeltest.Render(t, sf.w*shotScale, sf.h*shotScale, &ops)
			f, err := os.Create(filepath.Join(dir, "i18n-"+loc+"-huddle-"+sf.name+".png"))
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

// TestHuddleWindowIdleFrames is internal/ui TestIdleFrames for the huddle
// window (CLACK_IDLE_FRAMES=1): you alone in a huddle against the fake
// Chime, microphone silent, camera off, nothing moving, for 10 s. Slack's
// huddle window draws nothing then (no caret, and it shows no timer:
// window.go). Allowed: idleOtherFrames, for a clock tick. (With someone
// else in it, their tile's spinner until their media connects, their
// speaking bars and a shared screen animate, as in Slack.)
func TestHuddleWindowIdleFrames(t *testing.T) {
	if os.Getenv("CLACK_IDLE_FRAMES") == "" {
		t.Skip("CLACK_IDLE_FRAMES not set")
	}
	p := idleprobe.New()
	defer p.Close()
	e := newShotEnv(t, true)
	invalidateHook = func(w *window) {
		if w == e.w {
			p.Invalidated()
		}
	}
	defer func() { invalidateHook = nil }()
	e.c.mu.Lock()
	e.c.win = e.w // the open huddle window: Controller.changed redraws it
	e.c.mu.Unlock()

	// A new DM huddle: rooms.join lists only you (the fake's answer for a
	// D… channel), SoloRoom has nobody on the media, and NewFake(nil)
	// shares no screen. Nothing on screen moves.
	const dm = "D0IDLE00001"
	e.h.app.S.PutConv(slack.Conversation{ID: dm, IsIM: true, User: huddle.FakeRemoteUser})
	e.fk = huddle.NewFake(nil, t.Errorf)
	t.Cleanup(e.fk.Close)
	e.fk.SoloRoom()
	granted := func() <-chan avperm.Status {
		ch := make(chan avperm.Status, 1)
		ch <- avperm.Authorized
		return ch
	}
	o := huddle.Options{Client: e.fk.Caller(), SelfID: huddle.FakeSelfUser, Logf: t.Logf, OnChange: e.c.onSession,
		MicAccess: granted, OpenAudio: nullAudio}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := huddle.Join(ctx, o, dm)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Leave)
	e.c.mu.Lock()
	e.c.s = s
	e.c.mu.Unlock()
	st := waitState(t, s, "connected", func(st huddle.State) bool { return st.Phase == huddle.Connected })
	for _, q := range st.Participants {
		t.Logf("participant %s self=%v inMedia=%v attendee=%s", q.UserID, q.Self, q.InMedia, q.AttendeeID)
	}
	t.Logf("invites %+v", st.Invites)

	var (
		r     input.Router
		ops   op.Ops
		patch slackc.SubWindow // the window's patch points, as run has
	)
	frame := func(now time.Time) {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(620, 400)), Source: r.Source()}
		slackc.LockFrame()
		restore := patch.Frame(gtx, "p-multi_view_window p-huddle_window", hudWhite)
		e.w.layout(gtx)
		restore()
		slackc.UnlockFrame()
		r.Frame(&ops)
	}
	for dl := time.Now().Add(3 * time.Second); time.Now().Before(dl); { // joining: the spinner, the join sound's banner
		frame(time.Now())
		time.Sleep(16 * time.Millisecond)
	}
	for _, q := range s.State().Participants {
		t.Logf("after 3 s: participant %s self=%v inMedia=%v", q.UserID, q.Self, q.InMedia)
	}
	res := p.Run("huddle window, alone", 10*time.Second, &r, frame)
	res.Log(t)
	if n := res.Count(); n > idleOtherFrames {
		t.Errorf("huddle window: %d frames in 10s idle, want at most %d", n, idleOtherFrames)
	}
}

// idleOtherFrames is internal/ui's: a clock tick and room for two more.
const idleOtherFrames = 3

// Karim, 2026-11-20 (Windows, α.112, in a huddle): "no dev tools" / "they
// dont appear": the inspect tool ran only in the main window. These drive
// each of huddleui's windows frame by frame as its run loop does
// (frameEvent), against the fake meeting and fakeslack (never a real
// huddle), with the tool on: the shortcut starts a session; F holds the
// window on the frame on screen (its frames draw the frozen frame, the
// animated images held) and lets it go; a dragged region is shot and
// reviewed, and Enter, once armed, copies and saves a report naming the
// window, which a toast in the window says; turned off in the main window,
// the window's tool goes.

// inspHost is the ui root's inspect tool for these tests: on, its reports
// saved in dir, the windows' holds on the images counted.
type inspHost struct {
	on    atomic.Bool
	dir   string
	holds atomic.Int32
}

func (h *inspHost) InspectOn() bool          { return h.on.Load() }
func (h *inspHost) InspectKey() key.Filter   { return inspKey }
func (h *inspHost) InspectConfigDir() string { return h.dir }
func (h *inspHost) InspectVersion() string   { return "test" }
func (h *inspHost) InspectHold(on bool) {
	if on {
		h.holds.Add(1)
	} else {
		h.holds.Add(-1)
	}
}

// inspKey is the shortcut here (the ui root's is Hyper+D); inspMods its
// modifiers.
const inspMods = key.ModShortcut | key.ModAlt | key.ModShift

var inspKey = key.Filter{Name: "D", Required: inspMods}

// inspWin is one of huddleui's windows driven through a router, frame by
// frame as its run loop drives it, its inspect tool on.
type inspWin struct {
	t     *testing.T
	kind  string
	r     input.Router
	size  image.Point
	wi    *winInspect
	frame func(e app.FrameEvent)
	h     *inspHost

	mu     sync.Mutex
	shots  int
	copied image.Image
}

func newInspWin(t *testing.T, kind string, size image.Point, wi *winInspect, frame func(app.FrameEvent)) *inspWin {
	t.Helper()
	if wi.kind != kind {
		t.Fatalf("the window names itself %q, want %q", wi.kind, kind)
	}
	h := &inspHost{dir: t.TempDir()}
	h.on.Store(true)
	wi.h = h
	e := &inspWin{t: t, kind: kind, size: size, wi: wi, frame: frame, h: h}
	prevShoot, prevWrite := inspect.Shoot, inspect.WriteImage
	inspect.Shoot = func(_ op.CallOp, region image.Rectangle, k float32) (*image.RGBA, error) {
		e.mu.Lock()
		e.shots++
		e.mu.Unlock()
		return image.NewRGBA(image.Rectangle{Max: inspect.ShotSize(region, k)}), nil
	}
	inspect.WriteImage = func(img image.Image) error {
		e.mu.Lock()
		e.copied = img
		e.mu.Unlock()
		return nil
	}
	t.Cleanup(func() {
		wi.close()
		inspect.Shoot, inspect.WriteImage = prevShoot, prevWrite
	})
	return e
}

// step is one frame of the window.
func (e *inspWin) step() {
	e.frame(app.FrameEvent{Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Size: e.size,
		Source: e.r.Source(), Frame: func(o *op.Ops) { e.r.Frame(o) }})
}

func (e *inspWin) key(name key.Name, mods key.Modifiers) {
	e.r.Queue(key.Event{Name: name, Modifiers: mods, State: key.Press}, key.Event{Name: name, Modifiers: mods, State: key.Release})
}

func (e *inspWin) ptr(evs ...pointer.Event) {
	for _, ev := range evs {
		ev.Source = pointer.Mouse
		e.r.Queue(ev)
	}
}

func (e *inspWin) counts() (int, image.Image) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.shots, e.copied
}

// start starts a session with the shortcut.
func (e *inspWin) start() {
	e.t.Helper()
	e.key("D", inspMods)
	e.step()
	if !e.wi.active() {
		e.t.Fatalf("%s: the shortcut started no session", e.kind)
	}
	e.step()
}

// run is the scenario every window kind goes through.
func (e *inspWin) run() {
	t := e.t
	t.Helper()
	e.step()
	e.step()
	if e.wi.tool == nil {
		t.Fatalf("%s: the tool is on, and the window has none", e.kind)
	}
	e.start()

	// F holds the window on the frame on screen: its frames draw that
	// frame again, laying nothing out (a SubWindow's patch frame is begun
	// only by a layout), the animated images held
	e.key(inspect.FreezeKey, 0)
	e.step()
	subs := slackc.SubFrames()
	e.step()
	e.step()
	if !e.wi.tool.Frozen() || e.h.holds.Load() != 1 || slackc.SubFrames() != subs {
		t.Fatalf("%s: after F: frozen %v, image holds %d, frames laid out %d; want frozen, one hold, none laid out",
			e.kind, e.wi.tool.Frozen(), e.h.holds.Load(), slackc.SubFrames()-subs)
	}
	e.key(inspect.FreezeKey, 0) // and again lets it go
	e.step()
	e.step()
	if e.wi.tool.Frozen() || e.h.holds.Load() != 0 || !e.wi.active() {
		t.Fatalf("%s: after F again: frozen %v, image holds %d, session %v; want unfrozen, none, the session on",
			e.kind, e.wi.tool.Frozen(), e.h.holds.Load(), e.wi.active())
	}

	// a region dragged out is shot and reviewed
	from := f32.Pt(float32(e.size.X)/4, float32(e.size.Y)/4)
	to := f32.Pt(float32(e.size.X)*3/4, float32(e.size.Y)*3/4)
	e.ptr(pointer.Event{Kind: pointer.Move, Position: from}, pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonPrimary, Position: from})
	e.step()
	e.ptr(pointer.Event{Kind: pointer.Move, Buttons: pointer.ButtonPrimary, Position: from.Add(f32.Pt(3, 2))})
	e.step()
	e.ptr(pointer.Event{Kind: pointer.Move, Buttons: pointer.ButtonPrimary, Position: to})
	e.step()
	e.ptr(pointer.Event{Kind: pointer.Release, Position: to})
	e.step()
	e.step()
	if shots, _ := e.counts(); shots != 1 || !e.wi.tool.Reviewing() {
		t.Fatalf("%s: a dragged region: %d shots, reviewing %v; want one, the review up", e.kind, shots, e.wi.tool.Reviewing())
	}
	// Enter, once the review has been on screen a while, copies it and
	// saves the report: the frame after the one that drew the review
	// finds it shown (it arms 300 ms on)
	e.step()
	time.Sleep(450 * time.Millisecond)
	e.step()
	e.key(key.NameReturn, 0)
	e.step()
	for dl := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, img := e.counts(); img != nil {
			break
		}
		if time.Now().After(dl) {
			t.Fatalf("%s: Enter in the review copied nothing", e.kind)
		}
		e.step()
	}
	e.wi.tool.Wait()
	e.step() // the toast the delivery posted
	e.step()
	if e.wi.active() {
		t.Errorf("%s: the session still runs after the copy", e.kind)
	}
	rows := e.report()
	if rows["page"] != e.kind || !strings.HasPrefix(rows["region"], e.kind) || rows["capture"] != "dragged region" {
		t.Errorf("%s: the report's page %q, region %q, capture %q; want the window, the window first, a dragged region",
			e.kind, rows["page"], rows["region"], rows["capture"])
	}
	e.wi.mu.Lock()
	note := e.wi.note
	e.wi.mu.Unlock()
	if !strings.HasPrefix(note, "Copied the inspect report") {
		t.Errorf("%s: the window's toast says %q, want that the report was copied", e.kind, note)
	}

	// the tool turned off in the main window goes from this one at its
	// next frame
	e.h.on.Store(false)
	e.step()
	if e.wi.tool != nil {
		t.Errorf("%s: the tool turned off, and the window still has one", e.kind)
	}
}

// report reads the report saved last (its rows).
func (e *inspWin) report() map[string]string {
	e.t.Helper()
	d := filepath.Join(e.h.dir, "inspect-reports")
	names, err := filepath.Glob(filepath.Join(d, "*.txt"))
	if err != nil || len(names) == 0 {
		e.t.Fatalf("%s: no report saved in %s (%v)", e.kind, d, err)
	}
	sort.Strings(names)
	b, err := os.ReadFile(names[len(names)-1])
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(l, "  "); ok && k != "" && !strings.Contains(k, " ") {
			out[k] = strings.TrimLeft(v, " ")
		}
	}
	return out
}

// bareTheme is a window's own theme, as its run loop makes it.
func bareTheme(dark bool) *theme.Theme {
	th := theme.Bare(dark)
	sh := theme.NewShaperFor(dark)
	th.SetShapers(sh, sh)
	return th
}

// TestInspectHuddleWindow: the huddle window, in the fake meeting. Its ⋯
// menu is a layer of the record, as the main window's menus are: a row
// of it is picked as itself, not the window under it.
func TestInspectHuddleWindow(t *testing.T) {
	e := newShotEnv(t, false)
	s := e.join(nil, nil)
	waitState(t, s, "connected", func(st huddle.State) bool { return st.Phase == huddle.Connected && len(st.Participants) > 1 })
	w := e.w
	w.insp = w.newInspect()
	var ops op.Ops
	var patch slackc.SubWindow
	t.Cleanup(patch.Close)
	iw := newInspWin(t, "huddle window", image.Pt(620, 400), w.insp, func(ev app.FrameEvent) { w.frameEvent(ev, &ops, &patch) })
	iw.run()

	iw.h.on.Store(true)
	iw.step()
	iw.start()
	w.toggleMore(s, s.State())
	iw.step()
	iw.step()
	if w.more == nil {
		t.Fatal("the ⋯ menu didn't open")
	}
	mr := w.more.Rect()
	at := f32.Pt(float32(mr.Min.X+mr.Dx()/2), float32(mr.Min.Y+mr.Dy()/4))
	iw.ptr(pointer.Event{Kind: pointer.Move, Position: at})
	iw.step()
	iw.step()
	label, r, ok := w.insp.tool.Hovered()
	pt := image.Pt(int(at.X), int(at.Y))
	if !ok || !pt.In(r) || !r.In(mr) || r == mr || strings.HasPrefix(label, "menu (") || strings.HasPrefix(label, "huddle window") {
		t.Errorf("over the ⋯ menu's row at %v: outline %q %v (%v), the menu %v; want the row's own, inside the menu", pt, label, r, ok, mr)
	}
	found := false
	for _, rg := range w.insp.Regions() {
		found = found || rg.Name == "menu (popups.Menu)" && rg.Rect == mr
	}
	if !found {
		t.Errorf("the window's regions %v don't name the ⋯ menu", w.insp.Regions())
	}
}

// TestInspectScreensharePopout: a screen share popped out of the huddle
// window (the remote's, in the fake meeting).
func TestInspectScreensharePopout(t *testing.T) {
	e := newShotEnv(t, false)
	s := e.join(nil, nil)
	waitState(t, s, "the remote's share", func(st huddle.State) bool {
		for _, v := range st.Videos {
			if v.Content {
				return true
			}
		}
		return false
	})
	const share = "att-remote#content"
	w := &window{c: e.c, clicks: map[string]*widget.Clickable{}, popout: share, popoutUser: huddle.FakeRemoteUser, th: e.w.th}
	e.c.popout.wins = map[string]*window{share: w}
	w.insp = w.newInspect()
	var ops op.Ops
	var patch slackc.SubWindow
	t.Cleanup(patch.Close)
	newInspWin(t, "screen share popout", image.Pt(960, 600), w.insp, func(ev app.FrameEvent) { w.frameEvent(ev, &ops, &patch) }).run()
}

// TestInspectPresenterPanel: the presenter's panel while you share.
func TestInspectPresenterPanel(t *testing.T) {
	e := newShotEnv(t, false)
	s := e.join(nil, nil)
	waitState(t, s, "connected", func(st huddle.State) bool { return st.Phase == huddle.Connected })
	th := bareTheme(true)
	p := &miniPanel{c: e.c, src: huddle.ShareSource{ID: "screen:1:0", Name: "Entire Screen", Bounds: image.Rect(0, 0, 1280, 720)}}
	p.insp = p.newInspect(th)
	var ops op.Ops
	var patch slackc.SubWindow
	t.Cleanup(patch.Close)
	newInspWin(t, "presenter panel", image.Pt(panelW, panelH), p.insp, func(ev app.FrameEvent) {
		p.frameEvent(ev, &ops, &patch, th, ev.Now.Add(500*time.Millisecond))
	}).run()
}

// TestInspectInviteWindow: an invite's window (fakeslack's invite to a DM
// huddle).
func TestInspectInviteWindow(t *testing.T) {
	e := newInviteEnv(t, nil)
	e.invite(dmChannel)
	e.shown("the invite")
	e.c.mu.Lock()
	inv := e.c.inv
	e.c.mu.Unlock()
	w := &inviteWindow{c: e.c, inv: inv, th: bareTheme(false)}
	w.insp = w.newInspect()
	var ops op.Ops
	newInspWin(t, "huddle invite", image.Pt(380, 280), w.insp, func(ev app.FrameEvent) { w.frameEvent(ev, &ops) }).run()
}

// TestInspectJoinPreview: the join preview (its microphone a tone).
func TestInspectJoinPreview(t *testing.T) {
	e := newShotEnv(t, false)
	w := &previewWindow{c: e.c, channel: hcChannel, entry: EntryHeaderButton, fx: huddle.VideoEffectNone, th: bareTheme(false)}
	w.p = huddle.StartPreview(huddle.Options{Device: huddle.NewToneDevice(440)}, false)
	t.Cleanup(w.p.Close)
	w.insp = w.newInspect()
	var ops op.Ops
	newInspWin(t, "huddle preview", image.Pt(previewW, previewH), w.insp, func(ev app.FrameEvent) { w.frameEvent(ev, &ops) }).run()
}

// shotPictures fetches the shots' pictures: Slack's public CDN files
// (the huddle theme, emoji; static, no cookie) when CI can reach them,
// else a stand-in; avatars.test avatars are drawn here.
func shotPictures(ctx context.Context, url string) ([]byte, error) {
	if strings.HasPrefix(url, "https://avatars.test/") {
		return avatarPNG(url), nil
	}
	if strings.HasPrefix(url, "https://a.slack-edge.com/") {
		cl := http.Client{Timeout: 10 * time.Second}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err == nil {
			if resp, err := cl.Do(req); err == nil {
				b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
				resp.Body.Close()
				if resp.StatusCode == 200 && len(b) > 0 {
					return b, nil
				}
			}
		}
		if strings.Contains(url, "/img/huddles/") {
			return desertPNG(), nil // offline: a painted-desert stand-in
		}
		return discPNG(color.NRGBA{R: 0xf5, G: 0xc0, B: 0x2a, A: 0xff}), nil
	}
	return nil, errors.New("shot pictures: " + url)
}

// avatarPNG is a 192px avatar: a colour per user with a lighter head.
func avatarPNG(url string) []byte {
	h := 0
	for _, c := range url {
		h = h*31 + int(c)
	}
	base := []color.NRGBA{{0x2b, 0x6c, 0xb0, 0xff}, {0xc2, 0x4e, 0x3a, 0xff}, {0x3c, 0x8d, 0x5a, 0xff}, {0x8a, 0x4f, 0xa8, 0xff}}[(h&0x7fffffff)%4]
	const n = 192
	m := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			c := base
			if dx, dy := x-n/2, y-n*2/5; dx*dx+dy*dy < (n/5)*(n/5) || (y > n*7/10 && (x-n/2)*(x-n/2) < (n/3)*(n/3)) {
				c = color.NRGBA{R: 0xf3, G: 0xd9, B: 0xc4, A: 0xff}
			}
			m.SetNRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, m)
	return b.Bytes()
}

// desertPNG stands in for a theme picture when the CDN can't be reached.
func desertPNG() []byte {
	const w, h = 640, 400
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.NRGBA{R: uint8(250 - y/4), G: uint8(190 - y/5), B: uint8(150 - y/6), A: 0xff}
			if y > h/2+int(30*float64(x%160)/160) {
				c = color.NRGBA{R: 0xc8, G: 0x7a, B: 0x4a, A: 0xff}
			}
			m.SetNRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, m)
	return b.Bytes()
}

func discPNG(c color.NRGBA) []byte {
	const n = 64
	m := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if dx, dy := x-n/2, y-n/2; dx*dx+dy*dy < n*n/4 {
				m.SetNRGBA(x, y, c)
			}
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, m)
	return b.Bytes()
}

// windowShotEnv is a joined fake huddle whose window has pictures, the
// fake's themes and Clack's main theme in the given mode.
func windowShotEnv(t *testing.T, dark bool, people int) (*shotEnv, *huddle.Session) {
	t.Helper()
	e := newShotEnv(t, dark)
	users := []slack.User{
		{ID: huddle.FakeSelfUser, Name: "me", RealName: "Test Self"},
		{ID: huddle.FakeRemoteUser, Name: "remote", RealName: "Remote Example"},
		{ID: "U0THIRD001", Name: "third", RealName: "Third Person"},
		{ID: "U0FOURTH01", Name: "fourth", RealName: "Fourth Person"},
	}
	for i := range users {
		u := "https://avatars.test/" + users[i].ID + ".png"
		users[i].Profile.Image72, users[i].Profile.Image192, users[i].Profile.Image512 = u, u, u
	}
	e.h.app.S.PutUsers(users)
	e.h.imgs = imgcache.New(shotPictures, "", nil)
	e.w.th.Images = e.h.imgs
	e.noShare = true // the people, not a screen share, on the stage
	s := e.join(nil, nil)
	e.c.Client = e.fk.Caller() // huddles.listBackgrounds
	waitState(t, s, "connected", func(st huddle.State) bool {
		return st.Phase == huddle.Connected && len(st.Participants) > 1
	})
	// someone picked ⋯ › Choose a huddle theme › Arizona
	s.HandleRoomEvent("sh_room_update", huddle.FakeBackgroundUpdate(hcChannel, "ARIZONA"))
	if got := s.State().Background; got != "ARIZONA" {
		t.Fatalf("theme %q after the room update", got)
	}
	extra := []huddle.Participant{
		{UserID: "U0THIRD001", AttendeeID: "att-third", InMedia: true},
		{UserID: "U0FOURTH01", AttendeeID: "att-fourth", InMedia: true, Muted: true},
	}
	e.w.tweak = func(st *huddle.State) {
		for i := range st.Participants {
			if !st.Participants[i].Self {
				st.Participants[i].Muted = true
				st.Participants[i].Sticker = "coffee" // Be right back
			}
		}
		if people > 2 {
			st.Participants = append(st.Participants, extra[:people-2]...)
		}
	}
	return e, s
}

// settle lays the window out until its pictures have loaded and the
// theme has faded in.
func settle(t *testing.T, e *shotEnv, w, h int) {
	t.Helper()
	var ops op.Ops
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		ops.Reset()
		e.w.layout(shotCtx(&ops, w, h))
		if e.w.theme.url != "" && e.h.imgs.Pending() == 0 {
			e.w.theme.at = time.Now().Add(-time.Second) // past the fade
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the theme never loaded (shown %q, %d pending)", e.w.theme.url, e.h.imgs.Pending())
}

// The huddle window next to Slack's compact huddle window (Karim's α.37
// comparison): 2 and 4 people, light and dark, the other people on "Be
// right back", the Arizona theme, and the sticker tray open. Pictures:
// huddles-audit-shots' window-compact-*.png.
func TestHuddleShotsWindowCompact(t *testing.T) {
	const W, H = 589, 351 // the window's size (Slack's compact window)
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		for _, people := range []int{2, 4} {
			e, s := windowShotEnv(t, dark, people)
			st := s.State()
			e.w.tweak(&st)
			if title, sub := e.c.windowTitle(st); title != "Huddle in huddle-test" || sub == "" {
				t.Fatalf("title %q / %q", title, sub)
			}
			// the layout's logic, before any rendering (pixel tests skip
			// without a GPU)
			var ops op.Ops
			gtx := shotCtx(&ops, W, H)
			gallery := image.Rect(0, gtx.Dp(winTitleH)+gtx.Dp(16)+gtx.Dp(connBtnH), gtx.Dp(W), gtx.Dp(H)-gtx.Dp(winFooterH))
			g := compactTiles(gtx, gallery, people)
			if len(g.tiles) != people || g.more != 0 {
				t.Fatalf("%d people: %d tiles, +%d", people, len(g.tiles), g.more)
			}
			if side := g.tiles[0].Dx() / shotScale; side > 150 || side < 99 {
				t.Fatalf("%d people: %d dp tiles, want Slack's one row of 99-150", people, side)
			}
			settle(t, e, W, H)
			if e.c.themeURL(st.RoomID, "ARIZONA") != "https://a.slack-edge.com/f06881b/img/huddles/HaleyTippmann-Arizona.jpg" {
				t.Fatal("the theme's picture isn't huddles.listBackgrounds' url")
			}
			name := "window-compact-" + mode + "-" + itoa(people)
			img := render(t, name, W, H, func(gtx C) { e.w.layout(gtx) })
			// Leave ends the centred toolbar row, right after ⋯
			leave := image.Rect(e.w.moreBtn.Max.X, (H-winFooterH)*shotScale, e.w.moreBtn.Max.X+100*shotScale, (H-5)*shotScale)
			if n := pixeltest.Count(img, leave, hudLeave, 12); n < 3000 {
				t.Fatalf("%s: no Leave after ⋯ (%d px)", name, n)
			}
			// the connection-quality button, white, at the stage's top right
			cb := image.Rect((W-24-connBtnW)*shotScale, (winTitleH+16)*shotScale, (W-24)*shotScale, (winTitleH+16+connBtnH)*shotScale)
			if n := pixeltest.Count(img, cb, hudWhite, 8); n < cb.Dx()*cb.Dy()/2 {
				t.Fatalf("%s: no connection button (%d px)", name, n)
			}
			// the sticker pill follows the theme: dark in dark mode
			main := e.h.th
			t0 := g.tiles[1]
			pill := image.Rect(t0.Min.X+gtx.Dp(8), t0.Min.Y+gtx.Dp(8), t0.Min.X+gtx.Dp(40), t0.Min.Y+gtx.Dp(40))
			if n := pixeltest.Count(img, pill, main.C.Bg, 6); n < pill.Dx()*pill.Dy()/4 {
				t.Fatalf("%s: the sticker pill isn't the theme's background (%d px)", name, n)
			}
			if people == 2 {
				e.w.toggleStickers() // HuddleStickerGrid
				settle(t, e, W, H)   // its emoji pictures
				render(t, name+"-tray", W, H, func(gtx C) { e.w.layout(gtx) })
				e.w.closeMenus()
			}
		}
	}
}

// The sticker pill's emoji is Slack's 20px image: laid out at 18sp in a
// 20px box the label had no room for the 1.2em image and drew "…" (Karim:
// "…Be right back").
func TestStickerEmojiFits(t *testing.T) {
	th := theme.Bare(true)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	imgs := &askImages{}
	th.Images = imgs
	var ops op.Ops
	gtx := shotCtx(&ops, 100, 100)
	es := gtx.Dp(20)
	d := emojiAt(gtx, th, image.Pt(es, es), es, "☕")
	if imgs.n == 0 {
		t.Fatal("the coffee image was never asked for: the label truncated it")
	}
	if d.Size.X < es {
		t.Fatalf("emoji %d px wide, want %d", d.Size.X, es)
	}
	// the old sizing, for the record: it can't fit
	imgs.n = 0
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(es, es)}
	m := op.Record(gtx.Ops)
	th.Label(g, 18, theme.Regular, hudInk, "☕")
	m.Stop()
	if imgs.n != 0 {
		t.Log("note: the theme now fits a 1.2em emoji in a 20px box at 18sp")
	}
}

// askImages counts emoji image requests.
type askImages struct {
	mu sync.Mutex
	n  int
}

func (a *askImages) Get(string, int) (paint.ImageOp, bool) {
	a.mu.Lock()
	a.n++
	a.mu.Unlock()
	return paint.NewImageOp(image.NewRGBA(image.Rect(0, 0, 4, 4))), true
}

// karimTheme is Karim's account theme (α.112 on Windows: light, custom
// #FED4BE; theme_contrast_test.go's "karim picker light").
const karimTheme = `{"primary":{"palette":"aubergine","custom":"#FED4BE"},"highlight1":{"palette":"aubergine"},"highlight2":{"palette":"jade"},"important":{"palette":"aubergine"},"brightness":2,"sidebarInverted":false,"useCustomHex":true}`

// Themes whose chrome scope isn't the sidebar's (theme_contrast_test.go's
// cases, Slack's own scopes in internal/ui/testdata/theme-oracle.json):
// Ochin (a light preset at brightness 5, Darker sidebars off: the chrome
// inverted over its dark blue window, the sidebar light), Slack's default
// Aubergine with Darker sidebars unticked, and Karim's theme as Slack's
// Import stores it (brightness 6: the inverted chrome's white over a pale
// window).
const (
	ochinTheme        = `{"primary":{"palette":"ocean"},"highlight1":{"palette":"ocean"},"highlight2":{"palette":"cilantro"},"important":{"palette":"mojito"},"brightness":5,"sidebarInverted":false,"useCustomHex":false}`
	aubergineNoDarker = `{"primary":{"palette":"aubergine"},"highlight1":{"palette":"aubergine"},"highlight2":{"palette":"jade"},"important":{"palette":"aubergine"},"brightness":6,"sidebarInverted":false}`
	karimImportTheme  = `{"primary":{"palette":"aubergine","custom":"#FED4BE"},"highlight1":{"palette":"aubergine","custom":"#611F69"},"highlight2":{"palette":"jade","custom":"#2EB67D"},"important":{"palette":"aubergine","custom":"#E01E5A"},"brightness":6,"sidebarInverted":false,"useCustomHex":true}`
)

// themed is a theme in mode dark with account theme ia ("": Slack's
// default), as the main window builds it.
func themed(t *testing.T, ia string, dark bool) *theme.Theme {
	t.Helper()
	th := theme.New(dark)
	if ia != "" {
		iat, ok := theme.ParseIATheme(ia)
		if !ok {
			t.Fatal("bad theme JSON")
		}
		th.Restyle = func(th *theme.Theme, p *theme.Palette) { theme.ApplyIATheme(p, iat, th.Dark, true) }
		th.Refresh()
	}
	return th
}

// Karim, α.112: the huddle window is "not following color theme": its
// background was Slack's default aubergine and the mic caret's menu dark,
// under a light custom theme. Slack's huddle window is a client window in
// your theme (window_theme.go): the window shows the theme's
// .p-theme_background, the toolbar its chrome tokens, and the Audio
// settings menu is a c-menu of your mode.
func TestHuddleWindowFollowsYourTheme(t *testing.T) {
	const W, H = 589, 351
	for _, tc := range []struct {
		name string
		ia   string // "" = Slack's default theme
		dark bool
	}{
		{"karim-light", karimTheme, false},
		{"default-dark", "", true},
		{"ochin-light", ochinTheme, false},
		{"aubergine-darker-sidebars-off", aubergineNoDarker, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newShotEnv(t, tc.dark)
			main := e.h.th
			if tc.ia != "" {
				ia, ok := theme.ParseIATheme(tc.ia)
				if !ok {
					t.Fatal("bad theme JSON")
				}
				main.Restyle = func(th *theme.Theme, p *theme.Palette) { theme.ApplyIATheme(p, ia, th.Dark, true) }
				main.Refresh()
			}
			s := e.join(nil, nil)
			waitState(t, s, "connected", func(st huddle.State) bool { return st.Phase == huddle.Connected })
			// the main window's frame: it draws the docked bar in your theme
			var ops op.Ops
			e.c.LayoutDock(shotCtx(&ops, 1000, dockBar+dockPad), main)
			for i := 0; i < 2; i++ {
				ops.Reset()
				e.w.layout(shotCtx(&ops, W, H))
			}
			img := render(t, "theme-window-"+tc.name, W, H, func(gtx C) { e.w.layout(gtx) })

			// the window's background, at the title bar's left end: the
			// theme's window colours (the gradient runs between them)
			bg := img.RGBAAt(8*shotScale, 16*shotScale)
			got := color.NRGBA{R: bg.R, G: bg.G, B: bg.B, A: 0xff}
			if d := segDist(got, main.C.ChromeA, main.C.ChromeB); d > 14 {
				t.Errorf("the window's background is %v, not your theme's window colours (%v to %v; %d off; Slack's default aubergine is %v)",
					got, main.C.ChromeA, main.C.ChromeB, d, hudFrame)
			}

			// the toolbar's icons (the footer's left half: the mic, camera
			// and share buttons; Leave is at the right end) in the chrome's
			// ink, the title's: never the sidebar's, dark on Ochin's dark
			// blue window (exact pixels: an unmuted mic's base-pry tile is
			// near the chrome's white there)
			foot := image.Rect(0, (H-winFooterH)*shotScale, W/2*shotScale, H*shotScale)
			if n := pixeltest.Count(img, foot, main.C.ChromeText, 8); n < 40 {
				t.Errorf("the toolbar's icons aren't in your theme's chrome ink %v: %d px of it in the toolbar's left half", main.C.ChromeText, n)
			}

			// the mic caret's Audio settings menu: a c-menu in your mode
			e.w.toggleAudio(s)
			if e.w.audio == nil {
				t.Fatal("no Audio settings menu")
			}
			img = render(t, "theme-window-"+tc.name+"-audio-menu", W, H, func(gtx C) { e.w.layout(gtx) })
			r := e.w.audio.Rect()
			in := image.Rect(r.Min.X+r.Dx()/4, r.Min.Y+r.Dy()/4, r.Max.X-r.Dx()/4, r.Max.Y-r.Dy()/4)
			if in.Empty() {
				t.Fatalf("the menu's rectangle %v", r)
			}
			if n := pixeltest.Count(img, in, main.C.BgRaised, 8); n < in.Dx()*in.Dy()/2 {
				t.Errorf("the Audio settings menu isn't your mode's menu: %d of %d px are %v (dark=%v)", n, in.Dx()*in.Dy(), main.C.BgRaised, tc.dark)
			}
			e.w.closeMenus()
		})
	}
}

// segDist is how far c is from the line between a and b (per channel, the
// largest), for a colour of a gradient between them.
func segDist(c, a, b color.NRGBA) int {
	best := 1 << 30
	for i := 0; i <= 64; i++ {
		t := float64(i) / 64
		lerp := func(x, y uint8) int { return int(float64(x) + (float64(y)-float64(x))*t + .5) }
		d := 0
		for _, p := range [][2]int{{int(c.R), lerp(a.R, b.R)}, {int(c.G), lerp(a.G, b.G)}, {int(c.B), lerp(a.B, b.B)}} {
			if v := p[0] - p[1]; v > d {
				d = v
			} else if -v > d {
				d = -v
			}
		}
		best = min(best, d)
	}
	return best
}

// Slack's HuddleToolbar paints in the chrome's scope (boot-shared
// 13b0d600: HuddleToolbar puts useInvertedTheme({view: "chrome"})'s class
// on its toolbarContainer; vYdp inverts "chrome" in a light client at a
// dark brightness, "sidebar" only with Darker sidebars on as well): its
// tile surf-inv-pry, :hover surf-inv-ter, the segment's line otl-inv-pry,
// the icons content-inv-pry, a toggled button base-pry with content-ter.
// These are the chrome scope's tokens in Slack's own code
// (theme-oracle.json), and over a dark window they read.
func TestHuddleToolbarInksLikeSlack(t *testing.T) {
	type inks struct{ icon, btn, btnHov, divider, btnOn, onFg color.NRGBA }
	for _, tc := range []struct {
		name, ia string
		dark     bool
		want     inks
		reads    bool // the window is dark: Slack's ink reads over it
	}{
		{"ochin light", ochinTheme, false, inks{rgbHex(0xffffff), rgbaHex(0xe6f5fe, 0x40), rgbaHex(0xe6f5fe, 0x14), rgbaHex(0xe6f5fe, 0x38), rgbHex(0xe6f5fe), rgbHex(0x122a59)}, true},
		{"aubergine, Darker sidebars off", aubergineNoDarker, false, inks{rgbHex(0xffffff), rgbaHex(0xf9edff, 0x40), rgbaHex(0xf9edff, 0x14), rgbaHex(0xf9edff, 0x38), rgbHex(0xf9edff), rgbHex(0x39063a)}, true},
		{"karim picker light", karimTheme, false, inks{rgbHex(0x1c0901), rgbaHex(0x1c0901, 0x21), rgbaHex(0x41281a, 0x21), rgbaHex(0x41281a, 0x21), rgbHex(0x573c2c), rgbHex(0xfff4f0)}, false},
		{"default dark", "", true, inks{rgbHex(0xf8f8f8), rgbaHex(0xefe1f5, 0x40), rgbaHex(0xefe1f5, 0x14), rgbaHex(0xefe1f5, 0x38), rgbHex(0xe3ceeb), rgbHex(0x200221)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := windowInks(themed(t, tc.ia, tc.dark))
			if got := (inks{k.icon, k.btn, k.btnHov, k.divider, k.btnOn, k.onFg}); got != tc.want {
				t.Errorf("the toolbar's inks (icon, tile, hover, divider, toggled, toggled ink) are %v, Slack's chrome scope %v", got, tc.want)
			}
			if k.title != tc.want.icon {
				t.Errorf("the title is %v, Slack's %v", k.title, tc.want.icon)
			}
			if tc.reads {
				for _, bg := range []color.NRGBA{k.bgA, k.bgB} {
					if c := contrastRatio(k.icon, bg); c < 4.5 {
						t.Errorf("the toolbar's icons %v over the window's %v: %.2f:1", k.icon, bg, c)
					}
				}
			}
		})
	}
}

// The Windows caption takes the window's colour, and its title and its
// buttons' glyphs are both chosen by that colour's lightness: an inverted
// chrome's white title over a pale window (Karim's theme as Slack's Import
// stores it) would vanish into a light caption.
func TestHuddleWindowCaptionReads(t *testing.T) {
	for _, tc := range []struct {
		name, ia string
		dark     bool
	}{
		{"karim import light", karimImportTheme, false},
		{"karim picker light", karimTheme, false},
		{"ochin light", ochinTheme, false},
		{"default light", "", false},
		{"default dark", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cl := windowInks(themed(t, tc.ia, tc.dark)).caption()
			if c := contrastRatio(cl.text, cl.bg); c < 4.5 {
				t.Errorf("the caption's title %v on %v: %.2f:1", cl.text, cl.bg, c)
			}
			if light := luma(cl.text) >= 0.5; light != cl.dark {
				t.Errorf("a caption with dark=%v (its buttons' glyphs) has a title %v", cl.dark, cl.text)
			}
		})
	}
}

func rgbHex(v uint32) color.NRGBA {
	return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff}
}

func rgbaHex(v uint32, a uint8) color.NRGBA { c := rgbHex(v); c.A = a; return c }

// contrastRatio is WCAG's contrast between two opaque colours.
func contrastRatio(a, b color.NRGBA) float64 {
	lum := func(c color.NRGBA) float64 {
		ch := func(v uint8) float64 {
			x := float64(v) / 255
			if x <= 0.04045 {
				return x / 12.92
			}
			return math.Pow((x+0.055)/1.055, 2.4)
		}
		return 0.2126*ch(c.R) + 0.7152*ch(c.G) + 0.0722*ch(c.B)
	}
	la, lb := lum(a), lum(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// Huddle text Clack wraps itself (the invite card and the preview's title,
// the captions) breaks where the browser breaks Slack's text: after spaces,
// and between CJK characters, since ja-JP's sentences have no spaces
// (kit.go lineBreaks).

func spansText(lines [][]span) (text string, bold []bool) {
	var b strings.Builder
	for _, ln := range lines {
		for _, s := range ln {
			b.WriteString(s.Text)
			for range s.Text {
				bold = append(bold, s.Bold)
			}
		}
	}
	return b.String(), bold
}

func testWrapSpansCJK(t *testing.T) {
	th := theme.New(false)
	var ops op.Ops
	gtx := shotCtx(&ops, 400, 400)
	w := gtx.Dp(200)
	for _, in := range [][]span{
		// the ja-JP card: "{sender}さんから{channel}でのハドルミーティングに招待されました"
		{{Text: "Remote Example", Bold: true}, {Text: "さんから "}, {Text: "#huddle-test", Bold: true}, {Text: " でのハドルミーティングに招待されました。"}},
		{{Text: "Remote Example", Bold: true}, {Text: " is inviting you to a huddle in "}, {Text: "#huddle-test", Bold: true}},
	} {
		lines := wrapSpans(gtx, th, 15, in, w)
		if len(lines) < 2 {
			t.Fatalf("%v in one line at %d px", in, w)
		}
		for i, ln := range lines {
			lw := 0
			for j, s := range ln {
				wt := theme.Regular
				if s.Bold {
					wt = theme.Bold
				}
				txt := s.Text
				if j == len(ln)-1 {
					txt = strings.TrimRight(txt, " ") // a line's last spaces hang
				}
				lw += labelSize(gtx, th, 15, wt, txt).X
			}
			if lw > w {
				t.Errorf("line %d %v is %d px, over %d", i, ln, lw, w)
			}
			if i > 0 && strings.HasPrefix(ln[0].Text, " ") {
				t.Errorf("line %d %v starts with a space", i, ln)
			}
		}
		got, gotBold := spansText(lines)
		want, wantBold := spansText([][]span{in})
		if got != want {
			t.Fatalf("lines %q, want the text %q", got, want)
		}
		for i := range wantBold {
			if gotBold[i] != wantBold[i] {
				t.Fatalf("rune %d bold %v, want %v (%v)", i, gotBold[i], wantBold[i], lines)
			}
		}
	}
}

// testCaptionsWrapCJK: a ja-JP caption line ("Captions are on.") wraps in
// a narrow caption box instead of running out of it.
func testCaptionsWrapCJK(t *testing.T) {
	w := &window{th: theme.New(false)}
	var ops op.Ops
	gtx := shotCtx(&ops, 400, 400)
	maxW := gtx.Dp(120)
	// ccEvent's width is clamped to maxW; the lines show the wrapping
	sz := w.ccEvent(gtx, "", "字幕がオンになっています。字幕がオンになっています。", maxW)
	if sz.Y < 2*gtx.Sp(22) {
		t.Errorf("caption %d px tall: didn't wrap", sz.Y)
	}
}
