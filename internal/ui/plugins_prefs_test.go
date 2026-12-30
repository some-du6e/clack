package ui

import (
	"fmt"
	"image"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/pluginbench"
	"github.com/some-du6e/clack/internal/pluginlib"
	"github.com/some-du6e/clack/internal/slick"
	"github.com/some-du6e/clack/internal/taut"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// libraryIndexCategories are the (system, category) pairs the published
// plugin library's index.json uses (checked 2026-11-08); new ones must be
// mapped in pluginCategoryKeys.
var libraryIndexCategories = map[string][]string{
	pluginlib.Taut:  {"app", "fun", "messageBox", "messages", "people", "privacy"},
	pluginlib.Slick: {"app", "appearance", "channels", "composer", "hackclub", "messages", "other", "people", "privacy", "sounds"},
}

func TestPluginsPrefs(t *testing.T) {
	t.Run("PluginCategories", testPluginCategories)
	t.Run("PluginList", testPluginList)
	t.Run("PluginPairing", testPluginPairing)
	t.Run("PluginNav", testPluginNav)
	t.Run("RowPointer", testRowPointer)
	t.Run("ConfigEditor", testConfigEditor)
	t.Run("PluginKind", testPluginKind)
}

// One taxonomy for both systems, six groups: every key either system or
// the library uses is mapped, no two groups mean the same thing, and what
// is for fun is under Fun whatever its own category says.
func testPluginCategories(t *testing.T) {
	var labels []string
	keys := map[string]bool{}
	for _, c := range append(slices.Clone(pluginCategories), limitedCategory) {
		if keys[c.Key] {
			t.Errorf("category %q is listed twice", c.Key)
		}
		keys[c.Key] = true
		if !icons.Has(icons.Slack(c.Icon)) {
			t.Errorf("category %q: icon %q isn't registered", c.Key, c.Icon)
		}
		labels = append(labels, c.Label)
	}
	if got := strings.Join(labels, ", "); got != "Messages, Composer, People & channels, Huddles & sounds, App & privacy, Fun, Limited compatibility" {
		t.Errorf("cards %q", got)
	}
	known := map[string][]string{}
	for _, c := range taut.Categories {
		known[pluginlib.Taut] = append(known[pluginlib.Taut], c.Key)
	}
	for _, c := range slick.Categories {
		known[pluginlib.Slick] = append(known[pluginlib.Slick], c.Key)
	}
	for sys, ks := range libraryIndexCategories {
		known[sys] = append(known[sys], ks...)
	}
	for sys, ks := range known {
		for _, k := range ks {
			if shared, ok := pluginCategoryKeys[sys][k]; !ok || !keys[shared] {
				t.Errorf("%s category %q maps to %q (mapped %v)", sys, k, shared, ok)
			}
		}
	}
	for _, c := range []struct{ sys, id, key, label string }{
		{pluginlib.Taut, "X", "messageBox", "Composer"}, {pluginlib.Slick, "X", "composer", "Composer"},
		{pluginlib.Slick, "X", "channels", "People & channels"}, {pluginlib.Slick, "X", "other", "People & channels"},
		{pluginlib.Slick, "X", "privacy", "App & privacy"}, {pluginlib.Slick, "X", "appearance", "App & privacy"}, {pluginlib.Slick, "X", "hackclub", "App & privacy"},
		{pluginlib.Slick, "X", "", "App & privacy"}, {pluginlib.Taut, "X", "nonsense", "App & privacy"},
		{pluginlib.Slick, "oneko", "appearance", "Fun"}, {pluginlib.Taut, "HaikuWarning", "messageBox", "Fun"},
	} {
		if got := sharedCategory(c.sys, c.id, c.key).Label; got != c.label {
			t.Errorf("%s/%s %q: %q, want %q", c.sys, c.id, c.key, got, c.label)
		}
	}
}

// testLibrary is a library page over ix with both systems running;
// installed holds libKeys.
func testLibrary(t *testing.T, ix *pluginlib.Index, installed map[string]bool) *libraryPage {
	t.Helper()
	a, _ := ttApp(t, t.TempDir())
	v := newLibraryPage(a)
	v.bench = &pluginbench.Data{} // how they work in Clack, then Slick's
	v.hosts = func(sys string) (libraryHost, bool) {
		return libraryHost{installed: func(id string) (string, string) {
			if installed[sys+"/"+id] {
				return "x", ""
			}
			return "", ""
		}}, true
	}
	v.setIndex(ix)
	return v
}

func testEntry(sys, id, name, desc, cat string) pluginlib.Entry {
	return pluginlib.Entry{System: sys, ID: id, Name: name, Description: desc, Category: cat, File: pluginlib.File{SHA256: "x"}}
}

// The list is every plugin of both systems once, installed or not: filed
// under the version Install puts in, so installing the other one doesn't
// move the row; those that don't fully work in Clack, or that their own
// project turned off, together at the end.
func testPluginList(t *testing.T) {
	off := testEntry(pluginlib.Taut, "OffExample", "Off Example", "Turned off by its project", "people")
	off.UpstreamDisabled, off.HackClubOnly = true, true
	ix := &pluginlib.Index{Schema: 1, Plugins: []pluginlib.Entry{
		testEntry(pluginlib.Taut, "ClearURLs", "Clear URLs", "Removes trackers from links", "messageBox"),
		testEntry(pluginlib.Slick, "ClearURLs", "ClearURLs", "Strips junk from links", "privacy"),
		testEntry(pluginlib.Slick, "Zebra", "Zebra", "Stripes", "composer"),
		testEntry(pluginlib.Slick, "BetterHuddles", "Better Huddles", "Huddles, better", "sounds"), // doesn't work in Clack
		testEntry(pluginlib.Slick, "CustomSounds", "Custom Sounds", "Your own sounds", "sounds"),   // partly works
		testEntry(pluginlib.Taut, "Oneko", "Oneko", "A cat that follows your cursor", "fun"),
		off,
	}}
	installed := map[string]bool{"taut/ClearURLs": true}
	v := testLibrary(t, ix, installed)
	ts := &taut.Settings{Categories: []taut.SettingsCategory{{Plugins: []taut.PluginInfo{
		{ID: "ClearURLs", Name: "Clear URLs", Category: "messageBox", Enabled: true, Running: true},
		{ID: "OwnExample", Name: "Own Example", Description: "Hide *typing*", Category: "messageBox", Enabled: true, Error: "boom",
			Authors: []taut.Author{{Name: "Jeremy", SlackID: "U06UYA5GMB5"}, {Name: "Second Person"}}, Options: []taut.OptionState{{}}},
	}}}}
	ss := &slick.Settings{Plugins: []slick.PluginInfo{{ID: "loose", Name: "Loose", WorkspaceAllowed: true, Authors: "<@U080A3QP42C>"}}}
	list := func() []*pluginItem { return v.pluginItems(ts, ss, true, creditResolver{hc: true}) }
	shape := func(cards []pluginCard) string {
		var out []string
		for _, c := range cards {
			var names []string
			for _, it := range c.rows {
				names = append(names, it.title)
			}
			out = append(out, c.cat.Label+": "+strings.Join(names, ", "))
		}
		return strings.Join(out, " | ")
	}
	items := list()
	const all = "Composer: Own Example, Zebra | App & privacy: Clear URLs, Loose | Fun: Oneko | Limited compatibility: Custom Sounds, Better Huddles, Off Example"
	if got := shape(pluginCards(items, "all", nil)); got != all {
		t.Errorf("cards\n got %s\nwant %s", got, all)
	}
	by := map[string]*pluginItem{}
	for _, it := range items {
		by[it.act.ID] = it
	}
	if it := by["ClearURLs"]; it.act.System != pluginlib.Taut || it.home.System != pluginlib.Slick || !it.on || it.key != "slick/ClearURLs" {
		t.Errorf("Clear URLs, Taut's installed: %+v", it)
	}
	if it := by["OwnExample"]; it.problem != "boom" || !it.options || it.desc != "Hide typing" || it.credit != "by Jeremy +1" {
		t.Errorf("an installed plugin the library hasn't got: %+v", it)
	}
	if it := by["loose"]; it.on || it.options || it.credit != "by Rowan" {
		t.Errorf("Loose: %+v", it)
	}
	if it := by["OffExample"]; !it.blocked() || !it.hackClub || it.limit.Line != "Disabled upstream — currently broken" {
		t.Errorf("a plugin off upstream: %+v", it)
	}
	if it := by["CustomSounds"]; it.blocked() || !it.limited() {
		t.Errorf("a plugin that partly works: %+v", it)
	}
	// A paired plugin only shows the Hack Club badge when the active version is Hack Club-only.
	tautHC := testEntry(pluginlib.Taut, "BringBackSlackbot", "Bring Back Slackbot", "Taut version", "messages")
	tautHC.HackClubOnly = true
	slickAny := testEntry(pluginlib.Slick, "CustomSlackbot", "Custom Slackbot", "Slick version", "messages")
	pairLib := testLibrary(t, &pluginlib.Index{Schema: 1, Plugins: []pluginlib.Entry{tautHC, slickAny}}, nil)
	pairItems := pairLib.pluginItems(&taut.Settings{}, &slick.Settings{}, true, creditResolver{hc: true})
	if len(pairItems) != 1 || pairItems[0].act.ID != "CustomSlackbot" || pairItems[0].hackClub {
		t.Errorf("Slick CustomSlackbot inherited HackClubOnly from Taut BringBackSlackbot: %+v", pairItems)
	}
	tautInstLib := testLibrary(t, &pluginlib.Index{Schema: 1, Plugins: []pluginlib.Entry{tautHC, slickAny}}, map[string]bool{"taut/BringBackSlackbot": true})
	tautPairItems := tautInstLib.pluginItems(&taut.Settings{Categories: []taut.SettingsCategory{{Plugins: []taut.PluginInfo{{ID: "BringBackSlackbot", Name: "Bring Back Slackbot", Enabled: true, HackClubOnly: true}}}}}, &slick.Settings{}, true, creditResolver{hc: true})
	if len(tautPairItems) != 1 || tautPairItems[0].act.ID != "BringBackSlackbot" || !tautPairItems[0].hackClub {
		t.Errorf("Taut BringBackSlackbot lost HackClubOnly when active: %+v", tautPairItems)
	}

	// the chips and their counts
	var chips []string
	for _, f := range pluginFilters(items) {
		chips = append(chips, fmt.Sprint(f.Label, " ", f.Count))
	}
	if got := strings.Join(chips, ", "); got != "All 8, Enabled 2, Installed 3, Limited 3" {
		t.Errorf("chips %q", got)
	}
	for _, c := range []struct{ filter, words, want string }{
		{"enabled", "", "Composer: Own Example | App & privacy: Clear URLs"},
		{"installed", "", "Composer: Own Example | App & privacy: Clear URLs, Loose"},
		{"limited", "", "Limited compatibility: Custom Sounds, Better Huddles, Off Example"},
		{"all", "clearurls", "App & privacy: Clear URLs"},
		{"all", "strips", "App & privacy: Clear URLs"}, // the other version's words
		{"all", "typing", "Composer: Own Example"},
		{"all", "slick", ""},    // a system isn't a match
		{"all", "composer", ""}, // nor a category
	} {
		if got := shape(pluginCards(items, c.filter, strings.Fields(c.words))); got != c.want {
			t.Errorf("%s %q: %q, want %q", c.filter, c.words, got, c.want)
		}
	}

	// installing the other version, or removing both, leaves the row where
	// it is and its key alone
	for _, in := range []map[string]bool{{}, {"slick/ClearURLs": true}, {"taut/ClearURLs": true, "slick/ClearURLs": true}} {
		clear(installed)
		for k := range in {
			installed[k] = true
		}
		v.states = nil
		var at *pluginItem
		for _, c := range pluginCards(list(), "all", nil) {
			for _, it := range c.rows {
				if it.key == "slick/ClearURLs" && c.cat.Key == "app" {
					at = it
				}
			}
		}
		if at == nil || len(at.inst) != len(in) {
			t.Errorf("with %v installed, Clear URLs moved: %+v", in, at)
		}
	}

	// an update: its chip, and the row's
	ix2 := *ix
	ix2.Plugins = slices.Clone(ix.Plugins)
	ix2.Plugins[0].SHA256 = "newer"
	clear(installed)
	installed["taut/ClearURLs"] = true
	v.setIndex(&ix2)
	if fs := pluginFilters(list()); len(fs) != 5 || fs[4].ID != "updates" || fs[4].Count != 1 {
		t.Errorf("chips with an update: %+v", fs)
	}
	// anywhere but the Hack Club Slack, Taut's Hack Club plugins aren't listed
	for _, it := range v.pluginItems(ts, ss, false, creditResolver{}) {
		if it.act.ID == "OffExample" {
			t.Error("a Hack Club-only plugin is offered outside the Hack Club Slack")
		}
	}
	// and with nothing running, no library: nothing
	if n := len(newLibraryPage(v.a).pluginItems(nil, nil, true, creditResolver{})); n != 0 {
		t.Errorf("%d rows of nothing", n)
	}
}

// After Slack's tabs: a divider, then Clack's own tabs (Preferences >
// Clack, Plugins, Themes while Slick runs), then the plugins' own tabs. The
// old ids land on their new homes: the list, a plugin's page, or
// Plugins > Advanced for Plugin settings.
func testPluginNav(t *testing.T) {
	a, _ := ttApp(t, t.TempDir())
	a.data.startTaut(a)
	t.Cleanup(func() { a.data.stopTaut() })
	pm := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	defer pm.close()
	nav := func() string {
		var ids []string
		for i, it := range pm.extraNav() {
			if it.divider != (i == 0) { // Clack starts Clack's group (Karim 2026-11-13)
				t.Errorf("tab %s divider %v", it.id, it.divider)
			}
			if !icons.Has(it.icon) {
				t.Errorf("tab %s: icon %q isn't registered", it.id, it.icon)
			}
			ids = append(ids, it.id)
		}
		return strings.Join(ids, " ")
	}
	want := "clack plugins slick_themes"
	if a.Slick() == nil {
		want = "clack plugins"
	}
	if got := nav(); got != want {
		t.Errorf("tabs %q, want %q", got, want)
	}
	a.tautTabs = []taut.PreferencesTab{{ID: "myplugin", Label: "My plugin"}}
	if got := nav(); got != want+" myplugin" {
		t.Errorf("with a plugin tab: %q", got)
	}
	a.tautTabs = nil
	for _, c := range []struct{ target, section, screen, open string }{
		{"library", pluginsTabID, "main", ""},
		{"slick_install", pluginsTabID, "main", ""},
		{"taut", pluginsTabID, "main", ""},
		{"slick_plugins", pluginsTabID, "main", ""},
		{"taut:Example", pluginsTabID, "main", "taut/Example"},
		{"slick_plugins:Example", pluginsTabID, "main", "slick/Example"},
		{pluginSettingsTabID, pluginsTabID, "advanced", ""},
		{"slick", pluginsTabID, "advanced", ""},
		{"slick_themes", themesTabID, "", ""},
		{"themes", "appearance", "", ""},
		{"notifications", "notifications", "", ""},
	} {
		pm.selectTab(c.target)
		pp := pm.pluginsPage()
		open := ""
		if pp.open.id != "" {
			open = pp.open.system + "/" + pp.open.id
		}
		if pm.section != c.section || c.screen != "" && (pp.taut.screen != c.screen || open != c.open) {
			t.Errorf("%s: section %q screen %q plugin %q, want %q %q %q", c.target, pm.section, pp.taut.screen, open, c.section, c.screen, c.open)
		}
	}
	if !pm.ownSection(pluginsTabID) || pm.ownSection(pluginSettingsTabID) || pm.ownSection("library") {
		t.Error("ownSection")
	}
}

// The install box tells Slick's files from Taut's.
func testPluginKind(t *testing.T) {
	if pluginKind([]byte(libSlickPlugin)) != pluginlib.Slick || pluginKind([]byte(libSlickMain)) != pluginlib.Slick {
		t.Error("a Slick file isn't Slick's")
	}
	if pluginKind(libTestPlugin("x")) != pluginlib.Taut {
		t.Error("a Taut file isn't Taut's")
	}
}

// Advanced's plugins.json box is the file both systems share: it follows
// the file until it's edited, keeps an edit when the file changes under it
// and says so, saves only what it can, and applies it to both.
func testConfigEditor(t *testing.T) {
	home := t.TempDir()
	a, _ := ttApp(t, home)
	a.data.startTaut(a)
	t.Cleanup(func() { a.data.stopTaut() })
	tt, sl := a.Taut(), a.Slick()
	if tt == nil || sl == nil {
		t.Fatal("taut or slick didn't start")
	}
	if _, err := tt.Import(t.Context(), synthTaut("ExampleTaut", "Example Taut", "", "app", false), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := sl.Import(t.Context(), synthSlick("ExampleSlick", "Example Slick", "", "app")); err != nil {
		t.Fatal(err)
	}
	pm := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	t.Cleanup(pm.close)
	pm.selectTab(pluginSettingsTabID)
	tp := pm.taut
	r := &ttRenderer{t: t, a: a, sz: image.Pt(800, 900)}
	draw := func() string {
		var b strings.Builder
		theme.DrawHook = func(s string) { b.WriteString(s + "\n") }
		defer func() { theme.DrawHook = nil }()
		r.frame(func(gtx layout.Context) { pm.layout(gtx) })
		return b.String()
	}
	save := func() string {
		t.Helper()
		tp.saveConfig()
		waitFor(t, a, "the save", func() bool { return tp.busy == "" })
		return draw()
	}
	conf := tt.Config()
	if conf.Path() != filepath.Join(home, "plugins.json") || conf != sl.Config() {
		t.Fatalf("the systems don't share %s", conf.Path())
	}
	for _, not := range []string{"Installation", "Run Slick plugins", "config.json", "directory"} {
		if text := draw(); strings.Contains(text, not) {
			t.Errorf("Advanced still says %q:\n%s", not, text)
		}
	}

	// follows the file
	if err := tt.SetEnabled(t.Context(), "ExampleTaut", true); err != nil {
		t.Fatal(err)
	}
	draw()
	if got := tp.cfg.ed.Text(); got != conf.Text() || !strings.Contains(got, `"taut/ExampleTaut"`) || tp.cfg.dirty() {
		t.Fatalf("the box has %q", got)
	}
	// a bad edit says why and stays; nothing is written
	was := conf.Text()
	for text, why := range map[string]string{
		`{"plugins":{"ExampleTaut":{}}}`:   `Not saved: plugin key "ExampleTaut" must include a platform prefix (e.g. taut/ExampleTaut)`,
		`{"plugins":{"slick/Nowhere":{}}}`: `Not saved: unknown plugin "slick/Nowhere"`,
		`{"plugins":`:                      "Not saved: unexpected end",
	} {
		tp.cfg.ed.SetText(text)
		if got := save(); !strings.Contains(got, why) || tp.cfg.ed.Text() != text || conf.Text() != was {
			t.Errorf("saving %s: want %q with the edit kept, the box has %q:\n%s", text, why, tp.cfg.ed.Text(), got)
		}
	}
	// a switch flipped elsewhere while there's an edit
	const edit = `{"plugins":{"taut/ExampleTaut":{"enabled":false},"slick/ExampleSlick":{"enabled":true}}}`
	tp.cfg.ed.SetText(edit)
	if strings.Contains(draw(), "Changed elsewhere") {
		t.Error("says the file changed when it didn't")
	}
	if err := sl.SetEnabled(t.Context(), "ExampleSlick", false); err != nil {
		t.Fatal(err)
	}
	if got := draw(); !strings.Contains(got, "Changed elsewhere — Discard to reload or Save to overwrite.") || tp.cfg.ed.Text() != edit {
		t.Errorf("a change under an edit: the box has %q:\n%s", tp.cfg.ed.Text(), got)
	}
	// saved: applied to both systems, the box on the file again
	got := save()
	if strings.Contains(got, "Not saved") || strings.Contains(got, "Changed elsewhere") || tp.cfg.dirty() || tp.cfg.ed.Text() != conf.Text() {
		t.Errorf("after Save (%q):\n%s", tp.cfg.ed.Text(), got)
	}
	if len(tt.Running()) != 0 || strings.Join(sl.Running(), "") != "ExampleSlick" {
		t.Errorf("after Save: Taut runs %v, Slick %v; want ExampleSlick alone", tt.Running(), sl.Running())
	}
	// Show file reveals the file itself, written if need be
	shown := make(chan string, 1)
	old := revealFile
	revealFile = func(p string) error { shown <- p; return nil }
	t.Cleanup(func() { revealFile = old })
	tp.btn("cfg.show").Click()
	draw()
	select {
	case p := <-shown:
		if p != conf.Path() {
			t.Errorf("Show file shows %q", p)
		}
	case <-time.After(10 * time.Second):
		t.Error("Show file did nothing")
	}
}

// The JSON boxes are in a monospaced face, whatever fonts there are: with
// Lato an i and an M would take different widths.
func TestPluginsPrefsMonospace(t *testing.T) {
	a, _ := ttApp(t, t.TempDir())
	p := newTautPage(a)
	width := func(s string) int {
		e := new(widget.Editor)
		e.SetText(s)
		gtx := ttContext(new(op.Ops), image.Pt(600, 200))
		p.input(gtx, e, 600, 200, "", true)
		rs := e.Regions(0, len(s), nil)
		if len(rs) != 1 {
			t.Fatalf("%q is on %d lines", s, len(rs))
		}
		return rs[0].Bounds.Dx()
	}
	if i, m := width("iiiiiiiiii"), width("MMMMMMMMMM"); i != m || i == 0 {
		t.Errorf("ten i's are %d px, ten M's %d", i, m)
	}
}

// A row under a real pointer: its switch flips the plugin without opening
// it, a click anywhere else opens its page, and the Hack Club logo says
// what it is in the frame the pointer reaches it.
func testRowPointer(t *testing.T) {
	const w = 515
	e := testEntry(pluginlib.Slick, "clubExample", "Club Example", "A synthetic plugin", "app")
	e.HackClubOnly = true
	v := testLibrary(t, &pluginlib.Index{Schema: 1, Plugins: []pluginlib.Entry{e}}, nil)
	pp := newPluginsPage(v.a, newTautPage(v.a))
	t.Cleanup(pp.close)
	pp.lib = v
	it := pp.item(pluginlib.Slick, "clubExample")
	if it == nil {
		t.Fatal("no row")
	}
	var r input.Router
	ops := new(op.Ops)
	h, tip := 0, false
	theme.DrawHook = func(s string) { tip = tip || s == "Hack Club only" }
	t.Cleanup(func() { theme.DrawHook = nil })
	frame := func() {
		ops.Reset()
		tip = false
		gtx := layout.Context{Ops: ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(w, 400)}, Source: r.Source()}
		h = pp.row(gtx, w, it).Size.Y
		r.Frame(ops)
	}
	move := func(x, y int) {
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(x), float32(y))})
		frame()
	}
	click := func(x, y int) {
		at := f32.Pt(float32(x), float32(y))
		move(x, y)
		r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at})
		frame()
		frame()
	}
	frame()
	// the right side is the 28dp switch, 8dp, the 14dp caret, 12dp in
	click(w-12-14-8-14, h/2)
	if pp.open.id != "" || !v.busy["slick/clubExample"] {
		t.Errorf("the switch opened %q, installing %v", pp.open.id, v.busy)
	}
	click(40, h/2)
	if pp.open.id != "clubExample" {
		t.Errorf("a click on the row opened %q", pp.open.id)
	}
	name := v.a.th.Measure(layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}, 15, theme.Bold, "Club Example")
	if move(40, h/2); tip {
		t.Error("the tooltip shows off the logo")
	}
	if move(16+name+6+7, 12+11); !tip {
		t.Error("no tooltip on the logo in the frame the pointer reached it")
	}
}

// Paired Taut and Slick plugins collapse to one row across library, offline,
// and mixed local+library setups, and per-variant metadata (HackClubOnly,
// UpstreamDisabled, compatibility status, authors, descriptions) never leaks
// across variants.
func testPluginPairing(t *testing.T) {
	// 1. Every explicit pair in pluginlib.Pairs() collapses to one row even
	// when display names differ or are empty, and same-ID plugins across
	// systems collapse even if display names diverge.
	var entries []pluginlib.Entry
	for i, p := range pluginlib.Pairs() {
		entries = append(entries,
			testEntry(pluginlib.Taut, p.Taut, fmt.Sprintf("Taut Name %d", i), "Synthetic taut desc", "app"),
			testEntry(pluginlib.Slick, p.Slick, fmt.Sprintf("Slick Name %d", i), "Synthetic slick desc", "app"),
		)
	}
	entries = append(entries,
		testEntry(pluginlib.Taut, "SynthSameID", "Alpha Display", "Synthetic taut desc", "messages"),
		testEntry(pluginlib.Slick, "synthsameid", "Beta Display", "Synthetic slick desc", "messages"),
	)
	groups := libraryGroups(entries)
	wantGroups := len(pluginlib.Pairs()) + 1
	if len(groups) != wantGroups {
		t.Fatalf("libraryGroups produced %d rows, want %d (no duplicates)", len(groups), wantGroups)
	}
	for _, g := range groups {
		if len(g.Entries) != 2 {
			t.Errorf("expected paired row with 2 entries, got %+v", g.Entries)
		}
	}

	// 2. Offline / no-index installed plugins still pair with no duplicate rows.
	offlineLib := testLibrary(t, nil, nil)
	tsOffline := &taut.Settings{Categories: []taut.SettingsCategory{{Plugins: []taut.PluginInfo{
		{ID: "BringBackSlackbot", Name: "Bring Back Slackbot", Description: "Synthetic taut desc", Category: "messages", Enabled: false, HackClubOnly: true},
		{ID: "ClickToLoad", Name: "Click to Load", Description: "Synthetic taut desc", Category: "messages", Enabled: true},
	}}}}
	ssOffline := &slick.Settings{Plugins: []slick.PluginInfo{
		{ID: "CustomSlackbot", Name: "Custom Slackbot", Description: "Synthetic slick desc", Category: "messages", Enabled: true},
		{ID: "Click2Load", Name: "Click2Load", Description: "Synthetic slick desc", Category: "messages", Enabled: false},
	}}
	offlineItems := offlineLib.pluginItems(tsOffline, ssOffline, true, creditResolver{hc: true})
	if len(offlineItems) != 2 {
		t.Fatalf("offline installed pairs produced %d rows, want 2: %+v", len(offlineItems), offlineItems)
	}
	for _, it := range offlineItems {
		if len(it.group.Entries) != 2 || len(it.inst) != 2 {
			t.Errorf("offline pair %s did not merge both installed variants: entries=%d inst=%d", it.act.ID, len(it.group.Entries), len(it.inst))
		}
	}

	// 3. One variant in the library + paired variant installed locally merges
	// into one row without creating a duplicate or false update.
	partialIX := &pluginlib.Index{Schema: 1, Plugins: []pluginlib.Entry{
		testEntry(pluginlib.Taut, "NoTrack", "No Tracking", "Synthetic taut desc", "privacy"),
	}}
	partialLib := testLibrary(t, partialIX, nil)
	ssPartial := &slick.Settings{Plugins: []slick.PluginInfo{
		{ID: "NoTrack", Name: "No Track", Description: "Synthetic slick desc", Category: "privacy", Enabled: true},
	}}
	partialItems := partialLib.pluginItems(&taut.Settings{}, ssPartial, true, creditResolver{hc: true})
	if len(partialItems) != 1 || len(partialItems[0].group.Entries) != 2 || len(partialItems[0].inst) != 1 || len(partialItems[0].updates) != 0 || partialItems[0].act.System != pluginlib.Slick {
		t.Errorf("mixed library + local pair: %+v", partialItems)
	}

	// 4. UpstreamDisabled never leaks from an inactive variant to a working one,
	// and installPick prefers the working variant over an upstream-disabled one.
	tautOff := testEntry(pluginlib.Taut, "NoTrack", "No Tracking", "Synthetic taut desc", "privacy")
	tautOff.UpstreamDisabled = true
	tautOff.Authors = []pluginlib.Author{{Name: "Author Alpha"}}
	slickOK := testEntry(pluginlib.Slick, "NoTrack", "No Track", "", "privacy")
	offLib := testLibrary(t, &pluginlib.Index{Schema: 1, Plugins: []pluginlib.Entry{tautOff, slickOK}}, nil)
	offItems := offLib.pluginItems(&taut.Settings{}, &slick.Settings{}, true, creditResolver{hc: true})
	if len(offItems) != 1 {
		t.Fatalf("expected 1 row, got %d", len(offItems))
	}
	it := offItems[0]
	if it.home.System != pluginlib.Slick || it.act.System != pluginlib.Slick {
		t.Errorf("installPick chose upstream-disabled variant: home=%s act=%s", it.home.System, it.act.System)
	}
	if it.offUpstream || it.limited() || it.blocked() {
		t.Errorf("Slick variant inherited UpstreamDisabled from Taut: off=%v limit=%+v blocked=%v", it.offUpstream, it.limit, it.blocked())
	}
	// 5. Authors and descriptions never leak from the inactive variant.
	if it.credit != "" {
		t.Errorf("Slick variant without authors inherited credit %q from Taut", it.credit)
	}
	if it.desc != "" {
		t.Errorf("Slick variant without description inherited %q from Taut", it.desc)
	}

	// 6. Active variant's compatibility status is shown instead of home's.
	tautCTL := testEntry(pluginlib.Taut, "ClickToLoad", "Click to Load", "Synthetic taut desc", "messages")
	slickCTL := testEntry(pluginlib.Slick, "Click2Load", "Click to Load", "Synthetic slick desc", "messages")
	ctlLib := testLibrary(t, &pluginlib.Index{Schema: 1, Plugins: []pluginlib.Entry{tautCTL, slickCTL}}, map[string]bool{"slick/Click2Load": true})
	ctlItems := ctlLib.pluginItems(&taut.Settings{}, &slick.Settings{Plugins: []slick.PluginInfo{
		{ID: "Click2Load", Name: "Click to Load", Description: "Synthetic slick desc", Enabled: true},
	}}, true, creditResolver{hc: true})
	if len(ctlItems) != 1 || ctlItems[0].home.ID != "ClickToLoad" || ctlItems[0].act.ID != "Click2Load" {
		t.Fatalf("unexpected Click2Load active state: %+v", ctlItems)
	}
	if ctlItems[0].limit != pluginlib.CompatOf(pluginlib.Slick, "Click2Load") {
		t.Errorf("Click2Load row inherited home's compat %+v, want %+v", ctlItems[0].limit, pluginlib.CompatOf(pluginlib.Slick, "Click2Load"))
	}

	// 7. Installed Slick workspace restriction sets hackClub on that variant
	// only, and non-Hack-Club workspaces exclude installed HackClubOnly Taut plugins.
	tautOpen := testEntry(pluginlib.Taut, "AdminBackend", "Admin Backend", "Synthetic taut desc", "people")
	tautOpen.HackClubOnly = true
	slickHC := testEntry(pluginlib.Slick, "AdminBackend", "Admin Backend", "Synthetic slick desc", "hackclub")
	hcLib := testLibrary(t, &pluginlib.Index{Schema: 1, Plugins: []pluginlib.Entry{tautOpen, slickHC}}, map[string]bool{"slick/AdminBackend": true})
	var hcTeam string
	for id := range taut.HackClubIDs {
		hcTeam = id
		break
	}
	ssHC := &slick.Settings{Plugins: []slick.PluginInfo{{ID: "AdminBackend", Name: "Admin Backend", Enabled: true, Workspaces: []string{hcTeam}}}}
	hcItems := hcLib.pluginItems(&taut.Settings{}, ssHC, true, creditResolver{hc: true})
	if len(hcItems) != 1 || hcItems[0].act.System != pluginlib.Slick || !hcItems[0].hackClub {
		t.Errorf("installed Hack Club-only Slick variant missed hackClub badge: %+v", hcItems)
	}
	nonHCItems := hcLib.pluginItems(&taut.Settings{Categories: []taut.SettingsCategory{{Plugins: []taut.PluginInfo{
		{ID: "AdminBackend", Name: "Admin Backend", Enabled: true, HackClubOnly: true},
	}}}}, &slick.Settings{}, false, creditResolver{hc: false})
	if len(nonHCItems) != 1 || len(nonHCItems[0].group.Entries) != 1 || nonHCItems[0].group.Entries[0].System != pluginlib.Slick {
		t.Errorf("non-Hack-Club workspace leaked HackClubOnly Taut plugin: %+v", nonHCItems)
	}
}
