package ui

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/pluginlib"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/slick"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/taut"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// Preferences > Slick and the Slick wiring over a synthetic workspace.
// testSlickNoPluginsStartup and testDeepLinkRoute always run;
// testSlickPrefsRender needs Slick's plugins built by the ui-taut workflow
// (SLICK_PLUGINS_DIR, with Slick's themes/ copied in) and writes PNGs to
// TAUT_SHOTS_DIR when set.

func TestSlickPrefs(t *testing.T) {
	t.Run("SlickNoPluginsStartup", testSlickNoPluginsStartup)
	t.Run("DeepLinkRoute", testDeepLinkRoute)
	t.Run("SlickPrefsRender", testSlickPrefsRender)
	t.Run("SlickFieldBordersAtRest", testSlickFieldBordersAtRest)
}

func testSlickNoPluginsStartup(t *testing.T) {
	a, _ := ttApp(t, t.TempDir())
	t0 := time.Now()
	a.data.startTaut(a)
	d := time.Since(t0)
	t.Cleanup(func() { a.data.stopTaut() })
	s := a.Slick()
	if s == nil {
		t.Fatal("slick didn't start")
	}
	t.Logf("startTaut + slick.New with no plugins: %v", d)
	if a.Taut().Started() || s.Started() {
		t.Fatal("a JS runtime started with no plugins")
	}
	// every Slick tab draws from the Go model, without JS
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	var ids []string // the plugin tabs, both Plugins modes, and the old ids
	for _, tab := range pluginNav {
		ids = append(ids, tab.id)
	}
	for _, id := range append(ids, libraryTabID, "taut", "slick", "slick_plugins", "slick_install") {
		p.selectTab(id)
		gtx := ttContext(new(op.Ops), image.Pt(800, 560))
		a.slackcFrame(gtx)
		p.layout(gtx)
	}
	p.close()
	if a.Taut().Started() || s.Started() {
		t.Fatal("drawing Preferences > Slick started JS")
	}
	// route and theme reach Slick
	a.slickRoute(Route("c/" + ttGen))
	a.setDark(true)
	a.dispatchWait()
	if !a.th.Dark {
		t.Error("setDark didn't apply")
	}
}

// dispatchWait lets dispatched natives (goroutines) post, then drains.
func (a *App) dispatchWait() {
	time.Sleep(100 * time.Millisecond)
	a.drain()
}

func testDeepLinkRoute(t *testing.T) {
	for _, c := range []struct {
		uri, route, user string
		ok               bool
	}{
		{"slack://channel?team=T1&id=C123", "c/C123", "", true},
		{"slack://channel?team=T1&id=C123&thread_ts=1700000000.000100", "c/C123/t/1700000000.000100", "", true},
		{"slack://channel?team=T1&id=C123&message=1700000000.000100", "c/C123", "", true},
		{"slack://user?team=T1&id=U42", "", "U42", true},
		{"slack://open?team=T1", "home", "", true},
		{"slack://channel?team=T1", "", "", false},
		{"slack://app?team=T1&id=A1", "", "", false},
		{"https://example.com", "", "", false},
	} {
		r, u, ok := deepLinkRoute(c.uri)
		if r != c.route || u != c.user || ok != c.ok {
			t.Errorf("%s: %q %q %v, want %q %q %v", c.uri, r, u, ok, c.route, c.user, c.ok)
		}
	}
}

func testSlickPrefsRender(t *testing.T) {
	pdir := os.Getenv("SLICK_PLUGINS_DIR")
	if pdir == "" {
		t.Skip("SLICK_PLUGINS_DIR not set: the ui-taut workflow builds Slick's plugins and runs this")
	}
	home := t.TempDir()
	// Slick's bundled themes come from <slick dir>/themes (Clack doesn't ship them)
	if themes, _ := filepath.Glob(filepath.Join(pdir, "themes", "*.json")); len(themes) > 0 {
		dst := filepath.Join(home, "slick", "themes")
		if err := os.MkdirAll(dst, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, f := range themes {
			b, _ := os.ReadFile(f)
			_ = os.WriteFile(filepath.Join(dst, filepath.Base(f)), b, 0o600)
		}
	}
	a, _ := ttApp(t, home)
	a.data.startTaut(a)
	t.Cleanup(func() { a.data.stopTaut() })
	s := a.Slick()
	if s == nil {
		t.Fatal("slick didn't start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()

	shots := os.Getenv("TAUT_SHOTS_DIR")
	r := &ttRenderer{t: t, a: a, sz: image.Pt(800, 1600), dir: shots}
	if shots != "" {
		w, err := pixeltest.NewWindow(r.sz.X, r.sz.Y)
		if err != nil {
			t.Fatalf("headless window: %v", err)
		}
		r.win = w
		defer w.Release()
	}
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}, section: pluginsTabID}
	defer p.close()
	draw := func(gtx layout.Context) { p.layout(gtx) }
	// tall draws a plugin tab's page alone, 600 wide (the dialog's page width).
	tall := func(tab string) func(gtx layout.Context) {
		return func(gtx layout.Context) {
			gtx.Constraints = layout.Exact(image.Pt(600, r.sz.Y))
			p.section1(gtx, tab, image.Point{})
		}
	}
	// the plugin tabs: Plugins > Installed and > Browse, Themes, Plugin settings
	shotTabs := func(suffix string) {
		for _, tab := range []struct{ id, name, mode string }{
			{pluginsTabID, "plugins-installed", "installed"}, {pluginsTabID, "plugins-browse", "browse"},
			{themesTabID, "themes", ""}, {pluginSettingsTabID, "plugin-settings", ""},
		} {
			p.section = tab.id
			if tab.mode != "" {
				p.pluginsPage().setMode(tab.mode)
			}
			r.save("slick-"+tab.name+"-"+suffix, r.settle(draw, 0, nil))
			r.save("slick-"+tab.name+"-"+suffix+"-full", r.settle(tall(tab.id), 0, nil), r.sz.Y)
		}
		p.pluginsPage().setMode("installed")
	}
	shotTabs("empty-light")

	files, _ := filepath.Glob(filepath.Join(pdir, "*.js"))
	var ids []string
	for _, f := range files {
		b := filepath.Base(f)
		if strings.HasSuffix(b, ".main.js") || strings.HasSuffix(b, ".user.js") {
			continue
		}
		ids = append(ids, strings.TrimSuffix(b, ".js"))
	}
	sort.Strings(ids)
	t0 := time.Now()
	for _, id := range ids {
		for _, f := range []string{id + ".js", id + ".main.js"} {
			code, err := os.ReadFile(filepath.Join(pdir, f))
			if err != nil {
				continue // no main half
			}
			if _, err := s.Import(ctx, code); err != nil {
				t.Errorf("import %s: %v", f, err)
			}
		}
	}
	t.Logf("imported %d Slick plugins in %v", len(ids), time.Since(t0))

	// Installed, all off: a fresh start loads cached metadata, no JS.
	for _, pl := range s.Settings().Plugins {
		if pl.Enabled {
			_ = s.SetEnabled(ctx, pl.ID, false)
		}
	}
	a.data.stopTaut()
	t0 = time.Now()
	a.data.startTaut(a)
	t.Logf("startTaut + slick.New with %d Slick plugins installed, none on: %v", len(ids), time.Since(t0))
	if s = a.Slick(); s == nil {
		t.Fatal("slick didn't restart")
	}
	if a.Taut().Started() || s.Started() {
		t.Error("JS started with every Slick plugin off")
	}
	p.close()
	p.slick, p.plugins, p.taut = nil, nil, nil
	shotTabs("off-light")

	t0 = time.Now()
	for _, pl := range s.Settings().Plugins {
		if err := s.SetEnabled(ctx, pl.ID, true); err != nil {
			t.Logf("enable %s: %v", pl.ID, err)
		}
	}
	t.Logf("enabled %d Slick plugins in %v", len(ids), time.Since(t0))
	r.settle(draw, 30*time.Second, func() bool {
		for _, pl := range s.Settings().Plugins {
			if pl.Enabled && !pl.Running && pl.StartError == "" {
				return false
			}
		}
		return true
	})
	kinds := map[string]int{}
	running := 0
	p.section = pluginsTabID
	pp := p.pluginsPage()
	for _, pl := range s.Settings().Plugins {
		if pl.Running {
			running++
		}
		if pl.StartError != "" {
			t.Logf("%s: %s", pl.ID, pl.StartError)
		}
		for _, o := range pl.Options {
			kinds[o.Type]++
		}
		pp.openPlugin(pluginlib.Slick, pl.ID)
		r.save("slick-plugin-"+safeName(pl.ID), r.settle(tall(pluginsTabID), time.Second, nil), r.sz.Y)
	}
	t.Logf("%d/%d running; setting kinds %v", running, len(ids), kinds)
	// a schedule rule with its days popover open, and a names entry
	for _, pl := range s.Settings().Plugins {
		for _, o := range pl.Options {
			switch o.Type {
			case "schedule":
				status := ""
				if len(o.Statuses) > 0 {
					status = o.Statuses[0].Value
				}
				rules := []any{
					map[string]any{"days": []any{1, 2, 3, 4, 5}, "start": "09:00", "end": "17:30", "status": status},
					map[string]any{"days": []any{0, 6}, "start": "22:00", "end": "08:00", "status": status},
				}
				if err := s.SetOption(ctx, pl.ID, o.Key, rules); err != nil {
					t.Errorf("schedule %s: %v", pl.ID, err)
				}
				pp.openPlugin(pluginlib.Slick, pl.ID)
				r.settle(tall(pluginsTabID), time.Second, nil)
				pp.s.daysOpen = pl.ID + "/" + o.Key + ".0"
				r.save("slick-schedule-"+safeName(pl.ID), r.settle(tall(pluginsTabID), time.Second, nil), r.sz.Y)
				pp.s.daysOpen = ""
			case "names":
				if err := s.SetOption(ctx, pl.ID, o.Key, map[string]any{"UALICE01": "Alice Example", "UBOB0002": "Bobby"}); err != nil {
					t.Errorf("names %s: %v", pl.ID, err)
				}
				pp.openPlugin(pluginlib.Slick, pl.ID)
				r.save("slick-names-"+safeName(pl.ID)+"-"+o.Key, r.settle(tall(pluginsTabID), time.Second, nil), r.sz.Y)
			}
		}
	}
	pp.s.open = ""
	for _, dark := range []bool{false, true} {
		a.th.SetDark(dark)
		s.SetDark(dark)
		mode := "light"
		if dark {
			mode = "dark"
		}
		shotTabs("on-" + mode)
	}
	a.th.SetDark(false)
	// pick a bundled theme and back
	for _, th := range s.Settings().Themes {
		if th.ID == "nord" {
			if err := s.SetTheme("nord"); err != nil {
				t.Error(err)
			}
			p.section = themesTabID
			r.save("slick-themes-nord-selected", r.settle(tall(themesTabID), 0, nil), 900)
			_ = s.SetTheme("")
		}
	}
}

// A plugin page's select and text field are bordered in otl-pry at rest,
// visible on the dark page too (a translucent near-black was not).
func testSlickFieldBordersAtRest(t *testing.T) {
	const w, h, m = 200, 36, 8
	a, _ := ttApp(t, t.TempDir())
	p := newSlickPage(a)
	for _, dark := range []bool{false, true} {
		want := color.NRGBA{R: 0x7c, G: 0x7a, B: 0x7f, A: 0xff}
		if dark {
			want = color.NRGBA{R: 0x79, G: 0x7c, B: 0x81, A: 0xff}
		}
		a.th.SetDark(dark) // a.setDark only posts the change for the next frame
		for name, draw := range map[string]layout.Widget{
			"select": func(gtx layout.Context) layout.Dimensions {
				return p.sselect(gtx, "sel.test", 2*w, 2*h, "a", []slick.SelectOption{{Value: "a", Label: "Alpha"}}, false, func(string) {})
			},
			"input": func(gtx layout.Context) layout.Dimensions {
				return p.sinput(gtx, new(widget.Editor), 2*w, 2*h, gtx.Dp(12), "", false)
			},
		} {
			var ops op.Ops
			paint.Fill(&ops, a.th.C.Bg)
			gtx := layout.Context{Ops: &ops, Source: new(input.Router).Source(),
				Metric:      unit.Metric{PxPerDp: 2, PxPerSp: 2},
				Constraints: layout.Exact(image.Pt(2*w, 2*h))}
			st := op.Offset(image.Pt(m, m)).Push(&ops)
			draw(gtx)
			st.Pop()
			img := pixeltest.Render(t, 2*w+2*m, 2*h+2*m, &ops)
			// the 2px stroke at the middle of the top and left edges
			for _, r := range []image.Rectangle{
				image.Rect(m+w, m, m+w+1, m+2),
				image.Rect(m, m+h, m+2, m+h+1),
			} {
				if n := pixeltest.Count(img, r, want, 2); n != 2 {
					t.Errorf("dark=%v %s: border at %v is %v, want %v", dark, name, r.Min, img.RGBAAt(r.Min.X, r.Min.Y), want)
				}
			}
		}
	}
}

// The confirmation shown before a Slick plugin file runs.
func TestSlickInstallText(t *testing.T) {
	title, body, action := slickInstallText(slick.Peek{ID: "HelloSlick", Name: "Hello Slick"}, "https://example.com/Hello.js")
	if title != "Install Hello Slick?" || action != "Install" {
		t.Fatalf("%q %q", title, action)
	}
	for _, want := range []string{"FULL ACCESS", "Only install code you trust!", "https://example.com/Hello.js", "every 3 hours", "runs the file's code"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q: %s", want, body)
		}
	}
	title, body, _ = slickInstallText(slick.Peek{ID: "ClearURLs", Name: "ClearURLs", Main: true, Installed: true, HasMain: true, Capabilities: []string{"net"}}, "")
	if title != "Install a privileged half?" || !strings.Contains(body, "privileged half (main.ts) of ClearURLs") || !strings.Contains(body, "can use net") || !strings.Contains(body, "FULL ACCESS") {
		t.Fatalf("main: %q %s", title, body)
	}
	title, _, action = slickInstallText(slick.Peek{ID: "X", Name: "X", Installed: true}, "")
	if title != "Update X?" || action != "Update" {
		t.Fatalf("update: %q %q", title, action)
	}
	_, body, _ = slickInstallText(slick.Peek{ID: "MessageLogger", Name: "Message Logger", StoresMessages: true}, "")
	if !strings.Contains(body, slick.StoresMessagesNote) {
		t.Fatalf("message-keeping plugin without the policy note: %s", body)
	}
	if slickCapabilities(nil) != "declares no capabilities" || slickCapabilities([]string{"net", "shell"}) != "can use net, shell" {
		t.Fatal("slickCapabilities")
	}
}

// Preferences > Taut and the Taut wiring, over a synthetic workspace (no
// live Slack, no window). testTautNoPluginsStartup always runs;
// testTautPrefsRender needs Taut's plugins built by the ui-taut workflow
// (TAUT_PLUGINS_DIR) and writes PNGs to TAUT_SHOTS_DIR when set.

const (
	ttSelf = "USELF0001"
	ttTeam = "T0266FRGM" // Hack Club, so Hack Club–only plugins run
	ttGen  = "C0GENERAL1"
)

// ttApp is a ui.App over an offline core with a synthetic workspace, its
// Taut started through the real startTaut wiring under CLACK_HOME=home.
func ttApp(t *testing.T, home string) (*App, *core.App) {
	t.Helper()
	t.Setenv("CLACK_HOME", home)
	c := slack.New(slack.Creds{Token: "xoxc-test", Cookie: "xoxd-test", UserID: ttSelf, Team: ttTeam,
		TeamURL: "http://127.0.0.1:1/", EnterpriseURL: "http://127.0.0.1:1/"})
	s := store.New("")
	s.Lock()
	s.TeamID, s.TeamName, s.TeamDomain = ttTeam, "Synthetic Club", "hackclub"
	s.Unlock()
	s.PutUsers([]slack.User{{ID: ttSelf, Name: "me", RealName: "Test Self", Profile: slack.Profile{DisplayName: "self", RealName: "Test Self"}}})
	s.PutConv(slack.Conversation{ID: ttGen, Name: "general", IsChannel: true, IsMember: true, IsGeneral: true, NumMembers: 3})
	ca := core.New(c, s)
	if u, ok := s.User(ttSelf); ok {
		ca.S.Self = *u
	}
	ca.ServeOffline()
	images := imgcache.New(func(ctx context.Context, url string) ([]byte, error) { return nil, errors.New("offline") }, "", nil)
	a := New(Options{ConfigDir: t.TempDir(), NoRealtime: true}, images)
	sh := theme.NewShaper()
	a.th.SetShapers(sh, sh)
	b := &backend{core: ca, app: a}
	a.data = b
	return a, ca
}

func TestTautCases(t *testing.T) {
	t.Run("NoPluginsStartup", testTautNoPluginsStartup)
	t.Run("PrefsRender", testTautPrefsRender)
}

func testTautNoPluginsStartup(t *testing.T) {
	a, _ := ttApp(t, t.TempDir())
	t0 := time.Now()
	a.data.startTaut(a)
	d := time.Since(t0)
	tt := a.Taut()
	if tt == nil {
		t.Fatal("taut didn't start")
	}
	t.Cleanup(func() { a.data.stopTaut() })
	t.Logf("startTaut with no plugins: %v", d)
	if tt.Started() {
		t.Fatal("the JS runtime started with no plugins")
	}

	// Natives run directly when nothing patches the thunk; still no JS.
	ran := map[string]bool{}
	for _, name := range []string{"showNotification", "setUserPrefByApi", "openPrefsModal", "joinChannel"} {
		name := name
		if _, err := taut.Dispatch(context.Background(), tt, name, map[string]any{"x": 1},
			func(ctx context.Context, args map[string]any) (any, error) { ran[name] = true; return nil, nil }); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(ran) != 4 {
		t.Errorf("natives ran: %v", ran)
	}

	// Preferences > Taut reads the model without starting JS.
	s := tt.Settings()
	n := 0
	for _, c := range s.Categories {
		n += len(c.Plugins)
	}
	if n != 0 || s.RuntimeError != "" {
		t.Errorf("settings: %d plugins, runtime error %q", n, s.RuntimeError)
	}
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}, section: pluginsTabID}
	gtx := ttContext(new(op.Ops), image.Pt(800, 560))
	a.slackcFrame(gtx)
	p.layout(gtx)
	p.close()
	if tt.Started() {
		t.Fatal("drawing Preferences > Taut started the JS runtime")
	}
	if a.tautGen != 0 {
		t.Errorf("Attached ran without a runtime (tautGen %d)", a.tautGen)
	}
}

func ttContext(ops *op.Ops, sz image.Point) layout.Context {
	return layout.Context{Ops: ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(sz)}
}

// ttRenderer draws frames into a headless GPU window.
type ttRenderer struct {
	t   *testing.T
	a   *App
	win *headless.Window
	sz  image.Point
	dir string
}

func (r *ttRenderer) frame(w func(gtx layout.Context)) *image.RGBA {
	ops := new(op.Ops)
	gtx := ttContext(ops, r.sz)
	r.a.drain()
	slackc.Pump()
	r.a.slackcFrame(gtx)
	theme.Fill(gtx, image.Rectangle{Max: r.sz}, r.a.th.C.Bg)
	w(gtx)
	if r.win == nil {
		return nil
	}
	if err := r.win.Frame(ops); err != nil {
		r.t.Fatalf("frame: %v", err)
	}
	img := image.NewRGBA(image.Rectangle{Max: r.sz})
	if err := r.win.Screenshot(img); err != nil {
		r.t.Fatalf("screenshot: %v", err)
	}
	return img
}

// save writes the top h pixels (the dialog is 560 tall; plugin pages are
// drawn full height).
func (r *ttRenderer) save(name string, img *image.RGBA, h ...int) {
	if r.dir == "" || img == nil {
		return
	}
	hh := 560
	if len(h) > 0 {
		hh = h[0]
	}
	img = img.SubImage(image.Rect(0, 0, img.Rect.Dx(), min(hh, img.Rect.Dy()))).(*image.RGBA)
	f, err := os.Create(filepath.Join(r.dir, name+".png"))
	if err != nil {
		r.t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		r.t.Fatal(err)
	}
}

// settle draws frames until cond holds (async editors, panels, actions).
func (r *ttRenderer) settle(w func(gtx layout.Context), d time.Duration, cond func() bool) *image.RGBA {
	deadline := time.Now().Add(d)
	for {
		r.frame(w)
		if cond == nil || cond() || time.Now().After(deadline) {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	return r.frame(w)
}

func testTautPrefsRender(t *testing.T) {
	pdir := os.Getenv("TAUT_PLUGINS_DIR")
	if pdir == "" {
		t.Skip("TAUT_PLUGINS_DIR not set: the ui-taut workflow builds Taut's plugins and runs this")
	}
	a, _ := ttApp(t, t.TempDir())
	a.data.startTaut(a)
	tt := a.Taut()
	if tt == nil {
		t.Fatal("taut didn't start")
	}
	t.Cleanup(func() { a.data.stopTaut() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	files, _ := filepath.Glob(filepath.Join(pdir, "*.js"))
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatal("no plugins in " + pdir)
	}
	t0 := time.Now()
	var ids []string
	for _, f := range files {
		code, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		id, err := tt.Import(ctx, code, "")
		if err != nil {
			t.Errorf("import %s: %v", filepath.Base(f), err)
			continue
		}
		ids = append(ids, id)
	}
	t.Logf("imported %d plugins in %v", len(ids), time.Since(t0))

	// Installed but all off: a fresh start reads metadata only, no JS.
	for _, id := range ids {
		if err := tt.SetEnabled(ctx, id, false); err != nil {
			t.Errorf("disable %s: %v", id, err)
		}
	}
	a.data.stopTaut()
	t0 = time.Now()
	a.data.startTaut(a)
	t.Logf("startTaut with %d plugins installed, none on: %v", len(ids), time.Since(t0))
	if tt = a.Taut(); tt == nil {
		t.Fatal("taut didn't restart")
	}
	if tt.Started() {
		t.Error("the JS runtime started with every plugin turned off")
	}

	shots := os.Getenv("TAUT_SHOTS_DIR")
	r := &ttRenderer{t: t, a: a, sz: image.Pt(800, 1400), dir: shots}
	if shots != "" {
		w, err := pixeltest.NewWindow(r.sz.X, r.sz.Y)
		if err != nil {
			t.Fatalf("headless window: %v", err)
		}
		r.win = w
		defer w.Release()
	}
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}, section: pluginsTabID}
	defer p.close()
	draw := func(gtx layout.Context) { p.layout(gtx) }
	page := func() *tautPage { return p.taut }
	// tall draws the Taut page alone, 600 wide and full height, so whole
	// plugin pages (editors, data panels) fit in one shot.
	tall := func(gtx layout.Context) {
		gtx.Constraints = layout.Exact(image.Pt(600, r.sz.Y))
		p.taut.layout(gtx)
	}

	for _, dark := range []bool{false, true} {
		a.th.SetDark(dark)
		mode := "light"
		if dark {
			mode = "dark"
		}
		r.save("taut-plugins-installed-off-"+mode, r.settle(draw, 0, nil))
		// custom CSS, config.json and About open from Plugin settings
		p.section = pluginSettingsTabID
		r.save("taut-plugin-settings-"+mode, r.settle(draw, 0, nil))
		page().go_("advanced", "")
		r.save("taut-config-json-"+mode, r.settle(draw, 0, nil))
		page().go_("appearance", "")
		r.save("taut-custom-css-"+mode, r.settle(draw, 0, nil))
		page().go_("about", "")
		r.save("taut-about-"+mode, r.settle(draw, 0, nil))
		page().go_("main", "")
		p.section = pluginsTabID
	}
	a.th.SetDark(false)

	// Enable everything (Taut's acceptance does the same), then every
	// plugin page: options, React editors, data panels.
	t0 = time.Now()
	for _, id := range ids {
		if err := tt.SetEnabled(ctx, id, true); err != nil {
			t.Errorf("enable %s: %v", id, err)
		}
	}
	t.Logf("enabled %d plugins in %v", len(ids), time.Since(t0))
	if !tt.Started() {
		t.Fatal("enabling plugins didn't start the runtime")
	}
	r.settle(draw, 20*time.Second, func() bool {
		for _, c := range tt.Settings().Categories {
			for _, pl := range c.Plugins {
				if pl.Enabled && !pl.Running && pl.Error == "" {
					return false
				}
			}
		}
		return true
	})
	r.save("taut-plugins-installed-on-light", r.frame(draw))
	p.plugins.s.query.SetText("emoji")
	r.save("taut-plugins-search-light", r.frame(draw))
	p.plugins.s.query.SetText("")

	var editors, panels, kinds = 0, 0, map[string]int{}
	for _, c := range tt.Settings().Categories {
		for _, pl := range c.Plugins {
			if pl.Error != "" {
				t.Logf("%s: %s", pl.ID, pl.Error)
			}
			page().go_("plugin", pl.ID)
			wantSubs := 0
			for _, o := range pl.Options {
				kinds[o.Kind.Type]++
				if o.HasEditor {
					wantSubs++
					editors++
				}
			}
			if pl.HasDataPanel && pl.Running {
				wantSubs++
				panels++
			}
			img := r.settle(tall, 10*time.Second, func() bool {
				ready := 0
				for _, s := range page().subs {
					if s.Ready() {
						ready++
					}
				}
				return ready >= wantSubs
			})
			for k, s := range page().subs {
				if !s.Ready() {
					t.Errorf("%s: %s never rendered", pl.ID, k)
				}
			}
			r.save("taut-plugin-"+safeName(pl.ID), img, r.sz.Y)
		}
	}
	t.Logf("option kinds %v; %d editors, %d data panels", kinds, editors, panels)
	page().go_("main", "")

	// Dark plugin page for the record.
	a.th.SetDark(true)
	if len(ids) > 0 {
		page().go_("plugin", ids[0])
		r.save("taut-plugin-first-dark", r.settle(tall, 5*time.Second, nil), r.sz.Y)
	}
	a.th.SetDark(false)
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '_'
	}, s)
}
