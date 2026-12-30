package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/some-du6e/clack/internal/pluginbench"
	"github.com/some-du6e/clack/internal/pluginlib"
)

// The plugin library is every official Taut and Slick plugin from the
// Clack repo's `plugins` release (internal/pluginlib), each built
// unmodified by its project's own build: the rows of Preferences > Plugins
// (plugins_prefs.go) that aren't installed yet, and the updates of those
// that are. A plugin both systems have is one row, under one name or names
// of their own (pluginlib.Pairs, docs/PLUGINS.md's pair table); its switch
// installs the better version (installPick: the one that works in Clack,
// then the plugin bench's pick, internal/pluginbench and
// docs/PLUGIN-BENCH.md, then Slick's) and its page has both. An installed
// one is an ordinary user plugin in that system's plugins/ dir.

var (
	pluginLibMu sync.Mutex
	pluginLibs  = map[string]*pluginlib.Library{} // by index URL
)

// pluginLibURL is the index the Library reads: CLACK_PLUGIN_LIBRARY (a URL,
// or "off"), else the published one.
func pluginLibURL() string {
	if u := strings.TrimSpace(os.Getenv("CLACK_PLUGIN_LIBRARY")); u != "" {
		if u == "off" {
			return ""
		}
		return u
	}
	return pluginlib.DefaultIndexURL
}

// pluginLib is the shared Library (no I/O until the Library tab opens);
// nil when the Library is turned off (or in offline demo mode without an
// explicit CLACK_PLUGIN_LIBRARY override).
func (a *App) pluginLib() *pluginlib.Library {
	if a.opts.Demo != "" && strings.TrimSpace(os.Getenv("CLACK_PLUGIN_LIBRARY")) == "" {
		return nil
	}
	u := pluginLibURL()
	if u == "" {
		return nil
	}
	pluginLibMu.Lock()
	defer pluginLibMu.Unlock()
	if l := pluginLibs[u]; l != nil {
		return l
	}
	dir := ""
	if a.opts.ConfigDir != "" {
		dir = filepath.Join(a.opts.ConfigDir, "cache", "plugin-library")
	}
	l := pluginlib.New(pluginlib.Options{IndexURL: u, CacheDir: dir})
	pluginLibs[u] = l
	return l
}

// libraryHost is what a plugin system gives the Library.
type libraryHost struct {
	// installed reports the hex sha256 of an installed plugin's files ("" = none)
	installed func(id string) (code, main string)
	// install imports a downloaded entry (update: replace the installed one)
	install func(ctx context.Context, e pluginlib.Entry, code, main []byte, update bool) error
	// enable turns an installed plugin on (nil: installs stay as they are)
	enable func(ctx context.Context, id string) error
}

// libraryPage is the plugin library as Preferences > Plugins has it.
type libraryPage struct {
	a       *App
	ix      *pluginlib.Index
	loading bool
	loadErr string
	busy    map[string]bool   // libKey → installing
	status  map[string]string // libKey → last result
	failed  map[string]bool   // status is an error
	rev     uint64            // moves with ix, busy and status

	// hosts overrides the systems' install paths (tests)
	hosts func(system string) (libraryHost, bool)
	// bench overrides the baked-in plugin bench data (tests)
	bench *pluginbench.Data

	// states are the entries' install states by libKey, read through their
	// hosts (each read opens the plugin's files and hashes them) once, and
	// again only when statesFor moves: a plugin system starts or stops, or
	// its installed plugins change (an install, an update, a removal:
	// PluginsGen). Scrolling read the files of all 71 every frame.
	states    map[string]pluginlib.State
	statesFor libStatesKey
	// groups is libraryGroups of groupsOf's entries, built once an index
	groups   []libGroup
	groupsOf *pluginlib.Index

	// ptrIn, ptrDown: the pointer is over the Plugins pane, a press is
	// down there (pluginsPage.trackPointer). A refreshed index waits
	// while either holds (follow): rows never move under a click
	ptrIn, ptrDown bool
}

// libStatesKey is what the install states were read under.
type libStatesKey struct {
	up        [2]bool // Taut, Slick running
	taut, sli uint64  // their PluginsGens
	ix        *pluginlib.Index
}

func newLibraryPage(a *App) *libraryPage {
	return &libraryPage{a: a, busy: map[string]bool{}, status: map[string]string{}, failed: map[string]bool{}}
}

// setStatus is how e's last install went ("" for nothing to say).
func (v *libraryPage) setStatus(e pluginlib.Entry, status string, failed bool) {
	v.status[libKey(e)], v.failed[libKey(e)] = status, failed
	v.rev++
}

// setIndex shows ix (its rows and states are made again, even when it's
// the one shown).
func (v *libraryPage) setIndex(ix *pluginlib.Index) {
	v.ix, v.groups, v.states = ix, nil, nil
	v.rev++
}

// libKey names an entry across both systems (ids may repeat: Taut and
// Slick both have a WhoReacted).
func libKey(e pluginlib.Entry) string { return e.System + "/" + e.ID }

// libraryEntries is the index's entries of both systems, grouped by the
// shared category (plugin_categories.go) in its order, by name within one.
func libraryEntries(ix *pluginlib.Index) []pluginlib.Entry {
	if ix == nil {
		return nil
	}
	out := append(ix.For(pluginlib.Taut), ix.For(pluginlib.Slick)...)
	sort.SliceStable(out, func(i, j int) bool {
		ci, cj := categoryRank(libCategory(out[i]).Key), categoryRank(libCategory(out[j]).Key)
		if ci != cj {
			return ci < cj
		}
		if ni, nj := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name); ni != nj {
			return ni < nj
		}
		return out[i].System < out[j].System // Slick before Taut ("slick" < "taut")
	})
	return out
}

// libCategory is an entry's shared category.
func libCategory(e pluginlib.Entry) pluginCategory { return sharedCategory(e.System, e.ID, e.Category) }

// host is an entry's system: where Install puts it and how it's found.
func (v *libraryPage) host(system string) (libraryHost, bool) {
	if v.hosts != nil {
		return v.hosts(system)
	}
	switch system {
	case pluginlib.Taut:
		t := v.a.Taut()
		if t == nil {
			return libraryHost{}, false
		}
		return libraryHost{
			installed: func(id string) (string, string) { return t.InstalledSHA256(id), "" },
			install: func(ctx context.Context, e pluginlib.Entry, code, _ []byte, update bool) error {
				replacing := ""
				if update {
					replacing = e.ID
				}
				_, err := t.Import(ctx, code, replacing)
				return err
			},
			enable: func(ctx context.Context, id string) error { return t.SetEnabled(ctx, id, true) },
		}, true
	case pluginlib.Slick:
		s := v.a.Slick()
		if s == nil {
			return libraryHost{}, false
		}
		return libraryHost{
			installed: s.InstalledSHA256,
			// the renderer first, then its privileged half
			install: func(ctx context.Context, e pluginlib.Entry, code, main []byte, _ bool) error {
				if _, err := s.Import(ctx, code); err != nil {
					return err
				}
				if main != nil {
					if _, err := s.Import(ctx, main); err != nil {
						return err
					}
				}
				return nil
			},
			enable: func(ctx context.Context, id string) error { return s.SetEnabled(ctx, id, true) },
		}, true
	}
	return libraryHost{}, false
}

// state is an entry's install state in its system (NotInstalled when the
// system isn't running), read once until the systems change (states).
func (v *libraryPage) state(e pluginlib.Entry) pluginlib.State {
	if k := v.statesKey(); k != v.statesFor || v.states == nil {
		v.states, v.statesFor = map[string]pluginlib.State{}, k
	}
	key := libKey(e)
	if st, ok := v.states[key]; ok {
		return st
	}
	st := pluginlib.NotInstalled
	if h, ok := v.host(e.System); ok {
		c, m := h.installed(e.ID)
		st = pluginlib.StateOf(e, c, m)
	}
	v.states[key] = st
	return st
}

// statesKey is libStatesKey now.
func (v *libraryPage) statesKey() libStatesKey {
	k := libStatesKey{ix: v.ix}
	if v.hosts != nil {
		_, k.up[0] = v.hosts(pluginlib.Taut)
		_, k.up[1] = v.hosts(pluginlib.Slick)
	} else {
		k.up = [2]bool{v.a.Taut() != nil, v.a.Slick() != nil}
	}
	if t := v.a.Taut(); t != nil {
		k.taut = t.PluginsGen()
	}
	if s := v.a.Slick(); s != nil {
		k.sli = s.PluginsGen()
	}
	return k
}

// allGroups is libraryGroups(libraryEntries(v.ix)), built once an index.
func (v *libraryPage) allGroups() []libGroup {
	if v.groupsOf != v.ix || v.groups == nil && v.ix != nil {
		v.groups, v.groupsOf = libraryGroups(libraryEntries(v.ix)), v.ix
	}
	return v.groups
}

// The Library's index refreshes itself (Karim, 2026-11-23: "should auto
// refresh idk"): a copy older than libraryTTL is fetched again when the
// Plugins pane shows it, when the window comes to the front, and by the
// hourly check (libraryLoop); Refresh forces one. One request at a time,
// held back after a failure (pluginlib.Library.Refresh).
const (
	libraryTTL   = 15 * time.Minute
	libraryEvery = time.Hour
)

// load shows the Library's index: the copy Clack has at once, then a fresh
// one when that's past libraryTTL, or whatever its age with force (the
// Refresh button). A failure shows only when there's no index to show, or
// the user asked (force).
func (v *libraryPage) load(force bool) {
	if v.loading {
		return
	}
	a := v.a
	lib := a.pluginLib()
	if lib == nil {
		if a.opts.Demo != "" && strings.TrimSpace(os.Getenv("CLACK_PLUGIN_LIBRARY")) == "" {
			v.loadErr = ""
			return
		}
		v.loadErr = "The plugin library is turned off (CLACK_PLUGIN_LIBRARY=off)."
		return
	}
	if v.ix == nil {
		if ix := lib.Cached(); ix != nil {
			v.setIndex(ix)
		}
	}
	started := lib.Refresh(libraryTTL, force, func(ix *pluginlib.Index, err error) {
		a.Post(func() {
			v.loading = false
			if err != nil {
				if force || v.ix == nil {
					v.loadErr = err.Error()
				}
			} else {
				v.loadErr = ""
				v.setIndex(ix)
			}
			a.Invalidate()
		})
	})
	if started {
		v.loading, v.loadErr = true, ""
	}
}

// follow is the Plugins pane's hold on the index, for every frame it
// draws: the copy Clack has at once (and a request when there's none),
// what a refresh the page didn't start brought (the hourly check's, the
// window's focus), and a fresh one asked for once the one shown is past
// libraryTTL, so the pane shows updated plugins with no click. Cheap once
// the cache has been read.
func (v *libraryPage) follow() {
	if v.loading {
		return
	}
	if v.ix == nil && v.loadErr == "" {
		v.load(false)
		return
	}
	lib := v.a.pluginLib()
	if lib == nil {
		return
	}
	// a newer index (a refresh the page didn't start) is taken once the
	// pointer is off the pane and no press is down: a row it adds above
	// another, or an Update in a Settings button's place, would otherwise
	// take a click meant for what was drawn there
	if c := lib.Cached(); c != nil && c != v.ix && !v.ptrIn && !v.ptrDown {
		v.loadErr = "" // an earlier failure's notice goes with it
		v.setIndex(c)
	}
	v.load(false)
}

// refreshing reports whether an index request is out: the page's own, or
// one in the background (Refresh waits for it).
func (v *libraryPage) refreshing() bool {
	if v.loading {
		return true
	}
	lib := v.a.pluginLib()
	return lib != nil && lib.Refreshing()
}

// refreshLibrary is the background refresh: the Library's index fetched
// again when it's past libraryTTL, only once the Library has been used (an
// index is cached), so nobody who never opened it gets the requests. Off
// the UI goroutine (the first read of the cache reads a file).
func (a *App) refreshLibrary() {
	lib := a.pluginLib()
	if lib == nil || lib.Cached() == nil {
		return
	}
	lib.Refresh(libraryTTL, false, func(*pluginlib.Index, error) { a.Invalidate() })
}

// libraryLoop is the hourly background refresh, until stop closes (the
// window's end: Run).
func (a *App) libraryLoop(stop <-chan struct{}) {
	t := time.NewTicker(libraryEvery)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			a.refreshLibrary()
		}
	}
}

// installEntry downloads e (sha256-checked) and installs it in its system,
// turned on unless it doesn't work in Clack; update replaces the installed
// one and leaves its switch alone.
func (v *libraryPage) installEntry(e pluginlib.Entry, update bool) { v.installThen(e, update, nil) }

// installThen is installEntry; then runs once it worked (UI goroutine).
func (v *libraryPage) installThen(e pluginlib.Entry, update bool, then func()) {
	k := libKey(e)
	if v.busy[k] {
		return
	}
	h, ok := v.host(e.System)
	a := v.a
	v.busy[k] = true
	v.setStatus(e, "", false)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		var code, main []byte
		err := errors.New("the plugin library is turned off")
		if !ok {
			err = fmt.Errorf("%s plugins start once %s has signed in to Slack", systemName(e.System), AppName)
		} else if lib := a.pluginLib(); lib != nil {
			code, main, err = lib.Download(ctx, e)
		}
		if err == nil {
			err = h.install(ctx, e, code, main, update)
		}
		// one that doesn't work in Clack stays off: its row says why
		works := entryLimit(e, e.UpstreamDisabled).Status != pluginlib.CompatBroken
		if err == nil && !update && works && h.enable != nil {
			err = h.enable(ctx, e.ID)
		}
		a.Post(func() {
			delete(v.busy, k)
			v.states = nil // the system's PluginsGen moves too; a failed install may have left files
			switch {
			case err != nil:
				v.setStatus(e, err.Error(), true)
			case update:
				v.setStatus(e, "Updated.", false)
			case !works:
				v.setStatus(e, "Installed and left off: it doesn't work in "+AppName+".", false)
			default:
				v.setStatus(e, "Enabled.", false)
			}
			if err == nil && then != nil {
				then()
			}
			a.Invalidate()
		})
	}()
}

func systemName(sys string) string {
	if sys == pluginlib.Slick {
		return "Slick"
	}
	return "Taut"
}

// libGroup is one Library listing: a plugin, in one system or in both
// (many plugins exist in Taut and in Slick, most under one name, some
// under names of their own: Taut's No Tracking is Slick's No Track).
type libGroup struct {
	Entries []pluginlib.Entry // in libraryEntries order: Taut before Slick
}

func (g libGroup) first() pluginlib.Entry { return g.Entries[0] }

// libNameKey is the name a plugin is listed under ("Clear URLs" and
// "ClearURLs" are one).
func libNameKey(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r > 0x7f {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// libraryGroups lists each plugin once: entries with the same name share a
// row, and so do the ids of a plugin with a name of its own in each system
// (pluginlib.Pairs, docs/PLUGINS.md's pair table: the one source of
// pairs; bench.json follows it, TestBenchPairsAreLibraryRows).
func libraryGroups(entries []pluginlib.Entry) []libGroup {
	// entries join by name and by pair, each row at its earliest entry
	root := make([]int, len(entries))
	for i := range root {
		root[i] = i
	}
	find := func(i int) int {
		for root[i] != i {
			root[i] = root[root[i]]
			i = root[i]
		}
		return i
	}
	join := func(i, j int) {
		if a, b := find(i), find(j); a != b {
			root[max(a, b)] = min(a, b)
		}
	}
	byName, byID, byFoldID := map[string]int{}, map[string]int{}, map[string]int{}
	for i, e := range entries {
		k := libNameKey(orStr(e.Name, e.ID))
		if j, ok := byName[k]; ok {
			join(j, i)
		} else {
			byName[k] = i
		}
		if ik := libNameKey(e.ID); ik != "" {
			if j, ok := byFoldID[ik]; ok {
				if entries[j].System != e.System {
					join(j, i)
				}
			} else {
				byFoldID[ik] = i
			}
		}
		byID[libKey(e)] = i
	}
	for _, p := range pluginlib.Pairs() {
		i, ok := byID[pluginlib.Taut+"/"+p.Taut]
		j, ok2 := byID[pluginlib.Slick+"/"+p.Slick]
		if ok && ok2 {
			join(i, j)
		}
	}
	var out []libGroup
	at := map[int]int{}
	for i, e := range entries {
		r := find(i)
		if k, ok := at[r]; ok {
			out[k].Entries = append(out[k].Entries, e)
			continue
		}
		at[r] = len(out)
		out = append(out, libGroup{Entries: []pluginlib.Entry{e}})
	}
	for i := range out { // Taut first within a row
		sort.SliceStable(out[i].Entries, func(a, b int) bool {
			return out[i].Entries[a].System == pluginlib.Taut && out[i].Entries[b].System != pluginlib.Taut
		})
	}
	// a row sits under its first (Taut) entry's category
	sort.SliceStable(out, func(i, j int) bool {
		if ri, rj := categoryRank(libCategory(out[i].first()).Key), categoryRank(libCategory(out[j].first()).Key); ri != rj {
			return ri < rj
		}
		return strings.ToLower(out[i].first().Name) < strings.ToLower(out[j].first().Name)
	})
	return out
}

// groupStates are the states of a row's entries.
func (v *libraryPage) groupStates(g libGroup) (installed, updates []pluginlib.Entry) {
	for _, e := range g.Entries {
		switch v.state(e) {
		case pluginlib.Installed:
			installed = append(installed, e)
		case pluginlib.UpdateAvailable:
			installed = append(installed, e)
			updates = append(updates, e)
		}
	}
	return installed, updates
}

// installChoices are a row's entries Install can put in a running system.
func (v *libraryPage) installChoices(g libGroup) []pluginlib.Entry {
	var out []pluginlib.Entry
	for _, e := range g.Entries {
		if _, ok := v.host(e.System); ok {
			out = append(out, e)
		}
	}
	return out
}

// libraryRank is how well words match a plugin: the worst of each word's
// match, -1 when one of them doesn't match. A word matches the name it
// starts (0), a word of the name it starts (1), somewhere in the name
// (2; the name without spaces counts, so "clearurls" is Clear URLs), or,
// from 3 letters, a word of the description it starts (3).
func libraryRank(e pluginlib.Entry, words []string) int {
	if len(words) == 0 {
		return 0
	}
	name := strings.ToLower(orStr(e.Name, e.ID))
	key := libNameKey(name)
	nameWords := searchWords(name)
	var descWords []string
	worst := 0
	for _, w := range words {
		wk := libNameKey(w)
		t := -1
		switch {
		case strings.HasPrefix(name, w) || wk != "" && strings.HasPrefix(key, wk):
			t = 0
		case wordStarts(nameWords, w):
			t = 1
		case strings.Contains(name, w) || wk != "" && strings.Contains(key, wk):
			t = 2
		case len([]rune(w)) >= 3:
			if descWords == nil {
				descWords = searchWords(plainMrkdwn(e.Description))
			}
			if wordStarts(descWords, w) {
				t = 3
			}
		}
		if t < 0 {
			return -1
		}
		worst = max(worst, t)
	}
	return worst
}

// home is the version a plugin's switch installs: the only running
// system's, or installPick's, else its first entry. The row is filed
// under it.
func (v *libraryPage) home(g libGroup) pluginlib.Entry {
	cs := v.installChoices(g)
	switch len(cs) {
	case 0:
		return g.first()
	case 1:
		return cs[0]
	}
	w, _ := v.installPick(cs)
	return w
}

// installPick is the version the switch puts in for a plugin more than one
// running system has, and why, in a few words for its page (Karim,
// 2026-11-23: "is this not the same shit? just download the best thing"):
//
//   - the version that works in Clack, by compat.go: fully, then partly,
//     then not at all. Working comes first, so a version that does nothing
//     never wins on its costs (library-dupes' review: Bring Back
//     Slackbot's Taut version did nothing and won on frame cost);
//   - of versions that work as well, the plugin bench's pick, the faster
//     or lighter one;
//   - with no bench data, Slick's, the recommended system.
//
// Installing never asks; the plugin's page still offers every version.
func (v *libraryPage) installPick(choices []pluginlib.Entry) (pluginlib.Entry, string) {
	switch len(choices) {
	case 0:
		return pluginlib.Entry{}, ""
	case 1:
		return choices[0], ""
	}
	status := func(e pluginlib.Entry) pluginlib.CompatStatus {
		return entryLimit(e, e.UpstreamDisabled).Status
	}
	best := status(choices[0])
	for _, e := range choices[1:] {
		best = min(best, status(e))
	}
	var tied []pluginlib.Entry
	for _, e := range choices {
		if status(e) == best {
			tied = append(tied, e)
		}
	}
	if len(tied) == 1 {
		w := tied[0]
		var others []string
		for _, e := range choices {
			if e.System != w.System {
				others = append(others, systemName(e.System)+"'s "+worksIn(status(e)))
			}
		}
		return w, "it " + worksIn(best) + " in Clack, " + strings.Join(others, ", ")
	}
	if p, ok := v.benchFor(tied); ok {
		for _, e := range tied {
			if e.System == p.Winner {
				why := benchCost(p) + " on the plugin bench"
				if !p.Exact {
					why += " (measured on an earlier build)"
				}
				return e, why
			}
		}
	}
	for _, e := range tied {
		if e.System == pluginlib.Slick {
			return e, "the recommended system (no plugin bench data)"
		}
	}
	return tied[0], ""
}

// worksIn is how a version works in Clack, in installPick's words.
func worksIn(s pluginlib.CompatStatus) string {
	switch s {
	case pluginlib.CompatOK:
		return "works fully"
	case pluginlib.CompatPartial:
		return "partly works"
	}
	return "doesn't work"
}

// benchFor is the plugin bench's result for a plugin offered as choices.
func (v *libraryPage) benchFor(choices []pluginlib.Entry) (pluginbench.Pick, bool) {
	d := v.bench
	if d == nil {
		d = pluginbench.Load()
	}
	es := make([]pluginbench.Entry, len(choices))
	for i, e := range choices {
		es[i] = pluginbench.Entry{System: e.System, ID: e.ID, SHA256: e.SHA256}
	}
	return d.For(es)
}

// benchCost is what the bench's pick won on, its first clause that's a
// cost ("3.0x faster to load", "smaller bundle (2.4 KB vs 6.1 KB)"), past
// what says both work ("no behaviour checks", "both load", "works fully in
// both", "same results (…)", "costs within noise"); else its reason as it
// is.
func benchCost(p pluginbench.Pick) string {
	for _, part := range strings.Split(strings.ReplaceAll(p.Reason, "; ", ", "), ", ") {
		switch c := strings.TrimSpace(part); {
		case c == "", c == "no behaviour checks", c == "both load", c == "costs within noise", c == "works fully",
			c == "works fully in both", strings.HasPrefix(c, "same results ("):
		default:
			return c
		}
	}
	if p.Reason != "" {
		return p.Reason
	}
	return "its pick"
}

// rowDescription is the shown version's own description; it does not fall
// back to another variant so per-variant copy never leaks across a pair.
func rowDescription(face pluginlib.Entry) string {
	return face.Description
}

// groupRank is a row's best libraryRank over its systems' entries.
func groupRank(g libGroup, words []string) int {
	best := -1
	for _, e := range g.Entries {
		if r := libraryRank(e, words); r >= 0 && (best < 0 || r < best) {
			best = r
		}
	}
	return best
}

// searchWords splits s into lower-case words: at anything but letters and
// digits, and where a capital follows a small letter ("DeArrow": de,
// arrow).
func searchWords(s string) []string {
	var out []string
	var b strings.Builder
	var prev rune
	flush := func() {
		if b.Len() > 0 {
			out = append(out, b.String())
			b.Reset()
		}
	}
	for _, r := range s {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && unicode.IsLower(prev):
			flush()
			b.WriteRune(unicode.ToLower(r))
		default:
			b.WriteRune(unicode.ToLower(r))
		}
		prev = r
	}
	flush()
	return out
}

// wordStarts reports whether one of words starts with w.
func wordStarts(words []string, w string) bool {
	for _, x := range words {
		if strings.HasPrefix(x, w) {
			return true
		}
	}
	return false
}

// sourceLine is "Taut 6fe5123 and Slick f52d55d" as mrkdwn links to the
// commits the library was built from.
func (v *libraryPage) sourceLine() string {
	if v.ix == nil {
		return ""
	}
	var parts []string
	for _, sys := range []string{pluginlib.Taut, pluginlib.Slick} {
		src, ok := v.ix.Sources[sys]
		if !ok {
			continue
		}
		name := orStr(src.Name, systemName(sys))
		c := shortSHA(src.Commit)
		if strings.HasPrefix(src.Repo, "https://") && src.Commit != "" {
			parts = append(parts, "<"+src.Repo+"/commit/"+src.Commit+"|"+name+" "+c+">")
		} else {
			parts = append(parts, strings.TrimSpace(name+" "+c))
		}
	}
	return strings.Join(parts, " and ")
}

// libDiff is how a plugin's Taut and Slick versions among es differ (pluginlib.DiffOf);
// ok is false when es hasn't both or they do the same thing.
func libDiff(es []pluginlib.Entry) (pluginlib.Diff, bool) {
	var t, s string
	for _, e := range es {
		switch e.System {
		case pluginlib.Taut:
			t = e.ID
		case pluginlib.Slick:
			s = e.ID
		}
	}
	if t == "" || s == "" {
		return pluginlib.Diff{}, false
	}
	return pluginlib.DiffOf(t, s)
}

// lowerFirst lower-cases s's first letter.
func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func shortSHA(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

func orStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
