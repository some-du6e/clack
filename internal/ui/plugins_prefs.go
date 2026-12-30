package ui

import (
	"context"
	"errors"
	"image"
	"image/color"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/gesture"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/pluginlib"
	"github.com/some-du6e/clack/internal/slick"
	"github.com/some-du6e/clack/internal/taut"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Clack runs Taut's and Slick's plugins side by side and shows them as one
// plugin system. After Slack's own Preferences tabs come:
//
//   - Plugins: every plugin of both systems in one list, installed or not
//     (library_prefs.go reads the ones to install), under rows to Bring
//     over your plugins, Advanced and About (taut_prefs.go). A row's switch
//     downloads a plugin the first time; the row opens its page
//     (plugin_detail.go), the same one for either system.
//   - Themes: Slick's themes page (slick_prefs.go).
//
// Plugins' own tabs follow, unchanged.

const (
	pluginsTabID        = "plugins"
	pluginSettingsTabID = "plugin_settings" // the old Plugin settings tab: Plugins > Advanced now
	themesTabID         = "slick_themes"    // Slick's own id for its themes tab
	libraryTabID        = "library"         // the old plugin library's: Plugins now
)

// pluginNav is Clack's plugin tabs, after a divider below Slack's.
var pluginNav = []navExtra{
	{id: pluginsTabID, label: "Plugins", icon: "apps"},
	{id: themesTabID, label: "Themes", icon: "paintbrush"},
}

// oldPluginTabs are the tab ids the plugin tabs had before they merged
// (Taut's, Slick's, the Library's, Plugin settings): opening one opens its
// new home.
var oldPluginTabs = map[string]string{
	"taut": pluginsTabID, "slick_plugins": pluginsTabID, "slick_install": pluginsTabID, libraryTabID: pluginsTabID,
	"slick": pluginsTabID, pluginSettingsTabID: pluginsTabID,
}

// ---- the list's rows ----

// offUpstream is the line of a plugin its own project has turned off.
const offUpstream = "Disabled upstream — currently broken"

// pluginItem is one row: a plugin, in one system or in both, installed or
// not.
type pluginItem struct {
	key   string // its home's, whichever version is installed
	group libGroup
	// home is the version Install puts in; the row is filed under it, so
	// installing the other one never moves the row. act is the version the
	// row shows: the one that is on, else the installed one, else home
	home, act   pluginlib.Entry
	title, desc string
	cat         pluginCategory
	limit       pluginlib.Compat  // how far it works in Clack
	inst        []pluginlib.Entry // the versions installed
	updates     []pluginlib.Entry // the versions with an update
	on          bool              // one of them is on
	options     bool              // act has settings to show
	problem     string            // why act isn't working
	busy        bool              // installing or updating
	status      string            // how the last install went
	failed      bool              // status is an error
	hackClub    bool              // Hack Club only
	offUpstream bool              // its project has turned it off
	credit      string            // "by Jeremy", "by Rowan +1"
	taut        *taut.PluginInfo  // act, installed in Taut
	slick       *slick.PluginInfo // act, installed in Slick
}

// blocked is a plugin that doesn't work and isn't installed: its row has
// Details in the switch's place.
func (it *pluginItem) blocked() bool {
	return it.limit.Status == pluginlib.CompatBroken && len(it.inst) == 0
}

// limited reports the Limited compatibility card.
func (it *pluginItem) limited() bool { return it.limit.Status != pluginlib.CompatOK }

// has reports whether the row is system's plugin id too.
func (it *pluginItem) has(system, id string) bool {
	return slices.ContainsFunc(it.group.Entries, func(e pluginlib.Entry) bool { return e.System == system && e.ID == id })
}

// entryLimit is how far e works in Clack, or that its project turned it off.
func entryLimit(e pluginlib.Entry, off bool) pluginlib.Compat {
	c := pluginlib.CompatOf(e.System, e.ID)
	if c.Status == pluginlib.CompatOK && off {
		return pluginlib.Compat{Status: pluginlib.CompatBroken, Line: offUpstream}
	}
	return c
}

// pluginItems makes the rows: each of the library's groups, then the
// installed plugins it doesn't have. ts and ss may be nil.
func (v *libraryPage) pluginItems(ts *taut.Settings, ss *slick.Settings, hackClub bool, cr creditResolver) []*pluginItem {
	tauts, slicks := map[string]*taut.PluginInfo{}, map[string]*slick.PluginInfo{}
	var own []pluginlib.Entry // the installed ones, as entries
	if ts != nil {
		for _, c := range ts.Categories {
			for i := range c.Plugins {
				pl := &c.Plugins[i]
				if !hackClub && pl.HackClubOnly {
					continue
				}
				tauts[pl.ID] = pl
				own = append(own, pluginlib.Entry{System: pluginlib.Taut, ID: pl.ID, Name: pl.Name, Description: pl.Description,
					Category: pl.Category, HackClubOnly: pl.HackClubOnly})
			}
		}
	}
	if ss != nil {
		for i := range ss.Plugins {
			pl := &ss.Plugins[i]
			slicks[pl.ID] = pl
			own = append(own, pluginlib.Entry{System: pluginlib.Slick, ID: pl.ID, Name: pl.Name, Description: pl.Description,
				Category: pl.Category, HackClubOnly: hackClubOnly(pl.Workspaces)})
		}
	}
	isOn := func(e pluginlib.Entry) bool {
		if e.System == pluginlib.Taut {
			pl := tauts[e.ID]
			return pl != nil && pl.Enabled
		}
		pl := slicks[e.ID]
		return pl != nil && pl.Enabled
	}
	var out []*pluginItem
	add := func(g libGroup, inst, updates []pluginlib.Entry) {
		it := &pluginItem{group: g, home: v.home(g), inst: inst, updates: updates}
		it.key, it.act = libKey(it.home), it.home
		if len(inst) > 0 {
			it.act = inst[0]
			if i := slices.IndexFunc(inst, isOn); i >= 0 {
				it.act, it.on = inst[i], true
			}
		}
		if len(inst) > 0 {
			switch it.act.System {
			case pluginlib.Taut:
				if pl := tauts[it.act.ID]; pl != nil {
					it.taut, it.options, it.problem = pl, len(pl.Options) > 0, tautProblem(*pl)
				}
			case pluginlib.Slick:
				if pl := slicks[it.act.ID]; pl != nil {
					it.slick, it.options, it.problem = pl, slickHasSettings(*pl), slickError(*pl)
				}
			}
		}
		it.title = orStr(it.act.Name, it.act.ID)
		desc := rowDescription(it.act)
		switch {
		case it.taut != nil:
			it.title = orStr(it.taut.Name, it.title)
			desc = orStr(it.taut.Description, desc)
		case it.slick != nil:
			it.title = orStr(it.slick.Name, it.title)
			desc = orStr(it.slick.Description, desc)
		}
		it.desc = plainMrkdwn(desc)
		it.cat = sharedCategory(it.home.System, it.home.ID, it.home.Category)
		it.hackClub = it.act.HackClubOnly || it.taut != nil && it.taut.HackClubOnly || it.slick != nil && hackClubOnly(it.slick.Workspaces)
		it.offUpstream = it.act.UpstreamDisabled
		if st := v.status[libKey(it.act)]; st != "" {
			it.status, it.failed = st, v.failed[libKey(it.act)]
		}
		for _, e := range g.Entries {
			if it.act.ID == "PrivateChannel" && e.ID == "PrivateChannelMapper" { // the name that says what it does
				it.title = orStr(e.Name, it.title)
			}
			k := libKey(e)
			it.busy = it.busy || v.busy[k]
			if st := v.status[k]; st != "" && it.status == "" {
				it.status, it.failed = st, v.failed[k]
			}
		}
		it.limit = entryLimit(it.act, it.offUpstream)
		it.credit = cr.short(it.people())
		out = append(out, it)
	}
	type pendingGroup struct {
		g       libGroup
		inst    []pluginlib.Entry
		updates []pluginlib.Entry
	}
	listed := map[string]bool{}
	var groups []pendingGroup
	byName, byFoldID, byPair := map[string]int{}, map[string]int{}, map[string]int{}
	pairPartner := map[string]string{}
	for _, p := range pluginlib.Pairs() {
		pairPartner[pluginlib.Taut+"/"+p.Taut] = pluginlib.Slick + "/" + p.Slick
		pairPartner[pluginlib.Slick+"/"+p.Slick] = pluginlib.Taut + "/" + p.Taut
	}
	for _, g := range v.allGroups() {
		if !hackClub { // Taut leaves its Hack Club plugins out anywhere else, installed ones too
			g.Entries = slices.DeleteFunc(slices.Clone(g.Entries), func(e pluginlib.Entry) bool {
				return e.System == pluginlib.Taut && e.HackClubOnly
			})
			if len(g.Entries) == 0 {
				continue
			}
		}
		idx := len(groups)
		for _, e := range g.Entries {
			k := libKey(e)
			listed[k] = true
			if nk := libNameKey(orStr(e.Name, e.ID)); nk != "" {
				byName[nk] = idx
			}
			if ik := libNameKey(e.ID); ik != "" {
				byFoldID[ik] = idx
			}
			if partner, ok := pairPartner[k]; ok {
				byPair[partner] = idx
			}
		}
		inst, updates := v.groupStates(g)
		groups = append(groups, pendingGroup{g: g, inst: inst, updates: updates})
	}
	var unlisted []pluginlib.Entry
	for _, e := range own {
		k := libKey(e)
		if listed[k] {
			continue
		}
		idx := -1
		if i, ok := byPair[k]; ok {
			idx = i
		} else if ik := libNameKey(e.ID); ik != "" {
			if i, ok := byFoldID[ik]; ok {
				idx = i
			}
		}
		if idx < 0 {
			if nk := libNameKey(orStr(e.Name, e.ID)); nk != "" {
				if i, ok := byName[nk]; ok {
					idx = i
				}
			}
		}
		if idx >= 0 && !slices.ContainsFunc(groups[idx].g.Entries, func(x pluginlib.Entry) bool { return x.System == e.System }) {
			es := append(slices.Clone(groups[idx].g.Entries), e)
			sort.SliceStable(es, func(a, b int) bool {
				return es[a].System == pluginlib.Taut && es[b].System != pluginlib.Taut
			})
			groups[idx].g.Entries = es
			groups[idx].inst = append(slices.Clone(groups[idx].inst), e)
			listed[k] = true
			continue
		}
		unlisted = append(unlisted, e)
	}
	for _, pg := range groups {
		add(pg.g, pg.inst, pg.updates)
	}
	for _, g := range libraryGroups(unlisted) {
		add(g, g.Entries, nil)
	}
	return out
}

// people is who made the version the row shows; it never falls back to
// another variant in the same paired group.
func (it *pluginItem) people() []creditPerson {
	if out := libraryPeople(it.act); len(out) > 0 {
		return out
	}
	switch {
	case it.taut != nil:
		if out := tautPeople(*it.taut); len(out) > 0 {
			return out
		}
	case it.slick != nil:
		if out := mrkdwnPeople(it.slick.Authors); len(out) > 0 {
			return out
		}
	}
	return nil
}

// tautProblem is why an installed Taut plugin needs a look ("" when it
// doesn't).
func tautProblem(pl taut.PluginInfo) string {
	switch {
	case pl.Error != "":
		return pl.Error
	case len(pl.Problems) > 0:
		return "Some of its settings aren't valid. Open it to see which."
	}
	return ""
}

// slickError is tautProblem for a Slick one.
func slickError(pl slick.PluginInfo) string {
	if s, isErr := slickProblem(pl); isErr {
		return s
	}
	return ""
}

// slickHasSettings reports whether its page has settings to show.
func slickHasSettings(pl slick.PluginInfo) bool {
	return pl.Panel || slices.ContainsFunc(pl.Options, func(o slick.OptionInfo) bool { return !o.Hidden })
}

// hackClubOnly reports a Slick plugin limited to the Hack Club Slack.
func hackClubOnly(workspaces []string) bool {
	if len(workspaces) == 0 {
		return false
	}
	for _, w := range workspaces {
		if !taut.HackClubIDs[w] {
			return false
		}
	}
	return true
}

// pluginFilters are the chips over the list, with how many rows each has;
// Updates only while there are some.
func pluginFilters(items []*pluginItem) []slick.Filter {
	n := map[string]int{}
	for _, it := range items {
		for _, id := range []string{"all", "enabled", "installed", "limited", "updates"} {
			if it.shownBy(id) {
				n[id]++
			}
		}
	}
	fs := []slick.Filter{{ID: "all", Label: "All", Count: n["all"]}, {ID: "enabled", Label: "Enabled", Count: n["enabled"]},
		{ID: "installed", Label: "Installed", Count: n["installed"]}, {ID: "limited", Label: "Limited", Count: n["limited"]}}
	if n["updates"] > 0 {
		fs = append(fs, slick.Filter{ID: "updates", Label: "Updates", Count: n["updates"]})
	}
	return fs
}

// shownBy reports whether a chip lists the row.
func (it *pluginItem) shownBy(filter string) bool {
	switch filter {
	case "enabled":
		return it.on
	case "installed":
		return len(it.inst) > 0
	case "limited":
		return it.limited()
	case "updates":
		return len(it.updates) > 0
	}
	return true
}

// rank is how well the search words match the row: groupRank's 0 to 3, 4
// when each is somewhere in its name or description, -1 for no match. Its
// category's name isn't one: "message" would list everything filed under
// Messages.
func (it *pluginItem) rank(words []string) int {
	if r := groupRank(it.group, words); r >= 0 {
		return r
	}
	hay := strings.ToLower(it.title + " " + it.desc + " " + it.act.ID)
	for _, w := range words {
		if !strings.Contains(hay, w) {
			return -1
		}
	}
	return 4
}

// pluginCard is one card of the list: a category and its rows.
type pluginCard struct {
	cat  pluginCategory
	rows []*pluginItem
}

// pluginCards are the rows a chip and the search leave, by category, then
// by name (a search's best matches first). Limited compatibility is last,
// those that partly work before those that don't.
func pluginCards(items []*pluginItem, filter string, words []string) []pluginCard {
	ranks := map[*pluginItem]int{}
	by := map[string][]*pluginItem{}
	for _, it := range items {
		if !it.shownBy(filter) {
			continue
		}
		if len(words) > 0 {
			r := it.rank(words)
			if r < 0 {
				continue
			}
			ranks[it] = r
		} else if it.limited() {
			ranks[it] = int(it.limit.Status)
		}
		k := it.cat.Key
		if it.limited() {
			k = limitedCategory.Key
		}
		by[k] = append(by[k], it)
	}
	var out []pluginCard
	for _, c := range append(slices.Clone(pluginCategories), limitedCategory) {
		rows := by[c.Key]
		if len(rows) == 0 {
			continue
		}
		sort.SliceStable(rows, func(i, j int) bool {
			if a, b := ranks[rows[i]], ranks[rows[j]]; a != b {
				return a < b
			}
			return strings.ToLower(rows[i].title) < strings.ToLower(rows[j].title)
		})
		out = append(out, pluginCard{c, rows})
	}
	return out
}

// ---- Preferences > Plugins ----

// pluginsPage is the Plugins tab: the list, a plugin's own page, and the
// Bring over, Advanced and About screens.
type pluginsPage struct {
	a    *App
	s    *slickPage   // the cards, the chips and the search, and Slick's settings rows
	taut *tautPage    // the other screens, and Taut's settings rows
	lib  *libraryPage // the plugins there are to install

	inst *pluginInstaller

	// open is the plugin whose page shows, by its system and id
	open struct{ system, id string }

	// items are the rows, made again when itemsFor moves
	items    []*pluginItem
	itemsFor pluginItemsKey

	hovers map[string]*gesture.Hover
	tips   map[string]*popups.TipState

	searchFocused bool // the search field has the focus (tests)
	focusSearch   bool // focus it in the next frame
}

// pluginItemsKey is what the rows were made from.
type pluginItemsKey struct {
	taut    *taut.Taut
	slick   *slick.Slick
	tg, sg  uint64 // their SettingsGens
	rev     uint64 // libraryPage.rev
	lib     libStatesKey
	hc      bool
	members int // names in the credits come from them
}

func newPluginsPage(a *App, tp *tautPage) *pluginsPage {
	pp := &pluginsPage{a: a, s: newSlickPage(a), taut: tp, lib: newLibraryPage(a), hovers: map[string]*gesture.Hover{}, tips: map[string]*popups.TipState{}}
	pp.inst = &pluginInstaller{pp: pp}
	tp.install, tp.open, tp.cards = pp.inst, pp.openPlugin, pp.s
	return pp
}

func (pp *pluginsPage) close() { pp.s.close() }

// rows are the list's rows now.
func (pp *pluginsPage) rows() []*pluginItem {
	t, s := pp.a.Taut(), pp.a.Slick()
	k := pluginItemsKey{taut: t, slick: s, rev: pp.lib.rev, lib: pp.lib.statesKey()}
	cr := pp.a.credits()
	k.hc = cr.hc
	if cr.s != nil {
		k.members = cr.s.UserCount()
	}
	if t != nil {
		k.tg = t.SettingsGen()
	}
	if s != nil {
		k.sg = s.SettingsGen()
	}
	if pp.items != nil && k == pp.itemsFor {
		return pp.items
	}
	var ts *taut.Settings
	var ss *slick.Settings
	if t != nil {
		v := t.Settings()
		ts = &v
	}
	if s != nil {
		v := s.Settings()
		ss = &v
	}
	pp.items, pp.itemsFor = pp.lib.pluginItems(ts, ss, k.hc, cr), k
	return pp.items
}

// item is the row of system's plugin id, nil when there's none.
func (pp *pluginsPage) item(system, id string) *pluginItem {
	for _, it := range pp.rows() {
		if it.has(system, id) {
			return it
		}
	}
	return nil
}

// openPlugin shows a plugin's page; the list keeps its place for when it
// closes.
func (pp *pluginsPage) openPlugin(system, id string) {
	pp.taut.go_("main")
	pp.s.k.close() // the last page's own React
	if pp.open.id == "" {
		pp.s.listBack = pp.s.list.Position
	}
	pp.open.system, pp.open.id, pp.s.daysOpen = system, id, ""
	pp.s.list.Position = layout.Position{}
	pp.a.Invalidate()
}

// showList goes back to the list.
func (pp *pluginsPage) showList() {
	pp.taut.go_("main")
	pp.s.k.close()
	if pp.open.id != "" {
		pp.open.system, pp.open.id, pp.s.daysOpen = "", "", ""
		pp.s.list.Position = pp.s.listBack
	}
	pp.a.Invalidate()
}

// openScreen shows import, advanced or about.
func (pp *pluginsPage) openScreen(screen string) {
	pp.showList()
	pp.taut.go_(screen)
}

func (pp *pluginsPage) layout(gtx layout.Context) layout.Dimensions {
	a, p := pp.a, pp.s
	if pp.taut.screen != "main" {
		return pp.taut.layout(gtx)
	}
	p.k.gtxNow, pp.taut.gtxNow = gtx, gtx
	sz := gtx.Constraints.Max
	page := func(w func(f *flow)) layout.Dimensions {
		return panelList(gtx, &p.list.List, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Min: image.Pt(sz.X, 0), Max: image.Pt(sz.X-gtx.Dp(8), 1<<24)}
			f := &flow{gtx: gtx, w: gtx.Constraints.Max.X}
			w(f)
			f.gap(24)
			return layout.Dimensions{Size: image.Pt(sz.X, f.y)}
		})
	}
	if a.opts.Demo != "" && runtime.GOOS == "js" {
		return page(func(f *flow) {
			pp.taut.muted(f, "Plugins aren't available in the browser demo. Download "+AppName+" for desktop to install Taut and Slick plugins.")
		})
	}
	if a.Taut() == nil && a.Slick() == nil {
		return page(func(f *flow) { pp.taut.muted(f, "Plugins start once "+AppName+" has signed in to Slack.") })
	}
	// what's new shows with no click (once the pointer is off the pane:
	// trackPointer)
	pp.trackPointer(gtx)
	pp.lib.follow()
	var d layout.Dimensions
	if pp.open.id != "" {
		d = page(pp.detail)
	} else {
		d = pp.list(gtx)
	}
	pp.pointerArea(gtx, d.Size)
	return d
}

// trackPointer keeps whether the pointer is over the pane and whether a
// press is down there (libraryPage.ptrIn, ptrDown), from what pointerArea
// saw: a refreshed Library index waits while either holds (follow).
func (pp *pluginsPage) trackPointer(gtx layout.Context) {
	v := pp.lib
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &v.ptrIn, Kinds: pointer.Enter | pointer.Leave | pointer.Press | pointer.Release | pointer.Cancel})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		switch e.Kind {
		case pointer.Enter:
			v.ptrIn = true
		case pointer.Leave:
			v.ptrIn = false
		case pointer.Press:
			v.ptrIn, v.ptrDown = true, true
		case pointer.Release, pointer.Cancel:
			v.ptrDown = false
		}
	}
}

// pointerArea is trackPointer's: the pane's sz, every event passed on to
// what's under it (the rows' buttons). Its tag is ptrIn's address, as a
// field of no size may share one.
func (pp *pluginsPage) pointerArea(gtx layout.Context, sz image.Point) {
	defer clip.Rect{Max: sz}.Push(gtx.Ops).Pop()
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &pp.lib.ptrIn)
}

// list is the list as list elements: its head as one, then each card's
// title and each of its rows as their own (slickPage.cardRow), so a scroll
// lays out the rows in view and not all 75 (Karim, α.112: "laggy?", "it
// feels capped"; Slack's pane scrolls on the compositor, with no layout at
// all).
func (pp *pluginsPage) list(gtx layout.Context) layout.Dimensions {
	p := pp.s
	sz := gtx.Constraints.Max
	// the search's typing first (its editor lays out later, in the head):
	// the cards follow the text this frame draws in the box
	for {
		if _, ok := p.query.Update(gtx); !ok {
			break
		}
	}
	items := pp.rows()
	fs := pluginFilters(items)
	if !slices.ContainsFunc(fs, func(f slick.Filter) bool { return f.ID == p.filter }) {
		p.filter = "all"
	}
	words := strings.Fields(strings.ToLower(p.query.Text()))
	cards := pluginCards(items, p.filter, words)
	type el func(gtx layout.Context, w int) layout.Dimensions
	els := []el{func(gtx layout.Context, w int) layout.Dimensions {
		f := &flow{gtx: gtx, w: w}
		pp.head(f, items, fs)
		if len(cards) == 0 && !(pp.lib.ix == nil && pp.lib.loading) {
			msg := "No plugins in this view."
			if len(words) > 0 {
				msg = "No plugins match “" + strings.TrimSpace(p.query.Text()) + "”."
			}
			p.empty(f, msg)
		}
		return layout.Dimensions{Size: image.Pt(w, f.y)}
	}}
	for _, c := range cards {
		els = append(els, func(gtx layout.Context, w int) layout.Dimensions {
			d := p.cardTitle(gtx, w, c.cat.Label, c.cat.Icon, nil)
			return layout.Dimensions{Size: image.Pt(w, d.Size.Y+gtx.Dp(8))}
		})
		for i, it := range c.rows {
			first, last := i == 0, i == len(c.rows)-1
			els = append(els, func(gtx layout.Context, w int) layout.Dimensions {
				d := p.cardRow(gtx, w, first, last, func(gtx layout.Context, w int) layout.Dimensions { return pp.row(gtx, w, it) })
				if last {
					d.Size.Y += gtx.Dp(24) // the card's margin
				}
				return d
			})
		}
	}
	els = append(els, func(gtx layout.Context, w int) layout.Dimensions {
		return layout.Dimensions{Size: image.Pt(w, gtx.Dp(24))} // the panel's padding-bottom
	})
	constrain := func(gtx layout.Context) (layout.Context, int) {
		gtx.Constraints = layout.Constraints{Min: image.Pt(sz.X, 0), Max: image.Pt(sz.X-gtx.Dp(8), 1<<24)}
		return gtx, gtx.Constraints.Max.X
	}
	if p.list.Position.First > 0 && gtx.Focused(&p.query) {
		// the head is out of view, the search focused: lay it out unseen so
		// the field keeps the focus and its typing (an editor that isn't
		// laid out loses it)
		g, w := constrain(gtx)
		m := op.Record(gtx.Ops)
		els[0](g, w)
		call := m.Stop()
		hid := clip.Rect{}.Push(gtx.Ops)
		call.Add(gtx.Ops)
		hid.Pop()
	}
	return panelListN(gtx, &p.list.List, len(els), func(gtx layout.Context, i int) layout.Dimensions {
		g, w := constrain(gtx)
		d := els[i](g, w)
		return layout.Dimensions{Size: image.Pt(sz.X, d.Size.Y)}
	})
}

// head is the list's top: the rows to the other screens, the updates, the
// search with its chips, and where the plugins come from.
func (pp *pluginsPage) head(f *flow, items []*pluginItem, fs []slick.Filter) {
	p, v := pp.s, pp.lib
	cl := p.colors()
	type nav struct{ key, icon, label, desc string }
	navs := []nav{{"advanced", "settings", "Advanced", "Install from a file or URL, plugins.json"}, {"about", "info", "About", "How plugins work, credits"}}
	if pp.taut.importsFound() { // plugin_import.go
		navs = append([]nav{{"import", "download", "Bring over your plugins", "From Slick or Taut on this computer"}}, navs...)
	}
	for _, r := range navs {
		f.put(0, func(gtx layout.Context) layout.Dimensions {
			d, c := pp.taut.navRow(gtx, "nav."+r.key, r.icon, r.label, r.desc)
			if c {
				pp.openScreen(r.key)
			}
			return d
		})
	}
	f.gap(14)
	var updates []pluginlib.Entry
	n := 0
	for _, it := range items {
		if len(it.updates) > 0 && !it.busy {
			n++
			updates = append(updates, it.updates...)
		}
	}
	if n > 0 {
		label := "1 plugin update available"
		if n > 1 {
			label = strconv.Itoa(n) + " plugin updates available"
		}
		f.put(0, func(gtx layout.Context) layout.Dimensions {
			tc := pp.taut.colors()
			padX, h := gtx.Dp(15), gtx.Dp(50)
			r := image.Rect(0, 0, f.w, h)
			theme.RRect(gtx, r, gtx.Dp(10), tc.pillBg)
			theme.Border(gtx, r, gtx.Dp(10), gtx.Dp(1), p.a.th.OnBg(theme.WithAlpha(tc.focus, 0x47)))
			call, bd := measured(gtx, func(gtx layout.Context) layout.Dimensions {
				d, c := p.btn(gtx, "lib.updateall", "Update all", popups.BtnPrimary, popups.BtnSmall, false)
				if c {
					for _, e := range updates {
						v.installEntry(e, true)
					}
				}
				return d
			})
			place(gtx, call, image.Pt(f.w-padX-bd.Size.X, (h-bd.Size.Y)/2))
			at(gtx, image.Pt(padX, 0), image.Pt(f.w-2*padX-bd.Size.X-gtx.Dp(12), h), func(gtx layout.Context) layout.Dimensions {
				return vcenter(gtx, h, func(gtx layout.Context) layout.Dimensions { return p.k.label(gtx, 13, theme.Bold, cl.pry, label) })
			})
			return layout.Dimensions{Size: r.Max}
		})
		f.gap(14)
	}
	f.put(0, func(gtx layout.Context) layout.Dimensions {
		if pp.focusSearch {
			gtx.Execute(key.FocusCmd{Tag: &p.query})
			pp.focusSearch = false
		}
		pp.searchFocused = gtx.Focused(&p.query)
		return p.search(gtx, f.w, "Search plugins")
	})
	f.gap(10)
	f.put(0, func(gtx layout.Context) layout.Dimensions { return p.chips(gtx, f.w, fs) })
	f.gap(12)
	f.put(0, func(gtx layout.Context) layout.Dimensions {
		h := gtx.Dp(28)
		label := "Refresh"
		if v.refreshing() {
			label = "Loading…"
		}
		call, bd := measured(gtx, func(gtx layout.Context) layout.Dimensions {
			d, c := p.btn(gtx, "lib.refresh", label, popups.BtnOutline, popups.BtnSmall, v.refreshing())
			if c {
				v.load(true)
			}
			return d
		})
		if src := v.sourceLine(); src != "" {
			at(gtx, image.Point{}, image.Pt(f.w-bd.Size.X-gtx.Dp(8), 1<<20), func(gtx layout.Context) layout.Dimensions {
				return vcenter(gtx, h, func(gtx layout.Context) layout.Dimensions {
					return p.k.mrkdwn(gtx, "lib.source", "Plugins from "+src+" (GPLv3).", true, cl.sec)
				})
			})
		}
		place(gtx, call, image.Pt(f.w-bd.Size.X, 0))
		return layout.Dimensions{Size: image.Pt(f.w, h)}
	})
	f.gap(16)
	switch {
	case v.loadErr != "":
		p.notice(f, v.loadErr, true)
	case v.ix == nil && v.loading:
		p.hint(f, "Loading plugins…")
		f.gap(16)
	case v.ix == nil && p.a.opts.Demo != "" && p.a.pluginLib() == nil:
		p.hint(f, "The plugin library isn't available in offline demo mode.")
		f.gap(16)
	}
}

// hover is whether the pointer was over the area hoverArea adds for key.
func (pp *pluginsPage) hover(gtx layout.Context, key string) (*gesture.Hover, bool) {
	h := pp.hovers[key]
	if h == nil {
		h = new(gesture.Hover)
		pp.hovers[key] = h
	}
	return h, h.Update(gtx.Source)
}

// hoverArea follows the pointer over sz, every event passed on to what's
// under it.
func hoverArea(gtx layout.Context, h *gesture.Hover, sz image.Point) {
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	defer clip.Rect{Max: sz}.Push(gtx.Ops).Pop()
	h.Add(gtx.Ops)
}

// row is one plugin: its name with who made it, how it works in Clack when
// that's short of all it does, what it does, and at the right its switch,
// with its settings and a caret to its page. A click anywhere else opens
// the page.
func (pp *pluginsPage) row(gtx layout.Context, w int, it *pluginItem) layout.Dimensions {
	p := pp.s
	th, cl := p.a.th, p.colors()
	gtx.Constraints = layout.Constraints{Max: image.Pt(w, 1<<20)}
	hv, hovered := pp.hover(gtx, "row."+it.key)
	open := func() { pp.openPlugin(it.act.System, it.act.ID) }

	// the right side first: the text gets what it leaves
	type part struct {
		call op.CallOp
		size image.Point
		x    int
	}
	var right []part
	rw := 0
	add := func(w layout.Widget) {
		call, d := measured(gtx, w)
		if rw > 0 {
			rw += gtx.Dp(8)
		}
		right = append(right, part{call, d.Size, rw})
		rw += d.Size.X
	}
	caret := false
	if it.busy {
		label := "Installing…"
		if len(it.inst) > 0 {
			label = "Updating…"
		}
		add(func(gtx layout.Context) layout.Dimensions { return p.k.label(gtx, 12, theme.Bold, cl.ter, label) })
	} else {
		if len(it.updates) > 0 {
			add(func(gtx layout.Context) layout.Dimensions {
				d, c := p.btn(gtx, "update."+it.key, "Update", popups.BtnPrimary, popups.BtnSmall, false)
				if c {
					for _, e := range it.updates {
						pp.lib.installEntry(e, true)
					}
				}
				return d
			})
		}
		if it.options {
			add(func(gtx layout.Context) layout.Dimensions {
				b := p.k.btn("gear." + it.key)
				col := cl.sec
				if b.Hovered() {
					col = cl.pry
				}
				d := iconButton(gtx, b, "settings", 24, 15, col, th.C.BgHover, 6)
				if clicked(b) {
					open()
				}
				return d
			})
		}
		if it.blocked() {
			add(func(gtx layout.Context) layout.Dimensions {
				d, c := p.btn(gtx, "details."+it.key, "Details", popups.BtnOutline, popups.BtnSmall, false)
				if c {
					open()
				}
				return d
			})
		} else {
			add(func(gtx layout.Context) layout.Dimensions {
				d, c := p.sw(gtx, "on."+it.key, it.on, false)
				if c {
					pp.toggle(it)
				}
				return d
			})
			add(func(gtx layout.Context) layout.Dimensions {
				col := theme.WithAlpha(cl.ter, 0x8c)
				if hovered {
					col = cl.sec
				}
				return icons.Get("caret-right")(gtx, 14, th.OnBg(col))
			})
			caret = true
		}
	}

	pad := gtx.Dp(16)
	rx := w - pad - rw
	if caret { // it stands 4px out, its shape has that much room beside it
		rx += gtx.Dp(4)
	}
	tw := rx - gtx.Dp(12) - pad
	// a line box is a font's own height here, so the 15/22 name starts 3px
	// down its line
	line, gap := gtx.Dp(22), gtx.Dp(6)
	y := 0
	tcall, _ := measured(gtx, func(gtx layout.Context) layout.Dimensions {
		one := func(size unit.Sp, weight font.Weight, col color.NRGBA, maxW int, s string) (op.CallOp, layout.Dimensions) {
			g := gtx
			g.Constraints = layout.Constraints{Max: image.Pt(max(0, maxW), line)}
			return measured(g, func(gtx layout.Context) layout.Dimensions {
				return th.Label(gtx, size, weight, col, s)
			})
		}
		extra := 0
		if it.hackClub {
			extra += gtx.Dp(14) + gap
		}
		if it.problem != "" {
			extra += gtx.Dp(15) + gap
		}
		nc, nd := one(15, theme.Bold, cl.pry, tw*7/10, it.title)
		ny := gtx.Dp(3)
		base := ny + nd.Size.Y - nd.Baseline
		place(gtx, nc, image.Pt(0, ny))
		x := nd.Size.X + gap
		if it.hackClub {
			s := gtx.Dp(14)
			at(gtx, image.Pt(x, (line-s)/2+gtx.Dp(1)), image.Pt(s, s), func(gtx layout.Context) layout.Dimensions {
				hk := "hc." + it.key
				h, on := pp.hover(gtx, hk)
				hackClubLogo(gtx, 14)
				hoverArea(gtx, h, image.Pt(s, s))
				tip := pp.tips[hk]
				if tip == nil {
					tip = &popups.TipState{NoDelay: true}
					pp.tips[hk] = tip
				}
				popups.Tooltip(gtx, th, tip, on, image.Pt(s, s), popups.Above, "Hack Club only", "")
				return layout.Dimensions{Size: image.Pt(s, s)}
			})
			x += s + gap
		}
		if it.credit != "" {
			room := tw - nd.Size.X - gap - extra
			if room > gtx.Dp(24) {
				bc, bd := one(12, theme.Regular, cl.ter, room, it.credit)
				place(gtx, bc, image.Pt(x, base-(bd.Size.Y-bd.Baseline)))
				x += bd.Size.X + gap
			}
		}
		if it.problem != "" {
			s := gtx.Dp(15)
			at(gtx, image.Pt(x, (line-s)/2+gtx.Dp(1)), image.Pt(s, s), func(gtx layout.Context) layout.Dimensions {
				return icons.Get("warning")(gtx, 15, cl.imp)
			})
		}
		y = line
		para := func(st theme.TextStyle, s string) {
			y += gtx.Dp(2)
			y += at(gtx, image.Pt(0, y), image.Pt(tw, 1<<20), func(gtx layout.Context) layout.Dimensions {
				return th.Layout(gtx, st, s)
			}).Size.Y
		}
		if it.limited() {
			col := cl.sec
			if it.limit.Status == pluginlib.CompatBroken {
				col = cl.imp
			}
			para(theme.TextStyle{Size: 13, LineHeight: 18, Color: col, MaxLines: 2, Wrap: text.WrapWords}, it.limit.Line)
		}
		if it.problem != "" {
			para(theme.TextStyle{Size: 13, LineHeight: 18, Color: cl.imp, MaxLines: 2, Wrap: text.WrapWords}, it.problem)
		} else if it.desc != "" {
			para(theme.TextStyle{Size: 13, LineHeight: 18, Color: cl.sec, MaxLines: 2, Wrap: text.WrapWords}, it.desc)
		}
		if it.status != "" {
			col := cl.ter
			if it.failed {
				col = cl.imp
			}
			para(theme.TextStyle{Size: 12, LineHeight: 16, Weight: theme.Bold, Color: col, MaxLines: 3, Wrap: text.WrapWords}, it.status)
		}
		return layout.Dimensions{Size: image.Pt(tw, y)}
	})

	size := image.Pt(w, y+gtx.Dp(24))
	if hovered {
		theme.Fill(gtx, image.Rectangle{Max: size}, pp.taut.colors().hover)
	}
	// the row's own click area is under its controls', which keep theirs
	b := p.k.btn("row." + it.key)
	clickArea(gtx, b, nil, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{Size: size} })
	place(gtx, tcall, image.Pt(pad, gtx.Dp(12)))
	for _, r := range right {
		place(gtx, r.call, image.Pt(rx+r.x, (size.Y-r.size.Y)/2))
	}
	hoverArea(gtx, hv, size)
	if clicked(b) {
		open()
	}
	return layout.Dimensions{Size: size}
}

// The Hack Club logo (Hack Club's branding), in its 256 box.
const (
	hackClubTile = "M128 256C230.4 256 256 230.4 256 128C256 25.6 230.4 0 128 0C25.6 0 0 25.6 0 128C0 230.4 25.6 256 128 256Z"
	hackClubH    = "M115.103 48.3682C115.103 47.1299 113.989 46.1892 112.769 46.3965L81.6652 51.6777C80.7036 51.8409 80 52.6741 80 53.6494V205.085C80 206.189 80.8954 207.085 82 207.085H113.103C114.208 207.085 115.103 206.189 115.103 205.085V148.397C115.103 131.127 124.261 120.429 131.892 120.429C138.76 120.429 140.744 127.307 140.744 137.699V205.085C140.744 206.189 141.639 207.085 142.744 207.085H174C175.105 207.085 176 206.189 176 205.085V132.656C176 109.12 167.148 93.9892 144.102 93.9892C134.852 93.9892 125.825 96.2163 118.633 101.146C117.205 102.125 115.103 101.161 115.103 99.4284V48.3682Z"
)

func hackClubLogo(gtx layout.Context, size unit.Dp) layout.Dimensions {
	s := gtx.Dp(size)
	sc := float32(s) / 256
	paint.FillShape(gtx.Ops, rgbT(0xec3750), clip.Outline{Path: icons.ClipPath(gtx, hackClubTile, sc)}.Op())
	paint.FillShape(gtx.Ops, rgbT(0xffffff), clip.Outline{Path: icons.ClipPath(gtx, hackClubH, sc)}.Op())
	return layout.Dimensions{Size: image.Pt(s, s)}
}

// toggle is a plugin's switch: it turns every installed version off, or
// the one the row shows on, and downloads a plugin that isn't installed.
func (pp *pluginsPage) toggle(it *pluginItem) {
	if it.busy {
		return
	}
	for _, e := range it.group.Entries {
		pp.lib.setStatus(e, "", false) // how the install went is old news
	}
	switch {
	case len(it.inst) == 0:
		pp.install(it.act, nil)
	case it.on:
		for _, e := range it.inst {
			pp.setEnabled(e, false)
		}
	default:
		pp.setEnabled(it.act, true)
	}
}

// install downloads a plugin and turns it on, asking first for one that
// keeps messages; then runs once it worked.
func (pp *pluginsPage) install(e pluginlib.Entry, then func()) {
	if e.System == pluginlib.Slick && slick.StoresMessages(e.ID) {
		popups.Confirm(pp.a, "Turn on "+orStr(e.Name, e.ID)+"?", slick.StoresMessagesNote, "Turn on", false, nil, func() { pp.lib.installThen(e, false, then) })
		return
	}
	pp.lib.installThen(e, false, then)
}

// setEnabled turns an installed plugin on or off in its own system.
func (pp *pluginsPage) setEnabled(e pluginlib.Entry, on bool) {
	if e.System == pluginlib.Slick {
		pp.s.setEnabled(slick.PluginInfo{ID: e.ID, Name: orStr(e.Name, e.ID), StoresMessages: slick.StoresMessages(e.ID)}, on)
		return
	}
	t := pp.a.Taut()
	if t == nil {
		return
	}
	a := pp.a
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if err := t.SetEnabled(ctx, e.ID, on); err != nil {
			a.Post(func() { popups.FailedToast(a, "plugins: enable", err) })
		}
		a.Invalidate()
	}()
}

// ---- installing (Advanced > Install a plugin) ----

// pluginInstaller installs a file or a URL in the right system, for
// Taut's ImportControls on the Advanced screen: a file with Slick's plugin
// header goes to Slick (after Slick's confirmation), anything else to
// Taut. Done (UI goroutine) gets the system and id of what was installed,
// or the error.
type pluginInstaller struct {
	pp   *pluginsPage
	busy bool
}

// enableInstalled turns a plugin just installed from a file or a URL on,
// as the library's Install does, unless it doesn't work in Clack
// (pluginlib.CompatOf): that one stays off with its status line showing.
func enableInstalled(ctx context.Context, a *App, system, id string) error {
	if pluginlib.CompatOf(system, id).Status == pluginlib.CompatBroken {
		return nil
	}
	switch system {
	case pluginlib.Taut:
		if t := a.Taut(); t != nil {
			return t.SetEnabled(ctx, id, true)
		}
	case pluginlib.Slick:
		if s := a.Slick(); s != nil {
			return s.SetEnabled(ctx, id, true)
		}
	}
	return nil
}

// pluginKind is which system a plugin file is for.
func pluginKind(code []byte) string {
	if slick.IsPluginFile(code) {
		return pluginlib.Slick
	}
	return pluginlib.Taut
}

// installURL downloads u and installs it.
func (in *pluginInstaller) installURL(u string, done func(system, id string, err error)) {
	u = strings.TrimSpace(u)
	if u == "" || in.busy {
		return
	}
	in.busy = true
	a := in.pp.a
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		var code []byte
		source := ""
		var err error
		if s := a.Slick(); s != nil {
			code, source, err = s.Download(ctx, u)
		} else if t := a.Taut(); t != nil {
			code, err = t.FetchPlugin(ctx, u)
		} else {
			err = errors.New("Plugins start once " + AppName + " has signed in to Slack.")
		}
		a.Post(func() {
			if err != nil {
				in.busy = false
				done("", "", err)
				return
			}
			in.install(code, source, done)
		})
	}()
}

// installFile asks for a .js file and installs it.
func (in *pluginInstaller) installFile(done func(system, id string, err error)) {
	if in.busy {
		return
	}
	in.busy = true
	a := in.pp.a
	go func() {
		files, err := a.pickFiles(".js,.mjs", false)
		a.Post(func() {
			if err != nil || len(files) == 0 {
				in.busy = false
				if err != nil {
					done("", "", err)
				}
				return
			}
			in.install(files[0].Data, "", done)
		})
	}()
}

// install confirms and installs a downloaded or picked file in its system
// (UI goroutine).
func (in *pluginInstaller) install(code []byte, source string, done func(system, id string, err error)) {
	a := in.pp.a
	if s := a.Slick(); s != nil {
		if pk, err := s.Peek(code); err == nil {
			in.busy = false
			title, body, action := slickInstallText(pk, source)
			popups.Confirm(a, title, body, action, pk.Main, nil, func() {
				in.busy = true
				in.run(pluginlib.Slick, func(ctx context.Context) (string, error) {
					if _, err := func() (string, error) {
						if source != "" {
							return s.InstallDownloaded(ctx, code, source)
						}
						return s.Import(ctx, code)
					}(); err != nil {
						return "", err
					}
					return pk.ID, nil
				}, done)
			})
			return
		}
	}
	if pluginKind(code) == pluginlib.Slick {
		in.busy = false
		done("", "", errors.New("That is a Slick plugin, and Slick plugins start once "+AppName+" has signed in to Slack."))
		return
	}
	t := a.Taut()
	if t == nil {
		in.busy = false
		done("", "", errors.New("That is not a Slick plugin, and Taut plugins start once "+AppName+" has signed in to Slack."))
		return
	}
	in.busy = false
	popups.Confirm(a, "Install this Taut plugin?",
		"Installing runs the file's code. Plugins you install will have FULL ACCESS to your Slack data: your messages, your session token, and posting as you. Only install code you trust!",
		"Install", false, nil, func() {
			in.busy = true
			in.run(pluginlib.Taut, func(ctx context.Context) (string, error) { return t.Import(ctx, code, "") }, done)
		})
}

// run installs off the UI goroutine and reports it.
func (in *pluginInstaller) run(system string, install func(ctx context.Context) (string, error), done func(system, id string, err error)) {
	a := in.pp.a
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		id, err := install(ctx)
		if err == nil && id != "" {
			err = enableInstalled(ctx, a, system, id)
		}
		a.Post(func() {
			in.busy = false
			done(system, id, err)
			a.Invalidate()
		})
	}()
}
