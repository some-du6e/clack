package ui

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"github.com/some-du6e/clack/internal/pluginbench"
	"github.com/some-du6e/clack/internal/pluginimport"
	"github.com/some-du6e/clack/internal/pluginlib"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/taut"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// publishedLibrary serves the plugins release's index.json as published
// (testdata/plugin-library-index.json: generated 2026-11-16, taut 6fe5123,
// slick b582605), every entry's metadata as the Library has it, with
// synthetic bundles in place of the ones a test installs (bundles:
// system/id → renderer and, for Slick, its privileged half). Nothing
// third-party runs and nothing is fetched from outside.
func publishedLibrary(t *testing.T, l *libServer, bundles map[string][2][]byte) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "plugin-library-index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ix pluginlib.Index
	if err := json.Unmarshal(b, &ix); err != nil {
		t.Fatal(err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range ix.Plugins {
		e := &ix.Plugins[i]
		code, ok := bundles[libKey(*e)]
		if !ok {
			continue
		}
		e.File = pluginlib.File{File: "synth-" + e.System + "-" + e.ID + ".js", SHA256: pluginlib.Hash(code[0]), Size: int64(len(code[0]))}
		l.files[e.File.File] = code[0]
		e.Main = nil
		if code[1] != nil {
			e.Main = &pluginlib.File{File: "synth-" + e.System + "-" + e.ID + ".main.js", SHA256: pluginlib.Hash(code[1]), Size: int64(len(code[1]))}
			l.files[e.Main.File] = code[1]
		}
	}
	out, err := json.Marshal(ix)
	if err != nil {
		t.Fatal(err)
	}
	l.files["index.json"] = out
}

// The published library's 96 entries (testdata) through Preferences >
// Plugins' real Layout: a plugin both systems ship is one row, whatever its
// names (docs/PLUGINS.md's pair table). Its switch installs the better
// version (installPick), its page has both and says which Clack
// recommends, and switching keeps the other one's settings. Search finds
// the row under either version's name.
func TestLibraryOneRowPerPlugin(t *testing.T) {
	tautCode := synthTaut("NoTrack", "No Tracking", "Blocks Slack's built-in tracking and analytics requests", "privacy", false)
	slickCode := synthSlick("NoTrack", "No Track", "Disable Slack's built-in tracking and telemetry", "privacy")
	slickMain := []byte(`// slick-main {"id":"NoTrack"}
(globalThis.__slickMainPlugins ??= []).push((require) => {
return { id: "NoTrack", capabilities: [] };
});
`)
	ls := newLibServer(t)
	publishedLibrary(t, ls, map[string][2][]byte{
		pluginlib.Taut + "/NoTrack":  {tautCode, nil},
		pluginlib.Slick + "/NoTrack": {slickCode, slickMain},
	})
	a, _ := ttApp(t, t.TempDir())
	a.data.startTaut(a)
	t.Cleanup(func() { a.data.stopTaut() })
	tt, sl := a.Taut(), a.Slick()
	if tt == nil || sl == nil {
		t.Fatal("taut or slick didn't start")
	}
	pm := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	pm.selectTab(pluginsTabID)
	defer pm.close()
	r := &ttRenderer{t: t, a: a, sz: image.Pt(800, 1400)}
	dialog := func(gtx layout.Context) { pm.layout(gtx) }
	// the whole list at once: every row laid out, as scrolling would
	tall := func(gtx layout.Context) {
		gtx.Constraints = layout.Exact(image.Pt(600, 40000))
		pm.plugins.layout(gtx)
	}
	r.frame(dialog)
	pp := pm.plugins
	lp := pp.lib
	wait := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(30 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s (status %v, load error %q)", what, lp.status, lp.loadErr)
			}
			r.frame(dialog)
		}
	}
	wait("the index", func() bool { return lp.ix != nil && !lp.loading })
	drawn := func() map[string]bool { // each string a frame of the whole page draws
		var mu sync.Mutex
		got := map[string]bool{}
		prev := theme.DrawHook
		theme.DrawHook = func(s string) { mu.Lock(); got[s] = true; mu.Unlock() }
		r.frame(tall)
		theme.DrawHook = prev
		return got
	}
	desc := func(g libGroup) string {
		var s []string
		for _, e := range g.Entries {
			s = append(s, libKey(e)+" "+e.Name)
		}
		return "[" + strings.Join(s, ", ") + "]"
	}
	rowOf := func(sys, id string) libGroup {
		t.Helper()
		for _, g := range lp.allGroups() {
			for _, e := range g.Entries {
				if e.System == sys && e.ID == id {
					return g
				}
			}
		}
		t.Fatalf("no library row has %s/%s", sys, id)
		return libGroup{}
	}

	// one row per plugin: the pairs read from the sources, and the bench's
	// (Click to Load's ids differ); related plugins that aren't one keep
	// their rows
	for _, p := range []struct{ taut, slick string }{
		{"NoTrack", "NoTrack"}, {"AnonymizeFilenames", "AnonymiseFileNames"}, {"PrivateChannel", "PrivateChannelMapper"},
		{"RealMarkdown", "NotShitMarkdown"}, {"IdvStatus", "HcaStatus"}, {"BringBackSlackbot", "CustomSlackbot"},
		{"ClearURLs", "ClearURLs"}, {"ClickToLoad", "Click2Load"},
	} {
		if g, h := rowOf(pluginlib.Taut, p.taut), rowOf(pluginlib.Slick, p.slick); len(g.Entries) != 2 || libKey(g.first()) != libKey(h.first()) {
			t.Errorf("Taut's %s and Slick's %s: row %s and row %s, want one row with both", p.taut, p.slick, desc(g), desc(h))
		}
	}
	for _, k := range []string{"taut/NativeAtChannel", "slick/bChannel", "taut/FasterSlack", "slick/Snappy", "taut/HuddleActivity", "slick/HuddleMuteDetector"} {
		sys, id, _ := strings.Cut(k, "/")
		if g := rowOf(sys, id); len(g.Entries) != 1 {
			t.Errorf("%s shares a row: %s", k, desc(g))
		}
	}
	if n := len(lp.allGroups()); n != 65 {
		t.Errorf("%d library rows, want 65: the published 96 entries, 31 plugins of them in both systems", n)
	}

	// No Tracking / No Track: both work fully in Clack, so the bench's pick,
	// Taut's; the list has it once
	row := func() *pluginItem {
		t.Helper()
		it := pp.item(pluginlib.Slick, "NoTrack")
		// by key: a plugin starting in between makes the rows again
		if tw := pp.item(pluginlib.Taut, "NoTrack"); it == nil || tw == nil || it.key != tw.key {
			t.Fatalf("No Tracking and No Track aren't one row: %+v", it)
		}
		return it
	}
	it := row()
	if it.home.System != pluginlib.Taut || it.title != "No Tracking" || len(it.inst) != 0 || it.blocked() {
		t.Errorf("the row before anything is installed: %+v", it)
	}
	seen := drawn()
	if !seen["No Tracking"] || seen["No Track"] {
		t.Errorf("drawn No Tracking %v, No Track %v: want the one row", seen["No Tracking"], seen["No Track"])
	}
	if d := it.desc; !seen[d] {
		t.Errorf("the row doesn't draw its description %q", d)
	}
	// Bring Back Slackbot's Taut version does nothing in Clack: the row is
	// Slick's Custom Slackbot, among what works
	if bb := pp.item(pluginlib.Taut, "BringBackSlackbot"); bb == nil || bb.title != "Custom Slackbot" || bb.limited() || bb.cat.Key != "fun" {
		t.Errorf("Bring Back Slackbot / Custom Slackbot: %+v", bb)
	}

	// the switch installs that version and turns it on
	enabled := func() string {
		var on []string
		for _, c := range tt.Settings().Categories {
			for _, pl := range c.Plugins {
				if pl.Enabled {
					on = append(on, "taut/"+pl.ID)
				}
			}
		}
		for _, pl := range sl.Settings().Plugins {
			if pl.Enabled {
				on = append(on, "slick/"+pl.ID)
			}
		}
		return strings.Join(on, " ")
	}
	pp.toggle(it)
	wait("Taut's version on", func() bool { return enabled() == "taut/NoTrack" && row().on && !row().busy })
	if st := lp.status["taut/NoTrack"]; st != "Enabled." {
		t.Errorf("the row says %q", st)
	}

	// its page: both versions, which one Clack recommends and why. Slick's
	// is downloaded, turned on and Taut's off; Taut's stays, and so do its
	// settings, for switching back
	pp.openPlugin(pluginlib.Taut, "NoTrack")
	seen = drawn()
	pick, why := lp.installPick(row().group.Entries)
	if note := "Clack recommends Taut's version (" + why + ")."; pick.System != pluginlib.Taut || !seen[note] || !seen["Version"] || !seen["Remove plugin"] {
		t.Errorf("its page doesn't draw %q, or its cards:\n%v", note, slices.Sorted(maps.Keys(seen)))
	}
	pp.s.k.btn("version.slick/NoTrack").Click()
	wait("Slick's version on, Taut's off", func() bool { return enabled() == "slick/NoTrack" })
	if pp.open.system != pluginlib.Slick || !tt.Installed("NoTrack") {
		t.Errorf("after switching: the page of %s, Taut's still here %v", pp.open.system, tt.Installed("NoTrack"))
	}
	if it := row(); it.act.System != pluginlib.Slick || it.title != "No Track" || it.key != "taut/NoTrack" || len(it.inst) != 2 {
		t.Errorf("the row after switching: %+v", it)
	}
	pp.s.k.btn("version.taut/NoTrack").Click()
	wait("Taut's version on again", func() bool { return enabled() == "taut/NoTrack" })

	// Remove asks first, in either system
	for _, sys := range []string{pluginlib.Slick, pluginlib.Taut} {
		pp.openPlugin(sys, "NoTrack")
		r.frame(dialog)
		title := ""
		old := mkConfirm
		var ok func()
		mkConfirm = func(_ *App, t, _, _ string, danger bool, do func()) {
			if danger {
				title, ok = t, do
			}
		}
		pp.s.k.btn("remove").Click()
		r.frame(dialog)
		mkConfirm = old
		if want := map[string]string{pluginlib.Taut: "Remove No Tracking?", pluginlib.Slick: "Remove No Track?"}[sys]; title != want {
			t.Fatalf("%s's Remove plugin asked %q, want %q", sys, title, want)
		}
		here := func() bool {
			if sys == pluginlib.Taut {
				return tt.Installed("NoTrack")
			}
			return sl.Installed("NoTrack")
		}
		if !here() {
			t.Fatalf("%s's Remove plugin didn't wait for an answer", sys)
		}
		ok()
		wait("the removal, back on the list", func() bool { return !here() && pp.open.id == "" })
	}

	// search finds the one row by either version's name or description
	find := func(q string) []*pluginItem {
		var out []*pluginItem
		for _, c := range pluginCards(pp.rows(), "all", strings.Fields(strings.ToLower(q))) {
			out = append(out, c.rows...)
		}
		return out
	}
	for _, c := range []struct{ q, sys, id string }{
		{"No Track", pluginlib.Taut, "NoTrack"}, {"No Tracking", pluginlib.Slick, "NoTrack"}, {"notrack", pluginlib.Taut, "NoTrack"},
		{"telemetry", pluginlib.Taut, "NoTrack"}, {"analytics", pluginlib.Slick, "NoTrack"},
		{"Anonymise", pluginlib.Taut, "AnonymizeFilenames"}, {"Anonymize", pluginlib.Slick, "AnonymiseFileNames"},
		{"Not Shit Markdown", pluginlib.Taut, "RealMarkdown"}, {"Real Markdown", pluginlib.Slick, "NotShitMarkdown"},
		{"HCA", pluginlib.Slick, "HcaStatus"}, {"Private Channel Mapper", pluginlib.Slick, "PrivateChannelMapper"},
		{"Custom Slackbot", pluginlib.Slick, "CustomSlackbot"},
	} {
		n := 0
		for _, it := range find(c.q) {
			if it.has(c.sys, c.id) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("search %q: %d rows with %s/%s, want 1", c.q, n, c.sys, c.id)
		}
	}
	pp.s.query.SetText("No Track") // the page's own search, drawn
	if seen = drawn(); !seen["No Tracking"] || seen["Custom Slackbot"] {
		t.Errorf("searching \"No Track\" draws No Tracking %v, Custom Slackbot %v", seen["No Tracking"], seen["Custom Slackbot"])
	}
}

// TestBenchPairsAreLibraryRows: the Library's pairs have one source,
// pluginlib's (pairs.go, docs/PLUGINS.md) plus one name in both systems;
// bench.json follows them and never pairs anything itself. Every plugin
// the bench has results for is one row of the published Library.
func TestBenchPairsAreLibraryRows(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "plugin-library-index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ix pluginlib.Index
	if err := json.Unmarshal(b, &ix); err != nil {
		t.Fatal(err)
	}
	groups := libraryGroups(libraryEntries(&ix))
	row := func(sys, id string) int {
		for i, g := range groups {
			for _, e := range g.Entries {
				if e.System == sys && e.ID == id {
					return i
				}
			}
		}
		return -1
	}
	d := pluginbench.Load()
	if len(d.Plugins) < 31 {
		t.Fatalf("bench.json has %d plugins", len(d.Plugins))
	}
	for _, p := range d.Plugins {
		tv, sv := p.Variant(pluginlib.Taut), p.Variant(pluginlib.Slick)
		if tv == nil || sv == nil {
			continue
		}
		if i, j := row(pluginlib.Taut, tv.ID), row(pluginlib.Slick, sv.ID); i < 0 || i != j {
			t.Errorf("bench.json's %s (taut %s, slick %s) isn't one Library row (rows %d, %d): list it in pluginlib's pairs or drop it", p.Name, tv.ID, sv.ID, i, j)
		}
	}
}

// Tests never reach the published Library unless they point it somewhere.
func init() {
	if os.Getenv("CLACK_PLUGIN_LIBRARY") == "" {
		os.Setenv("CLACK_PLUGIN_LIBRARY", "off")
	}
}

func libTestPlugin(desc string) []byte {
	return []byte(`(() => {
const TautPlugin = globalThis.TautPlugin, opt = globalThis.TautOpt;
class LibTest extends TautPlugin {
  static id = 'LibTest'
  static pluginName = 'Lib Test'
  static description = '` + desc + `'
  static authors = ['jeremy']
  static defaultConfig = { enabled: false }
  start() {}
  stop() {}
}
return LibTest
})()`)
}

// a Slick renderer and its privileged half, in build:plugin's / build.mjs's shape
const libSlickPlugin = `// slick-plugin {"id":"LibSlick","name":"Lib Slick","description":"A library test plugin for Slick"}
(globalThis.__slickPlugins ??= []).push((require) => {
var import_slick = require("$slick");
class LibSlick extends import_slick.SlickPlugin {
  static id = "LibSlick";
  static pluginName = "Lib Slick";
  static description = "A library test plugin for Slick";
  static category = "messages";
  static settings = {};
  static requiredAPIs = [];
  start() {}
}
return LibSlick;
});
`

const libSlickMain = `// slick-main {"id":"LibSlick"}
(globalThis.__slickMainPlugins ??= []).push((require) => {
return { id: "LibSlick", capabilities: [] };
});
`

// libServer serves a synthetic plugins release; publish swaps its files.
type libServer struct {
	mu    sync.Mutex
	files map[string][]byte
	hits  map[string]int // requests, by file name
	srv   *httptest.Server
}

func newLibServer(t *testing.T) *libServer {
	l := &libServer{files: map[string][]byte{}, hits: map[string]int{}}
	l.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/rel/")
		l.mu.Lock()
		l.hits[name]++
		b, ok := l.files[name]
		l.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(l.srv.Close)
	u := l.srv.URL + "/rel/index.json"
	t.Setenv("CLACK_PLUGIN_LIBRARY", u)
	t.Cleanup(func() { // a later server on this port starts with a Library of its own
		pluginLibMu.Lock()
		delete(pluginLibs, u)
		pluginLibMu.Unlock()
	})
	return l
}

// asked is how many requests name has had.
func (l *libServer) asked(name string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.hits[name]
}

// publish writes index.json for tautCode / the Slick pair, plus listing-only
// entries (never installed) so the page has several categories to show.
func (l *libServer) publish(tautCode []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	sc, sm := []byte(libSlickPlugin), []byte(libSlickMain)
	ix := pluginlib.Index{Schema: 1,
		Sources: map[string]pluginlib.Source{
			pluginlib.Taut:  {Name: "Taut", Repo: "https://github.com/jeremy46231/taut", Commit: "6fe5123e3b4cffaa", License: "GPL-3.0"},
			pluginlib.Slick: {Name: "Slick", Repo: "https://github.com/3kh0/slick", Commit: "f52d55dbd458feb0", License: "GPL-3.0"},
		},
		Plugins: []pluginlib.Entry{
			{System: pluginlib.Taut, ID: "LibTest", Name: "Lib Test", Description: "A library test plugin", Category: "messages",
				CategoryLabel: "Messages", Authors: []pluginlib.Author{{Name: "Jeremy", URL: "https://jeremywoolley.com"}, {Name: "Rowan"}},
				File: pluginlib.File{File: "taut-LibTest.js", SHA256: pluginlib.Hash(tautCode)}},
			{System: pluginlib.Slick, ID: "LibSlick", Name: "Lib Slick", Description: "A library test plugin for Slick", Category: "messages",
				CategoryLabel: "Messages", Contributors: []string{"synthetic-dev"},
				File: pluginlib.File{File: "slick-LibSlick.js", SHA256: pluginlib.Hash(sc)}, Main: &pluginlib.File{File: "slick-LibSlick.main.js", SHA256: pluginlib.Hash(sm)}},
			{System: pluginlib.Taut, ID: "LibOther", Name: "Another Example", Description: "Listed only, never installed", Category: "fun",
				CategoryLabel: "Fun", Authors: []pluginlib.Author{{Name: "Example Author"}}, File: pluginlib.File{File: "taut-LibOther.js", SHA256: pluginlib.Hash([]byte("x"))}},
			{System: pluginlib.Slick, ID: "LibClub", Name: "Club Example", Description: "A Hack Club-only example", Category: "hackclub",
				CategoryLabel: "Hack Club Specialities", HackClubOnly: true, File: pluginlib.File{File: "slick-LibClub.js", SHA256: pluginlib.Hash([]byte("y"))}},
			{System: pluginlib.Slick, ID: "LibOff", Name: "Off Example", Description: "Turned off upstream", Category: "privacy",
				CategoryLabel: "Privacy", UpstreamDisabled: true, File: pluginlib.File{File: "slick-LibOff.js", SHA256: pluginlib.Hash([]byte("z"))}},
		}}
	b, _ := json.Marshal(ix)
	l.files["index.json"], l.files["taut-LibTest.js"] = b, tautCode
	l.files["slick-LibSlick.js"], l.files["slick-LibSlick.main.js"] = sc, sm
}

func (l *libServer) set(name string, b []byte) {
	l.mu.Lock()
	l.files[name] = b
	l.mu.Unlock()
}

// Preferences > Plugins merges the release's Taut and Slick entries, each
// installed into its own system after checking its sha256 (Taut: one
// bundle; Slick: renderer, then the privileged half), offers an update when
// the release's bundle changes, and refuses a tampered one.
func TestLibraryMergesTautAndSlick(t *testing.T) {
	ls := newLibServer(t)
	v1, v2 := libTestPlugin("one"), libTestPlugin("two")
	ls.publish(v1)

	a, _ := ttApp(t, t.TempDir())
	a.data.startTaut(a)
	t.Cleanup(func() { a.data.stopTaut() })
	tt, sl := a.Taut(), a.Slick()
	if tt == nil || sl == nil {
		t.Fatal("taut or slick didn't start")
	}
	pm := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	pm.selectTab(libraryTabID) // the old Library tab: the list
	defer pm.close()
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
	dialog := func(gtx layout.Context) { pm.layout(gtx) }
	tall := func(gtx layout.Context) {
		gtx.Constraints = layout.Exact(image.Pt(600, r.sz.Y))
		pm.plugins.layout(gtx)
	}
	r.frame(dialog)
	if pm.section != pluginsTabID || pm.plugins == nil || pm.plugins.open.id != "" {
		t.Fatalf("the library opened section %q", pm.section)
	}
	lp := pm.plugins.lib
	wait := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s (status %v, load error %q)", what, lp.status, lp.loadErr)
			}
			r.frame(dialog)
			time.Sleep(10 * time.Millisecond)
		}
	}
	wait("the index", func() bool { return lp.ix != nil && !lp.loading })

	// one list, both systems, in the cards' order, by name within one
	es := libraryEntries(lp.ix)
	var got []string
	for _, e := range es {
		got = append(got, e.System+":"+e.ID+"@"+libCategory(e).Label)
	}
	want := []string{"slick:LibSlick@Messages", "taut:LibTest@Messages", "slick:LibClub@App & privacy", "slick:LibOff@App & privacy", "taut:LibOther@Fun"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("entries\n got %v\nwant %v", got, want)
	}
	counts := func() map[string]int {
		m := map[string]int{}
		for _, f := range pluginFilters(pm.plugins.rows()) {
			m[f.ID] = f.Count
		}
		return m
	}
	if c := counts(); c["all"] != 5 || c["enabled"] != 0 || c["installed"] != 0 || c["limited"] != 1 || c["updates"] != 0 {
		t.Errorf("filters %v", c)
	}
	if lp.sourceLine() != "<https://github.com/jeremy46231/taut/commit/6fe5123e3b4cffaa|Taut 6fe5123> and <https://github.com/3kh0/slick/commit/f52d55dbd458feb0|Slick f52d55d>" {
		t.Errorf("source line %q", lp.sourceLine())
	}
	if c := (creditResolver{}).list(libraryPeople(es[1])); c != "<https://hackclub.slack.com/team/U06UYA5GMB5|@Jeremy>, <https://hackclub.slack.com/team/U080A3QP42C|@Rowan>" { // outside the Hack Club Slack: their profiles there
		t.Errorf("taut credit %q", c)
	}
	if c := (creditResolver{hc: true}).list(libraryPeople(es[1])); c != "<@U06UYA5GMB5|Jeremy>, <@U080A3QP42C|Rowan>" {
		t.Errorf("taut credit in the Hack Club Slack %q", c)
	}
	if c := (creditResolver{}).list(libraryPeople(es[0])); c != "synthetic-dev" {
		t.Errorf("slick credit (contributors) %q", c)
	}
	r.save("plugins-browse-light", r.frame(dialog))
	r.save("plugins-browse-light-full", r.frame(tall), r.sz.Y)

	// install each into its own system
	byID := func(id string) pluginlib.Entry {
		for _, e := range libraryEntries(lp.ix) {
			if e.ID == id {
				return e
			}
		}
		t.Fatalf("no entry %s", id)
		return pluginlib.Entry{}
	}
	lp.installEntry(byID("LibTest"), false)
	lp.installEntry(byID("LibSlick"), false)
	wait("the installs", func() bool { return lp.status["taut/LibTest"] != "" && lp.status["slick/LibSlick"] != "" })
	if lp.failed["taut/LibTest"] || tt.InstalledSHA256("LibTest") != pluginlib.Hash(v1) {
		t.Fatalf("taut install: %q, installed %q", lp.status["taut/LibTest"], tt.InstalledSHA256("LibTest"))
	}
	if rc, mc := sl.InstalledSHA256("LibSlick"); lp.failed["slick/LibSlick"] || rc != pluginlib.Hash([]byte(libSlickPlugin)) || mc != pluginlib.Hash([]byte(libSlickMain)) {
		t.Fatalf("slick install: %q, installed %q %q", lp.status["slick/LibSlick"], rc, mc)
	}
	// Install turns each on in its own system, no restart (Karim: no
	// "turn it on" step; LibTest's own default is off)
	for _, k := range []string{"taut/LibTest", "slick/LibSlick"} {
		if lp.status[k] != "Enabled." {
			t.Errorf("%s after Install: %q", k, lp.status[k])
		}
	}
	wait("both on and running", func() bool {
		tOn, sOn := false, false
		for _, c := range tt.Settings().Categories {
			for _, pl := range c.Plugins {
				tOn = tOn || pl.ID == "LibTest" && pl.Enabled && pl.Running
			}
		}
		for _, pl := range sl.Settings().Plugins {
			sOn = sOn || pl.ID == "LibSlick" && pl.Enabled && pl.Running
		}
		return tOn && sOn
	})
	if tt.InstalledSHA256("LibSlick") != "" {
		t.Error("the Slick entry landed in Taut")
	}
	if rc, _ := sl.InstalledSHA256("LibTest"); rc != "" {
		t.Error("the Taut entry landed in Slick")
	}
	found := false
	for _, c := range tt.Settings().Categories {
		for _, pl := range c.Plugins {
			found = found || (pl.ID == "LibTest" && pl.IsUser)
		}
	}
	if !found {
		t.Error("the Library's Taut plugin isn't listed as a Taut user plugin")
	}
	found = false
	for _, pl := range sl.Settings().Plugins {
		found = found || (pl.ID == "LibSlick" && pl.User && pl.HasMain)
	}
	if !found {
		t.Error("the Library's Slick plugin isn't listed as a Slick user plugin with its main half")
	}
	if c := counts(); c["installed"] != 2 || c["enabled"] != 2 || c["updates"] != 0 {
		t.Errorf("filters after install %v", c)
	}

	// the release moves on: the Taut entry offers an update, which replaces the code
	ls.publish(v2)
	lp.load(true)
	wait("the new index", func() bool { return !lp.loading && lp.state(byID("LibTest")) == pluginlib.UpdateAvailable })
	if lp.state(byID("LibSlick")) != pluginlib.Installed {
		t.Error("the unchanged Slick entry offers an update")
	}
	if c := counts(); c["updates"] != 1 {
		t.Errorf("filters with an update %v", c)
	}
	r.save("plugins-browse-update-light", r.frame(dialog))
	for _, dark := range []bool{true, false} {
		a.th.SetDark(dark)
		mode := map[bool]string{true: "dark", false: "light"}[dark]
		r.save("plugins-browse-installed-"+mode+"-full", r.settle(tall, 0, nil), r.sz.Y)
	}
	pm.plugins.s.query.SetText("slick") // the page's search
	r.save("plugins-browse-search-light", r.frame(dialog))
	pm.plugins.s.query.SetText("")

	delete(lp.status, "taut/LibTest")
	lp.installEntry(byID("LibTest"), true)
	wait("the update", func() bool { return lp.status["taut/LibTest"] != "" })
	if lp.failed["taut/LibTest"] || tt.InstalledSHA256("LibTest") != pluginlib.Hash(v2) {
		t.Fatalf("update: %q", lp.status["taut/LibTest"])
	}

	// a bundle that doesn't match the index is refused
	ls.set("taut-LibTest.js", []byte("tampered"))
	delete(lp.status, "taut/LibTest")
	lp.installEntry(byID("LibTest"), true)
	wait("the tampered install", func() bool { return lp.status["taut/LibTest"] != "" })
	if !lp.failed["taut/LibTest"] || !strings.Contains(lp.status["taut/LibTest"], "integrity") || tt.InstalledSHA256("LibTest") != pluginlib.Hash(v2) {
		t.Errorf("tampered: %q", lp.status["taut/LibTest"])
	}

	// "taut:ID" and "slick_plugins:ID" open a plugin's own page, which
	// says where its code is from
	for target, want := range map[string]string{"taut:LibTest": "Taut · ID LibTest", "slick_plugins:LibSlick": "Slick · ID LibSlick"} {
		pm.selectTab(target)
		var b strings.Builder
		theme.DrawHook = func(s string) { b.WriteString(s + "\n") }
		r.frame(tall)
		theme.DrawHook = nil
		if pm.section != pluginsTabID || !strings.Contains(b.String(), want) || !strings.Contains(b.String(), "Remove plugin") {
			t.Errorf("%s: section %q, its page draws\n%s", target, pm.section, b.String())
		}
	}
	// and the old Library tab id comes back to the list
	pm.selectTab(libraryTabID)
	if pm.section != pluginsTabID || pm.plugins.open.id != "" {
		t.Errorf("the library tab: section %q plugin %q", pm.section, pm.plugins.open.id)
	}
}

func TestPluginCreditMentionsCases(t *testing.T) {
	t.Run("PluginCreditMentions", testPluginCreditMentions)
	t.Run("GroupCreditDedupes", testGroupCreditDedupes)
}

// Plugin credits (plugin_credit.go): a mention for a Slack id from the
// data in the Hack Club Slack (or wherever that member is loaded), or a
// unique member name match for people the data names without one; else a
// link to their Hack Club profile or own page; else their name.
func testPluginCreditMentions(t *testing.T) {
	st := store.New("")
	st.PutUsers([]slack.User{
		{ID: "U0ECHO0001", Name: "echo", Profile: slack.Profile{DisplayName: "Echo", RealName: "Echo Example"}},
		{ID: "U0TWIN0001", Name: "twin1", Profile: slack.Profile{DisplayName: "Twin"}},
		{ID: "U0TWIN0002", Name: "twin2", Profile: slack.Profile{DisplayName: "twin"}},
		{ID: "U0GONE0001", Name: "gone", Deleted: true, Profile: slack.Profile{DisplayName: "Gone"}},
		{ID: "U0BOT00001", Name: "botty", IsBot: true, Profile: slack.Profile{DisplayName: "Botty"}},
		{ID: "U0WORK0001", Name: "jeremy", Profile: slack.Profile{DisplayName: "Jeremy"}}, // a namesake, not Taut's Jeremy
		{ID: "U0PAGE0001", Name: "page", Profile: slack.Profile{DisplayName: "Paige"}},
	})
	hc, here := creditResolver{s: st, hc: true}, creditResolver{s: st}
	pl := taut.PluginInfo{Authors: []taut.Author{{Name: "Jeremy", SlackID: "U06UYA5GMB5", URL: "https://jeremywoolley.com"}, {Name: "adryd", URL: "https://adryd.com"}, {Name: "A <b>"}}}
	authors := func(r creditResolver, pl taut.PluginInfo) string { return r.list(tautPeople(pl)) }
	library := func(r creditResolver, e pluginlib.Entry) string { return r.list(libraryPeople(e)) }
	const team = "https://hackclub.slack.com/team/"
	if got := authors(hc, pl); got != "<@U06UYA5GMB5|Jeremy>, <https://adryd.com|adryd>, A &lt;b&gt;" {
		t.Errorf("hack club: %q", got)
	}
	if got := authors(here, pl); got != "<"+team+"U06UYA5GMB5|@Jeremy>, <https://adryd.com|adryd>, A &lt;b&gt;" { // Taut's Jeremy isn't U0WORK0001
		t.Errorf("elsewhere: %q", got)
	}
	old := taut.PluginInfo{AuthorsMrkdwn: "<@U06UYA5GMB5>, <@U0NOBODY01|Someone>, <@U0NOBODY02>"}
	if got := authors(here, old); got != "<"+team+"U06UYA5GMB5|@Jeremy>, <"+team+"U0NOBODY01|@Someone>, <"+team+"U0NOBODY02|@a Hack Club Slack member>" {
		t.Errorf("mrkdwn elsewhere: %q", got)
	}
	if got := authors(hc, old); got != "<@U06UYA5GMB5|Jeremy>, <@U0NOBODY01|Someone>, <@U0NOBODY02>" {
		t.Errorf("mrkdwn in the Hack Club Slack: %q", got)
	}
	// contributors and Slick's names: one live human member with the name
	e := pluginlib.Entry{Contributors: []string{"echo example", "Twin", "Gone", "Botty", "Nobody Here"}}
	if got := library(here, e); got != "<@U0ECHO0001|echo example>, Twin, Gone, Botty, Nobody Here" {
		t.Errorf("contributors: %q", got)
	}
	// an id the data carries that this workspace has; a /team/ URL
	e = pluginlib.Entry{Authors: []pluginlib.Author{{Name: "Echo", SlackID: "U0ECHO0001"}, {Name: "Paige", URL: "https://acme.slack.com/team/U0PAGE0001"},
		{Name: "Ghost", URL: "https://acme.slack.com/team/U0NOPE0001"}, {Name: "Club", URL: "https://hackclub.slack.com/team/U0CLUB0001"}, {Name: "Site", URL: "https://example.com"}}}
	if got := library(here, e); got != "<@U0ECHO0001|Echo>, <@U0PAGE0001|Paige>, <https://acme.slack.com/team/U0NOPE0001|Ghost>, <"+team+"U0CLUB0001|@Club>, <https://example.com|Site>" {
		t.Errorf("ids here: %q", got)
	}
	if got := library(hc, e); got != "<@U0ECHO0001|Echo>, <@U0PAGE0001|Paige>, <https://acme.slack.com/team/U0NOPE0001|Ghost>, <@U0CLUB0001|Club>, <https://example.com|Site>" {
		t.Errorf("ids in the Hack Club Slack: %q", got)
	}
	if got := here.list(mrkdwnPeople("<@U0ECHO0001>, Paige and <@U0NOBODY03|Nemo>")); got != "<@U0ECHO0001|Echo>, <@U0PAGE0001|Paige>, <"+team+"U0NOBODY03|@Nemo>" {
		t.Errorf("slick authors: %q", got)
	}
	// a list row's: the first name, and how many more
	if got := hc.short(libraryPeople(e)); got != "by Echo +4" {
		t.Errorf("short: %q", got)
	}
	if got := hc.short(tautPeople(old)); got != "by Jeremy +2" {
		t.Errorf("short, by id: %q", got)
	}
	if got := tautMrkdwnHere("say hi in <#C0A057686SF>", true); got != "say hi in <#C0A057686SF|taut>" {
		t.Errorf("channel in the Hack Club Slack: %q", got)
	}
	if got := tautMrkdwnHere("say hi in <#C0A057686SF>", false); got != "say hi in <https://hackclub.slack.com/archives/C0A057686SF|#taut on the Hack Club Slack>" {
		t.Errorf("channel: %q", got)
	}
}

// showNotification carries Slack's message object; a plugin that removes it
// (ShutUpSlackbot, StreamerMode) silences the notification, and one that
// rewrites its text (Censorship) changes what it shows.
func TestNotificationText(t *testing.T) {
	orig := map[string]any{"text": "the job fair", "user": "U1"}
	if _, b, ok := notificationText(map[string]any{"title": "T", "message": orig}, orig, "the job fair"); !ok || b != "the job fair" {
		t.Errorf("unchanged: %q %v", b, ok)
	}
	if _, _, ok := notificationText(map[string]any{"title": "T"}, orig, "x"); ok {
		t.Error("a removed message still notified")
	}
	if _, _, ok := notificationText(map[string]any{"title": "T", "message": nil}, orig, "x"); ok {
		t.Error("a null message still notified")
	}
	if _, b, ok := notificationText(map[string]any{"title": "T", "message": map[string]any{"text": "the *** fair"}}, orig, "the job fair"); !ok || b != "the *** fair" {
		t.Errorf("rewritten: %q", b)
	}
	if ti, b, _ := notificationText(map[string]any{"title": "New", "message": "plain"}, orig, "x"); ti != "New" || b != "plain" {
		t.Errorf("string message: %q %q", ti, b)
	}
}

// The list's search ranks plugins by how they match: the name's start, a
// word of the name, the name, then a word of the description, then the
// words anywhere in either. A category's or an author's name alone is no
// match (Karim, α.37: "message" listed everything filed under Messages).
// Names and descriptions are the published library's.
func TestPluginSuggestionsRank(t *testing.T) {
	lib := []pluginlib.Entry{
		{System: pluginlib.Slick, ID: "MessageLogger", Name: "Message Logger", Description: "Keep deleted and edited messages visible", CategoryLabel: "Messages"},
		{System: pluginlib.Taut, ID: "SlimMessageBox", Name: "Slim Message Box", Description: "Fits the message box on one line and hides the buttons you don't use", CategoryLabel: "Message Box"},
		{System: pluginlib.Taut, ID: "CopyReacted", Name: "Copy Reacted", Description: "Copies the list of people who reacted to a message", CategoryLabel: "Messages"},
		{System: pluginlib.Slick, ID: "CopyReacted", Name: "Copy Reacted", Description: "Copy the list of people who reacted to a message", CategoryLabel: "Messages"},
		{System: pluginlib.Taut, ID: "BringBackSlackbot", Name: "Bring Back Slackbot", Description: "Shows Slackbot's custom responses as sent by Slackbot again", CategoryLabel: "Messages"},
		{System: pluginlib.Slick, ID: "CustomSlackbot", Name: "Custom Slackbot", Description: "Customize the name and avatar used for workspace custom responses", CategoryLabel: "Messages",
			Authors: []pluginlib.Author{{Name: "messagebird"}}},
		{System: pluginlib.Taut, ID: "ShutUpSlackbot", Name: "Shut Up Slackbot", Description: "Marks Slackbot's \"an app took over your slash command\" DMs as read and silences them", CategoryLabel: "Messages"},
		{System: pluginlib.Slick, ID: "DeArrow", Name: "DeArrow", Description: "Replace clickbait YouTube titles and thumbnails with crowdsourced ones", CategoryLabel: "Messages"},
		{System: pluginlib.Slick, ID: "IgnoreTime", Name: "Ignore Time", Description: "Makes Slack not copy that stupid little timestamp", CategoryLabel: "Messages"},
		{System: pluginlib.Slick, ID: "CallTimer", Name: "Call Timer", Description: "Show how long you’ve been in a huddle", CategoryLabel: "Huddles & sounds"},
		{System: pluginlib.Slick, ID: "LocalTime", Name: "Local Time", Description: "Show each person's local time beside their messages and in their profile, even while they're away.", CategoryLabel: "Other"},
	}
	groups := libraryGroups(lib)
	names := func(q string) []string {
		var out []string
		words := strings.Fields(q)
		var hits []*pluginItem
		for _, g := range groups {
			e := g.first()
			if it := (&pluginItem{group: g, act: e, title: e.Name, desc: e.Description}); it.rank(words) >= 0 {
				hits = append(hits, it)
			}
		}
		sort.SliceStable(hits, func(i, j int) bool {
			if a, b := hits[i].rank(words), hits[j].rank(words); a != b {
				return a < b
			}
			return strings.ToLower(hits[i].title) < strings.ToLower(hits[j].title)
		})
		for _, it := range hits {
			out = append(out, it.title)
		}
		return out
	}
	for _, c := range []struct {
		q    string
		want []string
	}{
		// the name first; then descriptions that say it; never Bring Back
		// Slackbot, Custom Slackbot (an author is "messagebird"), DeArrow
		// or Ignore Time, which are only filed under Messages
		{"message", []string{"Message Logger", "Slim Message Box", "Copy Reacted", "Local Time"}},
		// Bring Back Slackbot and Custom Slackbot are one plugin, one row
		// (docs/PLUGINS.md's pair table)
		{"slackbot", []string{"Bring Back Slackbot", "Shut Up Slackbot"}},
		{"time", []string{"Call Timer", "Ignore Time", "Local Time"}},
		{"mesage", nil}, // a typo: no suggestion rather than a guess
		{"copyreacted", []string{"Copy Reacted"}},
		{"messages", []string{"Local Time", "Message Logger"}}, // descriptions only: "Messages" is a category, not a match
		{"mestamp", []string{"Ignore Time"}},                   // the middle of a word, after every better match
	} {
		if got := names(c.q); strings.Join(got, ", ") != strings.Join(c.want, ", ") {
			t.Errorf("%q: %q, want %q", c.q, got, c.want)
		}
	}
}

func TestLibraryCases(t *testing.T) {
	t.Run("InstallTurnsOn", testLibraryInstallTurnsOn)
	t.Run("DifferingVersionsAsk", testLibraryDifferingVersionsAsk)
}

// Installing turns a plugin on at once, but one that doesn't work in Clack
// (its ❌ row in docs/PLUGINS-live-*.md: pluginlib.CompatOf) installs and
// stays off; its row says so before, with Details in the switch's place.
func testLibraryInstallTurnsOn(t *testing.T) {
	ls := newLibServer(t)
	a, _ := ttApp(t, t.TempDir())
	var es []pluginlib.Entry
	ls.mu.Lock()
	for _, id := range []string{"MentionProfiles", "BetterHuddles"} {
		code := []byte("synthetic " + id)
		e := pluginlib.Entry{System: pluginlib.Slick, ID: id, Name: id, Description: "A synthetic plugin", Category: "messages",
			File: pluginlib.File{File: "slick-" + id + ".js", SHA256: pluginlib.Hash(code)}}
		es = append(es, e)
		ls.files[e.File.File] = code
	}
	ix, _ := json.Marshal(pluginlib.Index{Schema: 1, Plugins: es})
	ls.files["index.json"] = ix
	ls.mu.Unlock()

	lp := newLibraryPage(a)
	var mu sync.Mutex
	var installed, enabled []string
	lp.hosts = func(string) (libraryHost, bool) {
		return libraryHost{
			installed: func(string) (string, string) { return "", "" },
			install: func(_ context.Context, e pluginlib.Entry, _, _ []byte, _ bool) error {
				mu.Lock()
				installed = append(installed, e.ID)
				mu.Unlock()
				return nil
			},
			enable: func(_ context.Context, id string) error {
				mu.Lock()
				enabled = append(enabled, id)
				mu.Unlock()
				return nil
			},
		}, true
	}
	ops := new(op.Ops)
	gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(600, 400)}, Now: time.Now()}
	drawn := func(draw func()) string {
		var b strings.Builder
		theme.DrawHook = func(s string) { b.WriteString(s + "\n") }
		defer func() { theme.DrawHook = nil }()
		ops.Reset()
		draw()
		return b.String()
	}
	pp := newPluginsPage(a, newTautPage(a))
	defer pp.close()
	pp.lib = lp
	lp.setIndex(&pluginlib.Index{Schema: 1, Plugins: es})
	bh := pp.item(pluginlib.Slick, "BetterHuddles")
	const line = "Doesn't work in Clack: needs browser WebRTC"
	if got := drawn(func() { pp.row(gtx, 515, bh) }); !strings.Contains(got, line) || !strings.Contains(got, "Details") {
		t.Errorf("the row doesn't say %q with Details: %q", line, got)
	}

	for _, e := range es {
		lp.installEntry(e, false)
	}
	deadline := time.Now().Add(30 * time.Second)
	for lp.status["slick/MentionProfiles"] == "" || lp.status["slick/BetterHuddles"] == "" {
		if time.Now().After(deadline) {
			t.Fatalf("installs didn't finish: %v", lp.status)
		}
		a.drain()
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(installed) != 2 {
		t.Errorf("installed %v, want both", installed)
	}
	if strings.Join(enabled, ",") != "MentionProfiles" {
		t.Errorf("turned on %v, want MentionProfiles only (BetterHuddles doesn't work in Clack)", enabled)
	}
	if st := lp.status["slick/MentionProfiles"]; st != "Enabled." {
		t.Errorf("MentionProfiles: %q", st)
	}
	if st := lp.status["slick/BetterHuddles"]; st != "Installed and left off: it doesn't work in Clack." {
		t.Errorf("BetterHuddles: %q", st)
	}
}

// A plugin both systems ship credits each person once, in order (Karim
// 2026-11-13: Copy Reacted read "By @Jeremy, @Rowan, @Rowan"): by the
// member they resolve to, else by name.
func testGroupCreditDedupes(t *testing.T) {
	st := store.New("")
	st.PutUsers([]slack.User{{ID: "U0ALEX0001", Name: "alex", Profile: slack.Profile{DisplayName: "Alex", RealName: "Alex Example"}}})
	group := []pluginlib.Entry{
		{System: pluginlib.Taut, Authors: []pluginlib.Author{{Name: "Jeremy", SlackID: "U06UYA5GMB5"}, {Name: "Rowan", SlackID: "U080A3QP42C"}}},
		{System: pluginlib.Slick, Authors: []pluginlib.Author{{Name: "rowan", SlackID: "U080A3QP42C"}, {Name: "Alex"}}},
		{System: pluginlib.Slick, Contributors: []string{"alex example", "Jeremy", "Nemo", "nemo", "vxs"}},
	}
	var g []creditPerson
	for _, e := range group {
		g = append(g, libraryPeople(e)...)
	}
	hc, here := creditResolver{s: st, hc: true}, creditResolver{s: st}
	if got := hc.list(g); got != "<@U06UYA5GMB5|Jeremy>, <@U080A3QP42C|Rowan>, <@U0ALEX0001|Alex>, Nemo" {
		t.Errorf("hack club: %q", got)
	}
	if got := here.list(g); got != "<https://hackclub.slack.com/team/U06UYA5GMB5|@Jeremy>, <https://hackclub.slack.com/team/U080A3QP42C|@Rowan>, <@U0ALEX0001|Alex>, Nemo" {
		t.Errorf("elsewhere: %q", got)
	}
	if got := here.list(mrkdwnPeople("<@U0ALEX0001>, Alex and <@U0ALEX0001|Alex Example>")); got != "<@U0ALEX0001|Alex>" {
		t.Errorf("one member three ways: %q", got)
	}
}

// The plugin Library refreshes itself (Karim 2026-11-23: "should auto
// refresh idk"). The Plugins pane shows the index Clack has at once; when
// that copy is past libraryTTL the pane fetches it again and shows what's
// new with no click, and a fresh copy sends nothing. The window coming to
// the front refreshes a stale copy in the background, and an open pane
// shows what a refresh it didn't start brought. A failed refresh keeps
// the copy on screen, sends no request per frame (it backs off), and
// says nothing unless Refresh asked.
func TestLibraryRefreshesStale(t *testing.T) {
	// the published release has LibSlick; the copy on disk is the one
	// before it, age old
	setup := func(t *testing.T, age time.Duration) (*libServer, *App) {
		t.Helper()
		ls := newLibServer(t)
		ls.publish(libTestPlugin("one"))
		var ix pluginlib.Index
		ls.mu.Lock()
		err := json.Unmarshal(ls.files["index.json"], &ix)
		ls.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		var before []pluginlib.Entry
		for _, e := range ix.Plugins {
			if e.ID != "LibSlick" {
				before = append(before, e)
			}
		}
		ix.Plugins = before
		a, _ := ttApp(t, t.TempDir())
		a.data.startTaut(a) // the list shows once the plugin systems run
		t.Cleanup(func() { a.data.stopTaut() })
		b, _ := json.Marshal(ix)
		dir := filepath.Join(a.opts.ConfigDir, "cache", "plugin-library")
		p := filepath.Join(dir, "index.json")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
		return ls, a
	}
	// pane opens Preferences > Plugins ; draw draws a
	// frame of it and returns its text
	pane := func(t *testing.T, a *App) (*prefsModal, func() string) {
		t.Helper()
		pm := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
		pm.selectTab(pluginsTabID)
		t.Cleanup(pm.close)
		r := &ttRenderer{t: t, a: a, sz: image.Pt(800, 1000)}
		return pm, func() string {
			var b strings.Builder
			theme.DrawHook = func(s string) { b.WriteString(s + "\n") }
			defer func() { theme.DrawHook = nil }()
			r.frame(func(gtx layout.Context) { pm.layout(gtx) })
			return b.String()
		}
	}
	has := func(ix *pluginlib.Index, id string) bool {
		if ix != nil {
			for _, e := range ix.Plugins {
				if e.ID == id {
					return true
				}
			}
		}
		return false
	}
	until := func(t *testing.T, what string, draw func() string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			draw()
			time.Sleep(10 * time.Millisecond)
		}
	}

	t.Run("stale copy, pane opens", func(t *testing.T) {
		ls, a := setup(t, time.Hour)
		pm, draw := pane(t, a)
		draw()
		lp := pm.plugins.lib
		if lp.ix == nil || has(lp.ix, "LibSlick") {
			t.Fatalf("the pane didn't show the copy on disk at once (%d entries)", len(libraryEntries(lp.ix)))
		}
		if !lp.loading {
			t.Fatal("a copy an hour old opened without a request")
		}
		until(t, "the fresh index", draw, func() bool { return !lp.loading && has(lp.ix, "LibSlick") })
		if n := ls.asked("index.json"); n != 1 {
			t.Errorf("the index was asked for %d times, want 1", n)
		}
		// the new plugin is listed with no click and no second request
		var text string
		for range 5 {
			text = draw()
		}
		if !strings.Contains(text, "Lib Slick") {
			t.Errorf("the pane doesn't list the new plugin:\n%s", text)
		}
		if n := ls.asked("index.json"); n != 1 {
			t.Errorf("the index was asked for %d times, want 1", n)
		}
	})

	t.Run("fresh copy", func(t *testing.T) {
		ls, a := setup(t, time.Minute)
		pm, draw := pane(t, a)
		for range 5 {
			draw()
		}
		var text string
		for range 5 {
			text = draw()
		}
		lp := pm.plugins.lib
		if n := ls.asked("index.json"); n != 0 || lp.loading {
			t.Fatalf("a minute-old copy sent %d requests (loading %v)", n, lp.loading)
		}
		if lp.ix == nil || has(lp.ix, "LibSlick") || strings.Contains(text, "Lib Slick") || !strings.Contains(text, "Another Example") {
			t.Fatalf("the pane doesn't show the copy on disk:\n%s", text)
		}
		// a refresh the pane didn't start (the hourly check's): the open
		// pane shows what it brought
		lib := a.pluginLib()
		if !lib.Refresh(libraryTTL, true, func(*pluginlib.Index, error) { a.Invalidate() }) {
			t.Fatal("a forced refresh didn't start")
		}
		until(t, "the background refresh on screen", draw, func() bool { return !lib.Refreshing() && has(lp.ix, "LibSlick") })
		if lp.loading {
			t.Error("the pane counts a refresh it didn't start as its own")
		}
		until(t, "the new row", draw, func() bool { return strings.Contains(draw(), "Lib Slick") })
		// Refresh still asks, whatever the copy's age
		lp.load(true)
		if !lp.loading {
			t.Fatal("Refresh sent no request for a fresh copy")
		}
		until(t, "Refresh's answer", draw, func() bool { return !lp.loading })
		if n := ls.asked("index.json"); n != 2 || lp.loadErr != "" {
			t.Errorf("after Refresh: %d requests (want 2), error %q", n, lp.loadErr)
		}
	})

	t.Run("window focus", func(t *testing.T) {
		ls, a := setup(t, time.Hour)
		lib := a.pluginLib()
		a.setFocused(false)
		a.setFocused(true) // the window comes to the front: a stale copy is fetched again
		deadline := time.Now().Add(30 * time.Second)
		for ls.asked("index.json") == 0 || lib.Refreshing() {
			if time.Now().After(deadline) {
				t.Fatal("focusing the window didn't refresh an hour-old copy")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !has(lib.Cached(), "LibSlick") {
			t.Fatal("the background refresh didn't keep the new index")
		}
		// fresh now: the next focus, or the hourly check, sends nothing
		a.refreshLibrary()
		if lib.Refreshing() || ls.asked("index.json") != 1 {
			t.Errorf("a fresh copy was fetched again (%d requests)", ls.asked("index.json"))
		}
		// and the pane opens on it, no request
		pm, draw := pane(t, a)
		draw()
		if lp := pm.plugins.lib; !has(lp.ix, "LibSlick") || lp.loading {
			t.Errorf("the pane didn't open on the refreshed copy (loading %v)", lp.loading)
		}
		if n := ls.asked("index.json"); n != 1 {
			t.Errorf("opening the pane after the focus's refresh asked %d times, want 1", n)
		}
	})

	t.Run("failure backs off", func(t *testing.T) {
		ls, a := setup(t, time.Hour)
		ls.mu.Lock()
		delete(ls.files, "index.json") // the release answers 404
		ls.mu.Unlock()
		pm, draw := pane(t, a)
		draw()
		lp := pm.plugins.lib
		until(t, "the failed refresh", draw, func() bool { return !lp.loading })
		var text string
		for range 20 {
			text = draw()
		}
		if n := ls.asked("index.json"); n != 1 {
			t.Errorf("a failing release was asked %d times in 20 frames, want 1 (backoff)", n)
		}
		if lp.loadErr != "" || !strings.Contains(text, "Another Example") {
			t.Errorf("a failed background refresh: error %q, or the copy isn't shown:\n%s", lp.loadErr, text)
		}
		// Refresh isn't held back, and says why it failed
		lp.load(true)
		until(t, "Refresh's failure", draw, func() bool { return !lp.loading })
		if n := ls.asked("index.json"); n != 2 || !strings.Contains(lp.loadErr, "404") {
			t.Errorf("Refresh on a failing release: %d requests (want 2), error %q", n, lp.loadErr)
		}
		if !strings.Contains(draw(), "404") {
			t.Error("the pane doesn't show Refresh's error")
		}
		// the release answers again, and a refresh the pane didn't start
		// (the hourly check's) lands: the notice goes with the old index
		ls.publish(libTestPlugin("one"))
		lib := a.pluginLib()
		if !lib.Refresh(libraryTTL, true, func(*pluginlib.Index, error) { a.Invalidate() }) {
			t.Fatal("the background refresh didn't start")
		}
		until(t, "the background refresh on screen", draw, func() bool { return !lib.Refreshing() && has(lp.ix, "LibSlick") })
		if text := draw(); lp.loadErr != "" || strings.Contains(text, "404") {
			t.Errorf("after a refresh that worked, the error stays: %q", lp.loadErr)
		}
	})

	t.Run("no copy: focus and the hourly check send nothing", func(t *testing.T) {
		ls := newLibServer(t)
		ls.publish(libTestPlugin("one"))
		a, _ := ttApp(t, t.TempDir()) // nothing cached: the Library was never opened
		a.setFocused(false)
		a.setFocused(true)
		a.refreshLibrary() // the hourly check's call
		if lib := a.pluginLib(); lib.Refreshing() {
			t.Error("a refresh went out with no index cached")
		}
		time.Sleep(300 * time.Millisecond) // the focus's goroutine
		if n := ls.asked("index.json"); n != 0 {
			t.Errorf("the index was asked for %d times by someone who never opened the Library, want 0", n)
		}
		// the hourly check stops with the window
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			a.libraryLoop(stop)
			close(done)
		}()
		close(stop)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("libraryLoop didn't stop once its window ended")
		}
	})

	t.Run("pointer over the pane", func(t *testing.T) {
		ls, a := setup(t, time.Minute)
		pm := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
		pm.selectTab(pluginsTabID)
		t.Cleanup(pm.close)
		pp := pm.pluginsPage()
		lp := pp.lib
		// the pane alone, through an input router: real pointer events
		var r input.Router
		ops := new(op.Ops)
		frame := func() {
			a.drain()
			ops.Reset()
			gtx := layout.Context{Ops: ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
				Constraints: layout.Exact(image.Pt(800, 900)), Source: r.Source()}
			pp.layout(gtx)
			r.Frame(ops)
		}
		move := func(p f32.Point) {
			r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
			frame()
		}
		for range 3 {
			frame()
		}
		if lp.ix == nil || has(lp.ix, "LibSlick") {
			t.Fatal("the pane didn't open on the copy on disk")
		}
		move(f32.Pt(400, 400))
		if !lp.ptrIn {
			t.Fatal("the pointer over the pane isn't seen")
		}
		// a refresh lands while the pointer is over the rows: held
		lib := a.pluginLib()
		if !lib.Refresh(libraryTTL, true, func(*pluginlib.Index, error) { a.Invalidate() }) {
			t.Fatal("the background refresh didn't start")
		}
		deadline := time.Now().Add(30 * time.Second)
		for lib.Refreshing() || !has(lib.Cached(), "LibSlick") {
			if time.Now().After(deadline) {
				t.Fatal("the background refresh didn't land")
			}
			time.Sleep(10 * time.Millisecond)
		}
		for range 5 {
			frame()
		}
		if has(lp.ix, "LibSlick") {
			t.Error("the rows changed under the pointer")
		}
		// a press down, the pointer dragged off: held until the release
		r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(400, 400)})
		frame()
		// a move with the button down: the router makes it a drag
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(900, 400)})
		frame()
		frame()
		if has(lp.ix, "LibSlick") || !lp.ptrDown {
			t.Errorf("the rows changed with a press down (down %v)", lp.ptrDown)
		}
		r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(900, 400)})
		frame()
		move(f32.Pt(901, 400)) // off the pane: its Leave, if the press held it back
		frame()
		if lp.ptrIn || lp.ptrDown {
			t.Errorf("off the pane, released: in %v, down %v", lp.ptrIn, lp.ptrDown)
		}
		if !has(lp.ix, "LibSlick") {
			t.Error("the refreshed index wasn't taken once the pointer left")
		}
		if n := ls.asked("index.json"); n != 1 {
			t.Errorf("%d requests, want the one refresh", n)
		}
	})
}

// testLibraryDifferingVersionsAsk: a plugin whose Taut and Slick versions
// don't do the same thing (pluginlib.DiffOf: Better Typing Indicator's
// Slick version has profile pictures, Taut's doesn't): its page says what
// each has (Karim, 2026-12-18: "if its not the exact same thing it should
// say, hey taut has no pfps and slick has pfps which one do u want").
func testLibraryDifferingVersionsAsk(t *testing.T) {
	ix := &pluginlib.Index{Schema: 1, Plugins: []pluginlib.Entry{
		testEntry(pluginlib.Taut, "BetterTypingIndicator", "Better Typing Indicator", "", "messageBox"),
		testEntry(pluginlib.Slick, "BetterTypingIndicator", "Better Typing Indicator", "", "people"),
	}}
	v := testLibrary(t, ix, nil)
	pp := newPluginsPage(v.a, newTautPage(v.a))
	defer pp.close()
	pp.lib = v
	it := pp.item(pluginlib.Taut, "BetterTypingIndicator")
	if it == nil || len(it.group.Entries) != 2 {
		t.Fatalf("not one row of both versions: %+v", it)
	}
	var b strings.Builder
	theme.DrawHook = func(s string) { b.WriteString(s + "\n") }
	defer func() { theme.DrawHook = nil }()
	pp.versionCard(&flow{gtx: ttContext(new(op.Ops), image.Pt(515, 400)), w: 515}, it, it.act)
	if got := b.String(); !strings.Contains(got, "Taut: names only, no profile pictures. Slick: names with profile pictures.") || strings.Contains(got, "recommends") {
		t.Errorf("the version card doesn't say how they differ: %q", got)
	}
}

// TestLibraryInstallPick: Install never asks which version of a plugin
// both running systems have (Karim, 2026-11-23: "is this not the same
// shit? just download the best thing"); it installs installPick's, and
// its page says which and why:
//
//   - the one that works in Clack, by compat.go: Bring Back Slackbot's
//     Taut version doesn't work and Slick's Custom Slackbot does, so
//     Slick's, whatever the bench's costs say (library-dupes' review: a
//     version that does nothing won on frame cost);
//   - of two that work fully, the plugin bench's pick on its costs: IDV
//     Status (Taut) and HCA Status (Slick), where the bench measured
//     Taut's smaller bundle;
//   - with no bench data, Slick's, the recommended system.
//
// The plugin's page still offers each version (versionCard).
func TestLibraryInstallPick(t *testing.T) {
	a, _ := ttApp(t, t.TempDir())
	ix := &pluginlib.Index{Schema: 1, Plugins: []pluginlib.Entry{
		{System: pluginlib.Taut, ID: "IdvStatus", Name: "IDV Status", Category: "hackclub", File: pluginlib.File{SHA256: "a1"}},
		{System: pluginlib.Slick, ID: "HcaStatus", Name: "HCA Status", Category: "hackclub", File: pluginlib.File{SHA256: "a2"}},
		{System: pluginlib.Taut, ID: "BringBackSlackbot", Name: "Bring Back Slackbot", Category: "fun", File: pluginlib.File{SHA256: "b1"}},
		{System: pluginlib.Slick, ID: "CustomSlackbot", Name: "Custom Slackbot", Category: "fun", File: pluginlib.File{SHA256: "b2"}},
		{System: pluginlib.Taut, ID: "WhoReacted", Name: "Who Reacted", Category: "messages", File: pluginlib.File{SHA256: "c1"}},
		{System: pluginlib.Slick, ID: "WhoReacted", Name: "Who Reacted", Category: "messages", File: pluginlib.File{SHA256: "c2"}},
	}}
	v := newLibraryPage(a)
	v.ix = ix
	v.hosts = func(sys string) (libraryHost, bool) {
		return libraryHost{
			installed: func(string) (string, string) { return "", "" },
			install:   func(ctx context.Context, e pluginlib.Entry, code, main []byte, update bool) error { return nil },
		}, true
	}
	// the bench's own data for the first two pairs; none for Who Reacted
	shipped := pluginbench.Load()
	v.bench = &pluginbench.Data{Schema: 1}
	for _, p := range shipped.Plugins {
		if p.Name == "IDV Status" || p.Name == "Bring Back Slackbot" {
			v.bench.Plugins = append(v.bench.Plugins, p)
		}
	}
	if len(v.bench.Plugins) != 2 {
		t.Fatalf("the shipped bench data has %d of IDV Status and Bring Back Slackbot", len(v.bench.Plugins))
	}
	groups := map[string]libGroup{}
	for _, g := range libraryGroups(libraryEntries(ix)) {
		if len(g.Entries) != 2 {
			t.Fatalf("%s isn't one row of both versions: %+v", g.first().ID, g.Entries)
		}
		groups[g.first().Name] = g
	}
	// IDV Status's why is what the bench measured, from bench.json (a bench
	// run rewrites it), past what says both work; this test's bundles
	// aren't the ones it measured
	idv, ok := v.bench.For([]pluginbench.Entry{{System: pluginlib.Taut, ID: "IdvStatus"}, {System: pluginlib.Slick, ID: "HcaStatus"}})
	if !ok || idv.Winner != pluginlib.Taut {
		t.Fatalf("bench.json's IDV Status / HCA Status: %+v (data %v), want Taut's", idv, ok)
	}
	idvWhy := benchCost(idv) + " on the plugin bench (measured on an earlier build)"
	for _, c := range []struct {
		row, system, why string
	}{
		{"IDV Status", pluginlib.Taut, idvWhy},
		{"Bring Back Slackbot", pluginlib.Slick, "it works fully in Clack, Taut's doesn't work"},
		{"Who Reacted", pluginlib.Slick, "the recommended system (no plugin bench data)"},
	} {
		g, ok := groups[c.row]
		if !ok {
			t.Fatalf("no %s row", c.row)
		}
		w, why := v.installPick(v.installChoices(g))
		if w.System != c.system || !strings.Contains(why, c.why) {
			t.Errorf("%s: Install adds %s's, %q; want %s's, %q", c.row, w.System, why, c.system, c.why)
		}
		if h := v.home(g); h.System != c.system {
			t.Errorf("%s's row is filed under %s's version", c.row, h.System)
		}
	}
}

// TestBenchCostShapes: the why line names what the bench's pick won on,
// past the clauses that say both versions work ("works fully in both",
// "same results (…)", "costs within noise", "no behaviour checks", "both
// load"): nine Library rows read "works fully in both on the plugin bench"
// before. No reason in bench.json leaves such a clause as the why.
func TestBenchCostShapes(t *testing.T) {
	for reason, want := range map[string]string{
		"works fully in both; costs within noise, smaller bundle (7.1 KB vs 9.1 KB)":            "smaller bundle (7.1 KB vs 9.1 KB)",
		"no behaviour checks, both load; costs within noise, smaller bundle (2.4 KB vs 6.2 KB)": "smaller bundle (2.4 KB vs 6.2 KB)",
		"works fully, 3.0x faster to load, 3.4x less JS memory":                                 "3.0x faster to load",
		"same results (3/3 checks each), 1.4x faster to load":                                   "1.4x faster to load",
		"works fully (Taut passes 0/1 checks)":                                                  "works fully (Taut passes 0/1 checks)",
	} {
		if got := benchCost(pluginbench.Pick{Reason: reason}); got != want {
			t.Errorf("benchCost(%q) = %q, want %q", reason, got, want)
		}
	}
	for _, p := range pluginbench.Load().Plugins {
		if p.Reason == "" {
			continue
		}
		got := benchCost(pluginbench.Pick{Reason: p.Reason})
		for _, filler := range []string{"works fully in both", "costs within noise", "no behaviour checks", "both load", "works fully"} {
			if got == filler {
				t.Errorf("%s: its why is %q (from %q)", p.Name, got, p.Reason)
			}
		}
		if strings.HasPrefix(got, "same results (") {
			t.Errorf("%s: its why is %q", p.Name, got)
		}
	}
}

// Tests never find this machine's own Slick or Taut unless they point
// pluginimport at a fixture.
func init() {
	for _, k := range []string{"SLICK_HANDOFF_PROFILE", "TAUT_CONFIG_DIR"} {
		if os.Getenv(k) == "" {
			os.Setenv(k, filepath.Join(os.TempDir(), "clack-tests-none", strings.ToLower(k)))
		}
	}
}

func writeFixture(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

// dirSnapshot is every file under dir: its mode, time and contents' hash.
func dirSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		v := st.Mode().String() + " " + st.ModTime().String()
		if !d.IsDir() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			v += fmt.Sprintf(" %x", sha256.Sum256(b))
		}
		out[p] = v
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// importFixtures is a Slick and a Taut install with plugins in and out of
// the Library, and a Library that has some of them; it returns both
// folders and the index.
func importFixtures(t *testing.T) (slick, taut string, ls *libServer) {
	t.Helper()
	slick, taut = t.TempDir(), t.TempDir()
	t.Setenv("SLICK_HANDOFF_PROFILE", slick)
	t.Setenv("TAUT_CONFIG_DIR", taut)
	writeFixture(t, filepath.Join(slick, "slick", "settings.json"), `{"plugins": {
		"LibSlick": {"enabled": false, "color": "red"},
		"BetterHuddles": {"enabled": true}
	}}`)
	writeFixture(t, filepath.Join(slick, "profile", "Cookies"), "session data")
	writeFixture(t, filepath.Join(taut, "config.json"), `{"plugins": {
		"LibTest": {"enabled": true, "speed": 5, "token": ""},
		"Ghost": {"enabled": true}
	}}`)
	writeFixture(t, filepath.Join(taut, "user-plugins", "MyTaut.js"), "(() => { class MyTaut {}; return MyTaut })()")
	writeFixture(t, filepath.Join(taut, "secrets.dat"), "secret")
	ls = newLibServer(t)
	code, sc, sm := libTestPlugin("one"), []byte(libSlickPlugin), []byte(libSlickMain)
	huddles := []byte("synthetic BetterHuddles")
	ix := pluginlib.Index{Schema: 1, Plugins: []pluginlib.Entry{
		{System: pluginlib.Taut, ID: "LibTest", Name: "Lib Test", File: pluginlib.File{File: "taut-LibTest.js", SHA256: pluginlib.Hash(code)}},
		{System: pluginlib.Slick, ID: "LibSlick", Name: "Lib Slick",
			File: pluginlib.File{File: "slick-LibSlick.js", SHA256: pluginlib.Hash(sc)}, Main: &pluginlib.File{File: "slick-LibSlick.main.js", SHA256: pluginlib.Hash(sm)}},
		{System: pluginlib.Slick, ID: "BetterHuddles", Name: "Better Huddles", File: pluginlib.File{File: "slick-BetterHuddles.js", SHA256: pluginlib.Hash(huddles)}},
	}}
	b, _ := json.Marshal(ix)
	ls.mu.Lock()
	ls.files["index.json"], ls.files["taut-LibTest.js"] = b, code
	ls.files["slick-LibSlick.js"], ls.files["slick-LibSlick.main.js"] = sc, sm
	ls.files["slick-BetterHuddles.js"] = huddles
	ls.mu.Unlock()
	return slick, taut, ls
}

// fakeImport records what an import does in each system, in order.
type fakeImport struct {
	mu    sync.Mutex
	calls []string
}

func (fk *fakeImport) note(s string) {
	fk.mu.Lock()
	fk.calls = append(fk.calls, s)
	fk.mu.Unlock()
}

func (fk *fakeImport) got() []string {
	fk.mu.Lock()
	defer fk.mu.Unlock()
	return append([]string(nil), fk.calls...)
}

func (fk *fakeImport) importer(a *App) *importer {
	return &importer{a: a,
		systems: func(sys string) (importSystem, bool) {
			return importSystem{
				installed: func(string) bool { return false },
				importCode: func(_ context.Context, code []byte) error {
					fk.note(sys + " import " + pluginlib.Hash(code)[:8])
					return nil
				},
				setOption: func(_ context.Context, id, k string, v any) error {
					fk.note(fmt.Sprintf("%s %s.%s=%v", sys, id, k, v))
					return nil
				},
				setEnabled: func(_ context.Context, id string, on bool) error {
					fk.note(fmt.Sprintf("%s %s on=%v", sys, id, on))
					return nil
				},
				isSecret: func(_, key string) bool { return key == "token" },
			}, true
		},
		hosts: func(sys string) (libraryHost, bool) {
			return libraryHost{install: func(_ context.Context, e pluginlib.Entry, code, main []byte, _ bool) error {
				m := ""
				if main != nil {
					m = " +main"
				}
				fk.note(sys + " install " + e.ID + " " + pluginlib.Hash(code)[:8] + m)
				return nil
			}}, true
		},
	}
}

// Bringing Slick's and Taut's plugins over (Karim, 2026-11-23): each
// plugin another app has is listed by its Library name, with the on or
// off it has there; a plugin the Library says doesn't work in Clack, or
// one the Library hasn't got (and the app no file of), is listed with why
// and can't be picked. What's picked comes over through the Library's
// install (its download, sha256-checked), a user plugin as its own file,
// then gets its settings and, where its app set it, its on or off. The
// other apps' folders are only read.
func TestPluginImportBringsPluginsOver(t *testing.T) {
	slick, taut, _ := importFixtures(t)
	beforeSlick, beforeTaut := dirSnapshot(t, slick), dirSnapshot(t, taut)
	a, _ := ttApp(t, t.TempDir())
	ctx := context.Background()
	ix, err := a.pluginLib().Index(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	items := importItems(ix, pluginimport.Find(), nil)
	type row struct {
		key, name, reason string
		on, pick          bool
	}
	var got []row
	for _, it := range items {
		got = append(got, row{it.key(), it.name, it.reason, it.on, it.pick})
	}
	want := []row{
		{"slick/BetterHuddles", "Better Huddles", pluginlib.CompatOf(pluginlib.Slick, "BetterHuddles").Line, true, false},
		{"slick/LibSlick", "Lib Slick", "", false, false},
		{"taut/Ghost", "Ghost", "Not in the catalog", true, false},
		{"taut/LibTest", "Lib Test", "", true, true},
		{"taut/MyTaut", "MyTaut", "", false, false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("items\n got %+v\nwant %+v", got, want)
	}
	if want[0].reason == "" || !strings.HasPrefix(want[0].reason, "Doesn't work in Clack") {
		t.Fatalf("BetterHuddles' compat row: %q", want[0].reason)
	}
	// the user picks the ones that are off there too; the others can't be
	for i := range items {
		switch items[i].found.ID {
		case "LibSlick", "MyTaut", "BetterHuddles", "Ghost":
			items[i].pick = true
		}
	}
	fk := &fakeImport{}
	rs := fk.importer(a).run(ctx, items)
	wantCalls := []string{
		"slick install LibSlick " + pluginlib.Hash([]byte(libSlickPlugin))[:8] + " +main",
		"slick LibSlick.color=red",
		"slick LibSlick on=false",
		"taut install LibTest " + pluginlib.Hash(libTestPlugin("one"))[:8],
		"taut LibTest.speed=5",
		"taut LibTest on=true",
		"taut import " + pluginlib.Hash([]byte("(() => { class MyTaut {}; return MyTaut })()"))[:8],
	}
	if calls := fk.got(); !reflect.DeepEqual(calls, wantCalls) {
		t.Errorf("the import did\n %q\nwant\n %q", calls, wantCalls)
	}
	if len(rs) != 3 {
		t.Fatalf("%d results, want the 3 that can come", len(rs))
	}
	for _, r := range rs {
		if r.err != nil {
			t.Errorf("%s: %v", r.it.key(), r.err)
		}
	}
	if s := importSummary(rs); s != "Brought over 3 plugins." {
		t.Errorf("summary %q", s)
	}
	if !reflect.DeepEqual(dirSnapshot(t, slick), beforeSlick) || !reflect.DeepEqual(dirSnapshot(t, taut), beforeTaut) {
		t.Error("the import changed something in Slick's or Taut's folder")
	}
}

// A pick that fails (its download, here) stays for the next start, and
// the toast says what failed, without the check mark; the picks that came
// over go.
func TestPluginImportKeepsFailedPicks(t *testing.T) {
	importFixtures(t)
	a, _ := ttApp(t, t.TempDir())
	ix, err := a.pluginLib().Index(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	items := importItems(ix, pluginimport.Find(), nil)
	for i := range items {
		items[i].pick = items[i].reason == "" && (items[i].found.ID == "LibTest" || items[i].found.ID == "LibSlick")
	}
	a.savePendingImport(items)
	fk := &fakeImport{}
	old := importerFor
	importerFor = func(a *App) *importer {
		im := fk.importer(a)
		hosts := im.hosts
		im.hosts = func(sys string) (libraryHost, bool) {
			h, ok := hosts(sys)
			if sys == pluginlib.Slick {
				h.install = func(context.Context, pluginlib.Entry, []byte, []byte, bool) error {
					return fmt.Errorf("the Library's download stopped")
				}
			}
			return h, ok
		}
		return im
	}
	t.Cleanup(func() { importerFor = old })
	a.resumePendingImport()
	deadline := time.Now().Add(30 * time.Second)
	for a.toast.text == "" {
		if time.Now().After(deadline) {
			t.Fatalf("no toast (calls %q)", fk.got())
		}
		a.drain()
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(a.toast.text, "Couldn't bring over Lib Slick") || !strings.Contains(a.toast.text, "try again") {
		t.Errorf("toast %q", a.toast.text)
	}
	b, err := os.ReadFile(a.pendingImportPath())
	if err != nil || string(b) != `{"picks":["slick/LibSlick"]}` {
		t.Errorf("the kept picks: %s, %v; want the one that failed", b, err)
	}
}

// The introduction's picks wait for the sign-in: kept in Clack's config
// folder, then brought over once the plugin systems run, from the apps as
// they are then, and the toast says how it went. The picks go after one
// run.
func TestPluginImportAfterSignIn(t *testing.T) {
	importFixtures(t)
	a, _ := ttApp(t, t.TempDir())
	ix, err := a.pluginLib().Index(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	items := importItems(ix, pluginimport.Find(), nil)
	a.savePendingImport(items) // the defaults: Lib Test
	b, err := os.ReadFile(a.pendingImportPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"picks":["taut/LibTest"]}` {
		t.Fatalf("the kept picks: %s", b)
	}
	fk := &fakeImport{}
	old := importerFor
	importerFor = fk.importer
	t.Cleanup(func() { importerFor = old })
	a.resumePendingImport()
	deadline := time.Now().Add(30 * time.Second)
	for a.toast.text == "" {
		if time.Now().After(deadline) {
			t.Fatalf("no toast after the sign-in's import (calls %q)", fk.got())
		}
		a.drain()
		time.Sleep(10 * time.Millisecond)
	}
	if a.toast.text != "Brought over Lib Test." {
		t.Errorf("toast %q", a.toast.text)
	}
	if calls := fk.got(); len(calls) == 0 || !strings.HasPrefix(calls[0], "taut install LibTest") {
		t.Errorf("calls %q", calls)
	}
	if _, err := os.Stat(a.pendingImportPath()); !os.IsNotExist(err) {
		t.Errorf("the picks stayed after their run: %v", err)
	}
}

// The first launch's plugins beat offers Slick's and Taut's plugins when
// an install is found: its card lists them in place of its illustration,
// it waits there for an answer (no auto-advance), a switch changes a
// pick, and Continue (here "Bring them over") keeps the picks for after
// the sign-in. Without an install the beat is as it was
// (TestIntroAutoAdvanceAndSkip).
func TestIntroOffersPluginImport(t *testing.T) {
	importFixtures(t)
	t.Setenv("CLACK_PLUGIN_LIBRARY", "off") // the offer by ids, the Library not reached
	a := introApp(t, "", nil)
	e := newIntroEnv(t, a, image.Pt(1280, 800))
	e.started()
	in := a.intro
	for i := 0; i < 300 && len(in.imp.installs) == 0; i++ {
		e.frame(time.Second / 60)
		time.Sleep(time.Millisecond)
	}
	if len(in.imp.installs) != 2 {
		t.Fatalf("the intro found %d installs, want Slick's and Taut's", len(in.imp.installs))
	}
	for in.cur < beatPlugins {
		e.key(key.NameRightArrow)
	}
	if in.cur != beatPlugins || !in.importing(a) {
		t.Fatalf("beat %d, offering %v", in.cur, in.importing(a))
	}
	rec := []introDrawn{}
	in.rec = &rec
	e.run(introDwell[beatPlugins] + 2*time.Second)
	if in.cur != beatPlugins {
		t.Fatalf("the plugins beat moved on by itself to %d while it offered the import", in.cur)
	}
	names := map[string]bool{}
	for _, d := range rec {
		names[d.name] = true
	}
	if !names["import-card"] || names["plugins-card"] {
		t.Errorf("the beat drew import-card %v, plugins-card %v", names["import-card"], names["plugins-card"])
	}
	in.rec = nil
	// LibSlick is off in Slick: its switch picks it
	var slickPick func() bool
	for i := range in.imp.items {
		if it := &in.imp.items[i]; it.key() == "slick/LibSlick" {
			slickPick = func() bool { return in.imp.items[i].pick }
			if it.pick {
				t.Fatal("LibSlick, off in Slick, was picked")
			}
		}
	}
	if slickPick == nil {
		t.Fatal("no LibSlick in the offer")
	}
	in.importBtn("slick/LibSlick").Click()
	e.frame(time.Second / 60)
	if !slickPick() {
		t.Error("its switch didn't pick it")
	}
	in.nextBtn.Click()
	e.frame(time.Second / 60)
	if in.cur != beatFinal || !in.signIn {
		t.Errorf("Bring them over went to beat %d", in.cur)
	}
	b, err := os.ReadFile(a.pendingImportPath())
	if err != nil {
		t.Fatal(err)
	}
	var pi pendingImport
	if err := json.Unmarshal(b, &pi); err != nil {
		t.Fatal(err)
	}
	// Ghost too: with no index the intro can't tell the Library hasn't
	// got it (the run after the sign-in leaves it out, with the index)
	if got := strings.Join(pi.Picks, " "); got != "slick/LibSlick taut/Ghost taut/LibTest" {
		t.Errorf("kept picks %q, want LibSlick (picked), Ghost and LibTest (on in Taut)", got)
	}
}

// Preferences > Plugins has a row to bring Slick's and Taut's plugins over
// when either is found, and its screen lists them, brings the picked ones
// over, and says how each went.
func TestPluginImportScreen(t *testing.T) {
	importFixtures(t)
	a, _ := ttApp(t, t.TempDir())
	a.data.startTaut(a)
	t.Cleanup(func() { a.data.stopTaut() })
	if a.Taut() == nil {
		t.Fatal("taut didn't start")
	}
	fk := &fakeImport{}
	old := importerFor
	importerFor = fk.importer
	t.Cleanup(func() { importerFor = old })
	pm := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	pm.selectTab(pluginsTabID)
	defer pm.close()
	r := &ttRenderer{t: t, a: a, sz: image.Pt(800, 1200)}
	draw := func() string {
		var b strings.Builder
		theme.DrawHook = func(s string) { b.WriteString(s + "\n") }
		defer func() { theme.DrawHook = nil }()
		r.frame(func(gtx layout.Context) { pm.layout(gtx) })
		return b.String()
	}
	until := func(what string, cond func(text string) bool) string {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			text := draw()
			if cond(text) {
				return text
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s:\n%s", what, text)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	until("the Plugins row to bring them over", func(s string) bool { return strings.Contains(s, "Bring over your plugins") })
	pm.pluginsPage().openScreen("import")
	text := until("the screen's list", func(s string) bool { return strings.Contains(s, "Lib Test") && strings.Contains(s, "Lib Slick") })
	for _, want := range []string{"From Slick", "From Taut", "Better Huddles", "Not in the catalog", "MyTaut (off there) (its own file)"} {
		if !strings.Contains(text, want) {
			t.Errorf("the screen doesn't say %q:\n%s", want, text)
		}
	}
	pm.taut.btn("import.run").Click()
	until("how it went", func(s string) bool { return strings.Contains(s, "Brought over Lib Test.") })
	if calls := fk.got(); len(calls) == 0 || !strings.HasPrefix(calls[0], "taut install LibTest") {
		t.Errorf("calls %q", calls)
	}
}
