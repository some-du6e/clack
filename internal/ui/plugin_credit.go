package ui

// Plugin credits ("By @Jeremy, Ingo Wolf"): a Slack member is an @mention,
// which opens the profile, as Taut's authorsMrkdwn gives them inside the
// Hack Club Slack (app/settings/common.tsx:158, `<@id>` for an author with
// a slackId); in another workspace it links to their Hack Club profile.
// Anyone else with a public page links to that (creditPages).
//
// Each credited person resolves to a member of the workspace Clack is
// signed in to:
//
//  1. a Slack id the data carries: a Taut author's slackId, a Slick
//     author's `<@U…>`, the id in a /team/U… URL, or the slackId of the
//     Taut author (shared/authors.ts) with that name or page. Those ids
//     are Hack Club Slack members, so the id is used in the Hack Club
//     Slack, and anywhere else only when this workspace has that member.
//  2. for a person the data names without any Slack id (Slick's and the
//     library's upstream contributors, unknown names): the one live,
//     human member whose display name, real name or username is the
//     name. Someone the data ties to a Hack Club id isn't name-matched
//     outside the Hack Club Slack: a namesake there is somebody else.
//
// Anyone else is their name as plain text.

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/some-du6e/clack/internal/pluginlib"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/taut"
)

// creditPerson is one name a plugin credits.
type creditPerson struct {
	Name    string
	URL     string
	SlackID string // a Hack Club Slack member id from the plugin's data
}

// creditResolver turns credited people into mrkdwn for one workspace.
type creditResolver struct {
	s  *store.Store // nil: nobody resolves by name or membership
	hc bool         // signed in to the Hack Club Slack
}

// credits is the resolver for the workspace a is signed in to.
func (a *App) credits() creditResolver {
	r := creditResolver{}
	if a == nil {
		return r
	}
	if c := a.Core(); c != nil {
		r.s = c.S
	}
	if t := a.Taut(); t != nil {
		r.hc = t.IsHackClub()
	} else if r.s != nil {
		r.s.RLock()
		r.hc = taut.HackClubIDs[r.s.TeamID] || taut.HackClubIDs[r.s.Self.TeamID]
		r.s.RUnlock()
	}
	return r
}

var creditSepRE = regexp.MustCompile(`\s*,\s*|\s+and\s+`)

var teamURLRE = regexp.MustCompile(`^https://([a-z0-9-]+)\.slack\.com/team/([UW][A-Z0-9]{2,})/?(?:[?#].*)?$`)

// knownCreditAuthor is the Taut author (shared/authors.ts) with that name
// or page.
func knownCreditAuthor(p creditPerson) (taut.Author, bool) {
	name := strings.TrimSpace(p.Name)
	for _, a := range taut.KnownAuthors() {
		if a.SlackID == "" {
			continue
		}
		if p.URL != "" && a.URL == p.URL || p.URL == "" && strings.EqualFold(a.Name, name) {
			return a, true
		}
	}
	return taut.Author{}, false
}

// member reports whether this workspace's store has the live member id.
func (r creditResolver) member(id string) bool {
	if r.s == nil {
		return false
	}
	u, ok := r.s.User(id)
	return ok && u != nil && !u.Deleted
}

// storeName is the loaded member's name, or "".
func (r creditResolver) storeName(id string) string {
	if r.s == nil {
		return ""
	}
	return r.s.UserName(id)
}

// id is p's member id here, or "".
func (r creditResolver) id(p creditPerson) string {
	var hcIDs []string // ids that name a Hack Club Slack member
	if p.SlackID != "" {
		hcIDs = append(hcIDs, p.SlackID)
	}
	if m := teamURLRE.FindStringSubmatch(p.URL); m != nil {
		if m[1] == "hackclub" {
			hcIDs = append(hcIDs, m[2])
		} else if r.member(m[2]) { // another workspace's profile page: only its own member
			return m[2]
		}
	}
	if a, ok := knownCreditAuthor(p); ok {
		hcIDs = append(hcIDs, a.SlackID)
	}
	for _, id := range hcIDs {
		if r.hc || r.member(id) {
			return id
		}
	}
	if len(hcIDs) > 0 {
		return ""
	}
	return r.byName(p.Name)
}

// creditPages are the public pages of contributors the plugins' data names
// without one, by their folded name: their own site, else their GitHub.
var creditPages = map[string]string{
	"adryd":              "https://adryd.com",
	"devansh awatramani": "https://devansh-awat.github.io/",
	"evan gan":           "https://evangan.com",
	"ingo wolf":          "https://inw.sh",
	"josthedude":         "https://jos.gg/",
	"ruben sutton":       "https://scstudios.tech",
	"skavvy":             "https://www.skavvy.net",
	"takahashi shuuji":   "https://shuuji3.xyz",
	"colten brant":       "https://github.com/kanokid",
	"joshua cohen":       "https://github.com/jcEntity",
	"karim":              "https://github.com/some-du6e",
	"kyto-agent":         "https://github.com/kyto-agent",
	"leo":                "https://github.com/leowilkin",
	"maaren":             "https://github.com/SSoggyTacoMan",
	"qwikster":           "https://github.com/qwikster",
	"stelle":             "https://github.com/purestellenium",
}

// creditAliases are other names the data has for one person.
var creditAliases = map[string]string{"echo": "Rowan", "barnav m.": "JosTheDude"}

// creditBots aren't people.
var creditBots = map[string]bool{"vxs": true, "altvxs": true}

// normalCredit is p under the one name they are credited by; false for a
// bot and for nobody.
func normalCredit(p creditPerson) (creditPerson, bool) {
	p.Name = strings.TrimSpace(p.Name)
	k := strings.ToLower(p.Name)
	if creditBots[k] || p.Name == "" && p.SlackID == "" {
		return p, false
	}
	if n := creditAliases[k]; n != "" && p.SlackID == "" {
		p.Name = n
	}
	return p, true
}

// The kinds of page a credit opens, in About's order.
const (
	creditSlack = iota + 1 // a Hack Club Slack profile
	creditSite
	creditGitHub
	creditNone
)

// page is where p's credit goes and what kind of page that is.
func (r creditResolver) page(p creditPerson) (url string, kind int) {
	id := p.SlackID
	if a, ok := knownCreditAuthor(p); ok && id == "" {
		id = a.SlackID
	}
	if id != "" {
		return "https://hackclub.slack.com/team/" + id, creditSlack
	}
	if m := teamURLRE.FindStringSubmatch(p.URL); m != nil && m[1] == "hackclub" {
		return p.URL, creditSlack
	}
	u := p.URL
	if v := creditPages[strings.ToLower(p.Name)]; v != "" {
		u = v
	}
	switch {
	case !strings.HasPrefix(u, "https://"):
		return "", creditNone
	case strings.HasPrefix(u, "https://github.com/"):
		return u, creditGitHub
	}
	return u, creditSite
}

// mention is p as a mention or a link to their page, else their name.
func (r creditResolver) mention(p creditPerson) string {
	name := strings.TrimSpace(p.Name)
	if id := r.id(p); id != "" {
		if name == "" || name == id {
			name = r.storeName(id)
		}
		if name == "" {
			if a, ok := tautAuthorBySlackID(id); ok {
				name = a.Name
			}
		}
		if name == "" || name == id {
			return "<@" + id + ">"
		}
		// labelled, in case the member isn't loaded yet (the store's name wins)
		return "<@" + id + "|" + mrkdwnEscape(strings.NewReplacer("|", " ").Replace(name)) + ">"
	}
	if u, kind := r.page(p); u != "" && name != "" {
		if kind == creditSlack {
			name = "@" + name
		}
		return "<" + u + "|" + mrkdwnEscape(strings.NewReplacer("|", " ").Replace(name)) + ">"
	}
	return mrkdwnEscape(name)
}

// list is people as mentions or names, joined with ", ", each person
// once (Karim 2026-11-13: "By @Jeremy, @Rowan, @Rowan"), in order.
func (r creditResolver) list(people []creditPerson) string {
	people = r.dedupe(people)
	out := make([]string, 0, len(people))
	for _, p := range people {
		if r.id(p) == "" {
			p = r.named(p)
		}
		out = append(out, r.mention(p))
	}
	return strings.Join(out, ", ")
}

// creditKey is who p is: their member id here when they resolve to one,
// else their folded name.
func (r creditResolver) creditKey(p creditPerson) string {
	if id := r.id(p); id != "" {
		return "id:" + id
	}
	if f := store.FoldName(p.Name); f != "" {
		return "name:" + f
	}
	return "id:" + p.SlackID
}

// dedupe drops empty people, bots and repeats of someone listed before (the
// same resolved member, or the same name when unresolved), keeping the
// first's place.
func (r creditResolver) dedupe(people []creditPerson) []creditPerson {
	seen := map[string]bool{}
	out := make([]creditPerson, 0, len(people))
	for _, p := range people {
		p, ok := normalCredit(p)
		if !ok {
			continue
		}
		k := r.creditKey(p)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, p)
	}
	return out
}

// mrkdwnPeople splits a mrkdwn author list (Slick's `<@U…>, <@U…|name>`,
// Taut's older string form) into people.
func mrkdwnPeople(s string) []creditPerson {
	var out []creditPerson
	for _, part := range creditSepRE.Split(strings.TrimSpace(s), -1) {
		if part == "" {
			continue
		}
		if m := mrkdwnUserRE.FindStringSubmatch(part); m != nil && m[0] == part {
			out = append(out, creditPerson{Name: m[2], SlackID: m[1]})
			continue
		}
		out = append(out, creditPerson{Name: mrkdwnUnescape(part)})
	}
	return out
}

func mrkdwnUnescape(s string) string {
	return strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(s)
}

// libraryPeople is a library entry's authors, else its upstream
// contributors.
func libraryPeople(e pluginlib.Entry) []creditPerson {
	var people []creditPerson
	for _, a := range e.Authors {
		if a.Name != "" || a.SlackID != "" {
			people = append(people, creditPerson{Name: a.Name, URL: a.URL, SlackID: a.SlackID})
		}
	}
	if len(people) == 0 {
		for _, c := range e.Contributors {
			people = append(people, creditPerson{Name: c})
		}
	}
	return people
}

// tautPeople is an installed Taut plugin's authors.
func tautPeople(pl taut.PluginInfo) []creditPerson {
	if len(pl.Authors) == 0 {
		return mrkdwnPeople(pl.AuthorsMrkdwn)
	}
	people := make([]creditPerson, 0, len(pl.Authors))
	for _, a := range pl.Authors {
		people = append(people, creditPerson{Name: a.Name, URL: a.URL, SlackID: a.SlackID})
	}
	return people
}

// named gives a person the data has only a Slack id for the name Clack
// knows them by ("a Hack Club Slack member" when it knows none).
func (r creditResolver) named(p creditPerson) creditPerson {
	if p.Name != "" || p.SlackID == "" {
		return p
	}
	p.Name = "a Hack Club Slack member"
	if a, ok := tautAuthorBySlackID(p.SlackID); ok {
		p.Name = a.Name
	} else if n := r.storeName(p.SlackID); n != "" {
		p.Name = n
	}
	return p
}

// short is a list row's credit: "by Jeremy", "by Rowan +1".
func (r creditResolver) short(people []creditPerson) string {
	people = r.dedupe(people)
	if len(people) == 0 {
		return ""
	}
	s := "by " + r.named(people[0]).Name
	if n := len(people) - 1; n > 0 {
		s += " +" + strconv.Itoa(n)
	}
	return s
}

// ---- name lookups ----

// creditNameTTL is how long a name lookup stands before the store is
// asked again (a member renamed); a store holding more or fewer members
// asks again at once (members load as the session goes on).
const creditNameTTL = 15 * time.Second

type creditNameHit struct {
	id    string // "" when nobody or several members have the name
	at    time.Time
	users int // the store's user count then
}

var creditNames struct {
	mu sync.Mutex
	by map[*store.Store]map[string]creditNameHit
}

// forgetCreditNames drops s's names: a stopped session's store.
func forgetCreditNames(s *store.Store) {
	creditNames.mu.Lock()
	delete(creditNames.by, s)
	creditNames.mu.Unlock()
}

// byName is the one member here called name, or "".
func (r creditResolver) byName(name string) string {
	f := store.FoldName(name)
	if r.s == nil || f == "" {
		return ""
	}
	now := time.Now()
	creditNames.mu.Lock()
	if creditNames.by == nil {
		creditNames.by = map[*store.Store]map[string]creditNameHit{}
	}
	m := creditNames.by[r.s]
	if m == nil {
		m = map[string]creditNameHit{}
		creditNames.by[r.s] = m
	}
	hit, ok := m[f]
	creditNames.mu.Unlock()
	users := r.s.UserCount()
	if ok && now.Sub(hit.at) < creditNameTTL && hit.users == users {
		return hit.id
	}
	ids := r.s.UsersNamed([]string{f})[f]
	hit = creditNameHit{at: now, users: users}
	if len(ids) == 1 {
		hit.id = ids[0]
	}
	creditNames.mu.Lock()
	m[f] = hit
	creditNames.mu.Unlock()
	return hit.id
}

// ---- About's contributors ----

// aboutLeads are who About credits first: Jeremy made Taut and Rowan
// Slick, the two plugin systems Clack runs.
var aboutLeads = []string{"jeremy", "rowan"}

// contributors is everyone who made or contributed to a plugin, each once:
// the library's authors and upstream contributors (entries) and the
// installed plugins' authors (more). Hack Club Slack members come first
// (Jeremy and Rowan before the rest), then people with a site of their
// own, then GitHub profiles, by name.
func (r creditResolver) contributors(entries []pluginlib.Entry, more []creditPerson) []creditPerson {
	lead := map[string]int{}
	var all []creditPerson
	for i, k := range aboutLeads {
		for _, a := range taut.KnownAuthors() {
			if strings.EqualFold(a.Name, k) {
				p := creditPerson{Name: a.Name, URL: a.URL, SlackID: a.SlackID}
				all = append(all, p)
				lead[r.creditKey(p)] = i + 1
			}
		}
	}
	for _, e := range entries {
		for _, a := range e.Authors {
			all = append(all, creditPerson{Name: a.Name, URL: a.URL, SlackID: a.SlackID})
		}
		for _, c := range e.Contributors {
			all = append(all, creditPerson{Name: c})
		}
	}
	all = r.dedupe(append(all, more...))
	type ranked struct {
		p          creditPerson
		kind, lead int
		name       string
	}
	rows := make([]ranked, len(all))
	for i, p := range all {
		p = r.named(p)
		_, kind := r.page(p)
		l, ok := lead[r.creditKey(p)]
		if !ok {
			l = len(lead) + 1
		}
		rows[i] = ranked{p, kind, l, store.FoldName(p.Name)}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.kind != b.kind {
			return a.kind < b.kind
		}
		if a.lead != b.lead {
			return a.lead < b.lead
		}
		return a.name < b.name
	})
	for i := range rows {
		all[i] = rows[i].p
	}
	return all
}

// installedPeople is the installed Taut and Slick plugins' authors.
func (a *App) installedPeople() []creditPerson {
	var out []creditPerson
	if t := a.Taut(); t != nil {
		for _, c := range t.Settings().Categories {
			for _, pl := range c.Plugins {
				out = append(out, tautPeople(pl)...)
			}
		}
	}
	if sl := a.Slick(); sl != nil {
		for _, pl := range sl.Settings().Plugins {
			out = append(out, mrkdwnPeople(pl.Authors)...)
		}
	}
	return out
}
