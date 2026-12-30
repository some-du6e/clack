package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/op"
	"gioui.org/widget"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/jsrt"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/slick"
	"github.com/some-du6e/clack/internal/ui/composer"
	"github.com/some-du6e/clack/internal/ui/hovercard"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/shortcut"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// The app behind Preferences (ui-slick workflow, real upstream themes):
// Karim, 2026-11-21, Verdant Circuit on Preferences > Themes: "intended?",
// a window of flat #0d1810 with nothing drawn behind the dialog.
//
// Slack draws a modal's scrim as .c-sk-overlay:before{background-color:
// var(--dt_color-base-modal)} (client-boot-styles) over the client, which
// stays drawn. Verdant Circuit sets --dt_color-base-modal to
// rgba(13,24,16,0.98), so Slack shows the client through it at 2%: dark,
// but there (its bright text and the sidebar still read as shapes). Clack
// corrected that alpha for linear blending against the theme's #101d14
// card, where the 8-bit blend rounds to the scrim itself, and drew it
// opaque (theme.LinearAlpha). Slick's Themes tab keeps the scrim: Slick
// tells the dialog it is on "advanced". Slack's own Appearance and
// Navigation tabs peek instead (peekSidebar): no scrim at all, the client
// undimmed, so a theme can be judged as it is picked. Every check reads the
// drawn window: the app alone, then with the dialog over it.

// sbCSSColor parses #rrggbb, #rrggbbaa and rgba(r,g,b,a) into the colour
// and its alpha.
func sbCSSColor(t *testing.T, s string) (color.NRGBA, float64) {
	t.Helper()
	s = strings.TrimSpace(s)
	if in, ok := strings.CutPrefix(s, "rgba("); ok {
		p := strings.Split(strings.TrimSuffix(in, ")"), ",")
		if len(p) != 4 {
			t.Fatalf("bad colour %q", s)
		}
		var v [4]float64
		for i, x := range p {
			f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
			if err != nil {
				t.Fatalf("bad colour %q", s)
			}
			v[i] = f
		}
		return color.NRGBA{uint8(v[0]), uint8(v[1]), uint8(v[2]), 0xff}, v[3]
	}
	h := strings.TrimPrefix(s, "#")
	a := 1.0
	if len(h) == 8 {
		n, err := strconv.ParseUint(h[6:], 16, 8)
		if err != nil {
			t.Fatalf("bad colour %q", s)
		}
		a, h = float64(n)/255, h[:6]
	}
	c := parseHexColor(h)
	if c.A == 0 {
		t.Fatalf("bad colour %q", s)
	}
	return c, a
}

// sbSamples are the window's pixels outside the dialog and its shadow,
// below the top bar and above the composer (which blinks): the app the
// scrim covers. Every third pixel.
func sbSamples(sz image.Point, dlg image.Rectangle) []image.Point {
	const shadow = 72 // the card's box-shadow reaches 18+48 px below it
	keep := dlg.Inset(-shadow)
	var out []image.Point
	for y := theme.TopNavH + 8; y < sz.Y-230; y += 3 {
		for x := 0; x < sz.X; x += 3 {
			if p := image.Pt(x, y); !p.In(keep) {
				out = append(out, p)
			}
		}
	}
	return out
}

func sbLuma(c color.RGBA) float64 {
	return .299*float64(c.R) + .587*float64(c.G) + .114*float64(c.B)
}

// sbCorr is the correlation of the app's and the dimmed window's luma over
// pts (0 when either is flat).
func sbCorr(app, got *image.RGBA, pts []image.Point) (r, sdApp, sdGot float64) {
	var sa, sg, saa, sgg, sag float64
	for _, p := range pts {
		a, g := sbLuma(app.RGBAAt(p.X, p.Y)), sbLuma(got.RGBAAt(p.X, p.Y))
		sa, sg, saa, sgg, sag = sa+a, sg+g, saa+a*a, sgg+g*g, sag+a*g
	}
	n := float64(len(pts))
	va, vg := saa/n-(sa/n)*(sa/n), sgg/n-(sg/n)*(sg/n)
	sdApp, sdGot = math.Sqrt(math.Max(va, 0)), math.Sqrt(math.Max(vg, 0))
	if sdApp == 0 || sdGot == 0 {
		return 0, sdApp, sdGot
	}
	return (sag/n - (sa/n)*(sg/n)) / (sdApp * sdGot), sdApp, sdGot
}

// sbOver is a browser's sRGB blend of c at alpha a over b.
func sbOver(c color.NRGBA, a float64, b color.RGBA) color.NRGBA {
	m := func(x, y uint8) uint8 { return uint8(math.Round(float64(x)*a + float64(y)*(1-a))) }
	return color.NRGBA{m(c.R, b.R), m(c.G, b.G), m(c.B, b.B), 0xff}
}

func sbNRGBA(c color.RGBA) color.NRGBA { return color.NRGBA{c.R, c.G, c.B, 0xff} }

// checkDimmed asserts the app is drawn behind the dialog and dimmed by the
// scrim c at alpha a: the window follows the app's shapes, and the message
// pane (the surface the scrim's alpha is corrected for: Gio blends in
// linear light, a browser in sRGB, so one fill matches Slack on one
// backdrop) comes out as Slack's sRGB blend of the scrim over it.
func checkDimmed(t *testing.T, tag string, app, got *image.RGBA, pts []image.Point, pane image.Rectangle, c color.NRGBA, a float64) {
	t.Helper()
	r, sdApp, sdGot := sbCorr(app, got, pts)
	t.Logf("%s: correlation %.3f (sd %.2f, the app's %.2f)", tag, r, sdGot, sdApp)
	if sdApp < 2 {
		t.Fatalf("%s: the app alone is flat (sd %.2f): nothing to dim", tag, sdApp)
	}
	if r < 0.7 {
		flat := sbNRGBA(got.RGBAAt(pts[0].X, pts[0].Y))
		t.Errorf("%s: the app isn't drawn behind the dialog: the window doesn't follow it (correlation %.2f, sd %.2f vs the app's %.2f; first sample %s)",
			tag, r, sdGot, sdApp, svHex(flat))
	}
	// the pane's own colour, where it shows beside the dialog
	counts := map[color.RGBA][]image.Point{}
	n := 0
	for _, p := range pts {
		if p.In(pane) {
			k := app.RGBAAt(p.X, p.Y)
			counts[k] = append(counts[k], p)
			n++
		}
	}
	var k color.RGBA
	for x, ps := range counts {
		if len(ps) > len(counts[k]) {
			k = x
		}
	}
	if n == 0 || len(counts[k]) < n/2 {
		t.Fatalf("%s: no pane colour beside the dialog (%d samples)", tag, n)
	}
	want := sbOver(c, a, k)
	var rs, gs, bs []int
	for _, p := range counts[k] {
		x := got.RGBAAt(p.X, p.Y)
		rs, gs, bs = append(rs, int(x.R)), append(gs, int(x.G)), append(bs, int(x.B))
	}
	med := func(v []int) uint8 { sort.Ints(v); return uint8(v[len(v)/2]) }
	g := color.NRGBA{med(rs), med(gs), med(bs), 0xff}
	if !svNear(g, want, 2) {
		t.Errorf("%s: the pane (%s alone) is %s behind the dialog; Slack's %s at %.2f over it is %s",
			tag, svHex(sbNRGBA(k)), svHex(g), svHex(c), a, svHex(want))
	}
}

// checkUndimmed asserts the window outside the dialog is the app as drawn
// alone (Appearance and Navigation: no scrim).
func checkUndimmed(t *testing.T, tag string, app, got *image.RGBA, pts []image.Point) {
	t.Helper()
	same := 0
	var bad image.Point
	for _, p := range pts {
		if svNear(sbNRGBA(got.RGBAAt(p.X, p.Y)), sbNRGBA(app.RGBAAt(p.X, p.Y)), 2) {
			same++
		} else {
			bad = p
		}
	}
	if share := float64(same) / float64(len(pts)); share < 0.98 {
		t.Errorf("%s: the app is dimmed behind the dialog: %.1f%% of it is drawn as it is alone (e.g. %v: %s, alone %s)",
			tag, share*100, bad, svHex(sbNRGBA(got.RGBAAt(bad.X, bad.Y))), svHex(sbNRGBA(app.RGBAAt(bad.X, bad.Y))))
	}
}

func TestSlickViewCases(t *testing.T) {
	t.Run("PrefsBackdrop", testSlickViewPrefsBackdrop)
	t.Run("ComposerKeepsFocus", testSlickViewComposerKeepsFocus)
	t.Run("ReplyBarOneClickShowSendingBot", testSlickViewReplyBarOneClickShowSendingBot)
	t.Run("BetterTypingIndicatorThread", testSlickViewBetterTypingIndicatorThread)
	t.Run("FullWidthTabBar", testSlickViewFullWidthTabBar)
	t.Run("MainErrorNotice", testSlickViewMainErrorNotice)
	t.Run("SplitView", testSlickViewSplitView)
	t.Run("WrappedBridgeStillPatches", testSlickViewWrappedBridgeStillPatches)
}

func testSlickViewPrefsBackdrop(t *testing.T) {
	e := svThemesEnv(t)
	sh := newSVShooter(t, e)
	p := newSlickPage(e.a)
	defer p.close()
	var pm *prefsModal
	prefsTap = func(x *prefsModal) { pm = x }
	t.Cleanup(func() { prefsTap = nil })

	// Slack's own --dt_color-base-modal (popups' measured Backdrop):
	// rgba(29,28,29,.7) light, rgba(0,0,0,.7) dark.
	slackLight, slackDark := "rgba(29,28,29,0.7)", "rgba(0,0,0,0.7)"
	verdant := svReadTheme(t, e.dir, "verdant")
	if got := fmt.Sprint(verdant.Vars["--dt_color-base-modal"]); got != "rgba(13,24,16,0.98)" {
		t.Errorf("upstream Verdant Circuit's scrim is %s now, the test expects rgba(13,24,16,0.98)", got)
	}
	nord := svReadTheme(t, e.dir, "nord")

	pick := func(id string, dark bool) {
		t.Helper()
		e.mode(dark)
		if err := e.s.SetTheme(""); err != nil {
			t.Fatal(err)
		}
		e.until(10*time.Second, "no theme", func() bool { return !e.s.ThemeApplies() })
		if id == "" {
			return
		}
		j := svReadTheme(t, e.dir, id)
		p.pickTheme(e.card(id))
		pane, _ := svPaneOf(j)
		e.until(15*time.Second, id+" applied", func() bool {
			return e.s.ThemeApplies() && e.a.th.Dark == (j.Mode == "dark") && e.a.th.C.Bg == pane
		})
	}
	open := func(section string) *popups.Modal {
		t.Helper()
		e.a.showPrefs(section)
		var m *popups.Modal
		e.until(10*time.Second, "Preferences", func() bool {
			x, ok := topOverlay[*popups.Modal](e.a)
			m = x
			return ok && x.Title() == "Preferences" && !x.Rect().Empty()
		})
		for i := 0; i < 8; i++ { // the Themes tab's cards and the fonts settle
			e.frame()
		}
		time.Sleep(250 * time.Millisecond) // past a scrim fade
		return m
	}
	closeAll := func() {
		for {
			m, ok := topOverlay[*popups.Modal](e.a)
			if !ok {
				break
			}
			m.Close()
			e.frame()
		}
		for i := 0; i < 8; i++ {
			e.frame()
		}
	}

	for _, c := range []struct {
		name, theme, scrim string
		dark               bool
	}{
		{"verdant", "verdant", fmt.Sprint(verdant.Vars["--dt_color-base-modal"]), true},
		{"nord", "nord", fmt.Sprint(nord.Vars["--dt_color-base-modal"]), true},
		{"slack-light", "", slackLight, false},
		{"slack-dark", "", slackDark, true},
	} {
		pick(c.theme, c.dark)
		closeAll()
		app := sh.shot()
		sh.save("backdrop-"+c.name+"-app", app)

		// Preferences > Themes (Slick's tab): the scrim
		m := open(themesTabID)
		got := sh.shot()
		sh.save("backdrop-"+c.name+"-themes", got)
		col, a := sbCSSColor(t, c.scrim)
		pts := sbSamples(e.sz, m.Rect())
		checkDimmed(t, c.name+" on Themes", app, got, pts, e.regions().pane, col, a)

		// Appearance (Slack's peekSidebar tab): no scrim, after its fade
		pm.selectTab("appearance")
		e.frame()
		time.Sleep(250 * time.Millisecond)
		got = sh.shot()
		sh.save("backdrop-"+c.name+"-appearance", got)
		checkUndimmed(t, c.name+" on Appearance", app, got, sbSamples(e.sz, m.Rect()))

		// back to a tab without peekSidebar (Notifications): the scrim fades back
		pm.selectTab("notifications")
		e.frame()
		time.Sleep(250 * time.Millisecond)
		got = sh.shot()
		sh.save("backdrop-"+c.name+"-notifications", got)
		checkDimmed(t, c.name+" on Notifications", app, got, sbSamples(e.sz, m.Rect()), e.regions().pane, col, a)
		closeAll()

		// opened on Navigation (the other peekSidebar tab): no scrim from the start
		m = open("navigation")
		got = sh.shot()
		sh.save("backdrop-"+c.name+"-navigation", got)
		checkUndimmed(t, c.name+" on Navigation", app, got, sbSamples(e.sz, m.Rect()))
		closeAll()
	}
}

// A runtime the UI detached (sign-out, an account switch: its plugins
// stop on a goroutine of their own) can't put its patches back into
// slackc: a plugin it starts after the detach leaves every component, the
// next session's message menus included, on the native path.
func TestDetachedRuntimeLeavesPatchesAlone(t *testing.T) {
	e := newSVIn(t, "")
	e.installCode("PassSlick", svPassPlugin)
	e.until(5*time.Second, "MAMenu patched", func() bool { return slackc.Patched("MAMenu") })
	b := e.a.data
	s, tt := b.slick, b.taut
	b.detachTaut()
	t.Cleanup(func() { closeTaut(s, tt) })
	if slackc.Patched("MAMenu") {
		t.Fatal("MAMenu still patched after the runtime was detached")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := s.SetEnabled(ctx, "PassSlick", false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetEnabled(ctx, "PassSlick", true); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		e.frame()
		if slackc.Patched("MAMenu") {
			t.Fatal("the detached runtime's patch reached slackc")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Karim (alpha.15, Chat Tabs and Message Logger on): "I have to click like
// 5 times", "I couldn't type cuz I was getting deselected until I went
// back and forth on the tabs". One click on a sidebar row navigates; one
// click on the composer focuses it, and it keeps focus while realtime
// messages, typing and reactions arrive and a hover card opens and closes,
// so what's typed afterwards lands in it. Alone and with the plugins.
func testSlickViewComposerKeepsFocus(t *testing.T) {
	for _, tc := range []struct {
		name    string
		plugins []string
	}{
		{"alone", nil},
		{"ChatTabs", []string{"ChatTabs"}},
		{"ChatTabs+MessageLogger", []string{"ChatTabs", "MessageLogger"}},
	} {
		t.Run(tc.name, func(t *testing.T) { composerKeepsFocus(t, tc.plugins) })
	}
}

func composerKeepsFocus(t *testing.T, plugins []string) {
	e := newSV(t)
	tabs := false
	for _, id := range plugins {
		e.install(id, nil)
		tabs = tabs || id == "ChatTabs"
	}
	if tabs {
		e.until(8*time.Second, "the tab bar", func() bool { return e.tree(`slick-chat-tabs`, `data-tab-count`) != "" })
	}
	e.wait(400*time.Millisecond, func() bool { return false })

	// sidebar rows: one click each
	for _, ch := range []string{svRandom, ttGen} {
		e.click(ch)
		if got := string(e.a.router.Current()); got != "c/"+ch {
			t.Fatalf("one click on %s's row: route %s", ch, got)
		}
	}
	e.wait(300*time.Millisecond, func() bool { return false })

	cv := e.a.convos[ttGen+"/"]
	if cv == nil || cv.comp == nil || cv.compRect.Empty() {
		t.Fatal("no #general composer laid out")
	}
	cb, ok := cv.comp.(composerBox)
	if !ok {
		t.Fatalf("the composer is a %T", cv.comp)
	}
	focused := func() bool { return e.rt.Source().Focused(cb.FocusTag()) }

	// one click on the composer focuses it
	p := cv.compRect.Min.Add(image.Pt(60, cv.compRect.Dy()/2))
	pt := f32.Pt(float32(p.X), float32(p.Y))
	e.clock += time.Second
	e.rt.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt, Time: e.clock},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt, Time: e.clock + 10*time.Millisecond},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt, Time: e.clock + 60*time.Millisecond},
	)
	for i := 0; i < 3; i++ {
		e.frame()
	}
	if !focused() {
		t.Fatal("one click on the composer didn't focus it")
	}

	// idle with realtime traffic and a hover card
	ctl := &e.a.hover.ctl
	lost := -1
	base := time.Now().Unix()
	for i := 0; i < 80; i++ {
		switch i % 20 {
		case 0: // someone posts
			ts := fmt.Sprintf("%d.%06d", base, 100+i)
			raw, _ := json.Marshal(map[string]any{"type": "message", "channel": ttGen, "user": svAlice, "text": "hi " + ts, "ts": ts})
			e.ca.Inject(slack.Event{Type: "message", Channel: json.RawMessage(`"` + ttGen + `"`), Raw: raw})
		case 5: // typing
			raw, _ := json.Marshal(map[string]any{"type": "user_typing", "channel": ttGen, "user": svBob})
			e.ca.Inject(slack.Event{Type: "user_typing", Channel: json.RawMessage(`"` + ttGen + `"`), Raw: raw})
		case 8: // a reaction on the newest message
			ts := fmt.Sprintf("%d.%06d", base, 100+i-8)
			raw, _ := json.Marshal(map[string]any{"type": "reaction_added", "user": svBob, "reaction": "tada",
				"item": map[string]any{"type": "message", "channel": ttGen, "ts": ts}})
			e.ca.Inject(slack.Event{Type: "reaction_added", Raw: raw})
		case 10: // a hover card opens over a name, then closes
			ctl.Show(hovercard.Request{Key: svAlice, UserID: svAlice, Anchor: image.Rect(300, 300, 360, 318)}, time.Now())
		case 15:
			ctl.Close()
		}
		e.frame()
		if lost < 0 && !focused() {
			lost = i
		}
		time.Sleep(15 * time.Millisecond)
	}
	if lost >= 0 {
		t.Errorf("the composer lost key focus at idle frame %d (realtime traffic and hover cards only)", lost)
	}
	t.Logf("frames the primary body was missing from (stood in): %d", e.a.standIns)

	// typing lands in it
	st := e.rt.EditorState()
	e.rt.Queue(key.EditEvent{Range: st.Selection.Range, Text: "hello"})
	for i := 0; i < 3; i++ {
		e.frame()
	}
	if got := cb.DocText(); !strings.Contains(got, "hello") {
		t.Errorf("typed after idling, the composer holds %q", got)
	}
	// leave no draft behind: drafts live per process, keyed by channel,
	// and later tests type into #general's composer
	e.rt.Queue(key.Event{Name: "A", Modifiers: key.ModShortcut, State: key.Press}, key.Event{Name: "A", Modifiers: key.ModShortcut, State: key.Release},
		key.Event{Name: key.NameDeleteBackward, State: key.Press}, key.Event{Name: key.NameDeleteBackward, State: key.Release})
	for i := 0; i < 3; i++ {
		e.frame()
	}
	if got := strings.TrimSpace(cb.DocText()); got != "" {
		t.Errorf("couldn't clear the composer: %q", got)
	}
}

// svJS evaluates an async function body in the shared runtime with a
// short deadline and reports how long the JS thread took to answer.
func (e *svEnv) svJS(rt *jsrt.Runtime, body string, d time.Duration) (string, time.Duration, error) {
	svJSN++
	name := fmt.Sprintf("__svProbe%d", svJSN)
	t0 := time.Now()
	if _, err := rt.Eval(name+".js", "globalThis."+name+" = async () => { "+body+" }"); err != nil {
		return "", time.Since(t0), err
	}
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	out, err := rt.Call(ctx, name)
	return string(out), time.Since(t0), err
}

var svJSN int

// HaikuWarning with ChatTabs (its renderer and main half, two tabs open
// so the tab bar wires Ctrl+W through before-input-event): typing a haiku
// in the channel composer and pressing Enter opens HaikuWarning's dialog
// in document.body, like Slick on Slack. Clack cleared the composer and
// the send never settled.
func TestSlickViewHaikuWarningWithChatTabs(t *testing.T) {
	t.Run("alone", func(t *testing.T) { haikuThroughComposer(t, 0) })
	t.Run("ChatTabs-one-tab", func(t *testing.T) { haikuThroughComposer(t, 1) })
	t.Run("ChatTabs-two-tabs", func(t *testing.T) { haikuThroughComposer(t, 2) })
}

func haikuThroughComposer(t *testing.T, tabs int) {
	e := newSV(t)
	if tabs > 0 {
		e.install("ChatTabs", nil)
		e.until(8*time.Second, "the tab bar", func() bool { return e.tree(`slick-chat-tabs`, `data-tab-count`) != "" })
	}
	e.install("HaikuWarning", nil)
	if tabs > 1 {
		chatTabsTwoTabs(t, e)
	}
	haikuSend(t, e, tabs > 0)
}

func chatTabsTwoTabs(t *testing.T, e *svEnv) {
	e.until(8*time.Second, "the tab bar", func() bool { return e.tree(`slick-chat-tabs`, `data-tab-count`) != "" })
	// a second tab, so the tab bar asks the main half for Ctrl+W
	e.until(8*time.Second, "ChatTabs' getTemplate on #random's trigger", func() bool {
		return e.tree(`"$key":"ct:`+svRandom+`"`, `"getTemplate":{"$fn"`) != "" && e.a.sbMenu.gts[svRandom].ID != 0
	})
	e.rightClick(svRandom)
	e.until(5*time.Second, "#random's context menu", func() bool { return e.lastMenu(svRandom) != nil })
	if open, ok := menuItem(e.lastMenu(svRandom), "slick-chat-tabs-open"); ok {
		open.Do()
	}
	e.until(8*time.Second, "two tabs", func() bool { return e.tree("slick-chat-tabs__tab", `data-tab-count":2`) != "" })
	e.dismissOverlays()
	e.click(ttGen)
	e.until(5*time.Second, "#general again", func() bool { return string(e.a.router.Current()) == "c/"+ttGen })
}

func haikuSend(t *testing.T, e *svEnv, logKeys bool) {
	rt, err := e.a.Taut().JS()
	if err != nil {
		t.Fatal(err)
	}
	probe := func(body string) string {
		out, d, err := e.svJS(rt, body, 3*time.Second)
		if err != nil || d > time.Second {
			t.Logf("  JS probe answered in %v: %s err=%v", d, out, err)
		}
		return out
	}
	t.Logf("window key listeners: keydown=%v keyup=%v", e.a.Taut().Bridge().WantsEvent("keydown"), e.a.Taut().Bridge().WantsEvent("keyup"))

	// what JS answers: the composer's send runs the checks in one JS call
	// with its thunk (taut's CheckThenDispatch), through __taut.sendCheck
	e.frame() // syncHooks installs taut's check
	if composer.SendChecks == nil {
		t.Fatal("the composer has no send check with HaikuWarning on")
	}
	probe(`const orig = __taut.sendCheck; globalThis.__scLog = []
		__taut.sendCheck = async (c) => {
			const e = { t0: Date.now(), c: JSON.stringify(c).slice(0, 400) }
			__scLog.push(e)
			try { const r = await orig(c); e.r = r; return r } catch (x) { e.err = String(x); throw x } finally { e.t1 = Date.now() }
		}`)
	defer func() {
		t.Logf("route %s; JS send checks: %s", e.a.router.Current(), probe(`return __scLog.map((e) => ({ ...e, ms: e.t1 ? e.t1 - e.t0 : 'pending' }))`))
	}()

	if logKeys {
		probe(`globalThis.__keys = []; window.addEventListener('keydown', (e) => __keys.push(e.key + '@' + (e.target?.localName ?? '?')), true)`)
		defer func() { t.Logf("keydowns JS saw: %s", probe(`return __keys.join(' ')`)) }()
	}
	cv := e.a.convos[ttGen+"/"]
	if cv == nil || cv.comp == nil {
		t.Fatal("no #general composer")
	}
	cb, ok := cv.comp.(composerBox)
	if !ok {
		t.Fatalf("the composer is a %T", cv.comp)
	}
	const haiku = "an old silent pond a frog jumps into the pond splash silence again"
	cb.InsertText(haiku)
	for i := 0; i < 4; i++ {
		e.frame()
	}
	t.Logf("route before Enter: %s", e.a.router.Current())
	t0 := time.Now()
	e.rt.Queue(key.Event{Name: key.NameReturn, State: key.Press}, key.Event{Name: key.NameReturn, State: key.Release})
	opened := e.wait(12*time.Second, func() bool {
		return probe(`return !!document.querySelector('dialog.slick-haiku-dialog')`) == "true"
	})
	if !opened {
		t.Logf("body: %s", probe(`return document.body.innerHTML.slice(0, 2000)`))
		direct := probe(`return await Promise.race([__taut.sendCheck({kind:'channel',channelId:'` + ttGen + `',blocks:[]}).then(String), new Promise((r) => setTimeout(() => r('pending'), 1500))])`)
		t.Logf("a direct sendCheck now: %s", direct)
		t.Fatalf("no haiku dialog %v after Enter", time.Since(t0))
	}
	t.Logf("haiku dialog after %v", time.Since(t0))
	var st struct {
		Open, Focused bool
	}
	_ = json.Unmarshal([]byte(probe(`const d = document.querySelector('dialog.slick-haiku-dialog')
		return { open: d.open, focused: d.contains(document.activeElement) }`)), &st)
	if !st.Open || !st.Focused {
		t.Errorf("the dialog: %+v; want open with its Keep editing button focused", st)
	}
	if n := probe(`return __scLog.length`); n != "1" {
		t.Fatalf("the send ran %s send checks, want 1", n)
	}
	// the page under it is modal: Escape goes to the dialog (cancel, close),
	// HaikuWarning settles false and the message goes back to the composer
	for i := 0; i < 3; i++ {
		e.frame()
	}
	e.rt.Queue(key.Event{Name: key.NameEscape, State: key.Press}, key.Event{Name: key.NameEscape, State: key.Release})
	closed := e.wait(5*time.Second, func() bool {
		return probe(`return !document.querySelector('dialog.slick-haiku-dialog')`) == "true"
	})
	if !closed {
		t.Fatal("Escape didn't close the dialog")
	}
	// no frames from here: the held-back haiku goes back into the composer
	// at its next layout and becomes #general's draft, which the next
	// subtest's composer would start with
	settled := false
	for dl := time.Now().Add(5 * time.Second); !settled && time.Now().Before(dl); time.Sleep(20 * time.Millisecond) {
		settled = probe(`return !!__scLog[0]?.t1`) == "true"
	}
	if !settled {
		t.Error("the send check didn't settle after Escape")
	} else if r := probe(`return __scLog[0].r ?? null`); r != "false" {
		t.Errorf("the send check settled %s after Escape (Keep editing), want false", r)
	}
	// and the haiku stayed unsent: a send puts its pending copy in at once
	time.Sleep(200 * time.Millisecond)
	if tl := e.ca.S.Timeline(ttGen); tl != nil {
		for _, m := range tl.Msgs {
			if m.Text == haiku {
				t.Errorf("the haiku went out after Keep editing (ts %s)", m.TS)
			}
		}
	}
}

// Slick themes on overlays (ui-slick workflow): a Slick theme's CSS
// applies document-wide in Slack, so Preferences, menus and every other
// dialog take it. Every bundled theme repaints them with one raw rule,
// `[role=menu],[role=dialog],[role=listbox],.c-menu,.p-ia4_floating_window,
// .c-popover__content{background-color:…;border:1px solid …}`, its active
// Preferences tab with `.c-tabs__tab_menu--vertical .c-tabs__tab
// .c-tabs__tab--active{background-color:…}`, and the rest with Slack's
// tokens. This draws Preferences and a menu over the real upstream themes
// and reads the pixels. Screenshots go to SLICK_SHOTS_DIR. Synthetic data
// only.

// svOverlayWant is what a theme's CSS gives the overlays ("" = the theme
// has no rule for it).
type svOverlayWant struct {
	id     string
	dialog string // [role=dialog] / .c-menu background-color
	tab    string // the active vertical tab's background-color
	text   string // --dt_color-content-pry / --sk_primary_foreground
	dark   bool   // the mode to draw in (dark-only themes)
	both   bool   // modeless: draw in light and dark
}

// Values copied from Slick's themes/*.json (main, 2026-11-08); the test
// re-reads the CSS so an upstream change shows up as a mismatch.
var svOverlayWants = []svOverlayWant{
	{id: "hot-dog-stand", dialog: "#cc0000", tab: "#cccc00", text: "#ffff00", both: true},
	{id: "nord", dialog: "#3b4252", tab: "#81a1c1", text: "#eceff4", dark: true},
	{id: "catppuccin-mocha", dialog: "#181825", tab: "#cba6f7", text: "#cdd6f4", dark: true},
	{id: "gruvbox-dark", dialog: "#32302f", tab: "#fabd2f", text: "#ebdbb2", dark: true},
	{id: "amoled", dialog: "#000000", dark: true},
}

// svPrefsRegions are Preferences' surfaces in the 1280×860 test window:
// the 800×700 dialog centred at (240, 80), its 76px header, the nav at
// (16, 17) under it with 29px tabs every 33px (Notifications, the second,
// is current), the page from x 249.
type svPrefsRegions struct{ panel, nav, tab image.Rectangle }

func svPrefsRegionsOf() svPrefsRegions {
	x, y := 240, 80
	body := y + 76
	return svPrefsRegions{
		panel: image.Rect(x+260, body+20, x+780, y+690),
		nav:   image.Rect(x+16, body+17+33*4, x+221, body+17+33*14),
		tab:   image.Rect(x+16+40, body+17+33+3, x+16+200, body+17+33+26),
	}
}

func (e *svEnv) closeOverlays() {
	for e.a.dismissTop() {
	}
	for i := 0; i < 3; i++ {
		e.frame()
	}
}

// checkPrefs opens Preferences and asserts its dialog and active tab.
func (e *svEnv) checkPrefs(sh *svShooter, w svOverlayWant, tag, shot string) {
	t := e.t
	t.Helper()
	e.closeOverlays()
	e.a.showPrefs("notifications")
	for i := 0; i < 6; i++ {
		e.frame()
	}
	img := sh.shot()
	sh.save(shot, img)
	r := svPrefsRegionsOf()
	bg, share := svDominant(img, r.panel)
	t.Logf("%s prefs panel: %s (%.0f%%)", tag, svHex(bg), share*100)
	if !svNear(bg, parseHexColor(w.dialog), 6) {
		t.Errorf("%s: Preferences is %s, the theme's [role=dialog] rule says %s", tag, svHex(bg), w.dialog)
	}
	if c, _ := svDominant(img, r.nav); !svNear(c, parseHexColor(w.dialog), 6) {
		t.Errorf("%s: the Preferences nav is %s, want the dialog's %s", tag, svHex(c), w.dialog)
	}
	if w.tab != "" {
		c, share := svDominant(img, r.tab)
		t.Logf("%s active tab: %s (%.0f%%)", tag, svHex(c), share*100)
		if !svNear(c, parseHexColor(w.tab), 6) {
			t.Errorf("%s: the active tab is %s, the theme says %s", tag, svHex(c), w.tab)
		}
	}
	if w.text != "" {
		if n := pixeltest.Ink(img, r.panel, parseHexColor(w.text), bg); n < 40 {
			t.Errorf("%s: no %s text on the Preferences page (%d px)", tag, w.text, n)
		}
	}
	// a theme: Slack's default dialog surfaces must not show through
	for _, gray := range []color.NRGBA{rgbT(0xffffff), rgbT(0x222529), rgbT(0x1a1d21), rgbT(0xf8f8f8)} {
		if w.id == "slack" || w.dialog == svHex(gray) {
			continue
		}
		if n := pixeltest.Count(img, r.panel, gray, 2); n > r.panel.Dx()*r.panel.Dy()/20 {
			t.Errorf("%s: %d px of Slack's default %s in Preferences", tag, n, svHex(gray))
		}
	}
}

// checkMenu opens a menu over the pane and asserts its card.
func (e *svEnv) checkMenu(sh *svShooter, w svOverlayWant, tag, shot string) {
	t := e.t
	t.Helper()
	e.closeOverlays()
	e.a.menu(image.Pt(520, 300), []MenuItem{{Label: "Copy link"}, {Label: "Mark unread"}, {Divider: true}, {Label: "Leave channel", Danger: true}})
	for i := 0; i < 4; i++ {
		e.frame()
	}
	img := sh.shot()
	sh.save(shot, img)
	area := image.Rect(480, 260, 900, 560)
	n := pixeltest.Count(img, area, parseHexColor(w.dialog), 6)
	t.Logf("%s menu %s: %d px", tag, w.dialog, n)
	if n < 15000 {
		t.Errorf("%s: the menu card isn't the theme's %s (%d px)", tag, w.dialog, n)
	}
	e.closeOverlays()
}

// TestSlickViewThemeOverlays picks upstream themes and checks Preferences
// and menus take their overlay rules and tokens, and that with Slack's own
// look they keep Slack's.
func TestSlickViewThemeOverlays(t *testing.T) {
	e := svThemesEnv(t)
	sh := newSVShooter(t, e)
	p := newSlickPage(e.a)
	defer p.close()
	defer e.closeOverlays()

	// no theme: Slack's measured dialog
	for _, dark := range []bool{false, true} {
		e.mode(dark)
		if err := e.s.SetTheme(""); err != nil {
			t.Fatal(err)
		}
		e.until(10*time.Second, "no theme", func() bool { return !e.s.ThemeApplies() })
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		// Preferences is .c-sk-modal (--dt_color-base-pry, #1a1d21 in
		// dark), menus .c-menu (--dt_color-ctr-pry)
		prefs := svOverlayWant{id: "slack", dialog: map[bool]string{false: "#ffffff", true: "#1a1d21"}[dark]}
		menu := svOverlayWant{id: "slack", dialog: map[bool]string{false: "#ffffff", true: "#222529"}[dark]}
		e.checkPrefs(sh, prefs, "Slack ("+mode+")", "overlay-slack-prefs-"+mode)
		e.checkMenu(sh, menu, "Slack ("+mode+")", "overlay-slack-menu-"+mode)
	}

	for _, w := range svOverlayWants {
		j := svReadTheme(t, e.dir, w.id)
		css := string(j.CSS)
		short := w.dialog // #000000 is written #000
		if len(short) == 7 && short[1] == short[2] && short[3] == short[4] && short[5] == short[6] {
			short = "#" + short[1:2] + short[3:4] + short[5:6]
		}
		if !strings.Contains(css, "[role=dialog]") || !strings.Contains(css, "background-color:"+w.dialog) && !strings.Contains(css, "background-color:"+short+" ") {
			t.Errorf("%s: upstream has no [role=dialog] rule with %s now", w.id, w.dialog)
		}
		if w.tab != "" && !strings.Contains(css, ".c-tabs__tab:active{background-color:"+w.tab) {
			t.Errorf("%s: upstream's active tab isn't %s now", w.id, w.tab)
		}
		modes := []bool{w.dark}
		if w.both {
			modes = []bool{false, true}
		}
		for _, dark := range modes {
			mode := map[bool]string{false: "light", true: "dark"}[dark]
			tag := fmt.Sprintf("%s (%s)", w.id, mode)
			e.closeOverlays()
			e.mode(dark)
			if err := e.s.SetTheme(""); err != nil {
				t.Fatal(err)
			}
			e.until(10*time.Second, "no theme", func() bool { return !e.s.ThemeApplies() })
			p.pickTheme(e.card(w.id))
			e.until(15*time.Second, tag+" applied", func() bool { return e.s.ThemeApplies() && e.a.th.Dark == dark })
			e.checkPrefs(sh, w, tag, "overlay-"+w.id+"-prefs-"+mode)
			e.checkMenu(sh, w, tag, "overlay-"+w.id+"-menu-"+mode)
		}
	}
}

// svPanelOf reports whether a plugin set an api.settings.panel (in a file
// of its own: a branch proving the tests fail on the code before it stands
// it in).
func svPanelOf(p slick.PluginInfo) bool { return p.Panel }

// Karim, 2026-12-19 (alpha.186): the reply bar ("2 replies") took two
// clicks to open its thread. Their inspect report has ShowSendingBot on,
// whose ProgressiveDisclosureSuccessCoachmarkWrapper context wrap sits
// around the bar (MessageKitGutter < ProgressiveDisclosure… < Message).
// One click, the pointer moved onto the bar over a few frames, must open
// the thread with the plugin on, a thread already open in the pane or not.
func testSlickViewReplyBarOneClickShowSendingBot(t *testing.T) {
	const rootA, rootB = "1700000000.000100", "1700000060.000200"
	e := newSV(t)
	e.ca.S.SetLatest(ttGen, []slack.Message{
		{Type: "message", TS: rootA, ThreadTS: rootA, User: svAlice, Text: "synthetic root one", ReplyCount: 2,
			ReplyUsers: []string{svBob}, LatestReply: "1700000300.000100"},
		{Type: "message", TS: rootB, ThreadTS: rootB, User: svBob, Text: "synthetic root two", ReplyCount: 2,
			ReplyUsers: []string{svAlice}, LatestReply: "1700000400.000100"},
	}, false)
	for _, r := range []string{rootA, rootB} {
		e.ca.S.SetThread(ttGen, r, []slack.Message{
			{Type: "message", TS: r, ThreadTS: r, User: svAlice, Text: "root", ReplyCount: 1},
			{Type: "message", TS: r[:10] + ".900000", ThreadTS: r, User: svBob, Text: "a reply"},
		})
	}
	e.install("ShowSendingBot", nil)
	e.until(5*time.Second, "the coachmark point patched", func() bool {
		return slackc.Patched("ProgressiveDisclosureSuccessCoachmarkWrapper")
	})
	e.a.Navigate("c/" + ttGen)
	cv := func() *messages.ChannelView {
		if c := e.a.convos[ttGen+"/"]; c != nil {
			if l, ok := c.list.(channelList); ok {
				return l.ChannelView
			}
		}
		return nil
	}
	rowOf := func(ts string) (image.Rectangle, bool) {
		v := cv()
		if v == nil {
			return image.Rectangle{}, false
		}
		for _, r := range v.RowRects() {
			if r.TS == ts {
				return r.R, true
			}
		}
		return image.Rectangle{}, false
	}
	e.until(10*time.Second, "both roots drawn with their reply bars", func() bool {
		_, a := rowOf(rootA)
		_, b := rowOf(rootB)
		return a && b && e.tree(`"n":"ProgressiveDisclosureSuccessCoachmarkWrapper"`) != ""
	})
	for i := 0; i < 5; i++ {
		e.frame()
	}
	clickBar := func(ts string) {
		t.Helper()
		r, _ := rowOf(ts)
		// the bar: the row's bottom 34 px, 4 px over its padding
		p := image.Pt(r.Min.X+120, r.Max.Y-25)
		from := image.Pt(p.X, r.Min.Y+8)
		for i := 0; i <= 4; i++ {
			q := from.Add(p.Sub(from).Mul(i).Div(4))
			e.clock += 30 * time.Millisecond
			e.rt.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(q.X), float32(q.Y)), Time: e.clock})
			e.frame()
		}
		for i := 0; i < 5; i++ {
			e.frame()
		}
		pt := f32.Pt(float32(p.X), float32(p.Y))
		e.clock += time.Second
		e.rt.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt, Time: e.clock})
		e.frame()
		e.rt.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt, Time: e.clock + 90*time.Millisecond})
		e.frame()
	}
	opened := func(ts string) bool {
		s := e.a.secondary
		return s.kind == secThread && !s.hidden && s.channel == ttGen && s.ts == ts
	}
	clickBar(rootA)
	if !e.wait(3*time.Second, func() bool { return opened(rootA) }) {
		t.Fatalf("one click on the reply bar with ShowSendingBot on didn't open the thread (secondary %+v)", e.a.secondary.kind)
	}
	for i := 0; i < 10; i++ {
		e.frame()
	}
	clickBar(rootB)
	if !e.wait(3*time.Second, func() bool { return opened(rootB) }) {
		t.Fatalf("with a thread open, one click on another reply bar didn't switch to it (pane on %s)", e.a.secondary.ts)
	}
}

// Slick's bundled themes through the whole native window (ui-slick
// workflow): the real upstream themes/*.json (SLICK_PLUGINS_DIR/themes,
// cloned from github.com/3kh0/slick) selected the way Preferences > Slick
// > Themes selects them, over a Slack account theme (users.prefs
// ia_theme) that must lose to them, as in Slack + Slick. Each check reads
// the pixels the window drew: chrome, sidebar, header, message pane,
// composer, its border and the message text. Screenshots go to
// SLICK_SHOTS_DIR (light and dark). Synthetic data only.

// svThemeWant is what a theme's JSON says the main surfaces are ("" = the
// theme doesn't set it; checked loosely or not at all).
type svThemeWant struct {
	id                  string
	chrome, sidebar     string // .p-theme_background, .p-view_contents--sidebar
	pane, header        string // --sk_primary_background, .p-view_header
	composer, border    string // .p-message_input__input_container_unstyled
	text                string // --sk_primary_foreground
	sidebarDark         bool   // no sidebar colour: Slack's dark sidebar over the chrome (near black)
	modeless            bool   // no "mode": applies in light and dark
	composerIsPane      bool   // the composer's background is the pane's
	skipHeader, skipBox bool
	paneFromCSS         bool // the pane is a raw CSS background, not the vars'
}

// Values copied from Slick's themes/*.json (main, 2026-11-08); the test
// also re-reads the JSON so a changed upstream theme shows up as a
// mismatch, not a silent pass.
var svThemeWants = []svThemeWant{
	{id: "amoled", chrome: "#000000", sidebarDark: true, pane: "#000000", header: "#000000", border: "#2a2a2a", composerIsPane: true},
	{id: "catppuccin-mocha", chrome: "#11111b", sidebar: "#181825", pane: "#1e1e2e", header: "#1e1e2e", composer: "#181825", border: "#45475a", text: "#cdd6f4"},
	{id: "nord", chrome: "#2e3440", sidebar: "#3b4252", pane: "#2e3440", header: "#2e3440", composer: "#3b4252", border: "#4c566a", text: "#eceff4"},
	{id: "gruvbox-dark", chrome: "#1d2021", sidebar: "#32302f", pane: "#282828", header: "#282828", composer: "#32302f", border: "#504945", text: "#ebdbb2"},
	// Material paints the primary view and message pane with its own
	// --slick-material-background (raw CSS, not --sk_primary_background)
	// and floats the header and composer on lighter surfaces.
	{id: "material", paneFromCSS: true, chrome: "#1c1f2a", sidebar: "#1c1f2a", pane: "#1c1f2a", header: "#262b3c", composer: "#2e3449", text: "#dbe0e6"},
	{id: "hot-dog-stand", modeless: true, chrome: "#ff0000", sidebar: "#ffff00", pane: "#ff0000", header: "#ffff00", composer: "#cc0000", border: "#cccc00", text: "#ffff00"},
}

// svThemeJSON is the upstream theme file.
type svThemeJSON struct {
	Name string                    `json:"name"`
	Mode string                    `json:"mode"`
	Vars map[string]any            `json:"vars"`
	Side map[string]any            `json:"sidebar"`
	CSS  json.RawMessage           `json:"css"`
	Pal  map[string]map[string]any `json:"palette"`
}

func svReadTheme(t *testing.T, dir, id string) svThemeJSON {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "themes", id+".json"))
	if err != nil {
		t.Fatalf("upstream theme %s: %v", id, err)
	}
	var j svThemeJSON
	if err := json.Unmarshal(b, &j); err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	return j
}

// svTriple reads Slack's "r,g,b" token form.
func svTriple(s string) (color.NRGBA, bool) {
	var r, g, b int
	if _, err := fmt.Sscanf(strings.ReplaceAll(s, " ", ""), "%d,%d,%d", &r, &g, &b); err != nil {
		return color.NRGBA{}, false
	}
	return color.NRGBA{uint8(r), uint8(g), uint8(b), 0xff}, true
}

// svPaneOf is the pane colour a theme's vars give (Slack paints the
// primary view from --sk_primary_background).
func svPaneOf(j svThemeJSON) (color.NRGBA, bool) {
	if s, ok := j.Vars["--sk_primary_background"].(string); ok {
		if c, ok := svTriple(s); ok {
			return c, true
		}
	}
	if s, ok := j.Vars["--dt_color-base-pry"].(string); ok && len(s) == 7 {
		return parseHexColor(s), true
	}
	return color.NRGBA{}, false
}

// svCopyThemes puts the upstream themes where Slick reads bundled ones.
func svCopyThemes(t *testing.T, src, home string) int {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(src, "themes", "*.json"))
	if len(files) == 0 {
		t.Fatalf("no upstream themes in %s/themes (the workflow copies Slick's themes/ there)", src)
	}
	dst := filepath.Join(home, "slick", "themes")
	if err := os.MkdirAll(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, filepath.Base(f)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return len(files)
}

// svShooter renders the env's frames into a headless GPU window.
type svShooter struct {
	e   *svEnv
	win *headless.Window
	dir string
}

func newSVShooter(t *testing.T, e *svEnv) *svShooter {
	w, err := pixeltest.NewWindow(e.sz.X, e.sz.Y)
	if err != nil {
		if os.Getenv("CLACK_PIXEL_TESTS") != "" {
			t.Fatalf("headless GPU: %v", err)
		}
		t.Skipf("no headless GPU (%v)", err)
	}
	t.Cleanup(w.Release)
	return &svShooter{e: e, win: w, dir: os.Getenv("SLICK_SHOTS_DIR")}
}

// shot draws a frame and reads it back.
func (s *svShooter) shot() *image.RGBA {
	s.e.frame()
	if err := s.win.Frame(s.e.ops); err != nil {
		s.e.t.Fatalf("frame: %v", err)
	}
	img := image.NewRGBA(image.Rectangle{Max: s.e.sz})
	if err := s.win.Screenshot(img); err != nil {
		s.e.t.Fatalf("screenshot: %v", err)
	}
	return img
}

func (s *svShooter) save(name string, img *image.RGBA) {
	if s.dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(s.dir, name+".png"))
	if err != nil {
		s.e.t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		s.e.t.Fatal(err)
	}
}

// svRegions are the window's main surfaces (1 px per dp in tests).
type svRegions struct{ chrome, sidebar, header, pane, composer image.Rectangle }

func (e *svEnv) regions() svRegions {
	navH, railW, inset := theme.TopNavH, theme.RailW, theme.PanelInset
	sbW := e.a.sidebar.width
	sz := e.sz
	px := railW + sbW // the primary view's left edge
	return svRegions{
		chrome:   image.Rect(0, navH+260, railW, sz.Y),
		sidebar:  image.Rect(railW+12, navH+90, px-12, sz.Y-inset-12),
		header:   image.Rect(px+260, navH+6, sz.X-inset-260, navH+40),
		pane:     image.Rect(px+20, navH+140, sz.X-inset-20, sz.Y-230),
		composer: image.Rect(px+8, sz.Y-inset-170, sz.X-inset-8, sz.Y-inset-4),
	}
}

// svDominant is the most common colour in r and its share.
func svDominant(img *image.RGBA, r image.Rectangle) (color.NRGBA, float64) {
	r = r.Intersect(img.Bounds())
	counts := map[[3]uint8]int{}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			p := img.RGBAAt(x, y)
			counts[[3]uint8{p.R, p.G, p.B}]++
		}
	}
	var best [3]uint8
	n := -1
	for k, v := range counts {
		if v > n || (v == n && fmt.Sprint(k) < fmt.Sprint(best)) {
			best, n = k, v
		}
	}
	if r.Empty() {
		return color.NRGBA{}, 0
	}
	return color.NRGBA{best[0], best[1], best[2], 0xff}, float64(n) / float64(r.Dx()*r.Dy())
}

func svNear(a, b color.NRGBA, tol int) bool {
	d := func(x, y uint8) int {
		if x > y {
			return int(x - y)
		}
		return int(y - x)
	}
	return d(a.R, b.R) <= tol && d(a.G, b.G) <= tol && d(a.B, b.B) <= tol
}

func svHex(c color.NRGBA) string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }

func svLuma(c color.NRGBA) int { return (299*int(c.R) + 587*int(c.G) + 114*int(c.B)) / 1000 }

// card is Preferences > Slick > Themes' card for id.
func (e *svEnv) card(id string) slick.ThemeCard {
	e.t.Helper()
	for _, c := range e.s.Settings().Themes {
		if c.ID == id {
			return c
		}
	}
	e.t.Fatalf("no theme card %q", id)
	return slick.ThemeCard{}
}

// mode switches light/dark the way Appearance does and waits for it.
func (e *svEnv) mode(dark bool) {
	e.t.Helper()
	e.a.pickMode(dark)
	e.until(10*time.Second, fmt.Sprintf("dark=%v", dark), func() bool { return e.a.th.Dark == dark })
}

// svThemesEnv is the shell with the upstream themes installed, an account
// theme (Ocean) set, and synthetic messages in #general.
func svThemesEnv(t *testing.T) *svEnv {
	n := 0
	e := newSV(t, func(home string, a *App, ca *core.App) {
		n = svCopyThemes(t, os.Getenv("SLICK_PLUGINS_DIR"), home)
		ca.S.SetLatest(ttGen, []slack.Message{
			{Type: "message", TS: "1700000000.000100", User: svAlice, Text: "synthetic message one: the theme should paint this pane"},
			{Type: "message", TS: "1700000060.000200", User: svBob, Text: "synthetic message two, with *bold* and a <https://example.com|link>"},
			{Type: "message", TS: "1700000120.000300", User: ttSelf, Text: "synthetic message three"},
		}, false)
		// Slack's account theme (Ocean): Slick themes must still win over it
		pr := ca.S.Prefs
		pr.IATheme = ochinJSON
		ca.S.SetPrefs(pr, nil)
		a.applyAccountPrefs(ca.Prefs())
		if !a.acct.set {
			t.Fatal("the account theme didn't apply")
		}
	})
	if got := len(e.s.Settings().Themes); got < n+2 { // + Slack's and "Custom CSS only"
		t.Fatalf("%d theme cards for %d upstream themes", got, n)
	}
	e.a.Navigate("c/" + ttGen)
	for i := 0; i < 10; i++ {
		e.frame()
	}
	return e
}

// checkSurfaces asserts what the window shows for w in the current mode.
func (e *svEnv) checkSurfaces(img *image.RGBA, w svThemeWant, tag string) {
	t := e.t
	t.Helper()
	r := e.regions()
	type m struct {
		name string
		rect image.Rectangle
		want string
	}
	got := map[string]color.NRGBA{}
	for _, x := range []m{
		{"chrome", r.chrome, w.chrome},
		{"sidebar", r.sidebar, w.sidebar},
		{"header", r.header, w.header},
		{"pane", r.pane, w.pane},
	} {
		c, share := svDominant(img, x.rect)
		got[x.name] = c
		t.Logf("%s %s: %s (%.0f%% of %v)", tag, x.name, svHex(c), share*100, x.rect)
		if x.want == "" || (x.name == "header" && w.skipHeader) {
			continue
		}
		if !svNear(c, parseHexColor(x.want), 6) {
			t.Errorf("%s: the %s is %s, the theme says %s", tag, x.name, svHex(c), x.want)
		}
	}
	if w.sidebarDark && svLuma(got["sidebar"]) > 24 {
		t.Errorf("%s: the sidebar is %s, not near black over the theme's black chrome", tag, svHex(got["sidebar"]))
	}
	// the account theme (Ocean, #1264a3 chrome) must not show through
	if svNear(got["chrome"], rgbT(0x1264a3), 12) || svNear(got["chrome"], rgbT(0x093a73), 12) {
		t.Errorf("%s: the chrome is the account theme's %s, not the Slick theme's", tag, svHex(got["chrome"]))
	}
	if !w.skipBox {
		box := w.composer
		if w.composerIsPane {
			box = w.pane
		}
		if box != "" {
			n := pixeltest.Count(img, r.composer, parseHexColor(box), 6)
			share := float64(n) / float64(r.composer.Dx()*r.composer.Dy())
			t.Logf("%s composer %s: %.0f%%", tag, box, share*100)
			if share < 0.2 {
				t.Errorf("%s: the composer isn't %s (%.0f%% of its area)", tag, box, share*100)
			}
		}
		if w.border != "" {
			n := pixeltest.Count(img, r.composer, parseHexColor(w.border), 10)
			t.Logf("%s composer border %s: %d px", tag, w.border, n)
			if n < 500 {
				t.Errorf("%s: the composer border isn't %s (%d px)", tag, w.border, n)
			}
		}
	}
	fg := e.a.th.C.Fg
	if w.text != "" {
		fg = parseHexColor(w.text)
		if !svNear(e.a.th.C.Fg, fg, 2) {
			t.Errorf("%s: text colour %s, the theme says %s", tag, svHex(e.a.th.C.Fg), w.text)
		}
	}
	if n := pixeltest.Ink(img, r.pane, fg, got["pane"]); n < 40 {
		t.Errorf("%s: no %s message text on the pane (%d px)", tag, svHex(fg), n)
	}
}

// TestSlickViewThemes selects Slick's built-in themes the way Preferences
// does and checks the whole window takes their colours, in light and dark.
// A dark-only theme (Slick's "Only in dark mode") picked in light mode
// switches Clack to dark, and stays selected across a restart.
func TestSlickViewThemes(t *testing.T) {
	e := svThemesEnv(t)
	sh := newSVShooter(t, e)
	p := newSlickPage(e.a)
	defer p.close()

	for _, w := range svThemeWants {
		j := svReadTheme(t, e.dir, w.id)
		if pane, ok := svPaneOf(j); ok && !w.paneFromCSS && !svNear(pane, parseHexColor(w.pane), 1) {
			t.Errorf("%s: upstream pane is %s now, the test expects %s", w.id, svHex(pane), w.pane)
		}
		if (j.Mode == "") != w.modeless {
			t.Errorf("%s: upstream mode is %q", w.id, j.Mode)
		}
		for _, startDark := range []bool{false, true} {
			tag := fmt.Sprintf("%s (picked in %s)", w.id, map[bool]string{false: "light", true: "dark"}[startDark])
			e.mode(startDark)
			// Slack's own first, so every pick is a change
			if err := e.s.SetTheme(""); err != nil {
				t.Fatal(err)
			}
			e.until(10*time.Second, "no theme", func() bool { return !e.s.ThemeApplies() })
			p.pickTheme(e.card(w.id))
			wantDark := startDark
			if !w.modeless {
				wantDark = j.Mode == "dark"
			}
			pane := parseHexColor(w.pane)
			e.until(15*time.Second, tag+" applied", func() bool {
				return e.s.ThemeApplies() && e.a.th.Dark == wantDark && e.a.th.C.Bg == pane
			})
			if !w.modeless && startDark != wantDark && !strings.Contains(p.themeStatus, "switched") {
				t.Errorf("%s: no status for the mode switch (%q)", tag, p.themeStatus)
			}
			img := sh.shot()
			sh.save(fmt.Sprintf("theme-%s-%s", w.id, map[bool]string{false: "light", true: "dark"}[e.a.th.Dark]), img)
			e.checkSurfaces(img, w, tag)
		}
		if !w.modeless {
			// back to the other mode: the theme is off, as in Slick
			other := j.Mode != "dark"
			e.mode(other)
			e.until(10*time.Second, w.id+" off", func() bool { return !e.s.ThemeApplies() })
			img := sh.shot()
			sh.save(fmt.Sprintf("theme-%s-%s-off", w.id, map[bool]string{false: "light", true: "dark"}[other]), img)
			if c, _ := svDominant(img, e.regions().pane); svNear(c, parseHexColor(w.pane), 4) {
				t.Errorf("%s: still themed in %v mode (%s)", w.id, other, svHex(c))
			}
		}
	}

	// The selection is saved and applies at the next start.
	e.mode(true)
	p.pickTheme(e.card("amoled"))
	e.until(15*time.Second, "amoled", func() bool { return e.s.ThemeApplies() && e.a.th.C.Bg == rgbT(0) })
	e.a.data.stopTaut()
	e.frame()
	if e.a.th.C.Bg == rgbT(0) {
		t.Error("the theme stayed after Slick closed")
	}
	e.a.data.startTaut(e.a)
	if e.s = e.a.Slick(); e.s == nil {
		t.Fatal("slick didn't restart")
	}
	e.until(15*time.Second, "amoled after a restart", func() bool { return e.s.ThemeApplies() && e.a.th.C.Bg == rgbT(0) })
	img := sh.shot()
	sh.save("theme-amoled-dark-restarted", img)
	e.checkSurfaces(img, svThemeWants[0], "amoled (restarted)")
}

// TestSlickViewEveryTheme applies every upstream theme in each mode it is
// made for and checks the palette and the drawn pane, sidebar and chrome
// follow its JSON: any Slick theme, not a list of special cases.
func TestSlickViewEveryTheme(t *testing.T) {
	e := svThemesEnv(t)
	sh := newSVShooter(t, e)
	files, _ := filepath.Glob(filepath.Join(e.dir, "themes", "*.json"))
	var ids []string
	for _, f := range files {
		ids = append(ids, strings.TrimSuffix(filepath.Base(f), ".json"))
	}
	sort.Strings(ids)
	for _, id := range ids {
		j := svReadTheme(t, e.dir, id)
		modes := []bool{true}
		switch j.Mode {
		case "":
			modes = []bool{false, true}
		case "light":
			modes = []bool{false}
		}
		for _, dark := range modes {
			tag := fmt.Sprintf("%s/%s", id, map[bool]string{false: "light", true: "dark"}[dark])
			e.mode(dark)
			if err := e.s.SetTheme(id); err != nil {
				t.Fatal(err)
			}
			pane, hasPane := svPaneOf(j)
			e.until(15*time.Second, tag, func() bool { return e.s.ThemeApplies() && e.a.th.Tokens != nil })
			for i := 0; i < 3; i++ {
				e.frame()
			}
			img := sh.shot()
			sh.save("every-"+strings.ReplaceAll(tag, "/", "-"), img)
			r := e.regions()
			for _, x := range []struct {
				name string
				rect image.Rectangle
			}{{"chrome", r.chrome}, {"sidebar", r.sidebar}, {"header", r.header}, {"pane", r.pane}, {"composer", r.composer}} {
				c, share := svDominant(img, x.rect)
				t.Logf("%s %s: %s (%.0f%%)", tag, x.name, svHex(c), share*100)
			}
			// nothing on screen is Slack's unthemed pane any more
			def := theme.Flatten(theme.LightPalette).Bg
			if dark {
				def = theme.Flatten(theme.DarkPalette).Bg
			}
			if c, _ := svDominant(img, r.pane); hasPane && svNear(c, def, 2) && !svNear(pane, def, 2) {
				t.Errorf("%s: the message pane is Slack's own %s, not the theme's %s", tag, svHex(c), svHex(pane))
			}
			if c, _ := svDominant(img, r.chrome); svNear(c, rgbT(0x1264a3), 12) || svNear(c, rgbT(0x093a73), 12) {
				t.Errorf("%s: the window chrome is the account theme's %s", tag, svHex(c))
			}
		}
	}
}

// BetterTypingIndicator patches TypingNames and hands <Original> member
// links as firstTyper/secondTyper. Karim's screenshot: the name came out
// at the 15px body size with "is typing…" as raised small text. In
// Slack's DOM those nodes sit in TypingNames' <b> inside
// .p-notification_bar__section (10.5px, 1rem line, foreground_max), so the
// whole line is one 10.5px run on one baseline in the 24px bar. Ink
// taller than ~12px means a name drew at the body size again.
func TestSlickViewBetterTypingIndicator(t *testing.T) {
	e := newSV(t)
	e.install("BetterTypingIndicator", map[string]any{"showAvatars": false})
	e.until(5*time.Second, "TypingNames patched", func() bool { return slackc.Patched("TypingNames") })
	sh := newSVShooter(t, e)
	var cv *convo
	e.until(8*time.Second, "#general's composer laid out", func() bool {
		cv = e.a.convos[ttGen+"/"]
		return cv != nil && !cv.compRect.Empty()
	})
	typing := func(users ...string) {
		for _, u := range users {
			raw, _ := json.Marshal(map[string]any{"type": "user_typing", "channel": ttGen, "user": u})
			e.ca.Inject(slack.Event{Type: "user_typing", Channel: json.RawMessage(`"` + ttGen + `"`), Raw: raw})
		}
	}
	for _, c := range []struct {
		name  string
		users []string
	}{
		{"better-typing-one", []string{svAlice}},
		{"better-typing-two", []string{svAlice, svBob}},
	} {
		typing(c.users...)
		e.until(6*time.Second, c.name+" through the plugin", func() bool { return e.tree("slick-typing-indicator") != "" })
		e.wait(600*time.Millisecond, func() bool { return false })
		logTree := func() {
			if tr := e.tree("slick-typing-indicator"); tr != "" {
				i := strings.Index(tr, "slick-typing-indicator")
				t.Logf("%s tree: %s", c.name, tr[max(i-600, 0):min(i+2400, len(tr))])
			}
		}
		for _, dark := range []bool{false, true} {
			e.a.th.SetDark(dark)
			e.wait(300*time.Millisecond, func() bool { return false })
			img := sh.shot()
			r := cv.compRect
			bar := image.Rect(r.Min.X, r.Max.Y-24, r.Max.X, r.Max.Y)
			// not the bar's last row: the pane's 1px border is drawn there
			// (dark theme), inside the pane's box as a CSS border is
			text := image.Rect(bar.Min.X, bar.Min.Y, bar.Max.X, bar.Max.Y-1)
			top, bottom, ok := inkRows(img, text)
			mode := map[bool]string{false: "-light", true: "-dark"}[dark]
			sh.save(c.name+mode, img.SubImage(image.Rect(r.Min.X, max(r.Min.Y-20, 0), r.Max.X, min(r.Max.Y+10, e.sz.Y))).(*image.RGBA))
			if !ok {
				t.Errorf("%s%s: no typing line drawn in the bar %v", c.name, mode, bar)
				continue
			}
			t.Logf("%s%s: ink rows %d..%d of the bar's %d..%d", c.name, mode, top, bottom, bar.Min.Y, bar.Max.Y)
			if h := bottom - top + 1; h > 12 {
				logTree()
				t.Errorf("%s%s: the typing line's ink is %dpx tall; 10.5px text is ~10px (a name at the 15px body size again?)", c.name, mode, h)
			}
			if top <= text.Min.Y || bottom >= text.Max.Y-1 {
				t.Errorf("%s%s: the typing line's ink (%d..%d) leaves the 24px bar %d..%d", c.name, mode, top, bottom, bar.Min.Y, bar.Max.Y)
			}
		}
		e.a.th.SetDark(false)
		typing(c.users...)
	}
}

// inkRows finds the first and last rows of r holding text ink: pixels
// far from the row's left-edge background.
func inkRows(img *image.RGBA, r image.Rectangle) (top, bottom int, ok bool) {
	r = r.Intersect(img.Bounds())
	return inkRowsIn(img, r.Min.X+4, r.Min.X+r.Dx()/2, r, img.RGBAAt(r.Max.X-4, r.Min.Y+r.Dy()/2), 90)
}

// inkRowsIn is inkRows over columns x0..x1 of r, against bg, for ink
// further than lim from it.
func inkRowsIn(img *image.RGBA, x0, x1 int, r image.Rectangle, bg color.RGBA, lim int) (top, bottom int, ok bool) {
	top, bottom = -1, -1
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := x0; x < x1; x++ {
			if colorDist(img.RGBAAt(x, y), bg) > lim {
				if top < 0 {
					top = y
				}
				bottom = y
				break
			}
		}
	}
	return top, bottom, top >= 0
}

func colorDist(a, b color.RGBA) int {
	d := func(x, y uint8) int {
		if x > y {
			return int(x - y)
		}
		return int(y - x)
	}
	return d(a.R, b.R) + d(a.G, b.G) + d(a.B, b.B)
}

// In a thread, with profile pictures on (the plugin's default), Better
// Typing Indicator draws its own line: the typer's 16px avatar and a
// member link, not Slack's plain "<b>name</b> is typing". Karim's thread
// composer (2026-12-18) showed the plain line with no picture, the
// plugin's fallback when it finds no typers for the conversation or no
// phrases. The line also sits in the 24px bar like the channel's.
func testSlickViewBetterTypingIndicatorThread(t *testing.T) {
	e := smEnv(t)
	// a root and a reply in the store: the thread list gives the reply box
	// its row only once it has the thread (this harness serves no API)
	e.ca.S.SetThread(smPriv, smRootTS, []slack.Message{
		{Type: "message", TS: smRootTS, ThreadTS: smRootTS, User: svBob, Text: "the root", ReplyCount: 1},
		{Type: "message", TS: "1700000200.000200", ThreadTS: smRootTS, User: svBob, Text: "a reply"},
	})
	e.install("BetterTypingIndicator", map[string]any{"showAvatars": true})
	e.until(5*time.Second, "TypingNames patched", func() bool {
		return slackc.Patched("TypingNames") && slackc.Patched("ThreadTypingIndicator")
	})
	e.smThread()
	var cv *convo
	e.until(8*time.Second, "the thread's composer laid out", func() bool {
		cv = e.a.convos[smPriv+"/"+smRootTS]
		return cv != nil && !cv.compRect.Empty()
	})
	raw, _ := json.Marshal(map[string]any{"type": "user_typing", "channel": smPriv, "user": svAlice, "thread_ts": smRootTS})
	e.ca.Inject(slack.Event{Type: "user_typing", Channel: json.RawMessage(`"` + smPriv + `"`), Raw: raw})
	if !e.wait(6*time.Second, func() bool { return e.tree("slick-typing-indicator__member") != "" }) {
		tr := e.tree("TypingNames")
		t.Fatalf("the thread's typing line fell back to Slack's plain one (no slick-typing-indicator__member); tree: %.3000s", tr)
	}
	if e.tree("slick-typing-indicator__avatar") == "" {
		t.Error("the thread's typing line has no avatar slot")
	}
	sh := newSVShooter(t, e)
	e.wait(600*time.Millisecond, func() bool { return false })
	img := sh.shot()
	r := cv.compRect
	sh.save("better-typing-thread", img.SubImage(image.Rect(r.Min.X, max(r.Min.Y-20, 0), r.Max.X, min(r.Max.Y+10, e.sz.Y))).(*image.RGBA))
	bar := image.Rect(r.Min.X, r.Max.Y-24, r.Max.X, r.Max.Y)
	top, bottom, ok := inkRows(img, bar)
	if !ok {
		t.Fatalf("no typing line drawn in the thread's bar %v", bar)
	}
	if top <= bar.Min.Y || bottom >= bar.Max.Y-1 {
		t.Errorf("the thread's typing line (%d..%d) leaves the 24px bar %d..%d", top, bottom, bar.Min.Y, bar.Max.Y)
	}
	// the avatar centres on the name (.slick-typing-indicator__avatar
	// align-self: center in MemberLink's flex box) and the name and "is
	// typing" share one baseline (the link's baseline is its name's, CSS
	// Flexbox 8.5). Karim saw the line off in this test's own screenshot
	// (2026-12-18): the phrase sat 4px below the name, the flex link's
	// baseline taken from the avatar. Columns: the avatar's (any tint: the
	// light theme's placeholder is pale), then the name's and the phrase's
	// ink runs, split at the first blank gap of 3px or more after the name.
	cols := inkCols(img, bar, 15)
	if len(cols) < 3 {
		t.Fatalf("ink runs in the bar %v: %v, want the avatar, the name and the phrase", bar, cols)
	}
	// the phrase is every run after the name ("is", "typing": a space
	// can be 3px wide)
	av, name, phrase := cols[0], cols[1], [2]int{cols[2][0], cols[len(cols)-1][1]}
	bg := img.RGBAAt(bar.Max.X-4, bar.Min.Y+bar.Dy()/2)
	at, ab, _ := inkRowsIn(img, av[0], av[1], bar, bg, 15)
	nt, nb, _ := inkRowsIn(img, name[0], name[1], bar, bg, 90)
	_, pb, _ := inkRowsIn(img, phrase[0], phrase[1], bar, bg, 90)
	ac, nc := float64(at+ab)/2, float64(nt+nb)/2
	t.Logf("avatar x%v rows %d..%d; name x%v rows %d..%d; phrase x%v bottom %d", av, at, ab, name, nt, nb, phrase, pb)
	if d := ac - nc; d < -2.5 || d > 2.5 {
		t.Errorf("the avatar's centre (%.1f) is %.1fpx off the name's (%.1f)", ac, d, nc)
	}
	// "alice" has no descender; "is typing" does (y, p, g): its bottom is
	// the baseline plus the descender, ~2-4px below the name's
	if d := pb - nb; d < 1 || d > 5 {
		t.Errorf("the phrase's ink ends %dpx below the name's (want 1..5: one baseline, the phrase's descenders)", d)
	}
}

// inkCols is r's runs of columns holding ink (further than thr from the
// bar's background), split at gaps of 3 or more blank columns, past r's
// left 4px.
func inkCols(img *image.RGBA, r image.Rectangle, thr int) [][2]int {
	r = r.Intersect(img.Bounds())
	bg := img.RGBAAt(r.Max.X-4, r.Min.Y+r.Dy()/2)
	var out [][2]int
	start, blank := -1, 0
	for x := r.Min.X + 4; x < r.Max.X; x++ {
		ink := false
		for y := r.Min.Y; y < r.Max.Y && !ink; y++ {
			ink = colorDist(img.RGBAAt(x, y), bg) > thr
		}
		switch {
		case ink && start < 0:
			start, blank = x, 0
		case ink:
			blank = 0
		case start >= 0:
			if blank++; blank >= 3 {
				out = append(out, [2]int{start, x - blank + 1})
				start = -1
			}
		}
	}
	if start >= 0 {
		out = append(out, [2]int{start, r.Max.X})
	}
	return out
}

// Slick plugins through the shell's native views (ui-slick workflow): each
// TestSlickView<Plugin> installs the real built plugin unmodified
// (SLICK_PLUGINS_DIR), draws the whole window (sidebar, top nav, primary
// view) over a synthetic workspace through a real input router, and checks
// what the user would see: the host trees the patched boundaries drew,
// the rows the sidebar laid out, the menu a right-click opened. Synthetic
// data only; nothing reaches the network.

const (
	svAlice  = "UALICE0001"
	svBob    = "UBOB000001"
	svRandom = "C0RANDOM01"
	svDM     = "D0ALICE001"
)

type svMenu struct {
	ch    string
	items []popups.MenuItem
}

// svEnv is the shell over a synthetic workspace with Slick running.
type svEnv struct {
	t     *testing.T
	a     *App
	ca    *core.App
	s     *slick.Slick
	dir   string
	ops   *op.Ops
	rt    *input.Router
	sz    image.Point
	clock time.Duration // pointer event times

	mu    sync.Mutex
	trees map[uint64][]byte
	menus []svMenu
}

// newSV starts the shell; setup runs before Taut and Slick start (home is
// CLACK_HOME, so <home>/slick is Slick's directory).
func newSV(t *testing.T, setup ...func(home string, a *App, ca *core.App)) *svEnv {
	t.Helper()
	dir := os.Getenv("SLICK_PLUGINS_DIR")
	if dir == "" {
		t.Skip("SLICK_PLUGINS_DIR not set: the ui-slick workflow builds Slick's plugins and runs this")
	}
	return newSVIn(t, dir, setup...)
}

// newSVIn is newSV over the built plugins in dir: "" for a test that
// installs plugin code of its own (installCode), which runs anywhere.
func newSVIn(t *testing.T, dir string, setup ...func(home string, a *App, ca *core.App)) *svEnv {
	t.Helper()
	home := t.TempDir()
	a, ca := ttApp(t, home)
	ca.C.EdgeURL = "http://127.0.0.1:1/edge/" // never the real edge API
	ca.S.PutUsers([]slack.User{
		{ID: svAlice, Name: "alice", RealName: "Alice Example", Profile: slack.Profile{DisplayName: "alice", RealName: "Alice Example"}},
		{ID: svBob, Name: "bob", RealName: "Bob Example", Profile: slack.Profile{DisplayName: "bob", RealName: "Bob Example"}},
	})
	ca.S.PutConv(slack.Conversation{ID: svRandom, Name: "random", IsChannel: true, IsMember: true, NumMembers: 3})
	ca.S.PutConv(slack.Conversation{ID: svDM, IsIM: true, User: svAlice, IsMember: true})

	b := newBackend(ca, "")
	b.app = a
	b.ctx, b.cancel = context.WithCancel(context.Background())
	for _, ch := range []string{ttGen, svRandom, svDM} {
		b.fetched[ch] = time.Now() // no tabs/facepile fetches (offline)
	}
	a.data = b
	b.apply(a, ca.Snapshot())
	m := &b.m
	m.Sections = []sbSection{
		{ID: "Lchannels", Name: "Channels", Type: "channels", Rows: []string{ttGen, svRandom}},
		{ID: "Ldms", Name: "Direct messages", Type: "direct_messages", Rows: []string{svDM}},
	}
	m.version++

	for _, f := range setup {
		f(home, a, ca)
	}
	e := &svEnv{t: t, a: a, ca: ca, dir: dir, ops: new(op.Ops), rt: new(input.Router), sz: image.Pt(1280, 860), trees: map[uint64][]byte{}}
	deliverTap = e.record
	sbMenuTap = e.menu
	t.Cleanup(func() { deliverTap, sbMenuTap = nil, nil })
	b.startTaut(a)
	t.Cleanup(func() { b.stopTaut(); b.cancel() })
	if e.s = a.Slick(); e.s == nil {
		t.Fatal("slick didn't start")
	}
	a.Navigate("c/" + ttGen)
	for i := 0; i < 5; i++ {
		e.frame()
	}
	return e
}

func (e *svEnv) record(root uint64, tree []byte) {
	e.mu.Lock()
	e.trees[root] = append([]byte(nil), tree...)
	e.mu.Unlock()
}

func (e *svEnv) menu(ch string, items []popups.MenuItem) {
	e.mu.Lock()
	e.menus = append(e.menus, svMenu{ch, items})
	e.mu.Unlock()
}

// install imports the plugin's built files as a user does, sets opts and
// enables it.
func (e *svEnv) install(id string, opts map[string]any) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, f := range []string{id + ".js", id + ".main.js"} {
		code, err := os.ReadFile(filepath.Join(e.dir, f))
		if err != nil {
			if f == id+".js" {
				e.t.Fatal(err)
			}
			continue // no main half
		}
		if _, err := e.s.Import(ctx, code); err != nil {
			e.t.Fatalf("import %s: %v", f, err)
		}
	}
	for k, v := range opts {
		if err := e.s.SetOption(ctx, id, k, v); err != nil {
			e.t.Fatalf("%s.%s: %v", id, k, err)
		}
	}
	if err := e.s.SetEnabled(ctx, id, true); err != nil {
		e.t.Fatalf("enable %s: %v", id, err)
	}
	for _, p := range e.s.Settings().Plugins {
		if p.ID == id && (!p.Running || p.StartError != "") {
			e.t.Fatalf("%s didn't start: running=%v error=%q", id, p.Running, p.StartError)
		}
	}
}

// installCode imports plugin code (a file as Slick's build:plugin writes
// one) as a user does and enables it.
func (e *svEnv) installCode(id, code string) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := e.s.Import(ctx, []byte(code)); err != nil {
		e.t.Fatalf("import %s: %v", id, err)
	}
	if err := e.s.SetEnabled(ctx, id, true); err != nil {
		e.t.Fatalf("enable %s: %v", id, err)
	}
	for _, p := range e.s.Settings().Plugins {
		if p.ID == id && (!p.Running || p.StartError != "") {
			e.t.Fatalf("%s didn't start: running=%v error=%q", id, p.Running, p.StartError)
		}
	}
}

// frame draws the whole window once.
func (e *svEnv) frame() {
	e.ops.Reset()
	gtx := ttContext(e.ops, e.sz)
	gtx.Source = e.rt.Source()
	e.a.drain()
	slackc.Pump()
	e.a.title = e.a.windowTitle() // no window to retitle
	e.a.frame(gtx)
	e.rt.Frame(e.ops)
	if e.a.login != nil {
		e.t.Fatal("the shell fell back to the sign-in screen (the core signed out)")
	}
}

// until draws frames until cond holds.
func (e *svEnv) until(d time.Duration, what string, cond func() bool) {
	e.t.Helper()
	if !e.wait(d, cond) {
		e.dump()
		e.t.Fatalf("timed out waiting for %s", what)
	}
}

func (e *svEnv) wait(d time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		e.frame()
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// tree returns the host trees delivered so far that contain every sub.
func (e *svEnv) tree(subs ...string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, tr := range e.trees {
		s := string(tr)
		ok := true
		for _, sub := range subs {
			if !strings.Contains(s, sub) {
				ok = false
				break
			}
		}
		if ok {
			return s
		}
	}
	return ""
}

func (e *svEnv) dump() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for root, tr := range e.trees {
		s := string(tr)
		for i := 0; ; {
			j := strings.Index(s[i:], "getTemplate")
			if j < 0 {
				break
			}
			j += i
			e.t.Logf("tree %d getTemplate@%d: …%s…", root, j, s[max(j-200, 0):min(j+80, len(s))])
			i = j + 1
		}
		if len(s) > 3000 {
			s = s[:3000] + "…"
		}
		e.t.Logf("tree %d (%d bytes): %s", root, len(tr), s)
	}
	e.t.Logf("menus opened: %d", len(e.menus))
}

// rowPos is the window position of conversation ch's sidebar row (dp =
// px here), from the rows the sidebar laid out.
func (e *svEnv) rowPos(ch string) (f32.Point, bool) {
	s := &e.a.sidebar
	top := int(theme.TopNavH)
	if s.origin.Y > 0 {
		top = s.origin.Y
	}
	y := top + 49 + 8 + 28 + 10 // header, filter top pad, jump box, gap
	idx := s.shown
	n := len(s.rows)
	if idx != nil {
		n = len(idx)
	}
	for k := 0; k < n; k++ {
		i := k
		if idx != nil {
			i = idx[k]
		}
		r := &s.rows[i]
		h := int(theme.SidebarRowH)
		switch r.kind {
		case sbGap, sbDivider:
			h = r.gap
		case sbNote:
			h = 44
		}
		if r.kind == sbConv && r.key == ch {
			return f32.Pt(float32(int(theme.RailW)+60), float32(y+h/2)), true
		}
		y += h
	}
	return f32.Point{}, false
}

// rightClick presses the secondary button over ch's sidebar row.
func (e *svEnv) rightClick(ch string) { e.press(ch, pointer.ButtonSecondary) }

// click clicks ch's sidebar row.
func (e *svEnv) click(ch string) { e.press(ch, pointer.ButtonPrimary) }

func (e *svEnv) press(ch string, b pointer.Buttons) {
	e.t.Helper()
	p, ok := e.rowPos(ch)
	if !ok {
		e.t.Fatalf("no sidebar row for %s", ch)
	}
	e.clock += time.Second
	e.rt.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: e.clock},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: b, Position: p, Time: e.clock + 10*time.Millisecond},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p, Time: e.clock + 60*time.Millisecond},
	)
	e.frame()
	e.frame()
}

func (e *svEnv) lastMenu(ch string) []popups.MenuItem {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := len(e.menus) - 1; i >= 0; i-- {
		if e.menus[i].ch == ch {
			return e.menus[i].items
		}
	}
	return nil
}

func menuItem(items []popups.MenuItem, key string) (popups.MenuItem, bool) {
	for _, it := range items {
		if it.Key == key {
			return it, true
		}
	}
	return popups.MenuItem{}, false
}

// shownConvs lists the conversation rows the sidebar lays out.
func (e *svEnv) shownConvs() []string {
	s := &e.a.sidebar
	var out []string
	for k := range s.rows {
		i := k
		if s.shown != nil {
			if k >= len(s.shown) {
				break
			}
			i = s.shown[k]
		}
		if s.rows[i].kind == sbConv {
			out = append(out, s.rows[i].key)
		}
	}
	return out
}

func hasStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ChannelListTyping: someone typing in #random shows the indicator in
// #random's sidebar row (BaseChannelSuffix inside the row's Channel).
func TestSlickViewChannelListTyping(t *testing.T) {
	e := newSV(t)
	e.install("ChannelListTyping", nil)
	e.until(5*time.Second, "BaseChannelSuffix patched", func() bool { return slackc.Patched("BaseChannelSuffix") })
	// the row's suffix renders through the plugin
	e.until(5*time.Second, "#random's suffix through the plugin", func() bool {
		return e.tree(`"n":"BaseChannelSuffix"`, `"channelId":"`+svRandom+`"`) != ""
	})
	raw, _ := json.Marshal(map[string]any{"type": "user_typing", "channel": svRandom, "user": svAlice})
	e.ca.Inject(slack.Event{Type: "user_typing", Channel: json.RawMessage(`"` + svRandom + `"`), Raw: raw})
	if !slackc.Patched("Channel") {
		// isSidebarChannel accepts a component whose
		// Function.prototype.toString source includes
		// "getSidebarChannelUiInfo"; Taut's natives (internal/taut
		// js/04_react.js) carry source markers through an own toString
		// only, and none for Channel, so the row context never arrives.
		e.frame()
		t.Skip("gap (internal/taut): Clack's Channel native doesn't satisfy ChannelListTyping's isSidebarChannel source filter; the shell renders the row as Channel > … > BaseChannelSuffix, ready for it")
	}
	e.until(6*time.Second, "the typing indicator in #random's row", func() bool {
		return e.tree("slick-channel-typing", `"channelId":"`+svRandom+`"`) != ""
	})
	if e.tree("slick-channel-typing", `"channelId":"`+ttGen+`"`) != "" {
		t.Error("the indicator shows in #general too, where nobody types")
	}

	// where it is drawn: Slack's suffix sits at the row's right edge
	// (before the mention badge; #random has none), not right after the
	// name, and is only as wide as the indicator
	var g sbSuffixGeom
	sbSuffixTap = func(ch string, x sbSuffixGeom) {
		if ch == svRandom {
			g = x
		}
	}
	t.Cleanup(func() { sbSuffixTap = nil })
	e.until(3*time.Second, "#random's suffix laid out with the indicator", func() bool { return g.X1 > g.X0 })
	t.Logf("#random's row: name ends at %d, suffix [%d, %d), suffix area ends at %d, row %d wide", g.NameEnd, g.X0, g.X1, g.Right, g.RowW)
	if g.X1 != g.Right {
		t.Errorf("the indicator ends at x=%d, not at the suffix area's right edge %d", g.X1, g.Right)
	}
	if g.RowW-g.Right > 10 {
		t.Errorf("the suffix area ends at x=%d, %dpx short of the row's right edge (%d) with no badge", g.Right, g.RowW-g.Right, g.RowW)
	}
	if g.X0 < g.NameEnd+24 {
		t.Errorf("the indicator starts at x=%d, right after the name (ends at %d), not at the row's right part", g.X0, g.NameEnd)
	}
	if w := g.X1 - g.X0; w > g.RowW/3 {
		t.Errorf("the indicator is %dpx wide in a %dpx row: it fills the row instead of fitting its content", w, g.RowW)
	}
}

// ChatTabs: its layout around ClientPrimaryView, its tab bar first inside
// the primary view element (RenderedViewContents, before the view's body),
// padding the view by its measured height; its "Open in new Slick tab"
// entry on a sidebar channel's right-click menu, and that entry opening
// the channel (handleDeepLink → Clack route) as a second tab.
func TestSlickViewChatTabs(t *testing.T) {
	e := newSV(t)
	e.install("ChatTabs", nil) // thread tabs "Thread only", its default
	// the bar "Above the chat", inside the view element (Slick ef6697432 and
	// later default to a full-width one; older builds have no such setting,
	// hence no error check). The full-width bar: TestSlickViewFullWidthTabBar
	_ = e.s.SetOption(context.Background(), "ChatTabs", "barPosition", "chat")
	e.until(5*time.Second, "ChatTabs' patches", func() bool {
		return slackc.Patched("ClientPrimaryView") && slackc.Patched("ConnectedChannel") &&
			slackc.Patched("ChannelContextMenu") && slackc.Patched("ContextMenuTriggerWithKeyboardFocus")
	})
	// the layout around the primary view, the view itself inside it
	e.until(8*time.Second, "the tab layout around the primary view", func() bool {
		return e.tree("slick-chat-tabs-layout", `"n":"ClientPrimaryView"`) != ""
	})
	e.until(8*time.Second, "the tab bar", func() bool { return e.tree(`slick-chat-tabs`, `data-tab-count`) != "" })
	// Slick since f52f03a: the bar inside the view element (RenderedViewContents),
	// ahead of the body (older ChatTabs, as ui-taut's pinned Slick, draw it
	// in ClientPrimaryView's tree)
	inView := slackc.Patched("RenderedViewContents")
	if inView {
		e.until(8*time.Second, "the tab bar inside .p-view_contents--primary", func() bool {
			tr := e.tree("p-view_contents--primary", `slick-chat-tabs`, `data-tab-count`, `"n":"`+viewBodySlot+`"`)
			return tr != "" && strings.Index(tr, `data-tab-count`) < strings.Index(tr, `"n":"`+viewBodySlot+`"`)
		})
	}
	if len(e.a.convos) == 0 {
		t.Error("the channel view didn't draw inside the patched primary view")
	}

	// #random's row inside ChatTabs' channel context: its trigger gets
	// ChatTabs' getTemplate (a JS function wrapping Clack's)
	e.until(8*time.Second, "ChatTabs' getTemplate on #random's trigger", func() bool {
		return e.tree(`"$key":"ct:`+svRandom+`"`, `"getTemplate":{"$fn"`) != "" && e.a.sbMenu.gts[svRandom].ID != 0
	})

	// right-click #random in the sidebar
	e.rightClick(svRandom)
	e.until(5*time.Second, "#random's context menu", func() bool { return e.lastMenu(svRandom) != nil })
	items := e.lastMenu(svRandom)
	open, ok := menuItem(items, "slick-chat-tabs-open")
	if !ok || open.Label != "Open in new Slick tab" || open.Do == nil {
		var labels []string
		for _, it := range items {
			labels = append(labels, it.Key+"="+it.Label)
		}
		t.Fatalf("no ChatTabs entry in the sidebar menu: %v", labels)
	}
	if _, ok := menuItem(items, "leave"); !ok {
		t.Error("Clack's own items are gone from the menu")
	}
	// it goes in before Leave (the first danger item), like Slack
	for i, it := range items {
		if it.Key == "leave" && (i == 0 || items[i-1].Key != "slick-chat-tabs-open") {
			t.Errorf("entry not right before Leave: %v", items)
		}
	}

	// choosing it: ChatTabs dispatches handleDeepLink slack://channel?…,
	// which UIHooks.DeepLink opens as Clack's route
	open.Do()
	e.until(8*time.Second, "the route c/"+svRandom, func() bool { return string(e.a.router.Current()) == "c/"+svRandom })
	e.until(8*time.Second, "two tabs, general and random", func() bool {
		return e.tree("slick-chat-tabs__tab", `data-tab-count":2`) != "" || e.tree("slick-chat-tabs__tab", "random", "general") != ""
	})

	// with two tabs the strip unfolds (one tab: an empty, collapsed bar):
	// its height measured (ResizeObserver over the bar Clack laid out) into
	// the variable the view's :has(> .slick-chat-tabs) padding reads, on
	// the layout's inline style (the geometry: slackc's TestViewContentsTabBar)
	heightVar := regexp.MustCompile(`"--slick-chat-tabs-height":"([0-9.]+)px"`)
	if inView {
		var barH float64
		e.until(8*time.Second, "the bar's laid-out height in --slick-chat-tabs-height", func() bool {
			m := heightVar.FindStringSubmatch(e.tree("slick-chat-tabs-layout", "--slick-chat-tabs-height"))
			if m == nil {
				return false
			}
			barH, _ = strconv.ParseFloat(m[1], 64)
			return barH > 0
		})
		if barH < 20 || barH > 120 {
			t.Errorf("--slick-chat-tabs-height %vpx, want the bar's row height", barH)
		}
	}

	// "Open in new Slick tab" on a message's More actions menu opens the
	// message's thread as a third tab: since Slick #473 ChatTabs' message
	// action (api.menu.addMessageActions), before it its patch on the
	// menu's renderer (MAMenu, found by a filter on its source). Thread
	// only tabs go there through Slack's navigate thunk ({viewType:
	// "Thread"}), which Clack routes as the thread's deep link: the thread
	// beside its channel (Clack draws no thread as a primary view)
	// It's ChatTabs' current tab while Clack shows it: Taut's view state
	// has it as the primary Thread view navigate asked for, so ChatTabs
	// adds no tab for the thread's channel (here a DM without one).
	openThreadTab := func(ch, ts string, tabs int) {
		t.Helper()
		e.dismissOverlays()
		e.a.OpenMessageMenu(image.Pt(900, 300), core.Message{Channel: ch, TS: ts, User: svBob, Text: "a thread to open"})
		var mm *popups.Menu
		i := -1
		e.until(8*time.Second, "Open in new Slick tab on the message's More actions", func() bool {
			if mm = e.topMenu(); mm == nil {
				return false
			}
			i = menuIndex(mm.Items(), "slick-chat-tabs-open-thread")
			return i >= 0 && len(mm.RowRects()) == len(mm.Items()) && !mm.RowRects()[i].Empty()
		})
		if tab := mm.Items()[i]; tab.Label != "Open in new Slick tab" {
			t.Fatalf("message action %+v", tab)
		}
		e.clickRect(mm.RowRects()[i])
		count := fmt.Sprintf(`data-tab-count":%d`, tabs)
		e.until(8*time.Second, "the message's thread as tab "+strconv.Itoa(tabs), func() bool { return e.tree("slick-chat-tabs__tab", count) != "" })
		e.until(8*time.Second, "the thread's route (navigate)", func() bool { return string(e.a.router.Current()) == "c/"+ch+"/t/"+ts })
		e.until(8*time.Second, "the thread tab current", func() bool { return svSelectedTab(e.tree("slick-chat-tabs__tab", count)) == ch+":"+ts })
		for k := 0; k < 20; k++ { // ChatTabs' route poll and its tab tracking
			e.frame()
			time.Sleep(20 * time.Millisecond)
		}
		if e.tree("slick-chat-tabs__tab", count) == "" {
			t.Errorf("tabs other than %d after the thread tab opened: a tab for its channel?", tabs)
		}
	}
	openThreadTab(svRandom, "1700000005.000500", 3)
	openThreadTab(svDM, "1700000007.000700", 4)

	// the rows still navigate on click while they're inside ChatTabs' tree
	e.dismissOverlays()
	e.click(ttGen)
	e.until(5*time.Second, "a click on #general's row opening it", func() bool { return string(e.a.router.Current()) == "c/"+ttGen })
}

// ChatTabs' full-width bar (its default): above the whole workspace, over
// the sidebar as well as the primary view, with both columns under it. The
// plugin is a synthetic one of ChatTabs' shape, so this runs without Slick.
func testSlickViewFullWidthTabBar(t *testing.T) {
	e := newSVIn(t, "")
	sidebar, primary := e.a.sidebar.origin, e.a.primaryOrigin
	e.installCode("TopBarShape", `// slick-plugin {"id":"TopBarShape"}
(globalThis.__slickPlugins ??= []).push((require) => {
var import_slick = require("$slick");
class P extends import_slick.SlickPlugin {
  static id = "TopBarShape";
  static pluginName = "TopBarShape";
  static description = "test: ChatTabs' full-width bar";
  static requiredAPIs = [];
  start() {
    this.api.setStyle(".slick-chat-tabs-layout { display:contents !important; } .slick-chat-tabs { position:absolute !important; top:0; left:0; right:0; height:40px; }");
    function Bar() {
      const [n, set] = React.useState(0);
      return React.createElement("div", { className: "slick-chat-tabs", "data-clicks": n, onClick: () => set(n + 1) }, "tabs");
    }
    this.api.patchComponent("ClientPrimaryView", (Original) => (props) =>
      React.createElement("div", { className: "slick-chat-tabs-layout", "data-position": "top" },
        React.createElement(Bar), React.createElement(Original, props)));
  }
}
return P;
});
`)
	bar := 40 // ttContext: 1px per dp
	e.until(8*time.Second, "the columns under the bar", func() bool {
		return e.a.sidebar.origin == sidebar.Add(image.Pt(0, bar)) && e.a.primaryOrigin == primary.Add(image.Pt(0, bar))
	})
	// the bar takes clicks over the sidebar and at the workspace's far end:
	// it spans both, above their headers
	for i, x := range []int{sidebar.X + 20, e.sz.X - 20} {
		at := image.Pt(x, sidebar.Y+bar/2)
		e.clickRect(image.Rectangle{Min: at.Sub(image.Pt(2, 2)), Max: at.Add(image.Pt(2, 2))})
		e.until(5*time.Second, fmt.Sprintf("a click on the bar at x=%d", x), func() bool {
			return e.tree(fmt.Sprintf(`"data-clicks":%d`, i+1)) != ""
		})
	}
	// the sidebar under the tree laid out over it still takes clicks
	e.click(svRandom)
	e.until(5*time.Second, "a click on #random's row", func() bool { return string(e.a.router.Current()) == "c/"+svRandom })
	if err := e.s.SetEnabled(context.Background(), "TopBarShape", false); err != nil {
		t.Fatal(err)
	}
	e.until(8*time.Second, "the columns back at the top", func() bool {
		return e.a.sidebar.origin == sidebar && e.a.primaryOrigin == primary
	})
}

// BetterMessageMenu's editor (api.settings.panel, Slick #473) in the
// Customize card of its Preferences > Slick page, where Slick's
// PluginDetail puts it (after any Settings card, before Workspaces), drawn through
// the slackc tree path the other plugin UI takes; the card goes when the
// plugin stops.
func TestSlickViewBetterMessageMenuPanel(t *testing.T) {
	e := newSV(t)
	if _, err := os.Stat(filepath.Join(e.dir, "BetterMessageMenu.js")); err != nil {
		t.Skip("this Slick has no BetterMessageMenu (it came in #473)")
	}
	e.install("BetterMessageMenu", nil)
	pm := &prefsModal{a: e.a, clicks: map[string]*widget.Clickable{}}
	defer pm.close()
	pm.selectTab("slick_plugins:BetterMessageMenu")
	p := pm.pluginsPage()
	// the labels the page draws, in order (theme.DrawHook)
	var mu sync.Mutex
	var drawn []string
	theme.DrawHook = func(s string) { mu.Lock(); drawn = append(drawn, s); mu.Unlock() }
	t.Cleanup(func() { theme.DrawHook = nil })
	page := func() []string {
		mu.Lock()
		drawn = drawn[:0]
		mu.Unlock()
		gtx := ttContext(new(op.Ops), image.Pt(800, 1200))
		e.a.slackcFrame(gtx)
		p.layout(gtx)
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), drawn...)
	}
	ready := func() bool {
		sub := p.s.k.subs["slickpanel.BetterMessageMenu"]
		return sub != nil && sub.Ready()
	}
	var labels []string
	e.until(10*time.Second, "the editor in the Customize card", func() bool {
		labels = page()
		return ready() && e.tree("slick-bmm-editor", "Big buttons", "Organize submenu", "Reset to defaults") != ""
	})
	// (Better Message Menu has no settings schema, so no Settings card)
	c, w := slices.Index(labels, "Customize"), slices.Index(labels, "Workspaces")
	if c < 0 || w < 0 || c > w || slices.Index(labels[c+1:], "Customize") >= 0 {
		t.Errorf("want one Customize card, before Workspaces: %q", labels)
	}
	// a stopped plugin has no panel to show, and its card goes
	if err := e.s.SetEnabled(context.Background(), "BetterMessageMenu", false); err != nil {
		t.Fatal(err)
	}
	e.until(5*time.Second, "no panel after stop", func() bool {
		for _, pl := range e.s.Settings().Plugins {
			if pl.ID == "BetterMessageMenu" {
				return !svPanelOf(pl)
			}
		}
		return false
	})
	e.until(5*time.Second, "no Customize card after stop", func() bool {
		labels = page()
		return !slices.Contains(labels, "Customize") && slices.Contains(labels, "Workspaces")
	})
}

// A plugin whose privileged half doesn't start (its ready threw: SlickMCP
// needs Node's http server) runs its renderer half, and its Preferences
// page says what failed and that what it does there doesn't happen.
func testSlickViewMainErrorNotice(t *testing.T) {
	e := newSVIn(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, code := range []string{
		`// slick-plugin {"id":"MainFailSlick"}
(globalThis.__slickPlugins ??= []).push((require) => {
var import_slick = require("$slick");
class P extends import_slick.SlickPlugin {
  static id = "MainFailSlick";
  static pluginName = "MainFailSlick";
  static description = "test";
  static requiredAPIs = [];
  start() {}
}
return P;
});
`,
		`// slick-main {"id":"MainFailSlick"}
(globalThis.__slickMainPlugins ??= []).push((require) => ({
  id: "MainFailSlick",
  capabilities: [],
  ready() { throw new Error("its server needs node:http"); },
}));
`,
	} {
		if _, err := e.s.Import(ctx, []byte(code)); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.s.SetEnabled(ctx, "MainFailSlick", true); err != nil {
		t.Fatal(err)
	}
	pm := &prefsModal{a: e.a, clicks: map[string]*widget.Clickable{}}
	defer pm.close()
	pm.selectTab("slick_plugins:MainFailSlick")
	p := pm.pluginsPage()
	var mu sync.Mutex
	var drawn []string
	theme.DrawHook = func(s string) { mu.Lock(); drawn = append(drawn, s); mu.Unlock() }
	t.Cleanup(func() { theme.DrawHook = nil })
	want := "Its privileged half didn't start, so what it does there doesn't happen: its server needs node:http"
	e.until(10*time.Second, "the notice on its page", func() bool {
		mu.Lock()
		drawn = drawn[:0]
		mu.Unlock()
		gtx := ttContext(new(op.Ops), image.Pt(800, 1200))
		e.a.slackcFrame(gtx)
		p.layout(gtx)
		mu.Lock()
		defer mu.Unlock()
		return slices.ContainsFunc(drawn, func(s string) bool { return strings.Contains(s, want) })
	})
	for _, pl := range e.s.Settings().Plugins {
		if pl.ID == "MainFailSlick" && !pl.Running {
			t.Error("the renderer half stopped with its main half")
		}
	}
}

// dismissOverlays closes open menus (as Esc would).
func (e *svEnv) dismissOverlays() {
	for e.a.dismissTop() {
	}
	e.frame()
}

// svSelectedTab is the data-tab-key of ChatTabs' tab whose button is
// aria-selected in host tree tr ("" for none).
func svSelectedTab(tr string) string {
	var top any // a delivered tree is one node or a list of them
	if json.Unmarshal([]byte(tr), &top) != nil {
		return ""
	}
	nodes, ok := top.([]any)
	if !ok {
		nodes = []any{top}
	}
	var walk func(ns []any, key string) string
	walk = func(ns []any, key string) string {
		for _, x := range ns {
			n, _ := x.(map[string]any)
			if n == nil {
				continue
			}
			p, _ := n["p"].(map[string]any)
			k := key
			if v, ok := p["data-tab-key"].(string); ok {
				k = v
			}
			if sel := p["aria-selected"]; (sel == true || sel == "true") && k != "" { // a DOM attribute: the string
				return k
			}
			c, _ := n["c"].([]any)
			if got := walk(c, k); got != "" {
				return got
			}
		}
		return ""
	}
	return walk(nodes, "")
}

// topMenu is the topmost open menu.
func (e *svEnv) topMenu() *popups.Menu {
	for i := len(e.a.overlays) - 1; i >= 0; i-- {
		if m, ok := e.a.overlays[i].(*popups.Menu); ok && !m.Dismissed() {
			return m
		}
	}
	return nil
}

// menuIndex is the row keyed key, or whose Slack action id is key; -1
// for none.
func menuIndex(items []popups.MenuItem, key string) int {
	for i, it := range items {
		if it.Key == key || it.Action == key {
			return i
		}
	}
	return -1
}

// jsString is the string value of JS expression expr in the plugins'
// runtime.
func (e *svEnv) jsString(expr string) string {
	e.t.Helper()
	rt, err := e.a.Taut().JS()
	if err != nil {
		e.t.Fatal(err)
	}
	v, err := rt.Eval("probe.js", "String("+expr+")")
	if err != nil {
		e.t.Fatal(err)
	}
	return v.String()
}

// clickRect clicks the middle of window rectangle r and draws the frames
// that handle it.
func (e *svEnv) clickRect(r image.Rectangle) { e.clickRectMods(r, 0) }

// clickRectMods is clickRect with modifier keys held (Slack's split click).
func (e *svEnv) clickRectMods(r image.Rectangle, mods key.Modifiers) {
	e.t.Helper()
	c := r.Min.Add(r.Max).Div(2)
	p := f32.Pt(float32(c.X), float32(c.Y))
	e.clock += time.Second
	e.rt.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: e.clock, Modifiers: mods},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p, Time: e.clock + 10*time.Millisecond, Modifiers: mods},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p, Time: e.clock + 60*time.Millisecond, Modifiers: mods},
	)
	e.frame()
	e.frame()
}

// BetterBlock: a blocked person's DM disappears from the sidebar
// (ChannelSidebar's rows), the rest stays.
func TestSlickViewBetterBlock(t *testing.T) {
	e := newSV(t)
	if !hasStr(e.shownConvs(), svDM) {
		t.Fatalf("the DM isn't in the sidebar before blocking: %v", e.shownConvs())
	}
	e.install("BetterBlock", map[string]any{"blockedUsers": map[string]any{svAlice: "alice"}})
	e.until(5*time.Second, "ChannelSidebar patched", func() bool { return slackc.Patched("ChannelSidebar") })
	e.until(8*time.Second, "Alice's DM gone from the sidebar", func() bool {
		return e.a.sidebar.shown != nil && !hasStr(e.shownConvs(), svDM)
	})
	got := e.shownConvs()
	if !hasStr(got, ttGen) || !hasStr(got, svRandom) {
		t.Errorf("other rows went too: %v", got)
	}
	if n := len(e.a.sidebar.shown); n != len(e.a.sidebar.rows)-1 {
		t.Errorf("%d of %d rows shown, want all but the DM", n, len(e.a.sidebar.rows))
	}
	if _, ok := e.rowPos(svDM); ok {
		t.Error("the DM row is still laid out")
	}
}

// ShowSendingBot: its coachmark context wrap reaches the shell's empty
// ProgressiveDisclosureSuccessCoachmarkWrapper point, which draws nothing,
// and the shell keeps drawing.
func TestSlickViewShowSendingBot(t *testing.T) {
	e := newSV(t)
	e.install("ShowSendingBot", nil)
	e.until(5*time.Second, "the coachmark point patched", func() bool {
		return slackc.Patched("ProgressiveDisclosureSuccessCoachmarkWrapper")
	})
	e.until(8*time.Second, "the coachmark point rendered through the plugin", func() bool {
		return e.tree(`"n":"ProgressiveDisclosureSuccessCoachmarkWrapper"`) != ""
	})
	for i := 0; i < 5; i++ {
		e.frame()
	}
	if got := e.shownConvs(); !hasStr(got, ttGen) || !hasStr(got, svDM) {
		t.Errorf("sidebar rows %v", got)
	}
}

// Snappy through the shell: its transitions scan finds Slack's stylesheet
// in the page (buildSlick passes slackc.NativeTransitionsCSS) and its
// override reaches the CSS engine, so the natives that draw Slack's
// transitions change at once (the join banner's slide-down here); its
// main half turns the composer spellcheck off. Turning it off gives both
// back.
func TestSlickViewSnappy(t *testing.T) {
	e := newSV(t)
	slide := func() time.Duration {
		d, _ := slackc.CurrentScope().Child(clsJoinBanner, 1).Transition("transform", jbSlide, 0)
		return d
	}
	near := func(d time.Duration) bool { return d > jbSlide-time.Millisecond && d < jbSlide+time.Millisecond }
	if d := slide(); !near(d) {
		t.Fatalf("before Snappy the join banner slides in %v, want Slack's %v", d, jbSlide)
	}
	e.install("Snappy", map[string]any{"disableSpellcheck": true})
	e.until(15*time.Second, "the join banner's transition collapsed", func() bool { return slide() < time.Millisecond })
	e.until(5*time.Second, "the composer spellcheck off", func() bool { return !e.a.spellcheckOn() })

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := e.s.SetEnabled(ctx, "Snappy", false); err != nil {
		t.Fatal(err)
	}
	e.until(5*time.Second, "the composer spellcheck back on", e.a.spellcheckOn)
	e.until(5*time.Second, "the join banner's own transition back", func() bool { return near(slide()) })
}

// Plugins work in the split view as in the main one (split.go): with
// BetterTypingIndicator on, someone typing in the split view's channel
// (not the main view's) shows through the plugin's TypingNames in the
// split view's composer.
func testSlickViewSplitView(t *testing.T) {
	e := newSV(t)
	e.install("BetterTypingIndicator", map[string]any{"showAvatars": false})
	e.until(5*time.Second, "TypingNames patched", func() bool { return slackc.Patched("TypingNames") })
	e.a.OpenSplit("c/" + svRandom)
	e.until(8*time.Second, "#random's composer in the split view", func() bool {
		cv := e.a.split.pane.convos[svRandom+"/"]
		return e.a.splitTop() == Route("c/"+svRandom) && cv != nil && !cv.compRect.Empty()
	})
	if cv := e.a.convos[svRandom+"/"]; cv != nil {
		t.Error("the split view's channel drew in the main view's conversations")
	}
	raw, _ := json.Marshal(map[string]any{"type": "user_typing", "channel": svRandom, "user": svAlice})
	e.ca.Inject(slack.Event{Type: "user_typing", Channel: json.RawMessage(`"` + svRandom + `"`), Raw: raw})
	e.until(6*time.Second, "the typing line through the plugin in the split view", func() bool {
		return e.tree("slick-typing-indicator") != ""
	})
	// with a plugin runtime up the sidebar's row menu keeps its split row
	e.rightClick(ttGen)
	e.until(5*time.Second, "#general's row menu", func() bool { return e.lastMenu(ttGen) != nil })
	if _, ok := menuItem(e.lastMenu(ttGen), "channel_ctx_open_split"); !ok {
		t.Errorf("no Open in split view in the sidebar menu: %v", e.lastMenu(ttGen))
	}
}

// svPassPlugin, in the shape Slick's build:plugin writes, replaces the
// root message menu's onSelectAction with one that records each pick and
// hands it on to the menu's own (falsy), so Clack's row runs.
const svPassPlugin = `// slick-plugin {"id":"PassSlick"}
(globalThis.__slickPlugins ??= []).push((require) => {
var import_slick = require("$slick");
class P extends import_slick.SlickPlugin {
  static id = "PassSlick";
  static pluginName = "PassSlick";
  static description = "test";
  static requiredAPIs = [];
  start() {
    globalThis.__passed = [];
    this.api.patchComponent("MAMenu", (Original) => (props) => {
      if (props.autoClogProps?.uiComponentName !== "message_actions_menu" || typeof props.onSelectAction !== "function") return React.createElement(Original, props);
      return React.createElement(Original, { ...props, onSelectAction: (event, action, context) => {
        globalThis.__passed.push(action?.id);
        return props.onSelectAction(event, action, context);
      } });
    });
  }
}
return P;
});
`

// A row a plugin's onSelectAction passes on runs in the view container
// its menu opened in, where Slack's dispatchMessageAction runs it: Reply
// in thread on a message's menu in the split view opens the thread there,
// and the main view's thread pane stays as it was. (No built plugins:
// this runs anywhere.)
func TestMessageMenuPickInSplitView(t *testing.T) {
	e := newSVIn(t, "")
	e.installCode("PassSlick", svPassPlugin)
	e.until(5*time.Second, "MAMenu patched", func() bool { return slackc.Patched("MAMenu") })
	e.a.OpenSplit("c/" + svRandom)
	e.until(8*time.Second, "#random in the split view", func() bool { return e.a.splitTop() == Route("c/"+svRandom) })
	const ts = "1700000006.000600"
	msg := core.Message{Channel: svRandom, TS: ts, User: svBob, Text: "a message in the split view"}
	// opened from the split view, as its message list's right-click does
	e.a.inPane(paneSplit, func() {
		e.a.ShowOverlay(popups.NewMessageContextMenu(e.a, image.Pt(900, 300), msg, popups.InChannel, popups.MessageMenuOpts{}))
	})
	var m *popups.Menu
	i := -1
	e.until(8*time.Second, "the menu as the plugin laid it out", func() bool {
		if m = e.topMenu(); m == nil {
			return false
		}
		i = menuIndex(m.Items(), "comment")
		return i >= 0 && len(m.RowRects()) == len(m.Items()) && !m.RowRects()[i].Empty() &&
			e.tree(`"onSelectAction":{"$fn"`) != ""
	})
	for k := 0; k < 3; k++ {
		e.frame()
	}
	main := e.a.secondary
	e.clickRect(m.RowRects()[i])
	e.until(8*time.Second, "the thread in the split view", func() bool { return e.a.splitTop() == Route("c/"+svRandom+"/t/"+ts) })
	if got := e.jsString("globalThis.__passed"); got != "comment" {
		t.Errorf("the plugin was asked about %q, want comment", got)
	}
	if s := e.a.secondary; s.kind != main.kind || s.channel != main.channel || s.ts != main.ts {
		t.Errorf("the main view's secondary changed: %v %s/%s, was %v %s/%s", s.kind, s.channel, s.ts, main.kind, main.channel, main.ts)
	}
}

// A row a plugin's onSelectAction passes on runs with the modifiers of
// the click that picked it, as Slack's dispatchMessageAction runs in the
// click's handler: a Ctrl+Alt (⌘⌥ on macOS) click on Reply in thread in
// the main view opens the thread in the split view (Slack's shouldSplit),
// and the main view's thread pane stays as it was.
func TestMessageMenuPickSplitClick(t *testing.T) {
	e := newSVIn(t, "")
	e.installCode("PassSlick", svPassPlugin)
	e.until(5*time.Second, "MAMenu patched", func() bool { return slackc.Patched("MAMenu") })
	const ts = "1700000008.000800"
	msg := core.Message{Channel: ttGen, TS: ts, User: svBob, Text: "a message in the main view"}
	e.a.ShowOverlay(popups.NewMessageContextMenu(e.a, image.Pt(900, 300), msg, popups.InChannel, popups.MessageMenuOpts{}))
	var m *popups.Menu
	i := -1
	e.until(8*time.Second, "the menu as the plugin laid it out", func() bool {
		if m = e.topMenu(); m == nil {
			return false
		}
		i = menuIndex(m.Items(), "comment")
		return i >= 0 && len(m.RowRects()) == len(m.Items()) && !m.RowRects()[i].Empty() &&
			e.tree(`"onSelectAction":{"$fn"`) != ""
	})
	for k := 0; k < 3; k++ {
		e.frame()
	}
	main := e.a.secondary
	e.clickRectMods(m.RowRects()[i], shortcut.Mod()|key.ModAlt)
	e.until(8*time.Second, "the thread in the split view", func() bool { return e.a.splitTop() == Route("c/"+ttGen+"/t/"+ts) })
	if got := e.jsString("globalThis.__passed"); got != "comment" {
		t.Errorf("the plugin was asked about %q, want comment", got)
	}
	// the main window got no conversation for it (one holding a focus
	// request would focus the box when the side pane next shows it)
	if c := e.a.convos[ttGen+"/"+ts]; c != nil {
		t.Errorf("the split click left a main-window conversation for %s/%s", ttGen, ts)
	}
	if s := e.a.secondary; s.kind != main.kind || s.channel != main.channel || s.ts != main.ts {
		t.Errorf("the main view's secondary changed: %v %s/%s, was %v %s/%s", s.kind, s.channel, s.ts, main.kind, main.channel, main.ts)
	}
}

// StreamerMode (Slick's and Taut's) through the whole native window: its
// blur rules target the classes and attributes Clack's natives carry, and
// the pixels show it. A private channel's and a group DM's sidebar rows
// and the thread pane header's private channel name (Slack's
// InlineChannelEntity, whose declared lock icon its :has() looks for) are
// blurred; a public channel's row isn't. The mode's top-nav toggle, a
// plugin element with Slack's p-top_nav__button classes, draws with
// Slack's button rules (the host base sheet). Screenshots go to
// SLICK_SHOTS_DIR / TAUT_SHOTS_DIR. Synthetic data only.

const (
	smPriv   = "C0SECRET01"
	smGroup  = "G0GROUP001"
	smRootTS = "1700000100.000100"
)

// smEnv is newSV with a private channel and a group DM in the sidebar.
func smEnv(t *testing.T) *svEnv {
	return newSV(t, func(home string, a *App, ca *core.App) {
		ca.S.PutConv(slack.Conversation{ID: smPriv, Name: "secret-plans", IsChannel: true, IsGroup: true, IsPrivate: true, IsMember: true, NumMembers: 3})
		ca.S.PutConv(slack.Conversation{ID: smGroup, Name: "mpdm-self--alice--bob-1", IsMPIM: true, IsMember: true,
			Members: []string{ttSelf, svAlice, svBob}})
		b := a.data
		for _, ch := range []string{smPriv, smGroup} {
			b.fetched[ch] = time.Now()
		}
		b.apply(a, ca.Snapshot())
		m := &b.m
		m.Sections = []sbSection{
			{ID: "Lchannels", Name: "Channels", Type: "channels", Rows: []string{ttGen, svRandom, smPriv}},
			{ID: "Ldms", Name: "Direct messages", Type: "direct_messages", Rows: []string{svDM, smGroup}},
		}
		m.version++
	})
}

// smThread opens a thread in the private channel (over #general) and
// returns its view once the header names the channel.
func (e *svEnv) smThread() *messages.ThreadView {
	e.t.Helper()
	e.a.OpenThread(smPriv, smRootTS)
	var tv *messages.ThreadView
	e.until(10*time.Second, "the thread header naming #secret-plans", func() bool {
		if c := e.a.convos[smPriv+"/"+smRootTS]; c != nil {
			if l, ok := c.list.(threadList); ok {
				tv = l.ThreadView
			}
		}
		if tv == nil {
			return false
		}
		sub, _, ok := tv.HeaderName()
		return ok && sub.Icon == "lock-filled"
	})
	return tv
}

// smInk measures how sharp the text in r is: the neighbouring pixel
// pairs (across and down) whose luma differs by more than 64. Crisp 15px
// text has hundreds; a 4px blur leaves its strokes' edges a few levels
// apart, so almost none.
func smInk(img *image.RGBA, r image.Rectangle) int {
	r = r.Intersect(img.Bounds())
	luma := func(x, y int) int {
		p := img.RGBAAt(x, y)
		return svLuma(color.NRGBA{p.R, p.G, p.B, 0xff})
	}
	n := 0
	for y := r.Min.Y; y < r.Max.Y-1; y++ {
		for x := r.Min.X; x < r.Max.X-1; x++ {
			l := luma(x, y)
			if d := luma(x+1, y) - l; d > 64 || d < -64 {
				n++
			}
			if d := luma(x, y+1) - l; d > 64 || d < -64 {
				n++
			}
		}
	}
	return n
}

// smLight counts the light pixels (luma over 170) in r.
func smLight(img *image.RGBA, r image.Rectangle) int {
	r = r.Intersect(img.Bounds())
	n := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			p := img.RGBAAt(x, y)
			if svLuma(color.NRGBA{p.R, p.G, p.B, 0xff}) > 170 {
				n++
			}
		}
	}
	return n
}

// smRowRect is the text area of ch's sidebar row.
func (e *svEnv) smRowRect(ch string) image.Rectangle {
	e.t.Helper()
	p, ok := e.rowPos(ch)
	if !ok {
		e.t.Fatalf("no sidebar row for %s (rows %v)", ch, e.shownConvs())
	}
	x, y := int(p.X), int(p.Y)
	return image.Rect(x-24, y-9, x+120, y+9)
}

// smCheck compares the frames with the mode off and on.
func smCheck(t *testing.T, e *svEnv, sh *svShooter, prefix string, on func()) {
	tv := e.smThread()
	e.dismissOverlays()
	for i := 0; i < 5; i++ {
		e.frame()
	}
	off := sh.shot()
	sh.save(prefix+"-off", off)
	// the top nav's right end: Slack's help button and, before it, the
	// plugin's toggle (HelpButton's patch renders both: they're the right
	// container's flex items), two 20px light glyphs on the aubergine bar
	nav := image.Rect(e.sz.X-140, 0, e.sz.X, int(theme.TopNavH))
	if n := smLight(off, nav); n < 140 { // the help glyph alone is ~96
		t.Errorf("the top nav's right end has %d light glyph pixels: the help button and the plugin's toggle aren't both drawn; HelpButton laid out as %s",
			n, slackc.LayoutShape("HelpButton"))
	} else {
		t.Logf("top nav glyph pixels: %d", n)
	}
	_, hr, _ := tv.HeaderName()
	regions := map[string]image.Rectangle{
		"private channel row": e.smRowRect(smPriv),
		"group DM row":        e.smRowRect(smGroup),
		"thread header name":  hr,
	}
	public := e.smRowRect(svRandom)
	before := map[string]int{}
	for name, r := range regions {
		if before[name] = smInk(off, r); before[name] < 15 {
			t.Fatalf("%s: only %d sharp text edges in %v before the mode is on", name, before[name], r)
		}
	}
	pubBefore := smInk(off, public)

	on()
	var img *image.RGBA
	deadline := time.Now().Add(15 * time.Second)
	for {
		img = sh.shot()
		blurred := true
		for name, r := range regions {
			if smInk(img, r)*3 > before[name] {
				blurred = false
			}
		}
		if blurred || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	sh.save(prefix+"-on", img)
	if sh.dir != "" {
		pane := e.a.secondary.drawnW
		if pane > 0 {
			sh.save(prefix+"-on-pane", img.SubImage(image.Rect(e.sz.X-pane, 0, e.sz.X, 140)).(*image.RGBA))
		}
		sh.save(prefix+"-on-topnav", img.SubImage(image.Rect(e.sz.X-320, 0, e.sz.X, 48)).(*image.RGBA))
	}
	for name, r := range regions {
		if got := smInk(img, r); got*3 > before[name] {
			t.Errorf("%s isn't blurred: %d of %d sharp text edges left", name, got, before[name])
		} else {
			t.Logf("%s blurred: %d → %d sharp text edges", name, before[name], got)
		}
	}
	if got := smInk(img, public); got*3 < pubBefore*2 {
		t.Errorf("the public channel's row lost its text (%d → %d): it must stay readable", pubBefore, got)
	}
}

func TestSlickViewStreamerMode(t *testing.T) {
	e := smEnv(t)
	sh := newSVShooter(t, e)
	e.install("StreamerMode", nil) // activation: while screen sharing (off)
	e.until(10*time.Second, "the HelpButton patched", func() bool { return e.tree("slick-streamer-mode__button") != "" })
	smCheck(t, e, sh, "streamer-mode-slick", func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := e.s.SetOption(ctx, "StreamerMode", "activation", "always"); err != nil {
			t.Fatal(err)
		}
	})
}

func TestTautViewStreamerMode(t *testing.T) {
	dir := os.Getenv("TAUT_PLUGINS_DIR")
	if dir == "" {
		t.Skip("TAUT_PLUGINS_DIR not set: the ui-taut workflow builds Taut's plugins and runs this")
	}
	e := smEnv(t)
	sh := newSVShooter(t, e)
	sh.dir = os.Getenv("TAUT_SHOTS_DIR")
	tt := e.a.Taut()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	code, err := os.ReadFile(filepath.Join(dir, "StreamerMode.js"))
	if err != nil {
		t.Fatal(err)
	}
	id, err := tt.Import(ctx, code, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.SetEnabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	e.until(10*time.Second, "the HelpButton patched", func() bool { return e.tree("taut-streamer-mode__button") != "" })
	smCheck(t, e, sh, "streamer-mode-taut", func() {
		if err := tt.SetOption(ctx, id, "alwaysOn", true); err != nil {
			t.Fatal(err)
		}
	})
}

// Nicknames (Slick's and Taut's) in @mentions, through the whole window:
// a mention names the member as plugins present it (the patched members
// slice, richview.MemberLabel installed by installTaut), as Slack's
// MemberSlug reads the member from the store. Screenshots of the message
// pane go to SLICK_SHOTS_DIR / TAUT_SHOTS_DIR. Synthetic data only.

const nkNick = "Ally Nickname"

func nkEnv(t *testing.T) *svEnv {
	return newSV(t, func(home string, a *App, ca *core.App) {
		ca.S.SetLatest(ttGen, []slack.Message{
			{Type: "message", TS: "1700000000.000100", User: svBob, Text: "<@" + svAlice + "> synthetic ping about the plan"},
		}, false)
	})
}

// nkCheck waits for alice's mention label to read the nickname and saves
// the window.
func nkCheck(t *testing.T, e *svEnv, dir, name string) {
	t.Helper()
	label := newMentionLabels(e.a.Taut())
	e.until(15*time.Second, "alice's mention label reading the nickname", func() bool {
		n, ok := label(svAlice)
		return ok && n == nkNick
	})
	if n, ok := label(svBob); ok && n != "bob" {
		t.Errorf("bob's mention label %q, want his own name", n)
	}
	sh := newSVShooter(t, e)
	sh.dir = dir
	for i := 0; i < 5; i++ {
		e.frame()
	}
	img := sh.shot()
	sh.save(name, img)
	if sh.dir != "" { // the primary view
		x := int(theme.RailW) + e.a.sidebar.width
		sh.save(name+"-pane", img.SubImage(image.Rect(x, int(theme.TopNavH), e.sz.X, e.sz.Y)).(*image.RGBA))
	}
}

func TestSlickViewNicknamesMentions(t *testing.T) {
	e := nkEnv(t)
	e.install("Nicknames", map[string]any{"names": map[string]any{svAlice: nkNick}})
	nkCheck(t, e, os.Getenv("SLICK_SHOTS_DIR"), "nicknames-mention-slick")
}

func TestTautViewNicknamesMentions(t *testing.T) {
	dir := os.Getenv("TAUT_PLUGINS_DIR")
	if dir == "" {
		t.Skip("TAUT_PLUGINS_DIR not set: the ui-taut workflow builds Taut's plugins and runs this")
	}
	e := nkEnv(t)
	tt := e.a.Taut()
	tt.DataWrite("plugin:Nicknames:storage", "nicknames", `{"`+svAlice+`":"`+nkNick+`"}`)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	code, err := os.ReadFile(filepath.Join(dir, "Nicknames.js"))
	if err != nil {
		t.Fatal(err)
	}
	id, err := tt.Import(ctx, code, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.SetEnabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	nkCheck(t, e, os.Getenv("TAUT_SHOTS_DIR"), "nicknames-mention-taut")
}

// svReactionPlugin patches Reaction (as Who Reacted does) and draws it
// unchanged.
const svReactionPlugin = `// slick-plugin {"id":"ReactionSlick"}
(globalThis.__slickPlugins ??= []).push((require) => {
var import_slick = require("$slick");
class P extends import_slick.SlickPlugin {
  static id = "ReactionSlick";
  static pluginName = "ReactionSlick";
  static description = "test";
  static requiredAPIs = [];
  start() {
    this.api.patchComponent("Reaction", (Original) => (props) => React.createElement(Original, props));
  }
}
return P;
});
`

// The plugin bench and the perf plugins job wrap slackc's bridge once the
// runtime is up (countingBridge), then enable the plugins they measure.
// Their patches must still reach slackc: whether a runtime may publish
// them is the UI's attachment (tautOwner), not which bridge value slackc
// holds. 1f17ed91 compared the two, so every patch registered after the
// wrap was dropped: none of the bench's 50 variants patched a component,
// and twelve plugins lost their checks in Taut and Slick.
func testSlickViewWrappedBridgeStillPatches(t *testing.T) {
	e := newSVIn(t, "")
	e.installCode("PassSlick", svPassPlugin)
	// a patch reached slackc, so Attached's post has bound the runtime
	e.until(5*time.Second, "MAMenu patched", func() bool { return slackc.Patched("MAMenu") })
	var calls benchCalls
	slackc.SetBridge(countingBridge{e.a.Taut().Bridge(), &calls}) // as plugin_bench_test.go does

	e.installCode("ReactionSlick", svReactionPlugin)
	e.until(5*time.Second, "Reaction patched with the bridge wrapped", func() bool { return slackc.Patched("Reaction") })
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := e.s.SetEnabled(ctx, "PassSlick", false); err != nil {
		t.Fatal(err)
	}
	e.until(5*time.Second, "MAMenu unpatched once PassSlick stopped", func() bool { return !slackc.Patched("MAMenu") })
	if !slackc.Patched("Reaction") {
		t.Fatal("Reaction lost its patch when PassSlick stopped")
	}
}
