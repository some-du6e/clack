package ui

// Preferences > Clack, Plugins (the list, with an update waiting, a search,
// a plugin's page in each system and the dialog that asks before one is
// removed, Advanced, About) and Themes, drawn over the whole client signed
// in to internal/fakeslack, with synthetic Taut and Slick plugins and a
// local synthetic plugin library (plugins-shots workflow).
// PLUGINS_SHOTS_DIR gets the PNGs, light and dark. Synthetic data only:
// nothing reaches Slack or the published library.

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"gioui.org/layout"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/pluginlib"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// synthTaut is a Taut plugin in build:user-plugin's shape.
func synthTaut(id, name, desc, cat string, broken bool) []byte {
	start := "start() {}"
	if broken {
		start = "start() { throw new Error('synthetic failure for the screenshot') }"
	}
	options := ""
	if id == "Oneko" { // one with a row of each common kind
		options = ", chase: opt(true, 'Follow the cursor, not just the clicks'), speed: opt.number(10, 'How far it runs each step', {min: 1, max: 100})," +
			" coat: opt.select(['black', 'white'], 'black', 'What it looks like'), names: opt.list(['one', 'two'], 'What to call it')"
	}
	return []byte(`(() => {
const TautPlugin = globalThis.TautPlugin, opt = globalThis.TautOpt
class ` + id + ` extends TautPlugin {
  static id = ` + jsStr(id) + `
  static pluginName = ` + jsStr(name) + `
  static description = ` + jsStr(desc) + `
  static category = ` + jsStr(cat) + `
  static authors = ['jeremy']
  static defaultConfig = { enabled: false` + options + ` }
  ` + start + `
  stop() {}
}
return ` + id + `
})()`)
}

// synthSlick is a Slick renderer in build:plugin's shape.
func synthSlick(id, name, desc, cat string) []byte {
	hdr, _ := json.Marshal(map[string]string{"id": id, "name": name, "description": desc})
	return []byte(`// slick-plugin ` + string(hdr) + `
(globalThis.__slickPlugins ??= []).push((require) => {
var import_slick = require("$slick");
class ` + id + ` extends import_slick.SlickPlugin {
  static id = ` + jsStr(id) + `;
  static pluginName = ` + jsStr(name) + `;
  static description = ` + jsStr(desc) + `;
  static category = ` + jsStr(cat) + `;
  static settings = {};
  static requiredAPIs = [];
  start() {}
}
return ` + id + `;
});
`)
}

type shotPlugin struct {
	system, id, name, desc, cat string
	on, broken                  bool
}

// shotInstalled are the plugins the shots have installed.
var shotInstalled = []shotPlugin{
	{pluginlib.Taut, "SilentTyping", "Silent Typing", "Don't tell others when you're typing", "messageBox", true, false},
	{pluginlib.Slick, "restrictedChannelWarning", "Restricted Channel Warning", "Warns before you post in a restricted channel", "composer", false, false},
	{pluginlib.Taut, "UserPronouns", "User Pronouns", "Shows pronouns next to names", "people", true, false},
	{pluginlib.Slick, "quickJoin", "Quick Join", "Join channels from the sidebar in one click", "channels", true, false},
	{pluginlib.Slick, "huddleSounds", "Huddle Sounds", "Custom sounds for huddle events", "sounds", false, false},
	{pluginlib.Taut, "BrokenExample", "Broken Example", "A synthetic plugin that fails to start", "app", true, true},
	{pluginlib.Taut, "Oneko", "Oneko", "A cat that follows your cursor", "fun", false, false},
}

// shotAuthors credit the library's plugins: a member by the id the data
// carries, one by name, and a name nobody in the workspace has.
var shotAuthors = []pluginlib.Author{{Name: "Robin", SlackID: fakeslack.ProfileID}, {Name: "Avery Admin", URL: "https://example.com/avery"}, {Name: "Synthetic Author", URL: "https://example.com"}}

// shotCredit is shotAuthors as a plugin's page draws them: two mentions
// and a link (plugin_credit.go).
var shotCredit = "<@" + fakeslack.ProfileID + "|Robin>, <@" + fakeslack.AdminID + "|Avery Admin>, <https://example.com|Synthetic Author>"

// publishShotLibrary writes a synthetic index: Clear URLs and Silent
// Typing exist in both systems (Silent Typing is installed in Taut).
func publishShotLibrary(l *libServer) {
	src := map[string]pluginlib.Source{
		pluginlib.Taut:  {Name: "Taut", Repo: "https://github.com/jeremy46231/taut", Commit: "6fe5123e3b4cffaa", License: "GPL-3.0"},
		pluginlib.Slick: {Name: "Slick", Repo: "https://github.com/3kh0/slick", Commit: "f52d55dbd458feb0", License: "GPL-3.0"},
	}
	silent := synthTaut("SilentTyping", "Silent Typing", "Don't tell others when you're typing", "messageBox", false)
	entry := func(sys, id, name, desc, cat string, code []byte) pluginlib.Entry {
		return pluginlib.Entry{System: sys, ID: id, Name: name, Description: desc, Category: cat,
			Authors: shotAuthors, File: pluginlib.File{File: sys + "-" + id + ".js", SHA256: pluginlib.Hash(code)}}
	}
	ix := pluginlib.Index{Schema: 1, Sources: src, Plugins: []pluginlib.Entry{
		entry(pluginlib.Taut, "ClearURLs", "Clear URLs", "Removes tracking parameters from links you send", "messageBox", []byte("a")),
		entry(pluginlib.Slick, "ClearURLs", "ClearURLs", "Strips tracking junk from links", "composer", []byte("b")),
		entry(pluginlib.Taut, "SilentTyping", "Silent Typing", "Don't tell others when you're typing", "messageBox", silent),
		entry(pluginlib.Slick, "silentTyping", "Silent Typing", "Hide your typing indicator", "privacy", []byte("c")),
		entry(pluginlib.Slick, "messageLinks", "Message Links", "Previews links to Slack messages", "messages", []byte("d")),
		entry(pluginlib.Taut, "Censorship", "Censorship", "Blurs words you choose", "fun", []byte("e")),
		entry(pluginlib.Slick, "CustomSounds", "Custom Sounds", "Plays your own notification sounds", "sounds", []byte("g")),
		entry(pluginlib.Slick, "BetterHuddles", "Better Huddles", "Adds more controls to huddles", "sounds", []byte("h")),
		// a newer build than the one installed
		entry(pluginlib.Taut, "UserPronouns", "User Pronouns", "Shows pronouns next to names", "people", []byte("i")),
		{System: pluginlib.Taut, ID: "OffExample", Name: "Off Example", Description: "Turned off by its own project", Category: "people",
			HackClubOnly: true, UpstreamDisabled: true, File: pluginlib.File{File: "taut-OffExample.js", SHA256: pluginlib.Hash([]byte("j"))}},
		{System: pluginlib.Slick, ID: "clubExample", Name: "Club Example", Description: "A Hack Club-only example", Category: "hackclub",
			HackClubOnly: true, File: pluginlib.File{File: "slick-clubExample.js", SHA256: pluginlib.Hash([]byte("f"))}},
	}}
	b, _ := json.Marshal(ix)
	l.mu.Lock()
	l.files["index.json"] = b
	l.mu.Unlock()
}

func TestPluginsPrefsShots(t *testing.T) {
	ls := newLibServer(t)
	publishShotLibrary(ls)
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	home := t.TempDir()
	t.Setenv("CLACK_HOME", home) // Taut's and Slick's dirs
	e := startEnv(t, fs, home)
	dir := os.Getenv("PLUGINS_SHOTS_DIR")
	if dir != "" && e.gpu == nil {
		w, err := pixeltest.NewWindow(e.size.X, e.size.Y)
		if err != nil {
			t.Fatalf("headless window: %v", err)
		}
		e.gpu = w
	}
	e.waitReady()
	e.until("Taut and Slick", 60*time.Second, func() bool { return e.a.Taut() != nil && e.a.Slick() != nil })
	tt, sl := e.a.Taut(), e.a.Slick()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	for _, sp := range shotInstalled {
		var err error
		if sp.system == pluginlib.Taut {
			if _, err = tt.Import(ctx, synthTaut(sp.id, sp.name, sp.desc, sp.cat, sp.broken), ""); err == nil && sp.on {
				_ = tt.SetEnabled(ctx, sp.id, true) // BrokenExample fails to start: its row shows why
			}
		} else if _, err = sl.Import(ctx, synthSlick(sp.id, sp.name, sp.desc, sp.cat)); err == nil && sp.on {
			err = sl.SetEnabled(ctx, sp.id, true)
		}
		if err != nil {
			t.Fatalf("install %s %s: %v", sp.system, sp.id, err)
		}
	}

	shot := func(name string) {
		e.settle(150 * time.Millisecond)
		if dir == "" || e.gpu == nil {
			return
		}
		img := image.NewRGBA(image.Rectangle{Max: e.size})
		if err := e.gpu.Screenshot(img); err != nil {
			t.Fatalf("screenshot: %v", err)
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
	var pm *prefsModal
	prefsTap = func(p *prefsModal) { pm = p }
	t.Cleanup(func() { prefsTap = nil })

	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		e.a.setDark(dark)
		e.settle(200 * time.Millisecond)
		for e.a.dismissTop() {
		}
		e.a.showPrefs(pluginsTabID)
		e.until("Preferences", 5*time.Second, func() bool { return pm != nil && pm.plugins != nil })
		pp := pm.plugins

		e.until("the library", 30*time.Second, func() bool { return pp.lib.ix != nil && !pp.lib.loading })
		installed := 0
		for _, it := range pp.rows() {
			installed += len(it.inst)
		}
		if installed != len(shotInstalled) {
			t.Fatalf("%d installed plugins in the list, want %d", installed, len(shotInstalled))
		}
		shot("plugins-list-" + mode)
		// the rest of it
		for i := 1; i <= 2; i++ {
			pp.s.list.Position = layout.Position{BeforeEnd: true, Offset: i * 560}
			shot(fmt.Sprintf("plugins-list-%d-%s", i, mode))
		}
		pp.s.list.Position = layout.Position{}

		// the search field focused (Karim, α.37 on Windows: its focus ring
		// and the All pill's left edge were cut at the controls' left
		// edge): Slack's ring, box-shadows 5px outside the field, shows
		// whole in the panel's 28px padding
		pp.focusSearch = true
		e.until("the search field focused", 5*time.Second, func() bool { return pp.searchFocused })
		shot("plugins-search-focused-" + mode)
		if e.gpu != nil {
			img := image.NewRGBA(image.Rectangle{Max: e.size})
			if err := e.gpu.Screenshot(img); err != nil {
				t.Fatal(err)
			}
			// the ring is otl-hgl-1 and its 30% halo, blue over the dialog:
			// its top and bottom are bands of long blue rows
			blue := func(x, y int) bool { c := img.RGBAAt(x, y); return int(c.B)-int(c.R) >= 20 }
			row := func(y int) (n, l, r int) {
				l = -1
				for x := 0; x < e.size.X; x++ {
					if blue(x, y) {
						n++
						if l < 0 {
							l = x
						}
						r = x
					}
				}
				return
			}
			// 37 to 45 rows apart with nothing much between them, unlike the
			// update banner above, which is as wide
			top, bottom, left, right := -1, -1, 0, 0
			for y := 0; y+48 < e.size.Y && top < 0; y++ {
				n, l, r := row(y)
				hollow := n >= 400
				for in := y + 10; in < y+26 && hollow; in++ {
					n, _, _ := row(in)
					hollow = n < 200
				}
				if !hollow {
					continue
				}
				for b := y + 47; b >= y+30; b-- {
					if n, _, _ := row(b); n >= 400 {
						top, bottom, left, right = y, b, l, r
						break
					}
				}
			}
			if top < 0 || bottom-top < 30 {
				t.Fatalf("%s: no focus ring round the search field (bands %d..%d)", mode, top, bottom)
			}
			// its two sides, away from the corners: the top band is inset by
			// the corner on both ends, so the right side's outer edge (on a
			// middle row) gives the inset, and the left side should sit as
			// far out from the band's start; that one was cut
			_, _, outer := row((top + bottom) / 2)
			inset := outer - right
			band := func(x0 int) int {
				n := 0
				for y := top + 10; y < bottom-10; y++ {
					for x := x0; x < x0+4; x++ {
						if blue(x, y) {
							n++
						}
					}
				}
				return n
			}
			l, r := band(left-inset), band(outer-3)
			t.Logf("%s: ring rows %d..%d, x %d..%d; side bands %d (left) and %d (right)", mode, top, bottom, left, right, l, r)
			if r == 0 || l < r*3/4 {
				t.Errorf("%s: the search field's focus ring is cut on its left: side bands %d (left) vs %d (right)", mode, l, r)
			}
		}

		pp.s.query.SetText("links")
		if n := len(pluginCards(pp.rows(), "all", []string{"links"})); n != 2 { // Clear URLs, Message Links
			t.Errorf("%s: \"links\" finds %d cards", mode, n)
		}
		shot("plugins-search-" + mode)
		pp.s.query.SetText("")

		// a plugin's page: Taut's with settings, Slick's, one both systems
		// have, one that doesn't work, and one its project turned off
		e.a.Core().EnsureUsers(ctx, []string{fakeslack.ProfileID, fakeslack.AdminID})
		e.until("members loaded for the credits", 30*time.Second, func() bool {
			_, ok := e.a.Core().S.User(fakeslack.AdminID)
			return ok
		})
		if it := pp.item(pluginlib.Slick, "messageLinks"); it == nil || e.a.credits().list(it.people()) != shotCredit {
			t.Errorf("%s: Message Links' credit %q, want %q", mode, e.a.credits().list(it.people()), shotCredit)
		}
		for name, k := range map[string][2]string{"taut": {pluginlib.Taut, "Oneko"}, "slick": {pluginlib.Slick, "quickJoin"}, "both": {pluginlib.Taut, "ClearURLs"},
			"broken": {pluginlib.Slick, "BetterHuddles"}, "error": {pluginlib.Taut, "BrokenExample"}} {
			pp.openPlugin(k[0], k[1])
			shot("plugins-page-" + name + "-" + mode)
		}
		pp.openPlugin(pluginlib.Taut, "Oneko")
		pp.taut.jsonEdit = true
		shot("plugins-page-json-" + mode)

		// Slick's plugins ask before they are removed, as Taut's do
		pp.openPlugin(pluginlib.Slick, "quickJoin")
		e.settle(50 * time.Millisecond)
		before := len(e.a.overlays)
		pp.s.k.btn("remove").Click()
		e.until("the dialog that asks", 5*time.Second, func() bool { return len(e.a.overlays) > before })
		shot("plugins-remove-" + mode)
		e.a.dismissTop()
		if e.settle(50 * time.Millisecond); !sl.Installed("quickJoin") {
			t.Fatal("quickJoin was removed without an answer")
		}

		// the old Plugin settings tab opens Advanced
		pm.selectTab(pluginSettingsTabID)
		e.settle(50 * time.Millisecond)
		if pm.section != pluginsTabID || pp.taut.screen != "advanced" {
			t.Errorf("Plugin settings opened %q / %q, want Plugins > Advanced", pm.section, pp.taut.screen)
		}
		if conf := tt.Config().Path(); filepath.Dir(conf) != home {
			t.Errorf("plugins.json is %q, not in the test home", conf)
		}
		shot("plugins-advanced-" + mode)
		pp.openScreen("about")
		shot("plugins-about-" + mode)
		pp.showList()
		pm.selectTab(themesTabID)
		shot("themes-" + mode)
		e.a.opts.CheckUpdate = func(context.Context) (UpdateInfo, bool, error) { return UpdateInfo{}, false, nil }
		pm.selectTab(clackTabID)
		shot("clack-" + mode)
		e.a.opts.CheckUpdate = nil
		for e.a.dismissTop() {
		}
		pm = nil
	}
}

func pointerMove(p image.Point) pointer.Event {
	return pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(p.X), float32(p.Y))}
}

// jsStr is s as a JS string literal.
func jsStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
