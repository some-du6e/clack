package ui

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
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

// TestLibraryOneRowPerPlugin: Karim (2026-11-22, #clack, Windows α.140)
// found "No Track" (Slick) and "No Tracking" (Taut) as two rows of the
// plugin library, "two of the same thing". Over the published Library,
// through Preferences > Plugins > Browse's real Layout: each plugin both
// systems ship is one row, whatever its names (docs/PLUGINS.md's pair
// table), and says which version Install installs: the plugin bench's
// pick, with the other one in Install's "Install for" menu. Whichever
// version is installed, the row shows that one, and nothing swaps it.
// Search and the chips find the row under either version's name, it sits
// in one category, and a plugin in one system keeps its row as it was.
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
	pm.selectTab(libraryTabID) // Plugins > Browse
	defer pm.close()
	r := &ttRenderer{t: t, a: a, sz: image.Pt(800, 1400)}
	dialog := func(gtx layout.Context) { pm.layout(gtx) }
	// the whole list at once: every row laid out, as scrolling would
	tall := func(gtx layout.Context) {
		gtx.Constraints = layout.Exact(image.Pt(600, 40000))
		pm.plugins.layout(gtx)
	}
	r.frame(dialog)
	lp := pm.plugins.lib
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
	// drawn is what a frame of the whole list draws: each string Text drew
	drawn := func() map[string]bool {
		var mu sync.Mutex
		got := map[string]bool{}
		prev := theme.DrawHook
		theme.DrawHook = func(s string) { mu.Lock(); got[s] = true; mu.Unlock() }
		r.frame(tall)
		theme.DrawHook = prev
		return got
	}
	has := func(g libGroup, sys, id string) bool {
		for _, e := range g.Entries {
			if e.System == sys && e.ID == id {
				return true
			}
		}
		return false
	}
	desc := func(g libGroup) string {
		var s []string
		for _, e := range g.Entries {
			s = append(s, e.System+"/"+e.ID+" "+e.Name)
		}
		return "[" + strings.Join(s, ", ") + "]"
	}
	rowOf := func(sys, id string) libGroup {
		t.Helper()
		for _, g := range lp.allGroups() {
			if has(g, sys, id) {
				return g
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
		if g := rowOf(pluginlib.Taut, p.taut); len(g.Entries) != 2 || !has(g, pluginlib.Slick, p.slick) {
			t.Errorf("Taut's %s and Slick's %s: row %s and row %s, want one row with both", p.taut, p.slick, desc(g), desc(rowOf(pluginlib.Slick, p.slick)))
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
	nt := rowOf(pluginlib.Taut, "NoTrack")
	if len(nt.Entries) != 2 {
		t.Fatalf("No Tracking (Taut) and No Track (Slick) aren't one row: %s and %s", desc(nt), desc(rowOf(pluginlib.Slick, "NoTrack")))
	}

	// No Tracking / No Track: both work fully in Clack, so Install adds the
	// plugin bench's pick on its costs, never asking, and the row says
	// which and why (what the bench measured: built from bench.json, which
	// a bench run rewrites) and names the other version
	entry := func(g libGroup, sys string) pluginlib.Entry {
		for _, e := range g.Entries {
			if e.System == sys {
				return e
			}
		}
		t.Fatalf("row %s has no %s entry", desc(g), sys)
		return pluginlib.Entry{}
	}
	tautNT, slickNT := entry(nt, pluginlib.Taut), entry(nt, pluginlib.Slick)
	if act := lp.action(nt); act.label != "Install" || act.menu == nil {
		t.Errorf("No Tracking / No Track: %q (menu %v), want Install with its chevron", act.label, act.menu != nil)
	}
	ntIDs := []pluginbench.Entry{{System: pluginlib.Taut, ID: "NoTrack"}, {System: pluginlib.Slick, ID: "NoTrack"}}
	ntPick, ok := pluginbench.Load().For(ntIDs)
	if !ok || benchChecked(ntPick) || ntPick.Winner != pluginlib.Taut {
		t.Fatalf("bench.json's No Tracking / No Track: %+v (data %v), want Taut's on costs only", ntPick, ok)
	}
	// this test's bundles aren't the ones the bench measured
	ntWhy := benchCost(ntPick) + " on the plugin bench (measured on an earlier build)"
	ask := "Install adds Taut's version: " + ntWhy + ". In Slick it's “No Track”."
	if face, line := libFace(lp, nt); face.System != pluginlib.Taut || line != ask {
		t.Errorf("the row shows %s's %q with %q, want Taut's %q with %q", face.System, face.Name, line, tautNT.Name, ask)
	}
	seen := drawn()
	if !seen[tautNT.Name] || !seen[ask] {
		t.Errorf("the list didn't draw the row's name %q and %q", tautNT.Name, ask)
	}
	if seen[slickNT.Name] || seen[plainMrkdwn(slickNT.Description)] {
		t.Errorf("the list drew %q or %q on its own: a second row for the other version", slickNT.Name, slickNT.Description)
	}
	menu := lp.installMenu(lp.installChoices(nt))
	if len(menu) != 3 || menu[1].Label != "Taut (recommended)" || menu[1].Subtitle != strings.ToUpper(ntWhy[:1])+ntWhy[1:] ||
		menu[2].Label != "Slick" || menu[2].Subtitle != "Slick's version, “No Track”" {
		t.Fatalf("Install for: %+v, want Taut's version recommended with why, then Slick's named", menu)
	}

	installedIn := func(sys string) bool {
		if sys == pluginlib.Taut {
			return tt.InstalledSHA256("NoTrack") != ""
		}
		c, _ := sl.InstalledSHA256("NoTrack")
		return c != ""
	}
	remove := func(sys string) {
		t.Helper()
		var err error
		if sys == pluginlib.Taut {
			err = tt.Remove(context.Background(), "NoTrack")
		} else {
			err = sl.Remove(context.Background(), "NoTrack")
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	install := func(what string, do func(), e pluginlib.Entry) {
		t.Helper()
		delete(lp.status, libKey(e))
		do()
		wait(what, func() bool { return lp.status[libKey(e)] != "" })
		if lp.failed[libKey(e)] {
			t.Fatalf("%s: %q", what, lp.status[libKey(e)])
		}
	}
	// installed, whichever version: the row shows that one and its Settings
	installedRow := func(e, o pluginlib.Entry) {
		t.Helper()
		if !installedIn(e.System) || installedIn(o.System) {
			t.Fatalf("installed in Taut %v, in Slick %v, want %s's only", installedIn(pluginlib.Taut), installedIn(pluginlib.Slick), e.System)
		}
		if act := lp.action(nt); act.label != "Settings" {
			t.Errorf("with %s's version installed the row says %q, want Settings", e.System, act.label)
		}
		want := systemName(e.System) + "'s version is installed. In " + systemName(o.System) + " it's “" + o.Name + "”."
		if face, line := libFace(lp, nt); face.System != e.System || line != want {
			t.Errorf("installed: the row shows %s's %q with %q, want %s's %q with %q", face.System, face.Name, line, e.System, e.Name, want)
		}
		for _, f := range lp.chips() {
			if f.ID == "installed" && f.Count != 1 {
				t.Errorf("the Installed chip counts %d rows, want this one", f.Count)
			}
		}
		seen := drawn()
		if !seen[e.Name] || !seen[want] || seen[o.Name] {
			t.Errorf("installed %s's: drawn %q %v, %q %v, %q %v; want the first two only", e.System, e.Name, seen[e.Name], want, seen[want], o.Name, seen[o.Name])
		}
	}
	install("Install for > Taut", menu[1].Do, tautNT)
	installedRow(tautNT, slickNT)

	// the other version, picked from Install's menu once Taut's is gone, is
	// the row's: nothing swaps it back
	remove(pluginlib.Taut)
	wait("the removal", func() bool { return lp.action(nt).label == "Install" })
	menu = lp.installMenu(lp.installChoices(nt))
	if len(menu) != 3 || menu[2].Label != "Slick" || menu[2].Do == nil {
		t.Fatalf("Install for after the removal: %+v", menu)
	}
	install("Install for > Slick", menu[2].Do, slickNT)
	for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		r.frame(dialog)
	}
	installedRow(slickNT, tautNT)

	// both versions installed (someone who had both before the rows
	// merged): Settings opens the first, and the chevron reaches either
	// one's settings
	install("Taut's version as well", func() { lp.installEntry(tautNT, false) }, tautNT)
	if act := lp.action(nt); act.label != "Settings" || act.menu == nil {
		t.Errorf("both versions installed: %q (menu %v), want Settings and a chevron", act.label, act.menu != nil)
	}
	both := "Both versions are installed. In Slick it's “No Track”."
	if _, line := libFace(lp, nt); line != both {
		t.Errorf("both installed: %q, want %q", line, both)
	}
	installed, _ := lp.groupStates(nt)
	sets := libSettingsMenu(lp, installed)
	if len(sets) != 3 || sets[0].Label != "Settings for" || sets[1].Label != "Taut" || sets[2].Label != "Slick" {
		t.Fatalf("both installed, the chevron: %+v, want Settings for Taut's and Slick's", sets)
	}
	sets[1].Do()
	if pm.section != pluginsTabID || pm.taut.screen != "plugin" || pm.taut.plugin != "NoTrack" {
		t.Errorf("Settings for > Taut: section %q screen %q plugin %q", pm.section, pm.taut.screen, pm.taut.plugin)
	}
	r.frame(dialog)
	sets[2].Do()
	r.frame(dialog)
	if pm.section != pluginsTabID || pm.plugins.s.open != "NoTrack" {
		t.Errorf("Settings for > Slick: section %q open %q", pm.section, pm.plugins.s.open)
	}
	pm.plugins.s.open = ""
	pm.selectTab(libraryTabID)
	r.frame(dialog)

	// Bring Back Slackbot / Custom Slackbot: Taut's does nothing in Clack
	// (compat.go), so Install installs Slick's, which works fully, and says
	// so; Taut's stays in the menu with how it works in Clack, and the row is
	// filed and sorted as the version it shows, Custom Slackbot
	bb := rowOf(pluginlib.Taut, "BringBackSlackbot")
	bpick, ok := pluginbench.Load().For([]pluginbench.Entry{{System: pluginlib.Taut, ID: "BringBackSlackbot"}, {System: pluginlib.Slick, ID: "CustomSlackbot"}})
	if !ok || !benchChecked(bpick) || bpick.Winner != pluginlib.Slick {
		t.Errorf("bench.json's Bring Back Slackbot / Custom Slackbot: %+v (data %v), want Slick's version, picked on a behaviour check", bpick, ok)
	}
	if act := lp.action(bb); act.label != "Install" || act.menu == nil {
		t.Errorf("Bring Back Slackbot / Custom Slackbot: %q (menu %v), want Install and its chevron", act.label, act.menu != nil)
	}
	recommend := "Install adds Slick's version: it works fully in Clack, Taut's doesn't work. In Taut it's “Bring Back Slackbot”."
	if face, line := libFace(lp, bb); face.ID != "CustomSlackbot" || line != recommend {
		t.Errorf("the row shows %s/%s with %q, want Slick's Custom Slackbot with %q", face.System, face.ID, line, recommend)
	}
	dead := pluginlib.CompatOf(pluginlib.Taut, "BringBackSlackbot")
	if bm := lp.installMenu(lp.installChoices(bb)); len(bm) != 3 || bm[1].Label != "Slick (recommended)" || bm[2].Label != "Taut" ||
		dead.Status != pluginlib.CompatBroken || bm[2].Subtitle != dead.Line {
		t.Errorf("Install for: %+v, want Slick's recommended, then Taut's saying %q", bm, dead.Line)
	}
	cards, _ := lp.cards(nil)
	filed := false
	for _, c := range cards {
		for i, g := range c.rows {
			if !has(g, pluginlib.Taut, "BringBackSlackbot") {
				continue
			}
			filed = true
			face, _ := libFace(lp, g)
			if c.label != libCategory(face).Label {
				t.Errorf("Custom Slackbot's row is under %q, want its own category %q", c.label, libCategory(face).Label)
			}
			for _, j := range []int{i - 1, i + 1} {
				if j < 0 || j >= len(c.rows) {
					continue
				}
				nb, _ := libFace(lp, c.rows[j])
				if a, b := strings.ToLower(face.Name), strings.ToLower(nb.Name); (j < i) != (b < a) {
					t.Errorf("%q is filed next to %q out of name order", face.Name, nb.Name)
				}
			}
		}
	}
	if !filed {
		t.Error("the cards have no Bring Back Slackbot / Custom Slackbot row")
	}
	seen = drawn()
	if !seen["Custom Slackbot"] || !seen[recommend] || seen["Bring Back Slackbot"] {
		t.Errorf("drawn Custom Slackbot %v, %q %v, Bring Back Slackbot %v: want the row as Slick's version", seen["Custom Slackbot"], recommend, seen[recommend], seen["Bring Back Slackbot"])
	}

	// the plugins page's search suggests that row too, and the suggestion's
	// Install installs the pick, as the row's does (it has no chevron)
	pm.plugins.setMode("installed")
	pm.plugins.s.query.SetText("slackbot")
	wait("the suggestions", func() bool {
		for _, g := range lp.suggest([]string{"slackbot"}) {
			if has(g, pluginlib.Slick, "CustomSlackbot") {
				return true
			}
		}
		return false
	})
	if act := libSuggestAction(lp, bb); act.label != "Install" || act.do == nil || act.menu != nil {
		t.Errorf("the suggestion's button: %q (menu %v), want Install", act.label, act.menu != nil)
	}
	{
		var mu sync.Mutex
		got := map[string]bool{}
		prev := theme.DrawHook
		theme.DrawHook = func(s string) { mu.Lock(); got[s] = true; mu.Unlock() }
		r.frame(dialog)
		theme.DrawHook = prev
		if !got["Custom Slackbot"] || !got["Install"] {
			t.Errorf("the suggestions drew Custom Slackbot %v, Install %v", got["Custom Slackbot"], got["Install"])
		}
	}
	pm.plugins.s.query.SetText("")
	pm.plugins.setMode("browse")
	r.frame(dialog)

	// search finds the one row by either version's name or description,
	// and the Taut, Slick and Installed chips list it, under one category
	for _, q := range []string{"No Track", "No Tracking", "notrack", "telemetry", "analytics"} {
		cards, _ := lp.cards(strings.Fields(strings.ToLower(q)))
		n := 0
		for _, c := range cards {
			for _, g := range c.rows {
				if has(g, pluginlib.Taut, "NoTrack") || has(g, pluginlib.Slick, "NoTrack") {
					n++
					if len(g.Entries) != 2 {
						t.Errorf("search %q found %s", q, desc(g))
					}
				}
			}
		}
		if n != 1 {
			t.Errorf("search %q: %d rows of No Tracking / No Track, want 1", q, n)
		}
	}
	for _, c := range []struct{ q, sys, id string }{
		{"Anonymise", pluginlib.Taut, "AnonymizeFilenames"}, {"Anonymize", pluginlib.Slick, "AnonymiseFileNames"},
		{"Not Shit Markdown", pluginlib.Taut, "RealMarkdown"}, {"Real Markdown", pluginlib.Slick, "NotShitMarkdown"},
		{"HCA", pluginlib.Taut, "IdvStatus"}, {"Private Channel Mapper", pluginlib.Taut, "PrivateChannel"},
		{"Bring Back", pluginlib.Slick, "CustomSlackbot"},
	} {
		cards, _ := lp.cards(strings.Fields(strings.ToLower(c.q)))
		found := false
		for _, cd := range cards {
			for _, g := range cd.rows {
				found = found || has(g, c.sys, c.id)
			}
		}
		if !found {
			t.Errorf("search %q doesn't find the row with %s/%s", c.q, c.sys, c.id)
		}
	}
	pm.plugins.s.query.SetText("No Track") // the page's own search, drawn
	seen = drawn()
	if !seen[tautNT.Name] || seen[slickNT.Name] {
		t.Errorf("searching \"No Track\": drawn %q %v, %q %v, want the row's name only", tautNT.Name, seen[tautNT.Name], slickNT.Name, seen[slickNT.Name])
	}
	pm.plugins.s.query.SetText("")
	for _, f := range []string{pluginlib.Taut, pluginlib.Slick, "installed", "all"} {
		lp.s.filter = f
		cards, _ := lp.cards(nil)
		n := 0
		for _, c := range cards {
			for _, g := range c.rows {
				if has(g, pluginlib.Taut, "NoTrack") || has(g, pluginlib.Slick, "NoTrack") {
					n++
				}
			}
		}
		if n != 1 {
			t.Errorf("the %s chip lists No Tracking / No Track %d times, want once", f, n)
		}
	}
	lp.s.filter = "all"

	// a plugin in one system keeps its row: one tag, its own name and
	// description, no line about versions, Install without a menu
	seen = drawn()
	for _, k := range []string{"taut/ThreadJump", "slick/MessageLogger", "slick/bChannel", "taut/NativeAtChannel"} {
		sys, id, _ := strings.Cut(k, "/")
		g := rowOf(sys, id)
		face, line := libFace(lp, g)
		if len(g.Entries) != 1 || face.System != sys || face.ID != id || line != "" {
			t.Errorf("%s: row %s shows %s/%s with %q, want its own row as it was", k, desc(g), face.System, face.ID, line)
		}
		if act := lp.action(g); act.label != "Install" || act.menu != nil {
			t.Errorf("%s: %q (menu %v), want Install alone", k, act.label, act.menu != nil)
		}
		if !seen[face.Name] || face.Description != "" && !seen[plainMrkdwn(face.Description)] {
			t.Errorf("%s: its name %q or description isn't drawn", k, face.Name)
		}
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

// The library-dupes tests (library_pairs_test.go) reach what the rows,
// suggestions and menus are made of only through this file.

// libFace is the version a library row shows and its line about the
// versions both systems have, as the row draws it.
func libFace(v *libraryPage, g libGroup) (pluginlib.Entry, string) {
	e, pick := v.face(g)
	which, alias := v.versions(g, e, pick)
	return e, strings.TrimSpace(which + " " + alias)
}

// libSuggestAction is a search suggestion's button for g.
func libSuggestAction(v *libraryPage, g libGroup) libAction { return v.suggestAction(g) }

// libSettingsMenu is the menu of each installed version's settings.
func libSettingsMenu(v *libraryPage, installed []pluginlib.Entry) []MenuItem {
	return v.settingsMenu(installed)
}

// benchChecked reports a bench pick that checked what the plugin does.
func benchChecked(p pluginbench.Pick) bool { return p.Checked }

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

// Preferences > Plugin library is one tab for both systems: it merges the
// release's Taut and Slick entries (each tagged with its system, grouped by
// category), installs each into its own system after checking its sha256
// (Taut: one bundle; Slick: renderer, then the privileged half), offers an
// update when the release's bundle changes, and refuses a tampered one.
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
	pm.selectTab(libraryTabID) // the old Library tab: Plugins > Browse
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
	if pm.section != pluginsTabID || pm.plugins == nil || pm.plugins.mode != "browse" {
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

	// one list, both systems, Taut's and Slick's category order, by name within one
	es := libraryEntries(lp.ix)
	var got []string
	for _, e := range es {
		got = append(got, e.System+":"+e.ID+"@"+libCategory(e).Label)
	}
	want := []string{"slick:LibSlick@Messages", "taut:LibTest@Messages", "slick:LibOff@Privacy", "taut:LibOther@Fun", "slick:LibClub@Hack Club"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("entries\n got %v\nwant %v", got, want)
	}
	counts := func() map[string]int {
		m := map[string]int{}
		for _, f := range lp.chips() { // the current index
			m[f.ID] = f.Count
		}
		return m
	}
	if c := counts(); c["all"] != 5 || c["taut"] != 2 || c["slick"] != 3 || c["installed"] != 0 || c["updates"] != 0 {
		t.Errorf("filters %v", c)
	}
	if lp.sourceLine() != "<https://github.com/jeremy46231/taut/tree/6fe5123e3b4cffaa|Taut 6fe5123> and <https://github.com/3kh0/slick/tree/f52d55dbd458feb0|Slick f52d55d>" {
		t.Errorf("source line %q", lp.sourceLine())
	}
	if c := (creditResolver{}).libraryCredit(es[1]); c != "Jeremy, Rowan" { // outside the Hack Club Slack: names, never links
		t.Errorf("taut credit %q", c)
	}
	if c := (creditResolver{hc: true}).libraryCredit(es[1]); c != "<@U06UYA5GMB5|Jeremy>, <@U080A3QP42C|Rowan>" {
		t.Errorf("taut credit in the Hack Club Slack %q", c)
	}
	if c := (creditResolver{}).libraryCredit(es[0]); c != "synthetic-dev" {
		t.Errorf("slick credit (contributors) %q", c)
	}
	lp.s.filter = pluginlib.Slick
	for _, g := range libraryGroups(es) {
		if lp.matches(g, nil) != (g.first().System == pluginlib.Slick) {
			t.Errorf("Slick filter: %s/%s", g.first().System, g.first().ID)
		}
	}
	lp.s.filter = "all"
	// the search matches names and descriptions, never a category or a
	// system name alone ("Lib Slick" is under Messages)
	if !libraryMatches(es[0], []string{"slick"}) || libraryMatches(es[0], []string{"slick", "messages"}) || libraryMatches(es[1], []string{"slick"}) {
		t.Error("the search matched on a category or system name, or missed a name")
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
		if lp.status[k] != "Installed and turned on." {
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
	if c := counts(); c["installed"] != 2 || c["updates"] != 0 {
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
	pm.plugins.s.query.SetText("slick") // the search Installed and Browse share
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

	// Settings on an installed entry opens its system's own page under Plugins
	pm.selectTab("taut:LibTest")
	if pm.section != pluginsTabID || pm.taut.screen != "plugin" || pm.taut.plugin != "LibTest" {
		t.Errorf("taut settings: section %q screen %q plugin %q", pm.section, pm.taut.screen, pm.taut.plugin)
	}
	r.frame(dialog)
	pm.selectTab("slick_plugins:LibSlick")
	r.frame(dialog)
	if pm.section != pluginsTabID || pm.plugins.s.open != "LibSlick" || pm.taut.screen == "plugin" {
		t.Errorf("slick settings: section %q open %q (taut screen %q)", pm.section, pm.plugins.s.open, pm.taut.screen)
	}
	// both installed plugins are in the merged Installed list, tagged
	var merged []string
	for _, u := range pm.plugins.installed() {
		merged = append(merged, u.System+":"+u.ID)
	}
	if got := strings.Join(merged, " "); !strings.Contains(got, "taut:LibTest") || !strings.Contains(got, "slick:LibSlick") {
		t.Errorf("installed list %q", got)
	}
	// and the old Library tab id comes back to Plugins > Browse
	pm.plugins.s.open = ""
	pm.plugins.setMode("installed")
	pm.selectTab(libraryTabID)
	if pm.section != pluginsTabID || pm.plugins.mode != "browse" {
		t.Errorf("Taut's library row: section %q mode %q", pm.section, pm.plugins.mode)
	}
}

func TestPluginCreditMentionsCases(t *testing.T) {
	t.Run("PluginCreditMentions", testPluginCreditMentions)
	t.Run("GroupCreditDedupes", testGroupCreditDedupes)
}

// Plugin credits draw as Slack user mentions (plugin_credit.go): a Slack
// id from the data in the Hack Club Slack (or wherever that member is
// loaded), a unique member name match for people the data names without
// one, and plain text, never a link, for anyone else.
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
	if got := hc.tautAuthors(pl); got != "<@U06UYA5GMB5|Jeremy>, adryd, A &lt;b&gt;" {
		t.Errorf("hack club: %q", got)
	}
	if got := here.tautAuthors(pl); got != "Jeremy, adryd, A &lt;b&gt;" { // Taut's Jeremy isn't U0WORK0001
		t.Errorf("elsewhere: %q", got)
	}
	old := taut.PluginInfo{AuthorsMrkdwn: "<@U06UYA5GMB5>, <@U0NOBODY01|Someone>, <@U0NOBODY02>"}
	if got := here.tautAuthors(old); got != "Jeremy, Someone, a Hack Club Slack member" {
		t.Errorf("mrkdwn elsewhere: %q", got)
	}
	if got := hc.tautAuthors(old); got != "<@U06UYA5GMB5|Jeremy>, <@U0NOBODY01|Someone>, <@U0NOBODY02>" {
		t.Errorf("mrkdwn in the Hack Club Slack: %q", got)
	}
	// contributors and Slick's names: one live human member with the name
	e := pluginlib.Entry{Contributors: []string{"echo example", "Twin", "Gone", "Botty", "Nobody Here"}}
	if got := here.libraryCredit(e); got != "<@U0ECHO0001|echo example>, Twin, Gone, Botty, Nobody Here" {
		t.Errorf("contributors: %q", got)
	}
	// an id the data carries that this workspace has; a /team/ URL
	e = pluginlib.Entry{Authors: []pluginlib.Author{{Name: "Echo", SlackID: "U0ECHO0001"}, {Name: "Paige", URL: "https://acme.slack.com/team/U0PAGE0001"},
		{Name: "Ghost", URL: "https://acme.slack.com/team/U0NOPE0001"}, {Name: "Club", URL: "https://hackclub.slack.com/team/U0CLUB0001"}, {Name: "Site", URL: "https://example.com"}}}
	if got := here.libraryCredit(e); got != "<@U0ECHO0001|Echo>, <@U0PAGE0001|Paige>, Ghost, Club, Site" {
		t.Errorf("ids here: %q", got)
	}
	if got := hc.libraryCredit(e); got != "<@U0ECHO0001|Echo>, <@U0PAGE0001|Paige>, Ghost, <@U0CLUB0001|Club>, Site" {
		t.Errorf("ids in the Hack Club Slack: %q", got)
	}
	if got := here.mrkdwn("<@U0ECHO0001>, Paige and <@U0NOBODY03|Nemo>"); got != "<@U0ECHO0001|Echo>, <@U0PAGE0001|Paige>, Nemo" {
		t.Errorf("slick authors: %q", got)
	}
	for _, got := range []string{here.tautAuthors(pl), hc.tautAuthors(pl), here.libraryCredit(e), hc.libraryCredit(e)} {
		if strings.Contains(got, "http") {
			t.Errorf("a credit links somewhere: %q", got)
		}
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

// The search suggestions (Preferences > Plugins with nothing installed
// that matches) rank the library's plugins by how they match: the name's
// start, a word of the name, the name, then a word of the description.
// A category's or an author's name alone is no match (Karim, α.37:
// "message" suggested everything filed under Messages). Names and
// descriptions are the published library's.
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
		for _, g := range rankGroups(groups, strings.Fields(q), nil) {
			out = append(out, g.first().Name)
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
		{"is", nil}, // under 3 letters a description word doesn't count
	} {
		if got := names(c.q); strings.Join(got, ", ") != strings.Join(c.want, ", ") {
			t.Errorf("%q: %q, want %q", c.q, got, c.want)
		}
	}
	// "See all N results" counts the same rows the library's search shows
	lp := &libraryPage{s: &slickPage{filter: "all"}}
	n := 0
	for _, g := range groups {
		if lp.matches(g, []string{"message"}) {
			n++
		}
	}
	if want := len(names("message")); n != want {
		t.Errorf("the library's search shows %d rows for \"message\", the suggestions count %d", n, want)
	}
}

func TestLibraryCases(t *testing.T) {
	t.Run("InstallTurnsOn", testLibraryInstallTurnsOn)
	t.Run("DifferingVersionsAsk", testLibraryDifferingVersionsAsk)
}

// Install turns a plugin on at once, from the library and from its search
// suggestions alike, but one that doesn't work in Clack (its ❌ row in
// docs/PLUGINS-live-*.md: pluginlib.CompatOf) installs and stays off.
// Its line is on the library row and the suggestion before Install.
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

	lp := newLibraryPage(a, nil)
	defer lp.close()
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
	groups := libraryGroups(es)
	var bh libGroup
	for _, g := range groups {
		if g.first().ID == "BetterHuddles" {
			bh = g
		}
	}
	const line = "Doesn't work in Clack: needs browser WebRTC"
	if got := drawn(func() { lp.row(gtx, 600, bh) }); !strings.Contains(got, line) {
		t.Errorf("the library row doesn't say %q before Install: %q", line, got)
	}
	pp := &pluginsPage{a: a, s: newSlickPage(a), taut: newTautPage(a), lib: lp}
	if got := drawn(func() { pp.suggestionRow(gtx, 600, bh) }); !strings.Contains(got, line) {
		t.Errorf("the suggestion doesn't say %q before Install: %q", line, got)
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
	if st := lp.status["slick/MentionProfiles"]; st != "Installed and turned on." {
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
	g := libGroup{Entries: []pluginlib.Entry{
		{System: pluginlib.Taut, Authors: []pluginlib.Author{{Name: "Jeremy", SlackID: "U06UYA5GMB5"}, {Name: "Rowan", SlackID: "U080A3QP42C"}}},
		{System: pluginlib.Slick, Authors: []pluginlib.Author{{Name: "rowan", SlackID: "U080A3QP42C"}, {Name: "Alex"}}},
		{System: pluginlib.Slick, Contributors: []string{"alex example", "Jeremy", "Nemo", "nemo"}},
	}}
	hc, here := creditResolver{s: st, hc: true}, creditResolver{s: st}
	if got := groupCredit(hc, g); got != "<@U06UYA5GMB5|Jeremy>, <@U080A3QP42C|Rowan>, <@U0ALEX0001|Alex>, Nemo" {
		t.Errorf("hack club: %q", got)
	}
	if got := groupCredit(here, g); got != "Jeremy, Rowan, <@U0ALEX0001|Alex>, Nemo" {
		t.Errorf("elsewhere: %q", got)
	}
	if got := here.mrkdwn("<@U0ALEX0001>, Alex and <@U0ALEX0001|Alex Example>"); got != "<@U0ALEX0001|Alex>" {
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
	// pane opens Preferences > Plugins (its Installed list); draw draws a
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
		if pm.plugins.mode != "installed" {
			t.Fatalf("the pane opened on %q, not its Installed list", pm.plugins.mode)
		}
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
		// Browse lists the new plugin with no click and no second request
		pm.plugins.setMode("browse")
		var text string
		for range 5 {
			text = draw()
		}
		if !strings.Contains(text, "Lib Slick") {
			t.Errorf("Browse doesn't list the new plugin:\n%s", text)
		}
		if n := ls.asked("index.json"); n != 1 {
			t.Errorf("after Browse the index was asked for %d times, want 1", n)
		}
	})

	t.Run("fresh copy", func(t *testing.T) {
		ls, a := setup(t, time.Minute)
		pm, draw := pane(t, a)
		for range 5 {
			draw()
		}
		pm.plugins.setMode("browse")
		var text string
		for range 5 {
			text = draw()
		}
		lp := pm.plugins.lib
		if n := ls.asked("index.json"); n != 0 || lp.loading {
			t.Fatalf("a minute-old copy sent %d requests (loading %v)", n, lp.loading)
		}
		if lp.ix == nil || has(lp.ix, "LibSlick") || strings.Contains(text, "Lib Slick") || !strings.Contains(text, "Another Example") {
			t.Fatalf("Browse doesn't show the copy on disk:\n%s", text)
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
		until(t, "Browse's new row", draw, func() bool { return strings.Contains(draw(), "Lib Slick") })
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
		pm.plugins.setMode("browse")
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
			t.Error("Browse doesn't show Refresh's error")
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
		pm.selectTab(libraryTabID) // Plugins > Browse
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
// Slick version has profile pictures, Taut's doesn't) gets no pick. The
// row says how they differ, Install opens the choice instead of
// installing, and the choice has no "(recommended)", each version saying
// what it has (Karim, 2026-12-18: "if its not the exact same thing it
// should say, hey taut has no pfps and slick has pfps which one do u
// want").
func testLibraryDifferingVersionsAsk(t *testing.T) {
	a, _ := ttApp(t, t.TempDir())
	ix := &pluginlib.Index{Schema: 1, Plugins: []pluginlib.Entry{
		{System: pluginlib.Taut, ID: "BetterTypingIndicator", Name: "Better Typing Indicator", Category: "messageBox", File: pluginlib.File{SHA256: "t"}},
		{System: pluginlib.Slick, ID: "BetterTypingIndicator", Name: "Better Typing Indicator", Category: "people", File: pluginlib.File{SHA256: "s"}},
	}}
	v := newLibraryPage(a, nil)
	defer v.close()
	v.ix = ix
	v.bench = pluginbench.Load() // its pick (Taut's, the smaller bundle) mustn't decide
	v.hosts = func(sys string) (libraryHost, bool) {
		return libraryHost{
			installed: func(string) (string, string) { return "", "" },
			install:   func(ctx context.Context, e pluginlib.Entry, code, main []byte, update bool) error { return nil },
		}, true
	}
	gs := libraryGroups(libraryEntries(ix))
	if len(gs) != 1 || len(gs[0].Entries) != 2 {
		t.Fatalf("not one row of both versions: %+v", gs)
	}
	g := gs[0]
	if _, line := libFace(v, g); !strings.Contains(line, "differ") || !strings.Contains(line, "profile pictures") {
		t.Errorf("the row says %q, want how the versions differ", line)
	}
	act := v.action(g)
	if act.label != "Install" || act.do == nil {
		t.Fatalf("action %q (do %v)", act.label, act.do != nil)
	}
	act.do()
	for _, e := range g.Entries {
		if v.busy[libKey(e)] {
			t.Errorf("Install installed %s's version without asking", e.System)
		}
	}
	items := v.installMenu(v.installChoices(g))
	if len(items) != 3 {
		t.Fatalf("menu %+v", items)
	}
	for _, it := range items[1:] {
		if strings.Contains(it.Label, "recommended") {
			t.Errorf("recommends one of two different plugins: %+v", it)
		}
	}
	got := map[string]string{}
	for _, it := range items[1:] {
		got[it.Label] = it.Subtitle
	}
	if !strings.Contains(got["Taut"], "no profile pictures") || !strings.Contains(got["Slick"], "profile pictures") || strings.Contains(got["Slick"], "no profile") {
		t.Errorf("the choice doesn't say what each has: %+v", got)
	}
}

// TestLibraryInstallPick: Install never asks which version of a plugin
// both running systems have (Karim, 2026-11-23: "is this not the same
// shit? just download the best thing"); it installs installPick's, and
// the row says which and why in one line:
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
// The chevron's "Install for" menu still offers each version, the pick
// first, "(recommended)", with why; a search suggestion's Install is the
// pick too.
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
	v := newLibraryPage(a, nil)
	defer v.close()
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
		// the row's line: which and why
		_, line := libFace(v, g)
		if want := "Install adds " + systemName(c.system) + "'s version: "; !strings.HasPrefix(line, want) || !strings.Contains(line, c.why) {
			t.Errorf("%s's row says %q, want %q… %q", c.row, line, want, c.why)
		}
		// Install installs it, never asking; the chevron offers both; a
		// search suggestion's Install is the same, with no chevron
		act := v.action(g)
		if act.label != "Install" || act.do == nil || act.menu == nil {
			t.Fatalf("%s: %q (do %v, menu %v), want Install with its chevron", c.row, act.label, act.do != nil, act.menu != nil)
		}
		if s := libSuggestAction(v, g); s.label != "Install" || s.menu != nil {
			t.Errorf("%s's search suggestion: %q (menu %v), want Install", c.row, s.label, s.menu != nil)
		}
		// it starts installing the pick, and only it (installEntry marks
		// what it installs busy before its download)
		act.do()
		for _, e := range g.Entries {
			if busy := v.busy[libKey(e)]; busy != (e.System == w.System) {
				t.Errorf("%s: Install left %s's version busy %v", c.row, e.System, busy)
			}
		}
		items := v.installMenu(v.installChoices(g))
		if len(items) != 3 || items[0].Label != "Install for" || !items[0].Disabled {
			t.Fatalf("%s's menu %+v", c.row, items)
		}
		if items[1].Label != systemName(c.system)+" (recommended)" || !strings.Contains(strings.ToLower(items[1].Subtitle), strings.ToLower(c.why)) {
			t.Errorf("%s's menu, its first row %+v", c.row, items[1])
		}
		if strings.Contains(items[2].Label, "recommended") {
			t.Errorf("%s's menu recommends both: %+v", c.row, items[2])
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
		{"taut/Ghost", "Ghost", "Not in the plugin Library", true, false},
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
	for _, want := range []string{"From Slick", "From Taut", "Better Huddles", "Not in the plugin Library", "MyTaut (off there) (its own file)"} {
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
