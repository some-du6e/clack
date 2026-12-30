package views

// Directories: Slack's People / Channels / User Groups browser (spec:
// /tmp/ui-views-spec/directories.md). This file also holds helpers that
// details.go shares (dirClick, dirPress, dirDropdown, dirTabStrip,
// dirSearchField, dirFill, dirImage, dirPresence, dirRowShape); they are
// prefixed to stay clear of the other views in the package.

import (
	"context"
	"image"
	"image/color"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

const (
	dirTabPeople = iota
	dirTabChannels
	dirTabGroups
	dirTabExternal
	dirTabInvites
)

const (
	dirPad      = 35  // content inset each side
	dirCardMin  = 180 // grid: repeat(auto-fill, minmax(180px, 1fr))
	dirCardGap  = 16
	dirCardText = 100 // info block under the card's square photo
	dirDebounce = 250 * time.Millisecond
)

var (
	dirTabLabels = []string{"People", "Channels", "User Groups", "External", "Invitations"}
	// UnifiedDirectoryTabs' svgIcons, and the "-filled" ones while selected
	dirTabIcons    = []string{"user", "channel-search", "user-groups", "buildings", "email-invite"}
	dirTabIconsSel = []string{"user-filled", "channel-search-filled", "user-groups-filled", "buildings-filled", "email-filled"}

	dirPlaceholders = [3]string{"Search for people", "Search for channels", "Search by team name, project or department"}
	// dirPlaceholderNS: BrowsePeopleView's and BrowseUserGroupsView's
	// browsers strings, BrowseChannelsView's search one
	dirPlaceholderNS = [3]i18n.NS{"browsers", "search", "browsers"}
	// dirActions: InvitePeopleButton, the channel browser's create button
	// and CreateUserGroupButton ("Create User Group", HF/B).
	dirActions = [3]string{"Invite People", "Create Channel", "Create User Group"}

	dirSortLabels = [3][]string{
		{"Most recommended", "A to Z", "Z to A"},
		{"Most recommended", "A to Z", "Most members", "Newest"},
		// useUserGroupExplorer's sort options (HF/B J; the two-option
		// Newest / Most members menu is the agentic browse toolbar's)
		{"A to Z", "Z to A", "Newest user group", "Oldest user group", "Most members", "Fewest members"},
	}
	// dirChanSorts maps the channel sort menu to core.ChannelBrowseOpts
	// (Sort, Desc).
	dirChanSorts = []struct {
		sort string
		desc bool
	}{{"", false}, {"name", false}, {"member_count", true}, {"created", true}}
	// dirGroupSorts maps the user group sort menu to core.UsergroupOpts
	// (userGroupsForSearcher's sortField and sortDir, wBUp _).
	dirGroupSorts = []struct {
		sort string
		desc bool
	}{{"name", false}, {"name", true}, {"date_create", true}, {"date_create", false}, {"member_count", true}, {"member_count", false}}

	// The tabs' education banners (ExplorerEducationBanner, rhjZ). People's
	// is BrowsePeopleView's (client-browse-people-view, build fa938a086569):
	// shown by showPeopleEducationBanner (dirPeopleHero), its "Invite
	// people" only for who sees the invite modal.
	dirHeroTitle = [3]string{"Invite your team to Slack", "", "Assemble your dream team"}
	dirHeroBody  = [3]string{
		"Bring your team members into Slack to start working better together. Send invites via email, or get a handy link to share.",
		"",
		"Easily @mention departments or teams all at once by bundling them into user groups.",
	}
	dirHeroBtn = [3]string{"Invite people", "", "Create a user group"}

	dirActive = rgb(0x20a271) // presence: active
)

type dirFilter struct {
	icon, label string
	caret       bool
}

var dirFilters = [3][]dirFilter{
	{{"", "Title", true}, {"", "Location", true}, {"", "Workspaces", true}, {"filter", "More", true}}, // Slack 2026: no Department button
	{{"", "All channels", true}, {"", "Any channel type", true}, {"", "Workspaces", true}, {"", "Organizations", true}},
	{{"", "Workspaces", true}, {"", "Exclude deactivated", false}},
}

// dirChans is the channel browser's accumulated result pages.
type dirChans struct {
	list               []core.ChannelHit
	total, page, pages int
	q                  string
}

// dirGroups is the user group browser's accumulated result pages: the
// groups so far, num_found and the next page's cursor.
type dirGroups struct {
	list  []core.Usergroup
	total int
	next  string
	q     string
}

// dirJoinOp is an optimistic Join/Leave in flight. prev is the membership
// shown before the click, restored if the write fails.
type dirJoinOp struct {
	id, name   string
	join, prev bool
	a          async[bool]
}

// dirMemberNote is a membership fact learned off the UI goroutine
// (realtime events, verification reads). seq is the channel's op sequence
// when the read started; a note older than the latest own write is dropped.
type dirMemberNote struct {
	id     string
	member bool
	seq    int
	ev     bool // straight from an event (applies unless a write is in flight)
	verify bool // a "conv" event: verify membership with a read
	// channel details' member counts: stale (a join or a leave) or a new
	// answer (core's "member_count_stale" and "member_count")
	countStale, counted bool
}

// dirEvents queues realtime notes for the UI goroutine. start subscribes
// once (UI goroutine only); stop unsubscribes.
type dirEvents struct {
	mu     sync.Mutex
	q      []dirMemberNote
	on     bool
	cancel func()
}

func (e *dirEvents) start(h Host, match func(ev core.Event) (dirMemberNote, bool)) {
	if e.on {
		return
	}
	e.on = true
	ch, cancel := h.Core().Subscribe()
	e.cancel = cancel
	go func() {
		for ev := range ch {
			if n, ok := match(ev); ok {
				e.push(h, n)
			}
		}
	}()
}

func (e *dirEvents) push(h Host, n dirMemberNote) {
	e.mu.Lock()
	if len(e.q) < 512 {
		e.q = append(e.q, n)
	}
	e.mu.Unlock()
	h.Invalidate()
}

func (e *dirEvents) drain() []dirMemberNote {
	e.mu.Lock()
	defer e.mu.Unlock()
	q := e.q
	e.q = nil
	return q
}

func (e *dirEvents) stop() {
	if e.cancel != nil {
		e.cancel()
		e.cancel = nil
	}
}

// dirPeople is the people browser's accumulated result pages.
type dirPeople struct {
	list               []core.User
	total, page, pages int
	q                  string
	titles, locs       []core.Facet // the last page's filter suggestions
}

// Directories is the Directories view.
type Directories struct {
	exclDisabled bool // User Groups "Exclude deactivated"
	base
	tab       *tabs
	srch      [3]*search
	deb       [3]debounce
	sorts     [3]dirDropdown
	press     dirPress
	retry     widget.Clickable
	clear     widget.Clickable
	action    [3]widget.Clickable
	heroClose [3]widget.Clickable
	heroBtn   [3]widget.Clickable
	heroOff   [3]bool
	pHero     dirPeopleHero // People's banner for this visit to the tab
	gHero     dirPeopleHero // User Groups' banner for this visit to the tab
	lastTab   int
	peopleReq int // the page loadPeople last asked for
	fclk      map[string]*widget.Clickable
	wantFocus int // frames left to try focusing the search box

	people  async[dirPeople]
	pusers  []core.User // the people a PeopleGrid patch left (slick.go)
	peopleQ string
	peopleL widget.List
	cards   map[string]*widget.Clickable
	acct    dirDropdown // People "More": account type

	chans   async[dirChans]
	chanL   widget.List
	rows    map[string]*widget.Clickable
	joinBtn map[string]*widget.Clickable
	caret   map[string]*widget.Clickable
	ops     []*dirJoinOp
	// member overrides the loaded hits' membership with what this client
	// knows better: its own Join/Leave and realtime conv events. It
	// survives reloads (search results can lag behind a join).
	member  map[string]bool
	opSeq   map[string]int
	evq     dirEvents
	menuID  string // channel whose Join/Leave caret menu is open
	rowMenu dirDropdown
	purp    map[string]string   // plainPurpose cache
	reset   [3]widget.Clickable // the filter bar's "Reset" (People, Channels)
	field   dirField            // People: a profile field filter (directories_field.go)
	// purpSpans caches purposes as rich first-line spans (purposeSpans).
	purpSpans richLineCache
	// Channel filters (server-side, core.ChannelBrowseOpts): membership
	// scope and channel type.
	chanScope dirDropdown
	chanType  dirDropdown
	// The Workspaces filter (each tab's own), Organizations (Channels),
	// Title and Location (People): dir_filters.go.
	wsPick    [3]dirPick
	team      [3]string
	orgPick   dirPick
	orgs      []string
	orgList   async[[]string] // users.slackConnect.orgList
	titlePick dirPick
	locPick   dirPick
	titles    []string
	locs      []string
	facetT    []core.Facet // filter suggestions (searchSharedFacets)
	facetL    []core.Facet
	facetAt   time.Time
	teamAsked map[string]bool // EnsureTeam started

	groups   async[dirGroups]
	groupsQ  string
	groupL   widget.List
	gRows    map[string]*widget.Clickable
	more     widget.Clickable            // the user group browser's "Load More"
	ugRights async[core.UsergroupRights] // canCreateUserGroups (0dhJ Mm)

	ext *scExternal // External: the Slack Connect hub (sc_external.go)
	inv *scInvites  // Invitations (sc_invites.go)
}

// NewDirectories builds the Directories view (People tab selected).
func NewDirectories(h Host) *Directories {
	d := &Directories{
		base:      newBase(h),
		tab:       &tabs{Labels: dirTabLabels, clicks: make([]widget.Clickable, len(dirTabLabels)), Tr: trIn("unified_directory_view")}, // UnifiedDirectoryTabs
		fclk:      map[string]*widget.Clickable{},
		cards:     map[string]*widget.Clickable{},
		rows:      map[string]*widget.Clickable{},
		joinBtn:   map[string]*widget.Clickable{},
		caret:     map[string]*widget.Clickable{},
		member:    map[string]bool{},
		opSeq:     map[string]int{},
		wantFocus: 3,
	}
	d.rowMenu.sel = -1
	d.tab.Hidden = d.tabHidden
	d.ext, d.inv = newSCExternal(d), newSCInvites(d)
	d.chanScope.labels, d.chanScope.ns = dirScopeLabels, nsSearch
	d.chanType.labels, d.chanType.ns = dirTypeLabels, nsSearch
	d.acct.labels, d.acct.ns = dirAcctLabels, nsSearch
	for i := range d.srch {
		d.srch[i] = newSearchIn(dirPlaceholderNS[i], dirPlaceholders[i])
		d.sorts[i].labels, d.sorts[i].ns = dirSortLabels[i], nsSearch
		d.wsPick[i] = newDirPickIn(nsSearch, "Ex. Acme Inc", false)
	}
	d.orgPick = newDirPickIn(nsActivity, "Ex. #project-unicorn", true)
	d.titlePick = newDirPickIn(nsSearch, "Ex. Director", true)
	d.locPick = newDirPickIn(nsSearch, "Ex. New York", true)
	return d
}

// ShowTab selects a tab: 0 People, 1 Channels, 2 User Groups (3 External,
// 4 Invitations).
func (d *Directories) ShowTab(i int) {
	if i < 0 || i >= len(d.tab.Labels) {
		return
	}
	d.tab.Sel = i
	d.wantFocus = 3
	d.closeMenus()
}

// Tab is the shown tab's label ("Channels").
func (d *Directories) Tab() string { return dirTabLabels[d.cur()] }

// tabHidden is UnifiedDirectoryTabs' list: User Groups only with
// isUserGroupsTabVisible (Va2n fB: not a guest, the user_groups__manage
// feature), External and Invitations only with isSlackConnectHubEnabled
// (HE3L: not a guest). Neither waits on the network as Slack has them:
// the viewer's is_restricted comes with the self user, and the
// featureAccess store is persisted (core.FeatureAccess reads last
// launch's answer until this one's), so the strip doesn't jump.
func (d *Directories) tabHidden(i int) bool {
	c := d.h.Core()
	if c == nil {
		return false
	}
	switch i {
	case dirTabGroups:
		if c.ViewerRestricted() {
			return true
		}
		// with neither this launch's answer nor a persisted one the tab is
		// drawn, and a later answer takes it away only for a viewer it
		// doesn't apply to (Slack's blocking boot read never draws the
		// strip without one)
		on, known := c.FeatureState(core.FeatureUserGroupsManage)
		return known && !on
	case dirTabExternal, dirTabInvites:
		return c.ViewerRestricted()
	}
	return false
}

// cur is the tab whose content shows: the selected one, or People when
// that one isn't in the strip (UnifiedDirectoryTabsContent's fallback;
// the selection stays, so the tab's content comes once it is allowed).
func (d *Directories) cur() int {
	if d.tabHidden(d.tab.Sel) {
		return dirTabPeople
	}
	return d.tab.Sel
}

// TabShown reports whether tab i is in the strip.
func (d *Directories) TabShown(i int) bool { return i >= 0 && i < len(d.tab.Labels) && !d.tabHidden(i) }

func (d *Directories) closeMenus() {
	for i := range d.sorts {
		d.sorts[i].open = false
	}
	d.menuID, d.rowMenu.open = "", false
	d.chanScope.open, d.chanType.open, d.acct.open = false, false, false
	d.closePicks()
}

// Layout draws the view, filling the constraints.
func (d *Directories) Layout(gtx C) D {
	d.frame()
	size := gtx.Constraints.Max
	defer d.press.begin(gtx).Pop()
	fill(gtx, image.Rectangle{Max: size}, d.p.Surface)
	if d.tab.update(gtx) {
		d.closeMenus()
		d.wantFocus = 3
	}
	d.update(gtx)
	gtx.Constraints = layout.Exact(size)
	col(gtx,
		layout.Rigid(d.titleRow),
		layout.Rigid(func(gtx C) D {
			return layout.Inset{Left: 16}.Layout(gtx, func(gtx C) D { return dirTabStripSel(&d.base, gtx, d.tab, dirTabIcons, dirTabIconsSel, nil) })
		}),
		layout.Flexed(1, d.body),
	)
	return D{Size: size}
}

// titleRow: h 49, "Directories" 18px/24px 900 at x 18.
func (d *Directories) titleRow(gtx C) D {
	w, h := gtx.Constraints.Max.X, gtx.Dp(49)
	g := gtx
	g.Constraints = layout.Exact(image.Pt(w, h))
	layout.Inset{Left: 18, Right: 18}.Layout(g, func(gtx C) D {
		return layout.W.Layout(gtx, func(gtx C) D {
			return d.label(gtx, 18, wBlack, d.p.Text, i18n.T("unified_directory_view", "Directories"))
		}) // UnifiedDirectoryViewHeader
	})
	return D{Size: image.Pt(w, h)}
}

// update runs searches (debounced), first loads, menus and pending writes.
func (d *Directories) update(gtx C) {
	t := d.cur()
	if t != d.lastTab {
		if d.lastTab == dirTabPeople { // BrowsePeopleView unmounted: a new visit next time
			d.pHero, d.heroOff[dirTabPeople] = dirPeopleHero{}, false
		}
		if d.lastTab == dirTabGroups { // BrowseUserGroupsView unmounted
			d.gHero, d.heroOff[dirTabGroups] = dirPeopleHero{}, false
		}
		d.lastTab = t
	}
	d.pollOps()
	d.watchMembership()
	d.applyNotes()
	if t > dirTabGroups {
		return
	}
	if d.wantFocus > 0 {
		// The editor may not have been laid out yet; retry for a few frames.
		if gtx.Focused(&d.srch[t].ed) {
			d.wantFocus = 0
		} else {
			gtx.Execute(key.FocusCmd{Tag: &d.srch[t].ed})
			d.wantFocus--
			gtx.Execute(op.InvalidateCmd{})
		}
	}
	if d.clear.Clicked(gtx) {
		d.srch[t].ed.SetText("")
		d.deb[t].set("", gtx.Now)
		d.deb[t].sent = ""
		d.load(t, "")
		gtx.Execute(key.FocusCmd{Tag: &d.srch[t].ed})
	}
	q, changed, submitted := d.srch[t].update(gtx)
	if changed {
		d.deb[t].set(q, gtx.Now)
	}
	if submitted {
		d.deb[t].set(q, gtx.Now)
		d.deb[t].sent = q
		d.load(t, q)
	} else if dq, ok := d.deb[t].due(gtx, dirDebounce); ok {
		d.load(t, dq)
	}
	switch t {
	case dirTabPeople:
		if !d.people.started() {
			d.load(t, q)
		}
	case dirTabChannels:
		if !d.chans.started() {
			d.load(t, q)
		}
	case dirTabGroups:
		if !d.groups.started() {
			d.load(t, q)
		}
	}
	if d.sorts[t].update(gtx) {
		d.load(t, q)
	}
	if d.reset[t].Clicked(gtx) {
		// Slack's "Reset": every filter back to its default, sort too
		changed := d.sorts[t].sel != 0
		d.sorts[t].sel = 0
		switch t {
		case dirTabPeople:
			fieldSet := d.field.clear() // always clear, even if an earlier filter already changed
			changed = changed || d.acct.sel != 0 || len(d.titles) > 0 || len(d.locs) > 0 || fieldSet
			d.acct.sel, d.titles, d.locs = 0, nil, nil
		case dirTabChannels:
			changed = changed || d.chanScope.sel != 0 || d.chanType.sel != 0 || len(d.orgs) > 0
			d.chanScope.sel, d.chanType.sel, d.orgs = 0, 0, nil
		}
		changed = changed || d.team[t] != ""
		d.team[t] = ""
		if changed {
			d.load(t, q)
		}
	}
	if d.sorts[t].open || d.acct.open || d.chanScope.open || d.chanType.open {
		d.closePicks()
	}
	switch t {
	case dirTabPeople:
		if v, ok, _ := d.people.get(); ok {
			d.takeFacets(gtx.Now, v.titles, v.locs)
		}
	case dirTabChannels:
		// SearchFilterOrgs reads the connected organizations on mount
		if c := d.h.Core(); c != nil && !d.orgList.started() {
			d.orgList.load(d.h, false, func(ctx context.Context) ([]string, error) { return c.ConnectedOrgs(ctx) })
		}
	}
	switch t {
	case dirTabPeople:
		if d.acct.update(gtx) {
			d.load(t, q)
		}
	case dirTabChannels:
		if d.chanScope.update(gtx) {
			d.chanType.open = false
			d.load(t, q)
		}
		if d.chanType.update(gtx) {
			d.chanScope.open = false
			d.load(t, q)
		}
	}
	action, hero := d.action[t].Clicked(gtx), d.heroBtn[t].Clicked(gtx)
	switch {
	case t == dirTabPeople && (action || hero):
		// InvitePeopleButton and the banner's primaryCTAOnClick:
		// openInviteModal({source: "people_browser"} / "people_browser_hero")
		d.InvitePeople(hero)
	case t == dirTabGroups && (action || hero):
		// CreateUserGroupButton and the banner's primaryCTAOnClick
		d.CreateUserGroup()
	case action || hero:
		// Slack's channel browser "Create Channel" opens the create modal
		if cc, ok := d.h.(interface{ OpenCreateChannel() }); ok && t == dirTabChannels {
			cc.OpenCreateChannel()
		}
	}
	if d.heroClose[t].Clicked(gtx) {
		switch t { // onCloseBanner: setUserPref({pref: prefName, value: true})
		case dirTabPeople:
			d.ClosePeopleHero()
		case dirTabGroups:
			d.CloseGroupsHero()
		default:
			d.heroOff[t] = true
		}
	}
}

// InvitePeople is the People tab's "Invite People" (hero false) or the
// banner's "Invite people" (hero true): openInviteModal with source
// people_browser or people_browser_hero. Without canUserSeeInviteModal
// neither button is drawn, so it does nothing.
func (d *Directories) InvitePeople(hero bool) {
	src := popups.InviteFromPeopleBrowser
	if hero {
		src = popups.InviteFromPeopleBrowserHero
	}
	if ph, ok := d.h.(popups.Host); ok && d.canSeeInvite() {
		popups.OpenInviteModal(ph, src)
	}
}

// PeopleHero reports whether the People banner is up, and whether it has
// its "Invite people" button.
func (d *Directories) PeopleHero() (shown, button bool) {
	if d.cur() != dirTabPeople || !d.showPeopleHero() {
		return false, false
	}
	return true, d.canSeeInvite()
}

// PageLeft is the route moving off Directories (the ui root's
// afterRoute): Slack unmounts BrowsePeopleView, so the next visit reads
// the banner's pref again.
func (d *Directories) PageLeft() {
	d.pHero, d.heroOff[dirTabPeople] = dirPeopleHero{}, false
	d.gHero, d.heroOff[dirTabGroups] = dirPeopleHero{}, false
}

// PeopleLoaded reports the People tab's first page in, not loading.
func (d *Directories) PeopleLoaded() bool {
	_, loaded, _ := d.people.get()
	return loaded && !d.people.busy()
}

// InviteButtonShown reports InvitePeopleButton beside People's search.
func (d *Directories) InviteButtonShown() bool { return d.canSeeInvite() }

// ClosePeopleHero is the banner's close button (onCloseBanner).
func (d *Directories) ClosePeopleHero() {
	d.heroOff[dirTabPeople] = true
	d.pHero.markSeen(d.h, dirPrefSeenPeopleEdu)
}

// canSeeInvite is canUserSeeInviteModal (client-boot c1OI Lz):
// InvitePeopleButton renders nothing without it, and the People banner
// drops its button.
func (d *Directories) canSeeInvite() bool {
	c := d.h.Core()
	return c != nil && c.CanSeeInviteModal()
}

// The People banner's prefs (client-boot ogf8 N_).
const (
	dirPrefSeenPeopleEdu         = "browsers_seen_initial_people_education"
	dirPrefDismissedPeopleLowEdu = "browsers_dismissed_people_low_results_education"
)

// dirPeopleHero is BrowsePeopleView's ExplorerEducationBanner (rhjZ, prefType
// "view_once", prefName SEEN_INITIAL_PEOPLE_BROWSER_EDUCATION) over one
// visit to the People tab. Slack's banner sets the pref when it unmounts
// (and on close), so it stays up for the rest of the visit; Clack's views
// are cached, so the pref is read once when a visit starts (after PageLeft,
// or on a switch back to the tab) and written the first
// time the banner shows.
type dirPeopleHero struct {
	started bool // the visit read the pref
	seen    bool // browsers_seen_initial_people_education at the visit's start
	wrote   bool
	up      bool // the banner was drawn last time the rule was read (User Groups)
}

func (p *dirPeopleHero) markSeen(h Host, pref string) {
	if p.wrote {
		return
	}
	p.wrote = true
	c := h.Core()
	if c == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = c.SetPref(ctx, pref, true)
	}()
}

// showPeopleHero is showPeopleEducationBanner (client-boot ot1p vf): not
// loading, no error, canUserInviteMembersToWorkspace (c1OI eY), and the
// banner not seen yet, or the browser in its initial state (no query, no
// filters) with fewer than 7 people and the low-results banner not
// dismissed.
func (d *Directories) showPeopleHero() bool {
	if d.heroOff[dirTabPeople] {
		return false
	}
	c := d.h.Core()
	if c == nil || !c.CanInviteMembers() {
		return false
	}
	st, loaded, err := d.people.get()
	if !loaded || err != nil || d.people.busy() && d.peopleReq == 1 {
		return false
	}
	h := &d.pHero
	if !h.started {
		h.started = true
		h.seen = c.PrefBool(dirPrefSeenPeopleEdu, false)
	}
	if h.seen && !(d.peopleInitial() && st.total < 7 && !c.PrefBool(dirPrefDismissedPeopleLowEdu, false)) {
		return false
	}
	h.markSeen(d.h, dirPrefSeenPeopleEdu)
	return true
}

// The User Groups banner's prefs (client-boot VpzY N_).
const (
	dirPrefSeenGroupsEdu         = "browsers_seen_initial_user_groups_education"
	dirPrefDismissedGroupsLowEdu = "browsers_dismissed_user_groups_low_results_education"
)

// showGroupsHero is useUserGroupExplorer's banner rule (HF/B D):
// canCreateUserGroups (0dhJ Mm) and showUserGroupsEducationBanner (puFU
// Lf): not loading, no error, and the banner not seen yet, or the browser
// in its initial state with fewer than 10 groups and the low-results
// banner not dismissed. The banner is BrowseUserGroupsView's
// ExplorerEducationBanner (view_once, prefName
// SEEN_INITIAL_USER_GROUPS_BROWSER_EDUCATION), so like People's it writes
// the pref the first time it shows. Slack reads the rule on every render
// and the banner writes the pref as it unmounts: the first fetch after
// it shows (Load More, a sort, a filter) takes it down, and with the pref
// now seen it doesn't come back unless the low-results case holds.
func (d *Directories) showGroupsHero() bool {
	h := &d.gHero
	live := d.groupsHeroLive()
	if h.up && !live { // ExplorerEducationBanner's unmount: view_once writes the pref
		h.seen = true
		h.markSeen(d.h, dirPrefSeenGroupsEdu)
	}
	h.up = live
	return live
}

func (d *Directories) groupsHeroLive() bool {
	if d.heroOff[dirTabGroups] || !d.canCreateGroups() {
		return false
	}
	c := d.h.Core()
	if c == nil {
		return false
	}
	st, loaded, err := d.groups.get()
	if !loaded || err != nil || d.groups.busy() {
		return false
	}
	h := &d.gHero
	if !h.started {
		h.started = true
		h.seen = c.PrefBool(dirPrefSeenGroupsEdu, false)
	}
	if h.seen && !(d.groupsInitial() && st.total < 10 && !c.PrefBool(dirPrefDismissedGroupsLowEdu, false)) {
		return false
	}
	h.markSeen(d.h, dirPrefSeenGroupsEdu)
	return true
}

// groupsInitial is browserHasInitialState for the user group browser: no
// query, no filters.
func (d *Directories) groupsInitial() bool {
	return d.groupsQ == "" && !d.exclDisabled && d.team[dirTabGroups] == ""
}

// GroupsHero reports whether the User Groups banner is up.
func (d *Directories) GroupsHero() bool { return d.cur() == dirTabGroups && d.showGroupsHero() }

// CloseGroupsHero is the User Groups banner's close button.
func (d *Directories) CloseGroupsHero() {
	d.heroOff[dirTabGroups] = true
	d.gHero.markSeen(d.h, dirPrefSeenGroupsEdu)
}

// canCreateGroups is canCreateUserGroups (0dhJ Mm): not a guest, the
// user_groups__manage feature, and CREATE_USER_GROUPS allowed in any of
// the viewer's workspaces (core.UsergroupRights' CreateAny; the answers
// are kept an hour). Without it Slack draws neither "Create User Group"
// nor the banner.
func (d *Directories) canCreateGroups() bool {
	c := d.h.Core()
	if c == nil {
		return false
	}
	if r, ok := c.CachedUsergroupRights(""); ok {
		return r.CreateAny
	}
	if !d.ugRights.busy() {
		d.ugRights.load(d.h, true, func(ctx context.Context) (core.UsergroupRights, error) { return c.UsergroupRights(ctx, ""), nil })
	}
	r, _, _ := d.ugRights.get()
	return r.CreateAny
}

// CreateGroupShown reports CreateUserGroupButton beside the search.
func (d *Directories) CreateGroupShown() bool { return d.canCreateGroups() }

// CreateUserGroup is CreateUserGroupButton's and the banner's onClick:
// openModal(UserGroupEditCreateDialog, focusKey "") — Create User
// Group's first step. Without canCreateUserGroups neither is drawn.
func (d *Directories) CreateUserGroup() {
	if ph, ok := d.h.(popups.Host); ok && d.canCreateGroups() {
		popups.OpenUserGroupCreate(ph)
	}
}

// peopleInitial is browserHasInitialState: no query and no filters.
func (d *Directories) peopleInitial() bool {
	return d.peopleQ == "" && d.acct.sel == 0 && len(d.titles) == 0 && len(d.locs) == 0 && d.team[dirTabPeople] == "" && d.field.custom() == nil
}

func (d *Directories) load(tab int, q string) {
	switch tab {
	case dirTabPeople:
		d.peopleL.Position = layout.Position{}
		d.loadPeople(q, 1)
	case dirTabChannels:
		d.chanL.Position = layout.Position{}
		d.loadChannels(q, 1)
	case dirTabGroups:
		d.groupsQ = q
		d.groupL.Position = layout.Position{}
		d.loadGroups(q, "", false)
	}
}

// loadGroups fetches a page of the user group directory (core.
// SearchUsergroups, 50 a page), as getResults does for it (HKCz h):
//
//   - a new query, sort or filter (more false) starts from nothing: the
//     results reset (uEfq), so the loading rows show until it answers;
//   - Load More (more true) asks from the last answer's cursorMark (none
//     if it had none: the first page again) and adds its groups to the
//     ones shown (updateResultsAndPagination prepends results[page]).
//
// Slack's user group searcher never fails a fetch: on a grid
// userGroupsForSearcher returns the error as its answer, which has no
// items and no totalCount, and off a grid fetchPaginatedUserGroupsWithQuery
// answers an empty page (core does that). So a failed fetch keeps what is
// shown and drops Load More (no totalCount), and with nothing shown it is
// "No results"; there is no error state.
func (d *Directories) loadGroups(q, cursor string, more bool) {
	gs := dirGroupSorts[min(d.sorts[dirTabGroups].sel, len(dirGroupSorts)-1)]
	o := core.UsergroupOpts{Query: q, Sort: gs.sort, Desc: gs.desc, ExcludeDisabled: d.exclDisabled, Team: d.team[dirTabGroups], Cursor: cursor}
	var prev []core.Usergroup
	if more {
		cur, _, _ := d.groups.get()
		prev = append([]core.Usergroup(nil), cur.list...)
	}
	c := d.h.Core()
	if c == nil {
		return
	}
	d.groups.load(d.h, more, func(ctx context.Context) (dirGroups, error) {
		pg, err := c.SearchUsergroups(ctx, o)
		if err != nil {
			if ctx.Err() != nil {
				return dirGroups{}, err // superseded: async drops it
			}
			return dirGroups{list: prev, q: q}, nil
		}
		return dirGroups{list: append(prev, pg.Groups...), total: pg.Total, next: pg.Next, q: q}, nil
	})
}

// loadPeople pages the people directory (core.BrowsePeople: an empty
// query browses everyone, sorted and filtered server-side).
func (d *Directories) loadPeople(q string, page int) {
	d.peopleQ, d.peopleReq = q, page
	o := core.PeopleBrowseOpts{Query: q, Page: page, AccountType: dirAcctKeys[min(d.acct.sel, len(dirAcctKeys)-1)],
		Team: d.team[dirTabPeople], Titles: append([]string(nil), d.titles...), Locations: append([]string(nil), d.locs...),
		CustomFields: d.field.custom()}
	switch d.sorts[dirTabPeople].sel {
	case 1:
		o.Sort = "name"
	case 2:
		o.Sort, o.Desc = "name", true
	}
	var prev []core.User
	if page > 1 {
		cur, _, _ := d.people.get()
		prev = append([]core.User(nil), cur.list...)
	}
	c := d.h.Core()
	d.people.load(d.h, true, func(ctx context.Context) (dirPeople, error) {
		res, err := c.BrowsePeople(ctx, o)
		if err != nil {
			if page > 1 || o.CustomFields != nil {
				return dirPeople{}, err
			}
			// Browse failed: fall back to the user search / the people
			// the client already knows, unsorted by the server.
			var us []core.User
			if q != "" {
				us, err = c.SearchUsers(ctx, q, 50)
			} else {
				us, err = dirKnownPeople(c), nil
			}
			return dirPeople{list: us, total: len(us), page: 1, pages: 1, q: q}, err
		}
		return dirPeople{list: append(prev, res.Users...), total: res.Total, page: res.Page, pages: res.Pages, q: q,
			titles: res.Titles, locs: res.Locations}, nil
	})
}

// dirKnownPeople lists the people in the core snapshot by name.
func dirKnownPeople(c *core.App) []core.User {
	snap := c.Snapshot()
	out := make([]core.User, 0, len(snap.Users))
	for _, u := range snap.Users {
		if u.IsBot || u.Deleted || u.ID == "USLACKBOT" {
			continue
		}
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(displayName(out[i])) < strings.ToLower(displayName(out[j]))
	})
	return out
}

// loadChannels pages the channel directory with the sort, scope and
// type filters (core.BrowseChannelsWith).
func (d *Directories) loadChannels(q string, page int) {
	cs := dirChanSorts[min(d.sorts[dirTabChannels].sel, len(dirChanSorts)-1)]
	o := core.ChannelBrowseOpts{Query: q, Page: page, Sort: cs.sort, Desc: cs.desc,
		Type:       dirTypeKeys[min(d.chanType.sel, len(dirTypeKeys)-1)],
		Membership: dirScopeKeys[min(d.chanScope.sel, len(dirScopeKeys)-1)],
		Team:       d.team[dirTabChannels], Orgs: append([]string(nil), d.orgs...)}
	var prev []core.ChannelHit
	if page > 1 {
		cur, _, _ := d.chans.get()
		prev = append([]core.ChannelHit(nil), cur.list...)
	}
	c := d.h.Core()
	d.chans.load(d.h, true, func(ctx context.Context) (dirChans, error) {
		res, err := c.BrowseChannelsWith(ctx, o)
		if err != nil {
			return dirChans{}, err
		}
		return dirChans{list: append(prev, res.Channels...), total: res.Total, page: res.Page, pages: res.Pages, q: q}, nil
	})
}

// leave is the row's Leave (useChannelExplorer onClickLeave: Slack's
// maybeLeaveChannel): a public channel is left at once, a private one
// after the LeaveChannel confirmation.
func (d *Directories) leave(ch core.ChannelHit) {
	if l, ok := d.h.(interface {
		MaybeLeaveChannel(name, kind string, general bool, leave func())
	}); ok {
		l.MaybeLeaveChannel(ch.Name, ch.Kind, false, func() { d.startJoin(ch, false) })
		return
	}
	d.startJoin(ch, false)
}

// retryToaster is the App's ToastRetry (toast_slack.go).
type retryToaster interface {
	ToastRetry(parts []i18n.Part, icon string, retry func())
}

// dirErrorToast is the search channel list's ErrorToast (client-boot
// render's ChannelListItem, build 83aff18a; the search I18n), on any
// failed join or leave: the warning icon, "Couldn’t join {channelName}."
// bold, then "This could be a connection issue, or just a little blip."
// and a Try again link that runs the same join or leave again; a leave the
// workspace's policy refuses (canLeaveChannelWithReason's
// CANT_LEAVE_GENERAL or CANT_LEAVE_MANDATORY_SHARED_CHANNEL) says
// "Your organization requires everyone to be in it, so no one misses
// important info." with no link.
func dirErrorToast(h interface{ Toast(string) }, join bool, name string, err error, retry func()) {
	ch := "#" + name
	head := nsSearch.T("Couldn’t join {channelName}.", "channelName", ch)
	if !join {
		head = nsSearch.T("Couldn’t leave {channelName}.", "channelName", ch)
	}
	code := core.ErrCode(err)
	policy := !join && (code == "cant_leave_general" || code == "cant_leave_mandatory_shared_channel")
	parts := []i18n.Part{{Text: head, Tag: "strong"}, {Text: " "}}
	if policy {
		parts = append(parts, i18n.Part{Text: nsSearch.T("Your organization requires everyone to be in it, so no one misses important info.")})
		retry = nil
	} else {
		parts = append(parts, i18n.Part{Text: nsSearch.T("This could be a connection issue, or just a little blip.")}, i18n.Part{Text: nsSearch.T("Try again"), Tag: "link"})
	}
	if t, ok := h.(retryToaster); ok && retry != nil {
		t.ToastRetry(parts, "warning", retry)
		return
	}
	if t, ok := h.(interface {
		ToastParts(parts []i18n.Part, icon string, iconCol color.NRGBA, d time.Duration)
	}); ok {
		t.ToastParts(parts, "warning", color.NRGBA{}, 6*time.Second)
		return
	}
	h.Toast(i18n.Plain(parts))
}

// startJoin joins or leaves optimistically; pollOps reverts on failure.
// Only called from a user's click. ch is the row as displayed.
func (d *Directories) startJoin(ch core.ChannelHit, join bool) {
	if d.pending(ch.ID) {
		return
	}
	d.opSeq[ch.ID]++
	d.member[ch.ID] = join
	o := &dirJoinOp{id: ch.ID, name: ch.Name, join: join, prev: ch.IsMember}
	c, id, tt := d.h.Core(), ch.ID, d.tt
	o.a.load(d.h, false, func(ctx context.Context) (bool, error) {
		if join {
			err := joinChannelThunk(ctx, tt, c, id)
			return err == nil, err
		}
		return true, c.Leave(ctx, id)
	})
	d.ops = append(d.ops, o)
}

func (d *Directories) pollOps() {
	keep := d.ops[:0]
	for _, o := range d.ops {
		_, done, err := o.a.get()
		if !done {
			keep = append(keep, o)
			continue
		}
		if err != nil {
			if d.member[o.id] == o.join {
				d.member[o.id] = o.prev
			}
			o := o
			dirErrorToast(d.h, o.join, o.name, err, func() {
				d.startJoin(core.ChannelHit{ID: o.id, Name: o.name, IsMember: o.prev}, o.join)
			})
		}
	}
	for i := len(keep); i < len(d.ops); i++ {
		d.ops[i] = nil
	}
	d.ops = keep
}

// pending reports whether a Join/Leave for id is in flight.
func (d *Directories) pending(id string) bool {
	for _, o := range d.ops {
		if o.id == id {
			return true
		}
	}
	return false
}

// pendingOp returns the in-flight Join/Leave for id, if any.
func (d *Directories) pendingOp(id string) *dirJoinOp {
	for _, o := range d.ops {
		if o.id == id {
			return o
		}
	}
	return nil
}

// watchMembership subscribes to the conversation events that change
// membership: "conv" (joined, renamed, created; verified with a read since
// channel_created also emits it for channels the viewer isn't in) and
// "conv_removed" (left, archived, deleted).
func (d *Directories) watchMembership() {
	d.evq.start(d.h, func(ev core.Event) (dirMemberNote, bool) {
		switch ev.Type {
		case "conv":
			if ev.Conv != nil && isDMKind(ev.Conv.Kind) {
				return dirMemberNote{}, false
			}
			return dirMemberNote{id: ev.Channel, verify: true}, ev.Channel != ""
		case "conv_removed":
			return dirMemberNote{id: ev.Channel, member: false, ev: true}, ev.Channel != ""
		}
		return dirMemberNote{}, false
	})
}

// applyNotes folds queued realtime notes into the membership overrides,
// for channels in the loaded list only.
func (d *Directories) applyNotes() {
	notes := d.evq.drain()
	if len(notes) == 0 {
		return
	}
	st, _, _ := d.chans.get()
	listed := make(map[string]bool, len(st.list))
	for _, h := range st.list {
		listed[h.ID] = true
	}
	c, h := d.h.Core(), d.h
	for _, n := range notes {
		if !listed[n.id] {
			continue
		}
		switch {
		case n.verify:
			d.opSeq[n.id]++
			id, seq := n.id, d.opSeq[n.id]
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				if inf, err := c.ChannelInfo(ctx, id); err == nil {
					d.evq.push(h, dirMemberNote{id: id, member: inf.IsMember, seq: seq})
				}
			}()
		default:
			d.applyMembership(n)
		}
	}
}

func (d *Directories) applyMembership(n dirMemberNote) {
	if n.ev {
		// A removal supersedes reads started before the event.
		d.opSeq[n.id]++
	} else if n.seq != d.opSeq[n.id] {
		return
	}
	if !d.pending(n.id) {
		d.member[n.id] = n.member
	}
}

// eff is a hit as displayed: membership (and the member count) adjusted
// by the overrides.
func (d *Directories) eff(h core.ChannelHit) core.ChannelHit {
	if m, ok := d.member[h.ID]; ok && m != h.IsMember {
		h.IsMember = m
		if m {
			h.NumMembers++
		} else if h.NumMembers > 0 {
			h.NumMembers--
		}
	}
	return h
}

// ---- body ----

// body is the #f8f8f8 area under the tabs: the search row, then a list
// with the hero banner, the filter bar and the results.
func (d *Directories) body(gtx C) D {
	fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, d.p.ReadFill)
	t := d.cur()
	switch t {
	case dirTabExternal:
		return d.ext.page(gtx)
	case dirTabInvites:
		return d.inv.layout(gtx)
	}
	return col(gtx,
		vgap(16),
		layout.Rigid(func(gtx C) D {
			return layout.Inset{Left: dirPad, Right: dirPad}.Layout(gtx, func(gtx C) D {
				return row(gtx, layout.Middle,
					layout.Flexed(1, func(gtx C) D {
						return dirSearchField(&d.base, gtx, d.srch[t], dirFieldStyle{H: 36, Icon: 20, PadL: 12, Gap: 16, Border: dirRing(&d.base, d.p.Surface), Over: d.p.ReadFill}, &d.clear)
					}),
					layout.Rigid(func(gtx C) D {
						if t == dirTabPeople && !d.canSeeInvite() { // InvitePeopleButton: null
							return D{}
						}
						if t == dirTabGroups && !d.canCreateGroups() { // CreateUserGroupButton: null
							return D{}
						}
						return layout.Inset{Left: 12}.Layout(gtx, func(gtx C) D {
							return d.button(gtx, &d.action[t], btnOutline, false, nsBrowsers.T(dirActions[t]))
						})
					}),
				)
			})
		}),
		vgap(16),
		layout.Flexed(1, func(gtx C) D {
			switch t {
			case dirTabPeople:
				return d.peopleTab(gtx)
			case dirTabChannels:
				return d.chansTab(gtx)
			}
			return d.groupsTab(gtx)
		}),
	)
}

// heads returns the list items above the results: hero, filter bar.
func (d *Directories) heads(t int) []W {
	var out []W
	if t == dirTabPeople && d.showPeopleHero() || t == dirTabGroups && d.showGroupsHero() {
		out = append(out, func(gtx C) D { return d.hero(gtx, t) })
	}
	return append(out, func(gtx C) D { return d.filterBar(gtx, t) })
}

// hero is the dismissible #e3f8ff banner: full width with a 4px inset,
// h 246 incl. 12px vertical padding, content at x 79, close button at the
// top right; 30px gap below.
func (d *Directories) hero(gtx C, t int) D {
	w := gtx.Constraints.Max.X
	h := gtx.Dp(246)
	in := gtx.Dp(4)
	rrect(gtx, image.Rect(in, 0, w-in, h), gtx.Dp(8), d.p.PillOnBg)
	x := in + gtx.Dp(75)
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(min(gtx.Dp(517), max(0, w-x-gtx.Dp(64))), h)}
	cd := col(g,
		layout.Rigid(func(gtx C) D {
			return layout.Inset{Bottom: 8}.Layout(gtx, func(gtx C) D { return d.para(gtx, 22, 30, wBlack, d.p.Text, 2, nsBrowsers.T(dirHeroTitle[t])) })
		}),
		layout.Rigid(func(gtx C) D {
			return layout.Inset{Bottom: 16}.Layout(gtx, func(gtx C) D { return d.para(gtx, 15, 22, wReg, d.p.Muted, 0, nsBrowsers.T(dirHeroBody[t])) })
		}),
		layout.Rigid(func(gtx C) D {
			if t == dirTabPeople && !d.canSeeInvite() { // primaryCTAButtonText: undefined
				return D{}
			}
			return d.button(gtx, &d.heroBtn[t], btnOutline, false, nsBrowsers.T(dirHeroBtn[t]))
		}),
	)
	call := m.Stop()
	func() {
		defer op.Offset(image.Pt(x, max(gtx.Dp(12), (h-cd.Size.Y)/2))).Push(gtx.Ops).Pop()
		call.Add(gtx.Ops)
	}()
	func() {
		defer op.Offset(image.Pt(w-gtx.Dp(16+36), gtx.Dp(17))).Push(gtx.Ops).Pop()
		d.iconButton(gtx, &d.heroClose[t], "close", 36, 20, d.p.Sec)
	}()
	return D{Size: image.Pt(w, h+gtx.Dp(30))}
}

// filterBar: h 28 filter buttons 8px apart, the sort select right-aligned,
// 16px above the results.
func (d *Directories) filterBar(gtx C, t int) D {
	return layout.Inset{Left: dirPad, Right: dirPad, Bottom: 16}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		ch := make([]layout.FlexChild, 0, 2*len(dirFilters[t])+2)
		for i, f := range dirFilters[t] {
			if dd := d.filterMenu(t, i); dd != nil {
				ch = append(ch,
					layout.Rigid(func(gtx C) D {
						label := dd.text(min(dd.sel, len(dd.labels)-1))
						if dd == &d.acct && dd.sel == 0 {
							label = nsSearch.T(f.label)
						}
						dims := dirFilterPill(&d.base, gtx, &dd.btn, dirPill{icon: f.icon, label: label, caret: f.caret, open: dd.open, active: dd.sel != 0})
						if dd.open {
							dd.menu(&d.base, gtx, dims.Size, false)
						}
						return dims
					}),
					hgap(8))
				continue
			}
			if pk := d.pickFor(t, f.label); pk != nil {
				ch = append(ch,
					layout.Rigid(func(gtx C) D {
						was := pk.open
						if o, ok := pk.update(gtx); ok && d.applyPick(t, f.label, o) {
							d.load(t, d.srch[t].text())
						}
						if pk.open && !was { // one menu at a time
							d.closeMenus()
							pk.open = true
						}
						text, team, active := d.pickTrigger(t, f.label)
						dims := dirFilterPill(&d.base, gtx, &pk.btn, dirPill{icon: f.icon, team: team, label: text, caret: f.caret, open: pk.open, active: active})
						if pk.open {
							opts, sel := d.pickOpts(t, f.label)
							pk.popover(&d.base, gtx, dims.Size, opts, sel, nsSearch.T("Nothing found"))
						}
						return dims
					}),
					hgap(8))
				continue
			}
			c := dirClick(d.fclk, dirTabLabels[t]+"/"+f.label)
			toggle := t == dirTabGroups && f.label == "Exclude deactivated"
			if c.Clicked(gtx) && toggle {
				d.exclDisabled = !d.exclDisabled
				d.load(dirTabGroups, d.groupsQ)
			}
			icon := f.icon
			if toggle && d.exclDisabled {
				icon = "check"
			}
			ch = append(ch,
				layout.Rigid(func(gtx C) D { return dirFilterBtn(&d.base, gtx, c, icon, nsSearch.T(f.label), f.caret) }),
				hgap(8))
		}
		if t != dirTabGroups {
			// Slack: "Reset", 13px link, 8px after the last filter (shown
			// with the defaults too; C0CFT52NEGM's browser, 2026-11-08)
			ch = append(ch, layout.Rigid(func(gtx C) D { return cdLinkReg(&d.base, gtx, &d.reset[t], 13, nsSearch.T("Reset")) }))
		}
		ch = append(ch,
			layout.Flexed(1, func(gtx C) D { return D{Size: image.Pt(gtx.Constraints.Min.X, 0)} }),
			layout.Rigid(func(gtx C) D {
				dd := &d.sorts[t]
				label := dd.text(dd.sel)
				if t == dirTabChannels && dd.sel == 0 && d.srch[t].text() != "" {
					label = nsSearch.T("Most relevant")
				}
				return dd.layoutSort(&d.base, gtx, label)
			}))
		return row(gtx, layout.Middle, ch...)
	})
}

// filterMenu returns the dropdown behind filter button i of tab t, or nil
// for filters core can't apply yet.
func (d *Directories) filterMenu(t, i int) *dirDropdown {
	switch {
	case t == dirTabPeople && i == 3: // More
		return &d.acct
	case t == dirTabChannels && i == 0:
		return &d.chanScope
	case t == dirTabChannels && i == 1:
		return &d.chanType
	}
	return nil
}

// Filter menus and their core option values.
var (
	dirScopeLabels = []string{"All channels", "My channels", "Other channels"}
	dirScopeKeys   = []string{"", "joined", "other"}
	dirTypeLabels  = []string{"Any channel type", "Public channels", "Private channels", "Archived channels", "External channels"}
	dirTypeKeys    = []string{"", "public", "private", "archived", "external"}
	dirAcctLabels  = []string{"Any account type", "Owners", "Admins", "Full members", "Guests", "Deactivated accounts"}
	dirAcctKeys    = []string{"", "owners", "admins", "members", "guests", "deactivated"}
)

// dirFilterBtn: h 28, radius 8, white, 1px hairline, 13px bold label with
// an optional leading icon and trailing 16px caret.
func dirFilterBtn(b *base, gtx C, c *widget.Clickable, icon, label string, caret bool) D {
	return dirFilterPill(b, gtx, c, dirPill{icon: icon, label: label, caret: caret})
}

// dirPill is a filter pill's content (getFilterTriggerContent).
type dirPill struct {
	icon  string // leading icon
	team  string // leading team icon (16px, 6px before the text)
	label string
	caret bool // FilterDropdownIcon
	open  bool // its menu is open: the caret turns over
	// active is c-filter-pill--active: content-hgl-1 fill and border,
	// inverted text
	active bool
}

// dirFilterPill is the filter bar's FilterPill (p-explorer_controls__button
// --next-filters, p-search_filter__block_item): h 28, radius 8, 1px
// otl-ter, 13px bold, at most 205 wide. Its caret is FilterDropdownIcon
// (DDoZ): SvgIcon caret-down (Slack's chevron) 16px, 4px after the text,
// in the text's colour, turned over (rotate 180deg) while the menu is
// open; p-search_filter__block_item--withCaret pads 4px after it.
func dirFilterPill(b *base, gtx C, c *widget.Clickable, pl dirPill) D {
	return c.Layout(gtx, func(gtx C) D {
		pointerCursor(gtx)
		h := gtx.Dp(28)
		padL, padR := gtx.Dp(12), gtx.Dp(12)
		if pl.icon != "" {
			padL = gtx.Dp(8)
		}
		if pl.caret {
			padR = gtx.Dp(4)
		}
		lead := 0
		if pl.icon != "" {
			lead = gtx.Dp(16 + 4)
		}
		if pl.team != "" {
			lead += gtx.Dp(16 + 6)
		}
		tail := 0
		if pl.caret {
			tail = gtx.Dp(4 + 16)
		}
		tw := b.th.Measure(gtx, 13, wBold, pl.label)
		tw = min(tw, max(0, gtx.Dp(205)-padL-lead-tail-padR))
		w := padL + lead + tw + tail + padR
		r := image.Rect(0, 0, w, h)
		rad := gtx.Dp(8)
		fg := b.p.Text
		if pl.active {
			rrect(gtx, r, rad, b.p.Link)
			fg = rgb(0xffffff)
		} else {
			rrect(gtx, r, rad, b.p.Surface)
			if c.Hovered() {
				rrect(gtx, r, rad, b.p.Hover)
			}
			border(gtx, r, rad, max(1, gtx.Dp(1)), b.p.Border)
		}
		x := padL
		if pl.icon != "" {
			dirAt(gtx, image.Pt(x, (h-gtx.Dp(16))/2), func(gtx C) D { return b.icon(gtx, pl.icon, 16, b.p.Sec) })
			x += gtx.Dp(16 + 4)
		}
		if pl.team != "" {
			s := gtx.Dp(16)
			if cr := b.h.Core(); cr != nil {
				if _, icon, _ := cr.Team(pl.team, 16); icon != "" {
					dirAt(gtx, image.Pt(x, (h-s)/2), func(gtx C) D { return dirImage(b, gtx, icon, image.Pt(s, s), gtx.Dp(4)) })
				}
			}
			x += s + gtx.Dp(6)
		}
		dirAt(gtx, image.Pt(x, 0), func(gtx C) D {
			gtx.Constraints = layout.Exact(image.Pt(tw, h))
			return layout.W.Layout(gtx, func(gtx C) D { return b.label(gtx, 13, wBold, fg, pl.label) })
		})
		if pl.caret {
			ic := "chevron-down"
			if pl.open {
				ic = "chevron-up"
			}
			dirAt(gtx, image.Pt(x+tw+gtx.Dp(4), (h-gtx.Dp(16))/2), func(gtx C) D { return b.icon(gtx, ic, 16, fg) })
		}
		return D{Size: r.Max}
	})
}

// ---- people ----

// dirGrid sizes the people grid for width w: columns, card width, gap.
func dirGrid(gtx C, w int) (cols, cw, gap int) {
	gap = gtx.Dp(dirCardGap)
	cols = max(1, (w+gap)/(gtx.Dp(dirCardMin)+gap))
	cw = (w - gap*(cols-1)) / cols
	return cols, max(cw, 1), gap
}

func (d *Directories) peopleTab(gtx C) D {
	return slackc.Component(gtx, "PeopleGrid", d, (*Directories).peopleProps, (*Directories).peopleGrid)
}

// peopleGrid is the people results (PeopleGrid's native, see slick.go):
// under a patch only the people the plugin left in users are drawn.
func (d *Directories) peopleGrid(gtx C, p slackc.Props) D {
	st, loaded, err := d.people.get()
	us := st.list
	if p != nil {
		us = d.peopleOverride(p, us)
	}
	head := d.heads(dirTabPeople)
	inner := gtx.Constraints.Max.X - 2*gtx.Dp(dirPad)
	cols, cw, gap := dirGrid(gtx, inner)
	cardH := cw + gtx.Dp(dirCardText)
	rows := (len(us) + cols - 1) / cols
	body := max(rows, 1)
	busy := d.people.busy()
	if p := d.peopleL.Position; loaded && err == nil && !busy && st.page < st.pages && p.First+p.Count >= len(head)+rows-2 {
		d.loadPeople(st.q, st.page+1)
		busy = true
	}
	return d.scrollList(gtx, &d.peopleL, len(head)+body+1, func(gtx C, i int) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		if i < len(head) {
			return head[i](gtx)
		}
		i -= len(head)
		switch {
		case i == body:
			if busy && len(us) > 0 {
				return layout.Inset{Top: 4, Bottom: 24}.Layout(gtx, func(gtx C) D {
					return d.centered(gtx, 13, wReg, d.p.Muted, "Loading more people…")
				})
			}
			return D{Size: image.Pt(gtx.Constraints.Max.X, gtx.Dp(24))}
		case !loaded:
			return d.gridSkeleton(gtx, cols, cw, gap, cardH)
		case err != nil && len(us) == 0:
			if d.retry.Clicked(gtx) {
				d.load(dirTabPeople, d.peopleQ)
			}
			return dirListState(gtx, func(gtx C) D { return d.errorState(gtx, err, &d.retry) })
		case len(us) == 0:
			if d.peopleQ == "" {
				return dirListState(gtx, func(gtx C) D {
					return d.emptyState(gtx, "people", i18n.T("channel_details", "Find people"), "Search by name or title to find anyone in "+d.teamName()+".", nil, "")
				})
			}
			return dirListState(gtx, func(gtx C) D {
				return d.emptyState(gtx, "search", "No results", "No one matches “"+d.peopleQ+"”. Check the spelling or try another name.", nil, "")
			})
		}
		return layout.Inset{Left: dirPad, Right: dirPad}.Layout(gtx, func(gtx C) D {
			for c := 0; c < cols; c++ {
				idx := i*cols + c
				if idx >= len(us) {
					break
				}
				dirAt(gtx, image.Pt(c*(cw+gap), 0), func(gtx C) D {
					gtx.Constraints = layout.Exact(image.Pt(cw, cardH))
					return d.personCard(gtx, us[idx], cw, cardH)
				})
			}
			return D{Size: image.Pt(gtx.Constraints.Max.X, cardH+gap)}
		})
	})
}

// personCard: 181x281 white card, radius 8, 1px #1d1c1d21 ring; square
// photo (radius 8 8 0 0); info padded 10px 16px with the name (15/22 700,
// 2 lines) followed by presence and status emoji, then "title · pronouns"
// (13/18, 3 lines). Hover adds a soft shadow and a #1d1c1d@.04 overlay.
func (d *Directories) personCard(gtx C, u core.User, w, h int) D {
	u = d.viewUser(u)
	c := dirClick(d.cards, u.ID)
	if c.Clicked(gtx) {
		d.h.OpenProfile(d.press.at, u.ID)
	}
	return c.Layout(gtx, func(gtx C) D {
		pointerCursor(gtx)
		rad := gtx.Dp(8)
		card := image.Rect(0, 0, w, h)
		if c.Hovered() {
			rrect(gtx, card.Add(image.Pt(0, gtx.Dp(1))).Inset(-gtx.Dp(1)), rad+gtx.Dp(1), flatten(argb(0x14000000), d.p.ReadFill))
		}
		// The hover overlay is flattened over the card surface (Gio blends
		// in linear space, which would make a translucent tint too strong)
		// and stays translucent only over the photo.
		bg := d.p.Surface
		if c.Hovered() {
			bg = flatten(dirHoverTint(&d.base), d.p.Surface)
		}
		rrect(gtx, card, rad, bg)
		func() {
			defer clip.RRect{Rect: image.Rect(0, 0, w, w), NW: rad, NE: rad}.Push(gtx.Ops).Pop()
			fill(gtx, image.Rect(0, 0, w, w), d.p.Track)
			if url := dirFirst(u.Avatar512, u.Avatar192, u.Avatar); url != "" && d.h.Images() != nil {
				if img, ok := d.h.Images().Get(url, w); ok {
					theme.Image(gtx, img, image.Pt(w, w), 0)
				}
			}
			if c.Hovered() {
				fill(gtx, image.Rect(0, 0, w, w), theme.LinearAlpha(dirHoverTint(&d.base), d.p.Surface))
			}
		}()
		dirAt(gtx, image.Pt(gtx.Dp(16), w+gtx.Dp(10)), func(gtx C) D {
			gtx.Constraints = layout.Constraints{Max: image.Pt(w-gtx.Dp(32), h-w-gtx.Dp(20))}
			return col(gtx,
				layout.Rigid(func(gtx C) D { return dirNameMarks(&d.base, gtx, u, displayName(u), 15, wBold, 2) }),
				layout.Rigid(func(gtx C) D {
					sub := dirJoin(" · ", u.Title, u.Pronouns)
					if sub == "" {
						return D{}
					}
					return d.para(gtx, 13, 18, wReg, d.p.Muted, 3, sub)
				}),
			)
		})
		border(gtx, card, rad, max(1, gtx.Dp(1)), dirRing(&d.base, d.p.ReadFill))
		return D{Size: card.Max}
	})
}

// dirNameMarks draws a name (wrapping to maxLines) followed by the 20px
// presence icon and a 16px status emoji, keeping room for them.
func dirNameMarks(b *base, gtx C, u core.User, name string, size unit.Sp, w font.Weight, maxLines int) D {
	extra := 0
	if u.Presence != "" {
		extra += gtx.Dp(20)
	}
	if u.StatusEmojiURL != "" {
		extra += gtx.Dp(20)
	}
	return row(gtx, layout.Start,
		layout.Rigid(func(gtx C) D {
			gtx.Constraints.Max.X = max(0, gtx.Constraints.Max.X-extra)
			gtx.Constraints.Min.X = 0
			return b.para(gtx, size, unit.Sp(float32(size)*22/15), w, b.p.Text, maxLines, name)
		}),
		layout.Rigid(func(gtx C) D {
			if u.Presence == "" {
				return D{}
			}
			return layout.Inset{Top: unit.Dp(float32(size)*22/15-20) / 2}.Layout(gtx, func(gtx C) D { return dirPresence(b, gtx, u.Presence) })
		}),
		layout.Rigid(func(gtx C) D {
			if u.StatusEmojiURL == "" {
				return D{}
			}
			return layout.Inset{Left: 4, Top: unit.Dp(float32(size)*22/15-16) / 2}.Layout(gtx, func(gtx C) D {
				return b.emojiImg(gtx, u.StatusEmojiURL, 16)
			})
		}),
	)
}

// dirJoin joins the non-empty parts with sep.
func dirJoin(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}

func (d *Directories) gridSkeleton(gtx C, cols, cw, gap, cardH int) D {
	rad := gtx.Dp(8)
	return layout.Inset{Left: dirPad, Right: dirPad}.Layout(gtx, func(gtx C) D {
		for r := 0; r < 2; r++ {
			for i := 0; i < cols; i++ {
				dirAt(gtx, image.Pt(i*(cw+gap), r*(cardH+gap)), func(gtx C) D {
					rrect(gtx, image.Rect(0, 0, cw, cardH), rad, d.p.Surface)
					func() {
						defer clip.RRect{Rect: image.Rect(0, 0, cw, cw), NW: rad, NE: rad}.Push(gtx.Ops).Pop()
						fill(gtx, image.Rect(0, 0, cw, cw), d.p.Track)
					}()
					y := cw + gtx.Dp(14)
					x := gtx.Dp(16)
					rrect(gtx, image.Rect(x, y, x+(cw-2*x)*(55+(i*13)%30)/100, y+gtx.Dp(12)), gtx.Dp(4), d.p.Skel)
					y += gtx.Dp(22)
					rrect(gtx, image.Rect(x, y, x+(cw-2*x)*(35+(i*17)%30)/100, y+gtx.Dp(10)), gtx.Dp(4), d.p.Skel)
					border(gtx, image.Rect(0, 0, cw, cardH), rad, max(1, gtx.Dp(1)), dirRing(&d.base, d.p.ReadFill))
					return D{}
				})
			}
		}
		return D{Size: image.Pt(gtx.Constraints.Max.X, 2*(cardH+gap))}
	})
}

// dirListState lays out an empty/error state inside a list (finite height).
func dirListState(gtx C, w W) D {
	h := gtx.Dp(280)
	gtx.Constraints = layout.Exact(image.Pt(gtx.Constraints.Max.X, h))
	w(gtx)
	return D{Size: gtx.Constraints.Max}
}

// ---- channels ----

func (d *Directories) chansTab(gtx C) D {
	st, loaded, err := d.chans.get()
	head := d.heads(dirTabChannels)
	list := st.list
	n := len(list)
	busy := d.chans.busy()
	filtering := d.chanType.sel != 0 || d.chanScope.sel != 0
	if p := d.chanL.Position; loaded && err == nil && !busy && st.page < st.pages && p.First+p.Count >= len(head)+n-5 {
		d.loadChannels(st.q, st.page+1)
		busy = true
	}
	body := max(n, 1)
	return d.scrollList(gtx, &d.chanL, len(head)+body+1, func(gtx C, i int) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		if i < len(head) {
			return head[i](gtx)
		}
		i -= len(head)
		switch {
		case i == body:
			if busy && n > 0 {
				return layout.Inset{Top: 12, Bottom: 24}.Layout(gtx, func(gtx C) D {
					return d.centered(gtx, 13, wReg, d.p.Muted, "Loading more channels…")
				})
			}
			return D{Size: image.Pt(gtx.Constraints.Max.X, gtx.Dp(24))}
		case !loaded:
			return layout.Inset{Left: dirPad - 20, Right: dirPad - 20}.Layout(gtx, func(gtx C) D { return d.skeleton(gtx, 6, 36) })
		case err != nil && n == 0:
			if d.retry.Clicked(gtx) {
				d.load(dirTabChannels, d.srch[dirTabChannels].text())
			}
			return dirListState(gtx, func(gtx C) D { return d.errorState(gtx, err, &d.retry) })
		case n == 0:
			if filtering {
				return dirListState(gtx, func(gtx C) D {
					return d.emptyState(gtx, "hash", "No matching channels", "No channels match these filters. Try another channel type or scope.", nil, "")
				})
			}
			if st.q == "" {
				return dirListState(gtx, func(gtx C) D {
					return d.emptyState(gtx, "hash", i18n.T("lists", "No channels"), "There aren’t any channels to browse yet.", nil, "")
				})
			}
			return dirListState(gtx, func(gtx C) D {
				return d.emptyState(gtx, "search", "No results", "No channels match “"+st.q+"”. Try a different name.", nil, "")
			})
		}
		return layout.Inset{Left: dirPad, Right: dirPad}.Layout(gtx, func(gtx C) D {
			return d.chanRow(gtx, list[i], i == 0, i == n-1)
		})
	})
}

// chanRow: white row in a bordered list (radius 12 on the ends), padding
// 16, h 77. "# name" 15/22 700 ("View channel" on hover), then
// "✓ Joined · N members · purpose" 13/18 #454447. On hover a Join/Leave
// split button. The row's clickable is a sibling below its buttons so a
// button click doesn't also open the channel.
func (d *Directories) chanRow(gtx C, ch core.ChannelHit, first, last bool) D {
	ch = d.eff(ch)
	rc := dirClick(d.rows, ch.ID)
	jb := dirClick(d.joinBtn, ch.ID)
	cb := dirClick(d.caret, ch.ID)
	if jb.Clicked(gtx) && !ch.IsArchived {
		switch {
		case ch.IsMember:
			d.menuID = ""
			d.leave(ch)
		default:
			d.startJoin(ch, true)
		}
	}
	if cb.Clicked(gtx) {
		if d.menuID == ch.ID && d.rowMenu.open {
			d.menuID, d.rowMenu.open = "", false
		} else {
			d.menuID, d.rowMenu.open = ch.ID, true
		}
	}
	menuOpen := d.menuID == ch.ID && d.rowMenu.open
	if menuOpen {
		d.rowMenuUpdate(gtx, ch)
		menuOpen = d.menuID == ch.ID && d.rowMenu.open
	}
	if rc.Clicked(gtx) {
		d.h.Navigate("c/" + ch.ID)
	}
	pend := d.pendingOp(ch.ID)
	hover := rc.Hovered() || jb.Hovered() || cb.Hovered()
	req := ch.IsMember && d.required(ch.ID)
	showBtn := (hover || menuOpen || pend != nil) && !ch.IsArchived && !req
	gtx.Constraints.Min.X = gtx.Constraints.Max.X

	m := op.Record(gtx.Ops)
	dims := layout.Inset{Top: 16, Bottom: 16, Left: 16, Right: 16}.Layout(gtx, func(gtx C) D {
		return row(gtx, layout.Middle,
			layout.Flexed(1, func(gtx C) D {
				return dirFill(gtx, func(gtx C) D {
					// Slack's rows are 75px between hairlines (the browser,
					// 2026-11-08): a 22px name line, 3px, an 18px meta line
					return col(gtx,
						layout.Rigid(func(gtx C) D { return dirMinH(gtx, 22, func(gtx C) D { return d.chanName(gtx, ch, hover, req) }) }),
						vgap(3),
						layout.Rigid(func(gtx C) D {
							return dirMinH(gtx, 18, func(gtx C) D { return d.chanMeta(gtx, ch) })
						}),
					)
				})
			}),
			layout.Rigid(func(gtx C) D {
				if !showBtn {
					return D{}
				}
				label := nsSearch.T("Join")
				if ch.IsMember {
					label = nsSearch.T("Leave")
				}
				if pend != nil {
					label = "Joining…"
					if !pend.join {
						label = "Leaving…"
					}
				}
				var menu func(gtx C, sz image.Point)
				if menuOpen {
					menu = func(gtx C, sz image.Point) { d.rowMenu.menu(&d.base, gtx, sz, true) }
				}
				return layout.Inset{Left: 12}.Layout(gtx, func(gtx C) D { return dirSplitBtn(&d.base, gtx, jb, cb, label, menu) })
			}),
		)
	})
	call := m.Stop()

	dirRowShape(&d.base, gtx, dims.Size, first, last)
	g := gtx
	g.Constraints = layout.Exact(dims.Size)
	rc.Layout(g, func(gtx C) D {
		pointerCursor(gtx)
		return D{Size: dims.Size}
	})
	call.Add(gtx.Ops)
	return dims
}

// dirRowMenu is the Join/Leave caret menu.
var dirRowMenu = []string{"View channel", "Copy link"}

// rowMenuUpdate handles the open caret menu of row ch.
func (d *Directories) rowMenuUpdate(gtx C, ch core.ChannelHit) {
	dd := &d.rowMenu
	dd.labels, dd.ns = dirRowMenu, nsSearch
	dd.sel = -1
	if !dd.update(gtx) {
		if !dd.open {
			d.menuID = ""
		}
		return
	}
	pick := dd.sel
	dd.sel, dd.open, d.menuID = -1, false, ""
	switch pick {
	case 0:
		d.h.Navigate("c/" + ch.ID)
	case 1:
		// the workspace's own link, as the channel menu's Copy link builds
		// it (the team's domain), not one workspace's for every workspace
		if ph, ok := d.h.(popups.Host); ok {
			cdCopy(gtx, popups.ChannelLink(ph, ch.ID))
			d.h.Toast(i18n.T("file", "Link copied to clipboard"))
		}
	}
}

func (d *Directories) chanName(gtx C, ch core.ChannelHit, hover, req bool) D {
	ic := "hash"
	if ch.Kind == "private" {
		ic = "lock"
	}
	return row(gtx, layout.Middle,
		layout.Rigid(func(gtx C) D { return d.icon(gtx, ic, 15, d.p.Text) }),
		hgap(2),
		layout.Rigid(func(gtx C) D { return d.label(gtx, 15, wBold, d.p.Text, ch.Name) }),
		layout.Rigid(func(gtx C) D {
			if !hover {
				return D{}
			}
			return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return d.label(gtx, 13, wReg, d.p.Muted, nsSearch.T("View channel")) })
		}),
		layout.Rigid(func(gtx C) D {
			if !req {
				return D{}
			}
			return layout.Inset{Left: 24}.Layout(gtx, func(gtx C) D { return d.label(gtx, 13, wReg, d.p.Muted, nsSearch.T("Required")) })
		}),
	)
}

func (d *Directories) chanMeta(gtx C, ch core.ChannelHit) D {
	sep := func() layout.FlexChild {
		return layout.Rigid(func(gtx C) D {
			return layout.Inset{Left: 6, Right: 6}.Layout(gtx, func(gtx C) D { return d.label(gtx, 13, wReg, d.p.Sec, "·") })
		})
	}
	var parts []layout.FlexChild
	add := func(ch ...layout.FlexChild) {
		if len(parts) > 0 {
			parts = append(parts, sep())
		}
		parts = append(parts, ch...)
	}
	switch {
	case ch.IsArchived:
		add(layout.Rigid(func(gtx C) D { return d.label(gtx, 13, wReg, d.p.Sec, nsSearch.T("Archived")) }))
	case ch.IsMember:
		add(layout.Rigid(func(gtx C) D { return d.icon(gtx, "check", 13, d.joinedColor()) }),
			hgap(2),
			layout.Rigid(func(gtx C) D { return d.label(gtx, 13, wBold, d.joinedColor(), nsSearch.T("Joined")) }))
	}
	// The client snapshot (My channels) has no member counts; a channel
	// never really has 0 members, so 0 means unknown.
	if ch.NumMembers > 0 {
		add(layout.Rigid(func(gtx C) D { return d.label(gtx, 13, wReg, d.p.Sec, dirMembers(ch.NumMembers)) }))
	}
	if strings.TrimSpace(ch.Purpose) != "" {
		if spans := d.purposeSpans(gtx.Now, ch.Purpose); len(spans) > 0 {
			add(layout.Flexed(1, func(gtx C) D {
				return dirFill(gtx, func(gtx C) D { return d.spanLine(gtx, spans, 13, d.p.Sec) })
			}))
		} else if p := d.plainPurpose(ch.Purpose); p != "" {
			add(layout.Flexed(1, func(gtx C) D {
				return dirFill(gtx, func(gtx C) D { return d.label(gtx, 13, wReg, d.p.Sec, p) })
			}))
		}
	}
	return row(gtx, layout.Middle, parts...)
}

// joinedColor is the "✓ Joined" green (#007a5a; the brighter presence
// green in dark mode, where #007a5a is unreadable on the dark surface).
func (d *Directories) joinedColor() color.NRGBA {
	if d.th.Dark {
		return d.p.Presence
	}
	return d.p.Green
}

// dirMinH lays w out with at least h (sp) of height, its content
// centered vertically in the extra space.
func dirMinH(gtx C, h unit.Sp, w W) D {
	m := op.Record(gtx.Ops)
	dims := w(gtx)
	call := m.Stop()
	min := gtx.Sp(h)
	off := 0
	if dims.Size.Y < min {
		off = (min - dims.Size.Y) / 2
		dims.Size.Y = min
	}
	t := op.Offset(image.Pt(0, off)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	t.Pop()
	return dims
}

// purposeSpans is a purpose's first line as rich spans (Slack's browser
// rows render the purpose's mrkdwn: emoji, channel names, links).
func (d *Directories) purposeSpans(now time.Time, raw string) []richtext.Span {
	c := d.h.Core()
	if c == nil {
		return nil
	}
	if d.purpSpans == nil || len(d.purpSpans) > 2000 {
		d.purpSpans = richLineCache{}
	}
	return d.purpSpans.get(raw, c.EmojiVersion(), c.Mrkdwn, now)
}

// plainPurpose renders a purpose's mrkdwn (<#C…>, <@U…>, <url|label>) to
// one plain line, cached by the raw text.
func (d *Directories) plainPurpose(raw string) string {
	if !strings.ContainsAny(raw, "<&*_~`") {
		return oneLine(raw)
	}
	if v, ok := d.purp[raw]; ok {
		return v
	}
	if d.purp == nil || len(d.purp) > 2000 {
		d.purp = map[string]string{}
	}
	bs := d.h.Core().Mrkdwn(raw)
	v := oneLine(richtext.PlainText(richtext.Doc{Blocks: bs}))
	if v == "" {
		v = oneLine(raw)
	}
	if !unresolvedMention(bs) { // else its name may still come: read it again
		d.purp[raw] = v
	}
	return v
}

// required reports whether a channel can't be left (the default
// #announcements-style channel); Slack shows "Required" and no button.
func (d *Directories) required(id string) bool {
	c, ok := d.h.Core().Conv(id)
	return ok && c.IsGeneral
}

// dirErr is a short reason for a failed Join/Leave.
func dirErr(err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, "cant_leave_general"):
		return "it’s the default channel, so everyone stays in it"
	case strings.Contains(s, "is_archived"):
		return "the channel is archived"
	case strings.Contains(s, "restricted_action"), strings.Contains(s, "not_allowed"):
		return "an admin restricted this"
	case strings.Contains(s, "channel_not_found"), strings.Contains(s, "method_not_supported_for_channel_type"):
		return "the channel isn’t available"
	}
	return friendlyErr(err)
}

// dirSplitBtn is the outline medium split button: an 80x36 label part
// (radius 8 0 0 8) and a 41x36 caret part (radius 0 8 8 0).
// menu, when set, is drawn in the caret part's frame (the caret menu).
func dirSplitBtn(b *base, gtx C, main, caret *widget.Clickable, label string, menu func(gtx C, sz image.Point)) D {
	h, mw, cw := gtx.Dp(36), gtx.Dp(80), gtx.Dp(41)
	rad := gtx.Dp(8)
	bw := max(1, gtx.Dp(1))
	part := func(c *widget.Clickable, x, w int, rr clip.RRect, inner W) {
		dirAt(gtx, image.Pt(x, 0), func(gtx C) D {
			gtx.Constraints = layout.Exact(image.Pt(w, h))
			return c.Layout(gtx, func(gtx C) D {
				pointerCursor(gtx)
				bg := b.p.Surface
				if c.Hovered() {
					bg = b.p.ReadFill
				}
				paint.FillShape(gtx.Ops, bg, rr.Op(gtx.Ops))
				theme.BorderRRect(gtx, rr, bw, b.p.BorderStr)
				return layout.Center.Layout(gtx, inner)
			})
		})
	}
	// the label part's right border falls outside its clip: the caret
	// part's left one is the only divider
	part(main, 0, mw, clip.RRect{Rect: image.Rect(0, 0, mw+bw, h), NW: rad, SW: rad}, func(gtx C) D {
		return b.label(gtx, 15, wBold, b.p.Text, label)
	})
	part(caret, mw, cw, clip.RRect{Rect: image.Rect(0, 0, cw, h), NE: rad, SE: rad}, func(gtx C) D {
		return b.icon(gtx, "caret-down", 16, b.p.Sec)
	})
	if menu != nil {
		dirAt(gtx, image.Pt(mw, 0), func(gtx C) D {
			menu(gtx, image.Pt(cw, h))
			return D{}
		})
	}
	return D{Size: image.Pt(mw+cw, h)}
}

// dirMembers formats "1 member" / "1,234 members".
func dirMembers(n int) string {
	if i18n.Locale() != i18n.EnUS {
		// the browsers' "{memberCount} {memberCount, plural, …}"
		return i18n.FormatNumber(i18n.Locale(), float64(n)) + " " + i18n.StripTags(nsBrowsers.T("{memberCount, plural, =1 {member} other {members}}", "memberCount", n))
	}
	if n == 1 {
		return "1 member"
	}
	return humanCount(n) + " members"
}

// ---- user groups ----

// groupsTab is useUserGroupExplorer's rows (HF/B): the banner and the
// controls, a loading list while nothing has come, the groups, then
// "No results" (no user groups at all: "No user groups have been
// created yet"; else "You may want to try adjusting your filters."), and
// Load More (ExplorerLoadMoreButton) while fewer than num_found are in,
// its spinner (Button loading) while that page loads.
func (d *Directories) groupsTab(gtx C) D {
	st, loaded, _ := d.groups.get()
	head := d.heads(dirTabGroups)
	list := st.list
	n := len(list)
	busy := d.groups.busy()
	if d.more.Clicked(gtx) && !busy && n < st.total { // onLoadMore: totalCount && results < totalCount
		d.loadGroups(st.q, st.next, true)
		busy = true
	}
	body := max(n, 1)
	return d.scrollList(gtx, &d.groupL, len(head)+body+1, func(gtx C, i int) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		if i < len(head) {
			return head[i](gtx)
		}
		i -= len(head)
		switch {
		case i == body:
			if loaded && n > 0 && n < st.total {
				// p-explorer_pagination margin_top_50: a centered outline
				// medium button, 4px under the list; loading, Slack's
				// LoadingButton (the spinner alone, 80px wide)
				return layout.Inset{Top: 4, Bottom: 24}.Layout(gtx, func(gtx C) D {
					return layout.Center.Layout(gtx, func(gtx C) D {
						if busy {
							return popups.LoadingButton(gtx, d.th, &d.more, popups.BtnMedium, 80)
						}
						return d.button(gtx, &d.more, btnOutline, false, nsBrowsers.T("Load More")) // medium: 36px
					})
				})
			}
			return D{Size: image.Pt(gtx.Constraints.Max.X, gtx.Dp(24))}
		case !loaded || n == 0 && busy:
			return layout.Inset{Left: dirPad - 20, Right: dirPad - 20}.Layout(gtx, func(gtx C) D { return d.skeleton(gtx, 6, 36) })
		case n == 0:
			desc := nsBrowsers.T("You may want to try adjusting your filters.")
			if d.groupsInitial() { // isZeroState
				desc = nsBrowsers.T("No user groups have been created yet")
			}
			return dirListState(gtx, func(gtx C) D { return d.emptyState(gtx, "", nsBrowsers.T("No results"), desc, nil, "") })
		}
		return layout.Inset{Left: dirPad, Right: dirPad}.Layout(gtx, func(gtx C) D { return d.groupRow(gtx, list[i], i == 0, i == n-1) })
	})
}

// GroupsShown is the user group browser's rows (tests): the groups in
// order, num_found, and whether Load More is drawn.
func (d *Directories) GroupsShown() (ids []string, total int, more bool) {
	st, loaded, _ := d.groups.get()
	for _, g := range st.list {
		ids = append(ids, g.ID)
	}
	return ids, st.total, loaded && len(st.list) > 0 && len(st.list) < st.total
}

// GroupsLoadingMore reports Load More drawn loading.
func (d *Directories) GroupsLoadingMore() bool {
	_, _, more := d.GroupsShown()
	return more && d.groups.busy()
}

// GroupsEmpty is the empty state's description when nothing is shown and
// nothing loads ("" otherwise).
func (d *Directories) GroupsEmpty() string {
	st, loaded, _ := d.groups.get()
	if !loaded || d.groups.busy() || len(st.list) > 0 {
		return ""
	}
	if d.groupsInitial() {
		return nsBrowsers.T("No user groups have been created yet")
	}
	return nsBrowsers.T("You may want to try adjusting your filters.")
}

// GroupsLoaded reports the browser's last fetch in, not loading.
func (d *Directories) GroupsLoaded() bool {
	_, loaded, _ := d.groups.get()
	return loaded && !d.groups.busy()
}

// LoadMoreGroups is Load More's onClick.
func (d *Directories) LoadMoreGroups() {
	st, loaded, _ := d.groups.get()
	if loaded && !d.groups.busy() && len(st.list) < st.total {
		d.loadGroups(st.q, st.next, true)
	}
}

// SortGroups picks the user group sort menu's option i (tests).
func (d *Directories) SortGroups(i int) {
	if i >= 0 && i < len(dirGroupSorts) && d.sorts[dirTabGroups].sel != i {
		d.sorts[dirTabGroups].sel = i
		d.load(dirTabGroups, d.groupsQ)
	}
}

// OpenGroup is a group row's onListItemSelect: showUserGroupDetails
// (SRkP q), the group's User Group pane.
func (d *Directories) OpenGroup(id string) {
	if o, ok := d.h.(interface{ OpenUserGroup(id string) }); ok {
		o.OpenUserGroup(id)
	}
}

// groupRow is BrowsePageUserGroup (NQBk; BaseBrowsePageUserGroupEntity,
// Wq+H): h 65, padding 12px 20px. The name 15 700 (a deactivated group:
// "{name} (Deactivated)", the row dim: content-sec text) then "@handle"
// 15 400 8px after it; "N members  ·  description" 13/18 muted on one
// line. The row opens the group's pane.
func (d *Directories) groupRow(gtx C, g core.Usergroup, first, last bool) D {
	if d.gRows == nil {
		d.gRows = map[string]*widget.Clickable{}
	}
	rc := dirClick(d.gRows, g.ID)
	if rc.Clicked(gtx) {
		d.OpenGroup(g.ID)
	}
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	name, fg := dirFirst(g.Name, g.Handle), d.p.Text
	if g.DateDelete != 0 { // !isUserGroupActive: c-base_entity--dim
		name, fg = nsSearch.T("{name} (Deactivated)", "name", name), d.p.Sec
	}
	m := op.Record(gtx.Ops)
	dims := layout.Inset{Top: 12, Bottom: 12, Left: 20, Right: 20}.Layout(gtx, func(gtx C) D {
		return dirFill(gtx, func(gtx C) D {
			return col(gtx,
				layout.Rigid(func(gtx C) D {
					return row(gtx, layout.Baseline,
						layout.Rigid(func(gtx C) D { return d.label(gtx, 15, wBold, fg, name) }),
						layout.Flexed(1, func(gtx C) D {
							return dirFill(gtx, func(gtx C) D {
								return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return d.label(gtx, 15, wReg, fg, "@"+g.Handle) })
							})
						}),
					)
				}),
				layout.Rigid(func(gtx C) D {
					return d.label(gtx, 13, wReg, d.p.Muted, dirJoin("\u00a0\u00a0·\u00a0\u00a0", dirMembers(g.UserCount), oneLine(g.Description)))
				}),
			)
		})
	})
	call := m.Stop()
	dirRowShape(&d.base, gtx, dims.Size, first, last)
	gg := gtx
	gg.Constraints = layout.Exact(dims.Size)
	rc.Layout(gg, func(gtx C) D {
		pointerCursor(gtx)
		return D{Size: dims.Size}
	})
	call.Add(gtx.Ops)
	return dims
}

// ---- shared helpers (also used by details.go) ----

// dirClick returns the persistent clickable for key k.
func dirClick(m map[string]*widget.Clickable, k string) *widget.Clickable {
	c, ok := m[k]
	if !ok {
		c = new(widget.Clickable)
		m[k] = c
	}
	return c
}

func dirFirst(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// dirAt lays out w at offset pt with loose constraints.
func dirAt(gtx C, pt image.Point, w W) D {
	defer op.Offset(pt).Push(gtx.Ops).Pop()
	gtx.Constraints.Min = image.Point{}
	gtx.Constraints.Max.X = max(0, gtx.Constraints.Max.X-pt.X)
	return w(gtx)
}

// dirFill lays out w and reports the full available width, so a Flexed
// child that draws something narrower keeps its neighbours in place.
func dirFill(gtx C, w W) D {
	g := gtx
	g.Constraints.Min.X = 0
	d := w(g)
	d.Size.X = gtx.Constraints.Max.X
	return d
}

// dirImage draws an image (photo) at size with radius, or a placeholder.
func dirImage(b *base, gtx C, url string, size image.Point, rad int) D {
	if url != "" && b.h.Images() != nil {
		if img, ok := b.h.Images().Get(url, max(size.X, size.Y)); ok {
			return theme.Image(gtx, img, size, rad)
		}
	}
	rrect(gtx, image.Rectangle{Max: size}, rad, b.p.Track)
	return D{Size: size}
}

// dirPresence is Slack's 20px presence icon: a filled #20a271 dot when
// active, a hollow #5e5d60 ring when away.
func dirPresence(b *base, gtx C, presence string) D {
	s := gtx.Dp(20)
	dot := gtx.Dp(10)
	c := image.Pt(s/2, s/2)
	if presence == "active" {
		theme.Circle(gtx, c, dot, dirActive)
	} else {
		theme.Circle(gtx, c, dot, b.p.Muted)
		theme.Circle(gtx, c, dot-2*max(1, gtx.Dp(1.5)), b.p.Surface)
	}
	return D{Size: image.Pt(s, s)}
}

// dirRaw picks a raw (unflattened) palette token for the theme, for
// translucent literals composited over a known background with flatten.
func dirRaw(b *base, f func(p *pal) color.NRGBA) color.NRGBA {
	if b.th != nil && b.th.Dark {
		return f(&darkPal)
	}
	return f(&lightPal)
}

// dirListBorder is the bordered-list hairline (#1d1c1d@0.1) over the gray
// body.
func dirListBorder(b *base) color.NRGBA {
	return flatten(dirRaw(b, func(p *pal) color.NRGBA { return p.CardLine }), b.p.ReadFill)
}

// dirRing is the 1px #1d1c1d@.13 ring of cards and field groups, flattened
// over the background it is drawn on.
func dirRing(b *base, over color.NRGBA) color.NRGBA {
	return flatten(dirRaw(b, func(p *pal) color.NRGBA { return p.Ring }), over)
}

// dirHoverTint is the card hover overlay (#1d1c1d@.04; white@.04 in dark).
// It stays translucent: it covers the photo too.
func dirHoverTint(b *base) color.NRGBA {
	if b.th != nil && b.th.Dark {
		return argb(0x0ae8e8e8)
	}
	return argb(0x0a1d1c1d)
}

// dirRowShape paints one row of a bordered list: white fill, 1px border,
// radius 12 at the top of the first row and the bottom of the last, a
// 0 1px 1px rgba(0,0,0,.06) shadow under the last. Non-last rows extend
// 1px down so the next row's top border is the only divider.
func dirRowShape(b *base, gtx C, sz image.Point, first, last bool) {
	r := gtx.Dp(12)
	rect := image.Rectangle{Max: sz}
	if !last {
		rect.Max.Y += max(1, gtx.Dp(1))
	}
	rr := clip.RRect{Rect: rect}
	if first {
		rr.NW, rr.NE = r, r
	}
	if last {
		rr.SW, rr.SE = r, r
		sh := rr
		sh.Rect = rect.Add(image.Pt(0, max(1, gtx.Dp(1))))
		paint.FillShape(gtx.Ops, flatten(argb(0x0f000000), b.p.ReadFill), sh.Op(gtx.Ops))
	}
	paint.FillShape(gtx.Ops, b.p.Surface, rr.Op(gtx.Ops))
	theme.BorderRRect(gtx, rr, max(1, gtx.Dp(1)), dirListBorder(b))
}

// dirTabStrip draws Slack's c-tabs: text-width tabs, padding 8px 0 (h 32),
// margin 0 20px 0 8px, 13px/16px bold; selected #1d1c1d with a 2px accent
// underline, others #454447; optional 16px icons (gap 4) and counts
// (13px 400 #454447, margin-left 4).
func dirTabStrip(b *base, gtx C, t *tabs, icons, counts []string) D {
	return dirTabStripSel(b, gtx, t, icons, nil, counts)
}

// dirTabStripSel is dirTabStrip with selIcons drawn for the selected tab
// (Slack's svgIcon switches to the "-filled" variant).
func dirTabStripSel(b *base, gtx C, t *tabs, icons, selIcons, counts []string) D {
	ch := make([]layout.FlexChild, 0, len(t.Labels))
	for i := range t.Labels {
		if t.Hidden != nil && t.Hidden(i) {
			continue
		}
		ch = append(ch, layout.Rigid(func(gtx C) D {
			return layout.Inset{Left: 8, Right: 20}.Layout(gtx, func(gtx C) D {
				return t.clicks[i].Layout(gtx, func(gtx C) D {
					pointerCursor(gtx)
					sel := i == t.Sel
					fg := b.p.Sec
					if sel || t.clicks[i].Hovered() {
						fg = b.p.Text
					}
					d := layout.Inset{Top: 8, Bottom: 8}.Layout(gtx, func(gtx C) D {
						return row(gtx, layout.Middle,
							layout.Rigid(func(gtx C) D {
								if i >= len(icons) || icons[i] == "" {
									return D{}
								}
								ic := icons[i]
								if sel && i < len(selIcons) && selIcons[i] != "" {
									ic = selIcons[i]
								}
								return layout.Inset{Right: 4}.Layout(gtx, func(gtx C) D { return b.icon(gtx, ic, 16, fg) })
							}),
							layout.Rigid(func(gtx C) D { return b.label(gtx, 13, wBold, fg, t.label(i)) }),
							layout.Rigid(func(gtx C) D {
								if i >= len(counts) || counts[i] == "" {
									return D{}
								}
								return layout.Inset{Left: 4}.Layout(gtx, func(gtx C) D { return b.label(gtx, 13, wReg, b.p.Sec, counts[i]) })
							}),
						)
					})
					if sel {
						h := gtx.Dp(2)
						fill(gtx, image.Rect(0, d.Size.Y-h, d.Size.X, d.Size.Y), b.p.TabLine)
					}
					return d
				})
			})
		}))
	}
	return row(gtx, layout.End, ch...)
}

// dirFieldStyle configures dirSearchField.
type dirFieldStyle struct {
	H, Icon, PadL, Gap unit.Dp
	Border             color.NRGBA
	Over               color.NRGBA // background under the field (focus ring is flattened over it)
	IconColor          color.NRGBA // zero: secondary
	IconDrop           unit.Dp     // the magnifier sits this far below centre
}

// cdFindStyle is Channel Details' search box, a medium c-filter_input:
// 36px, 1px otl-pry, padding 0 8px inside the border, the 20px
// search-medium glyph (nudge_top_1) in the field's content-pry, and 8px
// before the input's text.
func cdFindStyle(p *pal) dirFieldStyle {
	return dirFieldStyle{H: 36, Icon: 20, PadL: 9, Gap: 8, Border: p.InputLine, Over: p.Surface, IconColor: p.Text, IconDrop: 1}
}

// dirSearchField is a search input: radius 8, surface fill, 1px border, a
// magnifier, 15px text; focused its border gives way to Slack's ring (0 0 0 1px #1264a3,
// 0 0 0 5px #1264a3@.3). clear, when set, shows "Clear" while non-empty.
func dirSearchField(b *base, gtx C, s *search, st dirFieldStyle, clr *widget.Clickable) D {
	hgt := gtx.Dp(st.H)
	w := gtx.Constraints.Max.X
	r := image.Rect(0, 0, w, hgt)
	rad := gtx.Dp(8)
	focused := gtx.Focused(&s.ed)
	if focused {
		ring := gtx.Dp(5)
		rrect(gtx, r.Inset(-ring), rad+ring, flatten(theme.WithAlpha(b.p.Link, 0x4d), st.Over))
		one := max(1, gtx.Dp(1))
		rrect(gtx, r.Inset(-one), rad+one, b.p.Link)
	}
	rrect(gtx, r, rad, b.p.Surface)
	if !focused {
		border(gtx, r, rad, max(1, gtx.Dp(1)), st.Border)
	}
	ic := st.IconColor
	if ic == (color.NRGBA{}) {
		ic = b.p.Sec
	}
	g := gtx
	g.Constraints = layout.Exact(image.Pt(w, hgt))
	layout.Inset{Left: st.PadL, Right: 12}.Layout(g, func(gtx C) D {
		return row(gtx, layout.Middle,
			layout.Rigid(func(gtx C) D {
				defer op.Offset(image.Pt(0, gtx.Dp(st.IconDrop))).Push(gtx.Ops).Pop()
				return b.icon(gtx, "search", st.Icon, ic)
			}),
			hgap(st.Gap),
			layout.Flexed(1, func(gtx C) D {
				// the editor fills the field's height and centres its
				// line; the placeholder shares that baseline
				gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, hgt)
				if s.ed.Len() == 0 {
					b.th.EditorPlaceholder(gtx, 15, b.p.Muted, s.placeholder())
				}
				return b.th.Editor(gtx, &s.ed, 15, b.p.Text, b.p.Mention)
			}),
			layout.Rigid(func(gtx C) D {
				if clr == nil || s.ed.Len() == 0 {
					return D{}
				}
				return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D {
					return clr.Layout(gtx, func(gtx C) D {
						pointerCursor(gtx)
						return b.label(gtx, 13, wReg, b.p.Sec, nsSearch.T("Clear"))
					})
				})
			}),
		)
	})
	return D{Size: image.Pt(w, hgt)}
}

// dirPress remembers where the last pointer press landed, in the view's
// coordinates, to anchor popovers (OpenProfile). begin registers a
// pass-through handler that is an ancestor of the whole view, so it sees
// presses that land on any child; Pop the returned stack at the end of
// Layout.
type dirPress struct{ at image.Point }

func (t *dirPress) begin(gtx C) clip.Stack {
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: t, Kinds: pointer.Press})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok && e.Kind == pointer.Press {
			t.at = e.Position.Round()
		}
	}
	st := clip.Rect(image.Rectangle{Max: gtx.Constraints.Max}).Push(gtx.Ops)
	p := pointer.PassOp{}.Push(gtx.Ops)
	event.Op(gtx.Ops, t)
	p.Pop()
	return st
}

// dirDropdown is an inline select with a Slack menu (w 280, bg surface,
// radius 8, padding 8px 0, 28px rows of 15px text; the checked item is
// #1264a3 with a check at the left; hover fills #1264a3 with white text).
type dirDropdown struct {
	labels  []string
	sel     int
	open    bool
	btn     widget.Clickable
	catcher widget.Clickable
	panel   widget.Clickable
	items   []widget.Clickable

	// BasicSelect boundary (layoutSelect): this frame's base and width,
	// a plugin's pick through onSelectionChange, and option labels a
	// plugin overrode (same count as labels).
	b      *base
	width  unit.Dp
	picked int // index+1 of a pick made through onSelectionChange
	shown  []string
	ns     i18n.NS // labels are Slack's strings in ns ("": drawn as is)

	// counts are the options' member counts, drawn at the right of each
	// menu row (KcBz renderOption: 40px, right-aligned, foreground .7;
	// hidden in the field); "" for none. applied tints the field as
	// p-ia_details_popover__filter does once a non-default option is
	// picked (#1264a3 on #1d9bd11a, a #1264a3 border).
	counts  []string
	applied bool
	// head is a group's heading in the menu ("People from"), after a
	// divider, before option headAt; "" for none
	head   string
	headAt int
}

// text is option i's label as drawn (in the active locale when the
// labels are Slack's).
func (dd *dirDropdown) text(i int) string {
	if dd.ns != "" {
		return dd.ns.T(dd.labels[i])
	}
	return dd.labels[i]
}

// update handles clicks and reports whether the selection changed.
func (dd *dirDropdown) update(gtx C) bool {
	if len(dd.items) != len(dd.labels) {
		dd.items = make([]widget.Clickable, len(dd.labels))
	}
	if dd.btn.Clicked(gtx) {
		dd.open = !dd.open
	}
	if dd.catcher.Clicked(gtx) {
		dd.open = false
	}
	dd.panel.Clicked(gtx)
	changed := false
	if dd.picked > 0 {
		if i := dd.picked - 1; i < len(dd.labels) && i != dd.sel {
			dd.sel, changed = i, true
		}
		dd.picked = 0
	}
	for i := range dd.items {
		if dd.items[i].Clicked(gtx) {
			dd.open = false
			if dd.sel != i {
				dd.sel, changed = i, true
			}
		}
	}
	return changed
}

// layoutSort is the directory sort select: h 28, padding 0 12, radius 4,
// 1px #5e5d60@.45, 13px bold, a caret 4px after the label. The menu opens
// right-aligned under it.
func (dd *dirDropdown) layoutSort(b *base, gtx C, label string) D {
	dims := dd.layoutSortButton(b, gtx, label)
	if dd.open {
		dd.menu(b, gtx, dims.Size, true)
	}
	return dims
}

// layoutSortButton is layoutSort's button alone (the caller places the
// menu).
func (dd *dirDropdown) layoutSortButton(b *base, gtx C, label string) D {
	return dd.btn.Layout(gtx, func(gtx C) D {
		pointerCursor(gtx)
		tw := b.th.Measure(gtx, 13, wBold, label)
		h, pad, chev := gtx.Dp(28), gtx.Dp(12), gtx.Dp(16)
		sz := image.Pt(pad+tw+gtx.Dp(4)+chev+pad, h)
		r := image.Rectangle{Max: sz}
		rad := gtx.Dp(4)
		rrect(gtx, r, rad, b.p.Surface)
		if dd.btn.Hovered() || dd.open {
			rrect(gtx, r, rad, b.p.Hover)
		}
		border(gtx, r, rad, max(1, gtx.Dp(1)), b.p.BorderStr)
		dirAt(gtx, image.Pt(pad, 0), func(gtx C) D {
			gtx.Constraints = layout.Exact(image.Pt(tw, h))
			return layout.W.Layout(gtx, func(gtx C) D { return b.label(gtx, 13, wBold, b.p.Text, label) })
		})
		// SearchFilterSingleSelect's caret: SvgIcon caret-down (Slack's
		// chevron), turned over while open
		ic := "chevron-down"
		if dd.open {
			ic = "chevron-up"
		}
		dirAt(gtx, image.Pt(pad+tw+gtx.Dp(4), (h-chev)/2), func(gtx C) D { return b.icon(gtx, ic, 16, b.p.Sec) })
		return D{Size: sz}
	})
}

// layoutSelect is a form select (c-select_button--medium): w x 36, radius
// 8, 1px otl-pry, padding 0 12, 15px value, content-pry chevron at the
// right. The menu opens left-aligned.
func (dd *dirDropdown) layoutSelect(b *base, gtx C, width unit.Dp) D {
	if len(dd.labels) == 0 {
		return D{}
	}
	dd.b, dd.width = b, width
	return slackc.Component(gtx, "BasicSelect", dd, (*dirDropdown).selectProps, (*dirDropdown).layoutSelectNative)
}

// selectProps: BasicSelect {selectId, options [{label, value}],
// selectedOption, onSelectionChange(option), width, size, ariaLabel}.
// Values are the option indexes as strings.
func (dd *dirDropdown) selectProps() slackc.Props {
	opts := make([]any, len(dd.labels))
	for i := range dd.labels {
		opts[i] = slackc.Props{"label": dd.text(i), "value": strconv.Itoa(i)}
	}
	return slackc.Props{"$key": strings.Join(dd.labels, "\x00"), "options": opts,
		"selectedOption": opts[min(dd.sel, len(opts)-1)], "width": int(dd.width), "size": "medium",
		"onSelectionChange": func(o any) {
			var v any
			switch o := o.(type) {
			case slackc.Props:
				v = o["value"]
			case map[string]any:
				v = o["value"]
			}
			var i int
			switch v := v.(type) {
			case string:
				n, err := strconv.Atoi(v)
				if err != nil {
					return
				}
				i = n
			case float64:
				i = int(v)
			default:
				return
			}
			if i >= 0 && i < len(dd.labels) {
				dd.picked = i + 1
			}
		}}
}

// layoutSelectNative is the select field (BasicSelect's native). Under a
// patch it shows the selectedOption label and the options' labels the
// plugin passed (string or element).
func (dd *dirDropdown) layoutSelectNative(gtx C, p slackc.Props) D {
	b, width := dd.b, dd.width
	label := dd.text(min(dd.sel, len(dd.labels)-1))
	var elem slackc.Element
	dd.shown = nil
	if p != nil {
		if so := p.Map("selectedOption"); so != nil {
			if e, ok := so.Elem("label"); ok {
				elem = e
			} else {
				label = so.StrOr("label", label)
			}
		}
		if ol := p.List("options"); len(ol) == len(dd.labels) {
			dd.shown = make([]string, len(ol))
			for i, o := range ol {
				dd.shown[i] = dd.text(i)
				if m, ok := o.(slackc.Props); ok {
					dd.shown[i] = m.StrOr("label", dd.text(i))
				} else if m, ok := o.(map[string]any); ok {
					dd.shown[i] = slackc.Props(m).StrOr("label", dd.text(i))
				}
			}
		}
	}
	st := selectClass.Enter(gtx, hoverState(dd.btn.Hovered()), 0)
	defer st.Leave()
	if st.Hidden() {
		return D{}
	}
	dims := dd.btn.Layout(gtx, func(gtx C) D {
		pointerCursor(gtx)
		w, h, pad, chev := gtx.Dp(width), gtx.Dp(36), gtx.Dp(12), gtx.Dp(16)
		r := image.Rect(0, 0, w, h)
		rad := gtx.Dp(8)
		rrect(gtx, r, rad, b.p.Surface)
		fg, ic, line := st.Color(b.p.Text), b.p.Text, b.p.InputLine
		if dd.applied {
			rrect(gtx, r, rad, flatten(cdTileBg, b.p.Surface))
			fg, ic, line = b.p.Link, b.p.Link, b.p.Link
		}
		if dd.btn.Hovered() || dd.open {
			rrect(gtx, r, rad, b.p.Hover)
		}
		border(gtx, r, rad, max(1, gtx.Dp(1)), line)
		dirAt(gtx, image.Pt(pad, 0), func(gtx C) D {
			gtx.Constraints = layout.Exact(image.Pt(max(0, w-2*pad-chev-gtx.Dp(4)), h))
			if len(elem.Nodes) > 0 {
				return layout.W.Layout(gtx, func(gtx C) D { return slackc.LayoutElement(gtx, elem) })
			}
			return layout.W.Layout(gtx, func(gtx C) D { return b.label(gtx, st.FontSize(15), wReg, fg, label) })
		})
		dirAt(gtx, image.Pt(w-pad-chev, (h-chev)/2), func(gtx C) D { return b.icon(gtx, "chevron-down", 16, ic) })
		return D{Size: r.Max}
	})
	if dd.open {
		dd.menu(b, gtx, dims.Size, false)
	}
	return dims
}

// menu records the open menu and defers it so it draws above everything;
// a full-window catcher under it closes the menu on an outside click.
func (dd *dirDropdown) menu(b *base, gtx C, btn image.Point, right bool) {
	if len(dd.items) != len(dd.labels) {
		return
	}
	m := op.Record(gtx.Ops)
	func() {
		big := 1 << 14
		defer op.Offset(image.Pt(-big, -big)).Push(gtx.Ops).Pop()
		g := gtx
		g.Constraints = layout.Exact(image.Pt(2*big, 2*big))
		dd.catcher.Layout(g, func(gtx C) D { return D{Size: gtx.Constraints.Min} })
	}()
	itemH, padY := gtx.Dp(28), gtx.Dp(8)
	w := gtx.Dp(280)
	if len(dd.counts) > 0 {
		w = gtx.Dp(300) // MembersFilter's minOptionsListWidth
	}
	h := 2*padY + len(dd.labels)*itemH
	divH := 2*padY + max(1, gtx.Dp(1))
	itemY := func(i int) int {
		y := padY + i*itemH
		if dd.head != "" && i >= dd.headAt {
			y += divH + itemH
		}
		return y
	}
	if dd.head != "" {
		h += divH + itemH
	}
	x := 0
	if right {
		x = btn.X - w
	}
	func() {
		defer op.Offset(image.Pt(x, btn.Y+gtx.Dp(4))).Push(gtx.Ops).Pop()
		r := image.Rect(0, 0, w, h)
		rad := gtx.Dp(8)
		theme.Shadow(gtx, r, rad, gtx.Dp(12), argb(0x1f000000))
		rrect(gtx, r, rad, b.p.Surface)
		border(gtx, r, rad, max(1, gtx.Dp(1)), b.p.Ring)
		g := gtx
		g.Constraints = layout.Exact(r.Max)
		dd.panel.Layout(g, func(gtx C) D { return D{Size: r.Max} })
		labels := make([]string, len(dd.labels))
		for i := range labels {
			labels[i] = dd.text(i)
		}
		if len(dd.shown) == len(labels) {
			labels = dd.shown
		}
		if dd.head != "" {
			y := padY + dd.headAt*itemH
			fill(gtx, image.Rect(0, y+padY, w, y+divH-padY), b.p.Border)
			dirAt(gtx, image.Pt(gtx.Dp(24), y+divH), func(gtx C) D {
				gtx.Constraints = layout.Exact(image.Pt(w-gtx.Dp(48), itemH))
				return layout.W.Layout(gtx, func(gtx C) D { return b.label(gtx, 15, wReg, b.p.Sec, dd.head) })
			})
		}
		for i, l := range labels {
			dirAt(gtx, image.Pt(0, itemY(i)), func(gtx C) D {
				gtx.Constraints = layout.Exact(image.Pt(w, itemH))
				return dd.items[i].Layout(gtx, func(gtx C) D {
					pointerCursor(gtx)
					fg := b.p.Text
					if i == dd.sel {
						fg = b.p.Link
					}
					if dd.items[i].Hovered() {
						fill(gtx, image.Rect(0, 0, w, itemH), b.p.Link)
						fg = rgb(0xffffff)
					}
					if i == dd.sel {
						dirAt(gtx, image.Pt(gtx.Dp(4), (itemH-gtx.Dp(16))/2), func(gtx C) D { return b.icon(gtx, "check", 16, fg) })
					}
					dirAt(gtx, image.Pt(gtx.Dp(24), 0), func(gtx C) D {
						gtx.Constraints = layout.Exact(image.Pt(w-gtx.Dp(48), itemH))
						return layout.W.Layout(gtx, func(gtx C) D { return b.label(gtx, 15, wReg, fg, l) })
					})
					if i < len(dd.counts) && dd.counts[i] != "" {
						cfg := theme.WithAlpha(b.p.Text, 0xb3)
						if dd.items[i].Hovered() {
							cfg = rgb(0xffffff)
						}
						cw := gtx.Dp(40)
						dirAt(gtx, image.Pt(w-gtx.Dp(24)-cw, 0), func(gtx C) D {
							gtx.Constraints = layout.Exact(image.Pt(cw, itemH))
							return layout.E.Layout(gtx, func(gtx C) D { return b.label(gtx, 15, wReg, cfg, dd.counts[i]) })
						})
					}
					return D{Size: image.Pt(w, itemH)}
				})
			})
		}
	}()
	op.Defer(gtx.Ops, m.Stop())
}
