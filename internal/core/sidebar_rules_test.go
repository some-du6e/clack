package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// Synthetic fixtures only. Each case mirrors a branch of Slack's web client
// cited in sidebar_rules.go.

var dormantProps = json.RawMessage(`{"is_dormant":true}`)

// rulesApp: channels general (C1, active), old (C2, dormant), loud (C3,
// dormant with a mention), quiet (C4, muted, read), news (C5, unread).
func rulesApp(t *testing.T, p store.Prefs) *App {
	a, _ := testApp(t)
	a.S.PutConv(slack.Conversation{ID: "C2", Name: "old", IsChannel: true, Properties: dormantProps})
	a.S.PutConv(slack.Conversation{ID: "C3", Name: "loud", IsChannel: true, Properties: dormantProps})
	a.S.PutConv(slack.Conversation{ID: "C4", Name: "quiet", IsChannel: true})
	a.S.PutConv(slack.Conversation{ID: "C5", Name: "news", IsChannel: true})
	a.S.SetCounts(&slack.Counts{Channels: []slack.CountEntry{
		{ID: "C1", Latest: "100.0", LastRead: "100.0"},
		{ID: "C2", Latest: "50.0", LastRead: "50.0"},
		{ID: "C3", Latest: "60.0", LastRead: "10.0", HasUnreads: true, MentionCount: 1},
		{ID: "C4", Latest: "70.0", LastRead: "70.0"},
		{ID: "C5", Latest: "80.0", LastRead: "10.0", HasUnreads: true},
	}})
	a.S.SetPrefs(p, map[string]bool{"C4": true})
	select {
	case <-a.ready:
	default:
		close(a.ready)
	}
	return a
}

// Synthetic fixtures only: ids, names and timestamps are made up.

func tsAgo(d time.Duration) string {
	return strconv.FormatInt(time.Now().Add(-d).Unix(), 10) + ".000100"
}

func sectionsByType(a *App) map[string]string {
	got := map[string]string{}
	for _, s := range a.Snapshot().Sections {
		got[s.Type] = strings.Join(s.Channels, ",")
	}
	return got
}

// dmApp has five DMs; sidebar.dms says two are open.
func dmApp(t *testing.T) (*App, *fakeSlack) {
	a, f := testApp(t)
	a.S.PutUsers([]slack.User{{ID: "U3", Name: "carol"}, {ID: "U4", Name: "dave"}, {ID: "U5", Name: "erin"}})
	for _, c := range []slack.Conversation{
		{ID: "D2", IsIM: true, User: "U2"}, {ID: "D3", IsIM: true, User: "U3"},
		{ID: "D4", IsIM: true, User: "U4"}, {ID: "D5", IsIM: true, User: "U5"},
	} {
		a.S.PutConv(c)
	}
	a.S.SetCounts(&slack.Counts{IMs: []slack.CountEntry{{ID: "D1", Latest: tsAgo(time.Hour)}, {ID: "D3", Latest: tsAgo(2 * time.Hour)}}})
	f.reply["sidebar.dms"] = `{"ok":true,"ims":[
		{"id":"D1","user":"U1","is_open":true,"is_im":true},
		{"id":"D2","user":"U2","is_open":false,"is_im":true},
		{"id":"D3","user":"U3","is_open":true,"is_im":true},
		{"id":"D4","user":"U4","is_open":false,"is_im":true},
		{"id":"D5","user":"U5","is_open":false,"is_im":true}],"mpdms":[]}`
	list, err := a.C.SidebarDMs(context.Background())
	if err != nil || len(list) != 5 || !list[0].IsIM || list[1].IsOpen {
		t.Fatalf("SidebarDMs = %+v, %v", list, err)
	}
	a.setSidebarDMs(list)
	close(a.ready)
	return a, f
}

func TestSidebarShowsOnlyOpenDMs(t *testing.T) {
	a, _ := dmApp(t)
	if got := sectionsByType(a)["direct_messages"]; got != "D1,D3" { // Alice, carol
		t.Fatalf("direct messages = %q, want the open D1,D3", got)
	}
	// closed DMs are still known conversations (switcher, search, history)
	if c, ok := a.Conv("D2"); !ok || c.Kind != "im" {
		t.Errorf("closed DM D2 not resolvable: %+v %v", c, ok)
	}
	if n := len(a.Snapshot().Convs); n != 6 {
		t.Errorf("Snapshot.Convs = %d, want all 6 known conversations", n)
	}
}

// Synthetic fixtures only (fakeslack Size.FileChannels): canvases' and
// lists' hidden conversations, shaped like the real account's.

func bootFileChannels(t *testing.T) (*fakeslack.Server, *App) {
	t.Helper()
	sz := fakeslack.Small
	sz.FileChannels = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, g := range []string{ExpListsPinToSidebar, ExpProgrammableSidebar, ExpSidebarIA6} {
		a.SetExperimentGroup(g, "") // whatever the fake assigns: start from Slack's default (none)
	}
	return fs, a
}

func fileSecOf(s Snapshot, id string) string {
	for _, sec := range s.Sections {
		for _, l := range [][]string{sec.Channels, sec.All} {
			for _, c := range l {
				if c == id {
					return sec.ID
				}
			}
		}
	}
	return ""
}

func fileConvIn(s Snapshot, id string) (Conv, bool) {
	for _, c := range s.Convs {
		if c.ID == id {
			return c, true
		}
	}
	return Conv{}, false
}

// waitSnap polls the sidebar until cond holds (files.info is async).
func waitFileSnap(t *testing.T, a *App, what string, cond func(Snapshot) bool) Snapshot {
	t.Helper()
	dl := time.Now().Add(10 * time.Second)
	for {
		s := a.Snapshot()
		if cond(s) {
			return s
		}
		if time.Now().After(dl) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestEmojiText(t *testing.T) {
	r := emojiOnly{"tada": true}
	if got := richtext.EmojiText(r, "plain *title*"); got != nil {
		t.Errorf("no emoji: %+v, want nil", got)
	}
	got := richtext.EmojiText(r, "a :tada: b :nope: c:tada:")
	if len(got) != 4 || got[0].Text != "a " || got[1].Kind != richtext.Emoji || got[2].Text != " b :nope: c" || got[3].ID != "tada" {
		t.Errorf("spans %+v", got)
	}
}

type emojiOnly map[string]bool

func (e emojiOnly) Emoji(name string) (string, string, bool) {
	if e[name] {
		return "https://emoji.test/" + name + ".png", "", true
	}
	return "", "", false
}

func filterIDs(out []FilterSection) map[string][]string {
	m := map[string][]string{}
	for _, s := range out {
		m[s.ID] = s.Rows
	}
	return m
}

// dmPeopleApp is testApp with ims DMs (D0DMP…, with U0DMP…, every
// partner in the store) of which the first open are open, as sidebar.dms
// says, plus an open group DM with the viewer and two of the closed DMs'
// partners when mpim is set.
func dmPeopleApp(t *testing.T, ims, open int, mpim bool) *App {
	t.Helper()
	a, _ := testApp(t)
	var us []slack.User
	var list []slack.SidebarDM
	for i := range ims {
		uid, ch := fmt.Sprintf("U0DMP%06d", i), fmt.Sprintf("D0DMP%06d", i)
		us = append(us, slack.User{ID: uid, Name: strings.ToLower(uid), Profile: slack.Profile{DisplayName: "Person " + uid}})
		a.S.PutConv(slack.Conversation{ID: ch, IsIM: true, User: uid})
		list = append(list, slack.SidebarDM{ID: ch, IsIM: true, User: uid, IsOpen: i < open})
	}
	if mpim {
		a.S.PutConv(slack.Conversation{ID: "G0DMPMPIM01", Name: "mpdm-me--a--b-1", IsMPIM: true, IsGroup: true, IsPrivate: true,
			Members: []string{"USELF", "U0DMP000990", "U0DMP000991"}})
		list = append(list, slack.SidebarDM{ID: "G0DMPMPIM01", IsMPIM: true, IsOpen: true})
	}
	a.S.PutUsers(us)
	a.setSidebarDMs(list)
	return a
}

// Karim's log of 2026-11-15: each hourly members pass dropped ~580 DM
// partners and the next sidebar snapshot asked users/info for all of them
// (585 missed, 581 asked), because the snapshot read every DM's partner
// through getMemberById, closed DMs included, and the pass touched them
// all. Slack's sidebar reads only its candidates' people (lJBI
// imAndMpimMembers: open DMs and group DMs). Here the store holds more
// than 700 members and Convs 1000 DMs, 40 of them open, and a group DM:
// a pass followed by a snapshot asks for nobody, the open DMs' people
// stay and keep their names, and what went are closed DMs' partners.
func TestMembersPassThenSnapshotAsksNoClosedDMs(t *testing.T) {
	a := dmPeopleApp(t, 1000, 40, true)
	a.snapshotNow()
	if ids := a.S.TakeMissingUsers(); len(ids) != 0 {
		t.Fatalf("the first snapshot asked for %d members (all are in the store)", len(ids))
	}
	people := map[string]bool{"USELF": true, "U0DMP000990": true, "U0DMP000991": true}
	for i := range 40 {
		people[fmt.Sprintf("U0DMP%06d", i)] = true
	}
	if got := a.sidebarPeopleNow(); len(got) != len(people)-1 && len(got) != len(people) {
		t.Errorf("sidebar people %d, want the 40 open DMs' partners and the group DM's members", len(got))
	}
	for _, id := range a.sidebarPeopleNow() {
		if !people[id] {
			t.Errorf("%s is a sidebar person: only open DMs' and group DMs' people are", id)
		}
	}

	gone := a.EvictMembers()
	if n, _ := a.S.MembersStats(); len(gone) == 0 || n != store.MembersTarget {
		t.Fatalf("the pass let %d go, %d left (want %d)", len(gone), n, store.MembersTarget)
	}
	for _, id := range gone {
		if people[id] {
			t.Errorf("the pass let %s go, one of the sidebar's people", id)
		}
	}
	s := a.snapshotNow()
	if ids := a.S.TakeMissingUsers(); len(ids) != 0 {
		slices.Sort(ids)
		t.Fatalf("the snapshot after the pass asked users/info for %d members (%v…): closed DMs' partners aren't read",
			len(ids), ids[:min(len(ids), 5)])
	}
	names := map[string]string{}
	for _, c := range s.Convs {
		names[c.ID] = c.Name
	}
	for i := range 40 {
		ch, uid := fmt.Sprintf("D0DMP%06d", i), fmt.Sprintf("U0DMP%06d", i)
		if names[ch] != "Person "+uid {
			t.Fatalf("open DM %s is named %q after the pass", ch, names[ch])
		}
		if _, ok := s.Users[uid]; !ok {
			t.Fatalf("open DM %s's partner isn't in the snapshot's users", ch)
		}
	}
	// the lookups were hits: the open DMs' partners are the last found
	if a.S.MemberAccessed("U0DMP000000").IsZero() || !a.S.MemberAccessed("U0DMP000500").IsZero() {
		t.Error("the snapshot recorded hits on the wrong members")
	}
	// control: reading every DM's partner through getMemberById, as the
	// snapshot did (conv and Users for each DM), asks for the closed DMs'
	// partners the pass let go, so this test reproduces the bug
	var ims []string
	a.S.RLock()
	for _, c := range a.S.Convs {
		if c.IsIM {
			ims = append(ims, c.ID)
		}
	}
	a.S.RUnlock()
	for _, id := range ims {
		if c, ok := a.S.Conv(id); ok {
			a.users([]string{a.conv(c).User})
		}
	}
	if n := len(a.S.TakeMissingUsers()); n == 0 {
		t.Error("control: reading every DM's partner asked for nobody; the test no longer reproduces the bug")
	} else {
		t.Logf("control: the old snapshot's reads would have asked users/info for %d members", n)
	}
}

// Boot asks users/info for the sidebar's DM partners only: the open DMs'
// (sidebar.dms) and closed ones with unreads (client.counts), which are
// sidebar rows too. Neither the snapshot nor the members fetcher asks for
// another closed DM's partner or a closed group DM's members afterwards.
// Before, boot asked for every DM's partner (users.conversations lists
// the closed ones too), so with the closed ones dropped by the hourly pass
// every launch fetched them again.
func TestBootAsksOpenDMPartnersOnly(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	const closed, mpA, mpB = "U0CLOSEDDM1", "U0CLOSEDMP1", "U0CLOSEDMP2" // not in the fake's directory
	const unread = "U0CLOSEDUN1"                                         // a closed DM with unreads: a sidebar row
	fs.AddClosedDM("D0CLOSEDDM1", closed)
	fs.AddClosedMPDM("G0CLOSEDMP1", "mpdm-closed-1", []string{fakeslack.SelfID, mpA, mpB})
	fs.AddClosedDM("D0CLOSEDUN1", unread)
	// read up to an old message: client.counts has it unread
	if err := slack.New(fs.Creds()).Call(context.Background(), "conversations.mark",
		url.Values{"channel": {"D0CLOSEDUN1"}, "ts": {"1700000000.000000"}}, nil); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	asked := map[string]bool{}
	fs.SetEdgeHook(func(method string, body map[string]json.RawMessage) (any, bool) {
		if method == "edge/users/info" {
			var up map[string]int
			_ = json.Unmarshal(body["updated_ids"], &up)
			mu.Lock()
			for id := range up {
				asked[id] = true
			}
			mu.Unlock()
		}
		return nil, false
	})
	a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !a.SidebarDMsKnown() {
		t.Fatal("sidebar.dms didn't answer")
	}
	openPartner := ""
	var ims [][2]string // id, partner (dmOpen takes a.mu: not under the store's lock)
	a.S.RLock()
	for _, c := range a.S.Convs {
		if c.IsIM && c.User != fakeslack.SelfID && c.ID != "D0CLOSEDDM1" && c.ID != "D0CLOSEDUN1" {
			ims = append(ims, [2]string{c.ID, c.User})
		}
	}
	a.S.RUnlock()
	for _, im := range ims {
		if a.dmOpen(im[0]) {
			openPartner = im[1]
			break
		}
	}
	if openPartner == "" {
		t.Fatal("no open DM")
	}
	if _, ok := a.S.RawUser(openPartner); !ok {
		t.Errorf("boot didn't load open DM partner %s", openPartner)
	}
	for range 3 {
		a.Snapshot()
		a.InvalidateSnapshot()
		time.Sleep(300 * time.Millisecond) // the members fetcher's debounce: a miss is asked by now
	}
	mu.Lock()
	defer mu.Unlock()
	for _, id := range []string{closed, mpA, mpB} {
		if asked[id] {
			t.Errorf("users/info was asked for %s, a closed DM's person", id)
		}
	}
	if len(asked) == 0 {
		t.Error("the edge hook saw no users/info at all")
	}
	if !asked[unread] {
		t.Error("users/info wasn't asked for the partner of a closed DM with unreads (a sidebar row)")
	}
}

func TestTempMuteSidebar(t *testing.T) {
	t.Run("ActiveOnlyHidesDormantChannels", func(t *testing.T) {
		// hide_inactive_channels -> "active": dormant channels go, unless they
		// have a badge (improve_mute_pref); muted read channels go too.
		a := rulesApp(t, store.Prefs{SidebarBehavior: "hide_inactive_channels"})
		if got := sectionsByType(a)["channels"]; got != "C1,C3,C5" { // general, loud, news
			t.Errorf("Active only = %s", got)
		}
		// filter_dormant_channels off: "active" hides nothing dormant
		a.setExperiments(map[string]string{"improve_mute_pref": "on"})
		if got := sectionsByType(a)["channels"]; got != "C1,C3,C5,C2" { // old is back; muted quiet still hidden
			t.Errorf("without filter_dormant_channels = %s", got)
		}
	})

	t.Run("UnreadsOnlyAndMentionsOnly", func(t *testing.T) {
		a := rulesApp(t, store.Prefs{SidebarBehavior: "hide_read_channels"})
		if got := sectionsByType(a)["channels"]; got != "C3,C5" {
			t.Errorf("Unreads only = %s", got)
		}
		a.S.SetPrefs(store.Prefs{SidebarBehavior: "show_mentions_only"}, map[string]bool{"C4": true})
		if got := sectionsByType(a)["channels"]; got != "C3" {
			t.Errorf("Mentions only = %s", got)
		}
	})

	t.Run("CollapsedSectionKeepsUnreadMuted", func(t *testing.T) {
		a := rulesApp(t, store.Prefs{SidebarBehavior: "hide_inactive_channels"})
		a.S.SetCounts(&slack.Counts{Channels: []slack.CountEntry{
			{ID: "C1", Latest: "100.0", LastRead: "100.0"},
			{ID: "C4", Latest: "70.0", LastRead: "1.0", HasUnreads: true}, // muted, unread, no mention
			{ID: "C5", Latest: "80.0", LastRead: "10.0", HasUnreads: true},
		}})
		for _, s := range a.Snapshot().Sections {
			if s.Type != "channels" {
				continue
			}
			if c := strings.Join(s.Channels, ","); strings.Contains(c, "C4") {
				t.Errorf("expanded: muted C4 should be hidden: %s", c)
			}
			if c := strings.Join(s.CollapsedChannels, ","); c != "C5,C4" { // news, then muted quiet
				t.Errorf("collapsed rows = %s", c)
			}
		}
	})

	t.Run("StarredWinsSectionAssignment", func(t *testing.T) {
		a, _ := testApp(t)
		a.S.PutConv(slack.Conversation{ID: "C2", Name: "both", IsChannel: true})
		a.S.PutConv(slack.Conversation{ID: "C3", Name: "two-custom", IsChannel: true})
		sec := func(id, typ, next string, chans ...string) slack.Section {
			x := slack.Section{ID: id, Type: typ, Name: id, Next: next}
			x.ChannelIDsPage.ChannelIDs = chans
			return x
		}
		// L1 (custom) sits above Starred and lists C2; C2 is starred
		a.S.Sections = []slack.Section{sec("L1", "standard", "L2", "C2", "C3"), sec("L2", "stars", "L3"), sec("L3", "standard", "L4", "C3"), sec("L4", "channels", "")}
		a.setStarred("C2", true)
		close(a.ready)
		got := map[string]string{}
		for _, s := range a.Snapshot().Sections {
			got[s.ID] = strings.Join(s.Channels, ",")
		}
		if got["L2"] != "C2" || strings.Contains(got["L1"], "C2") {
			t.Errorf("starred C2 should be in Starred only: %v", got)
		}
		if got["L1"] != "C3" || got["L3"] != "" { // equal rank: the first listing wins
			t.Errorf("C3 in two custom sections: %v", got)
		}
	})

	t.Run("ClosedDMReappearsOnNewMessage", func(t *testing.T) {
		a, _ := dmApp(t)
		evs, cancel := a.Subscribe()
		defer cancel()
		// realtime: a new message in closed D2 reopens it
		a.handleNow(t, rtm("message", map[string]any{"channel": "D2", "user": "U2", "ts": tsAgo(-time.Minute), "text": "hi"}))
		next(t, evs, "sidebar_changed")
		if got := sectionsByType(a)["direct_messages"]; got != "D2,D1,D3" { // newest first (dm_recency_sort_rollout)
			t.Fatalf("after a message: %q", got)
		}
		// polling: counts show a newer message in closed D4
		a.mu.Lock()
		mark := a.dms.closedAt["D4"]
		a.mu.Unlock()
		if mark == "" {
			t.Fatal("no reopen mark for D4")
		}
		if a.reopenActive() {
			t.Error("reopened without a new message")
		}
		a.S.SetCounts(&slack.Counts{IMs: []slack.CountEntry{{ID: "D4", Latest: tsAgo(-2 * time.Minute), HasUnreads: true}}})
		if !a.reopenActive() {
			t.Fatal("counts with a new D4 message did not reopen it")
		}
		if got := sectionsByType(a)["direct_messages"]; !strings.Contains(got, "D4") {
			t.Errorf("after polled counts: %q", got)
		}
		// an old message (before it was closed) does not reopen D5
		a.S.SetCounts(&slack.Counts{IMs: []slack.CountEntry{{ID: "D5", Latest: tsAgo(48 * time.Hour)}}})
		if a.reopenActive() || strings.Contains(sectionsByType(a)["direct_messages"], "D5") {
			t.Error("an old message reopened D5")
		}
	})

	// lJBI: with lists_pin_to_sidebar, programmable_sidebar and sidebar_ia6
	// all off (O2By GH), no file channel is a sidebar candidate, even in a
	// section; none is in the snapshot's conversations, so nothing counts,
	// switches to or mentions it.
	t.Run("FileChannelsHiddenByDefault", func(t *testing.T) {
		_, a := bootFileChannels(t)
		c, ok := a.S.Conv(fakeslack.FileChanSnacks)
		if !ok || !IsFileChannel(c) || !c.IsPrivate {
			t.Fatalf("the fixture's file channel %+v (is_file and is_private, like Slack's)", c)
		}
		s := a.Snapshot()
		for _, id := range []string{fakeslack.FileChanSnacks, fakeslack.FileChanStatus, fakeslack.FileChanKitchen} {
			if sec := fileSecOf(s, id); sec != "" {
				t.Errorf("%s is in section %s with GH off", id, sec)
			}
			if _, ok := fileConvIn(s, id); ok {
				t.Errorf("%s is in the snapshot's conversations", id)
			}
			if k, _ := a.SidebarFileTarget(id); k != "" {
				t.Errorf("%s: click target %q with GH off, want the channel", id, k)
			}
		}
		// the conversation itself still resolves (activity, links), named
		// after its title
		if cv, ok := a.Conv(fakeslack.FileChanSnacks); !ok || !cv.File || cv.FileID != fakeslack.CanvasSnacks || cv.Name != fakeslack.CanvasSnacksTitle {
			t.Errorf("Conv = %+v", cv)
		}
	})

	// lists_pin_to_sidebar alone: the section's file channels stay (the one
	// in no section doesn't); the list is a document row, the canvas a
	// private channel row (getSidebarDocumentType wants programmable_sidebar
	// for canvases) that opens as a channel.
	t.Run("FileChannelsListsPinToSidebar", func(t *testing.T) {
		_, a := bootFileChannels(t)
		a.SetExperimentGroup(ExpListsPinToSidebar, "on")
		s := waitFileSnap(t, a, "the list's file loaded", func(s Snapshot) bool {
			c, ok := fileConvIn(s, fakeslack.FileChanKitchen)
			return ok && c.Doc == "list"
		})
		if got := fileSecOf(s, fakeslack.FileChanSnacks); got != fakeslack.FileChanSection {
			t.Errorf("canvas file channel in %q, want %s", got, fakeslack.FileChanSection)
		}
		if got := fileSecOf(s, fakeslack.FileChanKitchen); got != fakeslack.FileChanSection {
			t.Errorf("list file channel in %q, want %s", got, fakeslack.FileChanSection)
		}
		if got := fileSecOf(s, fakeslack.FileChanStatus); got != "" {
			t.Errorf("the file channel no section lists is in %s", got)
		}
		if _, ok := fileConvIn(s, fakeslack.FileChanStatus); ok {
			t.Error("the unlisted file channel is in the snapshot's conversations")
		}
		s = waitFileSnap(t, a, "the canvas's file loaded", func(Snapshot) bool { return a.sidebarFileOf(fakeslack.CanvasSnacks).done })
		cv, _ := fileConvIn(s, fakeslack.FileChanSnacks)
		if cv.Doc != "" || cv.Kind != "private" || cv.NameSpans != nil {
			t.Errorf("canvas row without programmable_sidebar: %+v, want a private channel row", cv)
		}
		if cv.Name != fakeslack.CanvasSnacksTitle {
			t.Errorf("canvas row name %q, want the file's title", cv.Name)
		}
		if k, f := a.SidebarFileTarget(fakeslack.FileChanKitchen); k != "list" || f != fakeslack.ListKitchen {
			t.Errorf("list click target %q %q", k, f)
		}
		if k, _ := a.SidebarFileTarget(fakeslack.FileChanSnacks); k != "" {
			t.Errorf("canvas click target %q, want the channel (neither programmable_sidebar nor sidebar_ia6)", k)
		}
		if ic := a.SidebarDocIcon("list"); ic != "bullet-list" {
			t.Errorf("list icon %q", ic)
		}
		// sidebar_ia6 opens the canvas in the canvas view, the row unchanged
		a.SetExperimentGroup(ExpSidebarIA6, "on")
		if k, f := a.SidebarFileTarget(fakeslack.FileChanSnacks); k != "canvas" || f != fakeslack.CanvasSnacks {
			t.Errorf("canvas click target under sidebar_ia6 %q %q", k, f)
		}
	})

	// programmable_sidebar: both are document rows; the canvas's title draws
	// its :shortcode: as an emoji, the list's icon is "lists".
	t.Run("FileChannelsProgrammableSidebar", func(t *testing.T) {
		_, a := bootFileChannels(t)
		a.SetExperimentGroup(ExpProgrammableSidebar, "on")
		s := waitFileSnap(t, a, "both files loaded", func(s Snapshot) bool {
			c1, ok1 := fileConvIn(s, fakeslack.FileChanSnacks)
			c2, ok2 := fileConvIn(s, fakeslack.FileChanKitchen)
			return ok1 && ok2 && c1.Doc == "canvas" && c2.Doc == "list"
		})
		cv, _ := fileConvIn(s, fakeslack.FileChanSnacks)
		if len(cv.NameSpans) != 2 || cv.NameSpans[0].Kind != richtext.Emoji || cv.NameSpans[0].ID != "shopping_trolley" ||
			cv.NameSpans[0].URL == "" || cv.NameSpans[1].Text != " Snack run" {
			t.Errorf("canvas name spans %+v, want the emoji then \" Snack run\"", cv.NameSpans)
		}
		if ic := a.SidebarDocIcon("list"); ic != "lists" {
			t.Errorf("list icon under programmable_sidebar %q", ic)
		}
		if ic := a.SidebarDocIcon("canvas"); ic != "canvas" {
			t.Errorf("canvas icon %q", ic)
		}
		if k, f := a.SidebarFileTarget(fakeslack.FileChanSnacks); k != "canvas" || f != fakeslack.CanvasSnacks {
			t.Errorf("canvas click target %q %q", k, f)
		}
	})

	// the open conversation stays a candidate (lJBI currentlySelectedId),
	// GH off included.
	t.Run("FileChannelSelectedStays", func(t *testing.T) {
		_, a := bootFileChannels(t)
		a.SetSelected(fakeslack.FileChanStatus)
		s := a.Snapshot()
		if fileSecOf(s, fakeslack.FileChanStatus) == "" {
			t.Error("the open file channel left the sidebar")
		}
	})

	// The filter (B7kx tD) over a sidebar like the test account's: bFRk's
	// match, sections without a match dropped, the rest keeping their order.
	t.Run("TextFilterMatches", func(t *testing.T) {
		secs := []FilterSection{
			{ID: "S1", Type: "stars", Rows: []string{"C1"}},
			{ID: "S2", Type: "channels", Rows: []string{"C2", "C3", "C4"}},
			{ID: "S3", Type: "direct_messages", Rows: []string{"D1", "G1"}},
		}
		n := FilterNames{Names: map[string]string{
			"C1": "hack-night", "C2": "bot-tests", "C3": "clack", "C4": "lounge",
			"D1": "Robin Example", "G1": "ann,bob,cat",
		}, Members: map[string][]string{"G1": {"ann", "bob", "cat"}}}
		if FilterSidebar(secs, "  ", false, false, n) != nil {
			t.Error("a blank filter filters")
		}
		cases := []struct {
			q    string
			want map[string][]string
		}{
			{"hack night", map[string][]string{"S1": {"C1"}}},                    // spaces and dashes don't count
			{"HACKNIGHT", map[string][]string{"S1": {"C1"}}},                     // nor case
			{"t", map[string][]string{"S1": {"C1"}, "S2": {"C2"}, "S3": {"G1"}}}, // substring anywhere
			{"robinex", map[string][]string{"S3": {"D1"}}},
			{"ann,bob", map[string][]string{"S3": {"G1"}}}, // the joined names
			{"zzz", map[string][]string{}},
		}
		for _, c := range cases {
			got := FilterSidebar(secs, c.q, false, false, n)
			if got == nil || !reflect.DeepEqual(filterIDs(got), c.want) {
				t.Errorf("%q: %v, want %v", c.q, filterIDs(got), c.want)
			}
		}
		got := FilterSidebar(secs, "t", false, false, n)
		if len(got) != 3 || got[0].ID != "S1" || got[1].ID != "S2" || got[2].ID != "S3" {
			t.Errorf("sections out of order: %v", got)
		}
		if got := FilterSidebar(secs, "zzz", false, false, n); got == nil || len(got) != 0 {
			t.Errorf("no match should be empty, not nil: %v", got)
		}
	})

	// sidebar_text_filter_m3 (Fyfu createSidebarFuzzyFilter): word starts
	// match fuzzily, dashed words match inside a name, and a group DM matches
	// when every word of the query matches one member.
	t.Run("TextFilterM3", func(t *testing.T) {
		secs := []FilterSection{
			{ID: "S2", Type: "channels", Rows: []string{"C1", "C2"}},
			{ID: "S3", Type: "direct_messages", Rows: []string{"G1", "D1"}},
		}
		n := FilterNames{Names: map[string]string{"C1": "hack-club-events", "C2": "lounge", "G1": "ann lee,bob ray", "D1": "Robin Example"},
			Members: map[string][]string{"G1": {"ann lee", "bob ray"}}}
		for _, c := range []struct {
			q       string
			m3, hit bool
			id      string
		}{
			{"hce", true, true, "C1"},     // h(ack) c(lub) e(vents): word boundaries
			{"hce", false, false, "C1"},   // bFRk: not a substring
			{"club-ev", true, true, "C1"}, // dashed words inside the name
			{"ann bob", true, true, "G1"}, // each word one member
			{"ann bob", false, false, "G1"},
			{"ann zed", true, false, "G1"},
			{"@bob", true, true, "G1"}, // a leading @ is dropped
			{"rob ex", true, true, "D1"},
		} {
			got := filterIDs(FilterSidebar(secs, c.q, false, c.m3, n))
			hit := false
			for _, rows := range got {
				for _, id := range rows {
					hit = hit || id == c.id
				}
			}
			if hit != c.hit {
				t.Errorf("%q (m3 %v): %s matched %v, want %v (%v)", c.q, c.m3, c.id, hit, c.hit, got)
			}
		}
	})

	// sidebar_text_filter_m2: closed DMs whose names match join Direct
	// messages, everything there by read cursor (newest first) then name; with
	// no open DM matching, Direct messages comes last.
	t.Run("TextFilterM2ClosedDMs", func(t *testing.T) {
		secs := []FilterSection{
			{ID: "S3", Type: "direct_messages", Rows: []string{"D1", "D2"}},
			{ID: "S2", Type: "channels", Rows: []string{"C1"}},
		}
		n := FilterNames{
			Names:       map[string]string{"D1": "robin", "D2": "sam", "C1": "robins-nest"},
			Closed:      []string{"D3", "D4", "G9"},
			ClosedNames: map[string]string{"D3": "robbie", "D4": "zed", "G9": "ann,robert"},
			ClosedMembers: map[string][]string{
				"G9": {"ann", "robert"},
			},
			LastRead: map[string]string{"D1": "1700000000.000100", "D3": "1700000500.000100", "G9": "1600000000.000000"},
		}
		got := FilterSidebar(secs, "rob", true, false, n)
		want := []FilterSection{
			{ID: "S3", Type: "direct_messages", Rows: []string{"D3", "D1", "G9"}},
			{ID: "S2", Type: "channels", Rows: []string{"C1"}},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("m2: %v, want %v", got, want)
		}
		if got := FilterSidebar(secs, "rob", false, false, n); len(got[0].Rows) != 1 {
			t.Errorf("without m2 closed DMs joined: %v", got)
		}
		// no open DM matches: Direct messages is appended after the others
		got = FilterSidebar(secs, "zed", true, false, n)
		want = []FilterSection{{ID: "S3", Type: "direct_messages", Rows: []string{"D4"}}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("m2 closed only: %v, want %v", got, want)
		}
		got = FilterSidebar(secs, "nest", true, false, n)
		if !reflect.DeepEqual(got, []FilterSection{{ID: "S2", Type: "channels", Rows: []string{"C1"}}}) {
			t.Errorf("m2 with no DM match: %v", got)
		}
		// m3 matches group DMs by member words
		got = FilterSidebar(secs, "ann rob", true, true, n)
		if len(got) != 1 || !reflect.DeepEqual(got[0].Rows, []string{"G9"}) {
			t.Errorf("m2+m3 group DM: %v", got)
		}
		// equal cursors fall back to the names (QJub)
		n.LastRead = map[string]string{}
		got = FilterSidebar(secs, "rob", true, false, n)
		if !reflect.DeepEqual(got[0].Rows, []string{"G9", "D3", "D1"}) {
			t.Errorf("by name: %v", got[0].Rows)
		}
	})

	// sidebar_text_filter_m2 against the fake: a closed DM is in FilterNames'
	// Closed list once sidebar.dms says so, and FetchSidebarDMs (the input's
	// onFocus) loads sidebar.dms when boot's call failed.
	t.Run("TextFilterClosedDMsFake", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fs.Close() })
		const closed, user = "D0CLOSED0001", "U0FAKE00050"
		fs.AddClosedDM(closed, user)
		fs.SetFault("sidebar.dms", fakeslack.Fault{Error: "fatal_error", Times: 1})
		a := New(slack.New(fs.Creds()), store.New(""))
		ctx := context.Background()
		if err := a.Boot(ctx); err != nil {
			t.Fatal(err)
		}
		if a.SidebarDMsKnown() {
			t.Fatal("known after a failed boot call")
		}
		if !a.SidebarTextFilterM2() || !a.SidebarTextFilterM3() {
			t.Errorf("the fake account's groups: m2 %v m3 %v", a.SidebarTextFilterM2(), a.SidebarTextFilterM3())
		}
		if err := a.FetchSidebarDMs(ctx); err != nil {
			t.Fatal(err) // the boot failure's backoff doesn't hold a user's retry
		}
		if !a.SidebarDMsKnown() {
			t.Fatal("FetchSidebarDMs didn't record sidebar.dms")
		}
		n := a.Snapshot().FilterNames
		found := false
		for _, id := range n.Closed {
			found = found || id == closed
		}
		if !found || n.ClosedNames[closed] == "" {
			t.Errorf("closed DM not offered: closed %v names %q", n.Closed, n.ClosedNames[closed])
		}
	})
}

func TestSidebar(t *testing.T) {
	t.Run("AllConversationsKeepsEverything", func(t *testing.T) {
		a := rulesApp(t, store.Prefs{SidebarBehavior: ""}) // "All"
		// improve_mute_pref on hides muted items unless shown outside menus
		if got := sectionsByType(a)["channels"]; got != "C1,C3,C5,C2" {
			t.Errorf("All (muted hidden) = %s", got)
		}
		a.S.SetPrefs(store.Prefs{ShowMutedOutside: true}, map[string]bool{"C4": true})
		if got := sectionsByType(a)["channels"]; got != "C1,C3,C5,C2,C4" { // muted last
			t.Errorf("All + show muted = %s", got)
		}
	})

	t.Run("CustomBySectionPrefs", func(t *testing.T) {
		// "Custom by section": sidebar_behavior hide_read_channels_unless_starred
		// makes each section's channel_sections "sidebar" pref count.
		p := store.Prefs{SidebarBehavior: "hide_read_channels_unless_starred",
			SectionPrefs: map[string]map[string]string{"LCH": {"sidebar": "all", "sort": "recent"}}}
		a := rulesApp(t, p)
		x := slack.Section{ID: "LCH", Type: "channels"}
		a.S.Sections = []slack.Section{x}
		// all + recent: newest first, muted hidden (improve_mute_pref)
		if got := sectionsByType(a)["channels"]; got != "C1,C5,C3,C2" {
			t.Errorf("custom all/recent = %s", got)
		}
		// without a section pref the Channels section defaults to "hid"
		a.S.SetPrefs(store.Prefs{SidebarBehavior: "hide_read_channels_unless_starred"}, map[string]bool{"C4": true})
		if got := sectionsByType(a)["channels"]; got != "C3,C5" {
			t.Errorf("unless starred default = %s", got)
		}
		// the "sidebar" pref is ignored under any other sidebar_behavior
		a.S.SetPrefs(store.Prefs{SidebarBehavior: "", SectionPrefs: map[string]map[string]string{"LCH": {"sidebar": "mentions"}}}, map[string]bool{"C4": true})
		if got := sectionsByType(a)["channels"]; got != "C1,C3,C5,C2" { // "All" (muted hidden)
			t.Errorf("pref leaked outside custom mode: %s", got)
		}
	})

	t.Run("BoostMentionsGroupsFirst", func(t *testing.T) {
		a := rulesApp(t, store.Prefs{BoostMentions: true, ShowMutedOutside: true})
		// mentions group first, then the rest alphabetically, muted last
		if got := sectionsByType(a)["channels"]; got != "C3,C1,C5,C2,C4" {
			t.Errorf("boost_mentions = %s", got)
		}
	})

	t.Run("DMSectionSortsByRecency", func(t *testing.T) {
		a, _ := testApp(t)
		a.S.PutUsers([]slack.User{{ID: "U3", Name: "carol"}, {ID: "UX", Name: "gone", Deleted: true}})
		a.S.PutConv(slack.Conversation{ID: "D2", IsIM: true, User: "U2"})
		a.S.PutConv(slack.Conversation{ID: "D3", IsIM: true, User: "U3"})
		a.S.PutConv(slack.Conversation{ID: "DS", IsIM: true, User: "USELF"})
		a.S.PutConv(slack.Conversation{ID: "DX", IsIM: true, User: "UX"})      // deleted user: never listed
		a.S.PutConv(slack.Conversation{ID: "DQ", IsIM: true, User: "USEARCH"}) // system user: never listed
		a.S.SetCounts(&slack.Counts{IMs: []slack.CountEntry{{ID: "D1", Latest: "10.0"}, {ID: "D2", Latest: "30.0"},
			{ID: "D3", Latest: "20.0"}, {ID: "DS", Latest: "40.0"}, {ID: "DX", Latest: "50.0"}}})
		close(a.ready)
		// dm_recency_sort_rollout: newest first; the self-DM sorts last in the
		// DM section (youNewTeam group)
		if got := sectionsByType(a)["direct_messages"]; got != "D2,D3,D1,DS" {
			t.Errorf("recent DMs = %s", got)
		}
		a.setExperiments(map[string]string{}) // rollout off: channel_sort "default" = alphabetical
		if got := sectionsByType(a)["direct_messages"]; got != "D1,D2,D3,DS" {
			t.Errorf("alphabetical DMs = %s", got)
		}
	})

	t.Run("ClosedUnreadDMStillListed", func(t *testing.T) {
		a, _ := dmApp(t)
		a.S.SetCounts(&slack.Counts{IMs: []slack.CountEntry{{ID: "D4", Latest: "5.0", LastRead: "1.0", HasUnreads: true, MentionCount: 1}}})
		if got := sectionsByType(a)["direct_messages"]; !strings.Contains(got, "D4") || strings.Contains(got, "D2") {
			t.Errorf("closed+unread D4 should show, closed+read D2 not: %s", got)
		}
	})

	t.Run("SectionPrefsParsed", func(t *testing.T) {
		raw := map[string]json.RawMessage{
			"channel_sections":                       json.RawMessage(`"{\"L1\":{\"c\":\"1\",\"sidebar\":\"hid\"},\"L2\":{\"c\":0}}"`),
			"show_muted_items_outside_sidebar_menus": json.RawMessage(`true`),
			"boost_mentions":                         json.RawMessage(`true`),
		}
		p, _ := store.ParsePrefs(raw)
		if p.SectionPrefs["L1"]["c"] != "1" || p.SectionPrefs["L1"]["sidebar"] != "hid" || p.SectionPrefs["L2"]["c"] != "0" || !p.ShowMutedOutside || !p.BoostMentions {
			t.Errorf("parsed %+v", p)
		}
		a, _ := testApp(t)
		a.S.SetPrefs(p, nil)
		a.S.Sections = []slack.Section{{ID: "L1", Type: "standard", Name: "A", Next: "L2"}, {ID: "L2", Type: "standard", Name: "B"}}
		close(a.ready)
		for _, s := range a.Snapshot().Sections {
			if (s.ID == "L1") != s.Collapsed && (s.ID == "L1" || s.ID == "L2") {
				t.Errorf("section %s collapsed=%v", s.ID, s.Collapsed)
			}
		}
	})

	t.Run("OrderSectionsLikeSlack", func(t *testing.T) {
		ids := func(ss []slack.Section) string {
			var out []string
			for _, s := range ss {
				out = append(out, s.ID)
			}
			return strings.Join(out, ",")
		}
		// two heads: the longer chain goes first
		got := ids(orderSections([]slack.Section{{ID: "A", Next: "B"}, {ID: "X"}, {ID: "B", Next: "C"}, {ID: "C"}}))
		if got != "A,B,C,X" {
			t.Errorf("two chains = %s", got)
		}
		// a cycle (every section pointed to) starts at the first section
		got = ids(orderSections([]slack.Section{{ID: "B", Next: "C"}, {ID: "C", Next: "A"}, {ID: "A", Next: "B"}}))
		if got != "B,C,A" {
			t.Errorf("cycle = %s", got)
		}
	})

	t.Run("NumericCollationAndGroupDMNames", func(t *testing.T) {
		a, _ := testApp(t)
		a.S.PutUsers([]slack.User{{ID: "U3", Name: "carol"}})
		a.S.PutConv(slack.Conversation{ID: "C10", Name: "proj-10", IsChannel: true})
		a.S.PutConv(slack.Conversation{ID: "C11", Name: "proj-2", IsChannel: true})
		a.S.PutConv(slack.Conversation{ID: "C12", Name: "Proj-3", IsChannel: true})
		// group DM sorts by the other members' names ("alice,carol"), not mpdm-…
		a.S.PutConv(slack.Conversation{ID: "G1", Name: "mpdm-me--zed-1", IsMPIM: true, Members: []string{"USELF", "U1", "U3"}})
		close(a.ready)
		a.setExperiments(map[string]string{}) // alphabetical DMs
		got := sectionsByType(a)
		if got["channels"] != "C1,C11,C12,C10" { // general, proj-2, Proj-3, proj-10 (Intl.Collator numeric)
			t.Errorf("channels = %s", got["channels"])
		}
		if got["direct_messages"] != "D1,G1" { // "Alice" < "Alice,carol"
			t.Errorf("dms = %s", got["direct_messages"])
		}
	})

	t.Run("ArchivedDMAndMutedGroupDMBadge", func(t *testing.T) {
		a, _ := testApp(t)
		a.S.PutConv(slack.Conversation{ID: "D2", IsIM: true, User: "U2", IsArchived: true})
		a.S.PutConv(slack.Conversation{ID: "G1", Name: "mpdm-a--b-1", IsMPIM: true})
		a.S.SetPrefs(store.Prefs{}, map[string]bool{"G1": true})
		close(a.ready)
		if got := sectionsByType(a)["direct_messages"]; strings.Contains(got, "D2") {
			t.Errorf("archived DM listed: %s", got)
		}
		e := a.S.NoteMessage("G1", &slack.Message{TS: "5.0", User: "U1", Text: "hi"}, false)
		if e.MentionCount != 0 || !e.HasUnreads {
			t.Errorf("muted group DM badge: %+v", e)
		}
	})

	t.Run("OrderSectionsUnreachableTail", func(t *testing.T) {
		var out []string
		for _, s := range orderSections([]slack.Section{{ID: "A", Next: "B"}, {ID: "B"}, {ID: "X", Next: "Y"}, {ID: "Y", Next: "X"}}) {
			out = append(out, s.ID)
		}
		// X and Y form a cycle no head reaches: index 0, like the first section
		if got := strings.Join(out, ","); got != "A,X,Y,B" {
			t.Errorf("order = %s", got)
		}
	})

	t.Run("UnknownOpenStateShowsEveryDM", func(t *testing.T) {
		a, _ := testApp(t) // sidebar.dms never answered: Clack's old behaviour
		a.S.PutConv(slack.Conversation{ID: "D2", IsIM: true, User: "U2"})
		close(a.ready)
		if got := sectionsByType(a)["direct_messages"]; got != "D1,D2" {
			t.Errorf("direct messages = %q", got)
		}
	})

	t.Run("DMOpenCloseEvents", func(t *testing.T) {
		a, f := dmApp(t)
		f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"D5","is_im":true,"user":"U5"}}`
		a.handleNow(t, rtm("im_open", map[string]any{"channel": "D5", "user": "U5"}))
		if got := sectionsByType(a)["direct_messages"]; got != "D1,D3,D5" {
			t.Fatalf("after im_open: %q", got)
		}
		a.handle(rtm("im_close", map[string]any{"channel": "D1", "user": "U1"}))
		if got := sectionsByType(a)["direct_messages"]; got != "D3,D5" {
			t.Fatalf("after im_close: %q", got)
		}
		if _, ok := a.Conv("D1"); !ok {
			t.Error("im_close forgot the conversation")
		}
	})

	// Slack keeps each user's section order as a linked list
	// (next_channel_section_id); built-in sections sit wherever it puts them.
	t.Run("SectionOrderFollowsLinkedList", func(t *testing.T) {
		a, _ := testApp(t)
		a.S.PutUsers([]slack.User{{ID: "UAPP", Name: "deploy", IsBot: true}})
		a.S.PutConv(slack.Conversation{ID: "DAPP", IsIM: true, User: "UAPP"})
		a.S.PutConv(slack.Conversation{ID: "C2", Name: "zebra", IsChannel: true})
		a.S.PutConv(slack.Conversation{ID: "C3", Name: "apple", IsChannel: true})
		a.S.PutConv(slack.Conversation{ID: "C4", Name: "mango", IsChannel: true})
		a.S.SetCounts(&slack.Counts{IMs: []slack.CountEntry{{ID: "DAPP", Latest: tsAgo(time.Hour)}}})
		a.S.CustomEmoji.Set(map[string]string{"orpheus": "https://e.example/orpheus.png"})
		sec := func(id, typ, name, emoji, next string, chans ...string) slack.Section {
			x := slack.Section{ID: id, Type: typ, Name: name, Emoji: emoji, Next: next}
			x.ChannelIDsPage.ChannelIDs = chans
			return x
		}
		// API order differs from the linked order on purpose:
		// Apps -> Projects -> Direct messages -> Channels -> Starred -> (empty agents)
		a.S.Sections = []slack.Section{
			sec("L5", "stars", "", "", "L6"),
			sec("L4", "channels", "Channels", "", "L5"),
			sec("L1", "recent_apps", "Recent Apps", "", "L2"),
			sec("L6", "agents", "Agents", "", ""),
			sec("L3", "direct_messages", "Direct Messages", "", "L4"),
			sec("L2", "standard", "Projects", ":orpheus:", "L3", "C2", "C3"),
		}
		close(a.ready)
		var order, chans []string
		for _, s := range a.Snapshot().Sections {
			order = append(order, s.Type)
			chans = append(chans, s.Name+"="+strings.Join(s.Channels, ","))
			if s.Type == "standard" && (s.Emoji != ":orpheus:" || s.EmojiURL != "https://e.example/orpheus.png") {
				t.Errorf("section emoji: %q %q", s.Emoji, s.EmojiURL)
			}
			if s.Type == "channels" && s.EmojiURL != "" {
				t.Errorf("built-in section got an emoji: %q", s.EmojiURL)
			}
		}
		// coding_channels: Slack's client-made Code channels section, spliced in first
		if got := strings.Join(order, ","); got != "coding_channels,recent_apps,standard,direct_messages,channels,stars" {
			t.Fatalf("section order = %s", got)
		}
		// alphabetical within each section; app DMs in the Apps slot
		if got := strings.Join(chans, " "); got != "Code channels= Apps=DAPP Projects=C3,C2 Direct messages=D1 Channels=C1,C4 Starred=" {
			t.Errorf("section contents = %s", got)
		}
	})

	// bootDMPeople: the open DMs' partners and closed ones with unreads, by
	// sidebar.dms' flags when given, else by core's own (a warm start's boot
	// data: no call waits, and a failed sidebar.dms asks for no closed DM's
	// partner); every DM's while nothing knows which are open (the sidebar
	// lists them all then).
	t.Run("BootDMPeople", func(t *testing.T) {
		a, _ := testApp(t)
		var convs []slack.Conversation
		for _, id := range []string{"OPEN", "CLOSED", "UNREAD"} {
			convs = append(convs, slack.Conversation{ID: "D" + id, IsIM: true, User: "U0" + id + "0000"})
		}
		convs = append(convs, slack.Conversation{ID: "C1", Name: "general", IsChannel: true})
		ts := "1762516800.000000"
		a.S.SetCounts(&slack.Counts{IMs: []slack.CountEntry{{ID: "DUNREAD", Latest: ts, LastRead: "1762500000.000000", HasUnreads: true},
			{ID: "DCLOSED", Latest: ts, LastRead: ts}, {ID: "DOPEN", Latest: ts, LastRead: ts}}})
		got := func(open map[string]bool) string {
			ids := a.bootDMPeople(convs, open)
			slices.Sort(ids)
			return strings.Join(ids, ",")
		}
		// nothing known yet (a cold start whose sidebar.dms failed): every DM
		if g := got(nil); g != "U0CLOSED0000,U0OPEN0000,U0UNREAD0000,USELF" {
			t.Errorf("nothing known: %s", g)
		}
		// sidebar.dms' flags (a cold start): the open one and the unread one
		if g := got(map[string]bool{"DOPEN": true}); g != "U0OPEN0000,U0UNREAD0000,USELF" {
			t.Errorf("sidebar.dms' flags: %s", g)
		}
		// core's own (a warm start's boot data), with no answer to wait for
		a.setSidebarDMs([]slack.SidebarDM{{ID: "DOPEN", IsOpen: true}, {ID: "DCLOSED"}, {ID: "DUNREAD"}})
		if g := got(nil); g != "U0OPEN0000,U0UNREAD0000,USELF" {
			t.Errorf("core's own flags: %s", g)
		}
	})
}

// TestAgentsSectionFollowsExperiment: client-boot Q drops Agents sections
// from the ordered list under agents_in_channels_improvements; what one
// listed goes back to its default section.
func TestAgentsSectionFollowsExperiment(t *testing.T) {
	a, _ := testApp(t)
	a.S.PutConv(slack.Conversation{ID: "C2", Name: "helper", IsChannel: true})
	ag := slack.Section{ID: "L2", Type: "agents", Name: "Agents"}
	ag.ChannelIDsPage.ChannelIDs = []string{"C2"}
	a.S.Sections = []slack.Section{{ID: "L1", Type: "channels", Name: "Channels", Next: "L2"}, ag}
	close(a.ready)
	layout := func() string {
		var out []string
		for _, s := range a.Snapshot().Sections {
			if s.Type == "channels" || s.Type == "agents" {
				out = append(out, s.Type+"="+strings.Join(s.Channels, ","))
			}
		}
		return strings.Join(out, " ")
	}
	a.setExperiments(map[string]string{"agents_in_channels_improvements": "off"})
	if got := layout(); got != "channels=C1 agents=C2" {
		t.Errorf("off: %s", got)
	}
	a.setExperiments(map[string]string{"agents_in_channels_improvements": "on"})
	if got := layout(); got != "channels=C1,C2" {
		t.Errorf("on: %s", got)
	}
}

// When the sidebar lists more people than the cache's target (600 open
// DMs against 500), the pass keeps all of them instead of dropping 100
// that the next snapshot would ask for again.
func TestMembersPassKeepsSidebarPastTarget(t *testing.T) {
	a := dmPeopleApp(t, 1000, 600, false)
	a.snapshotNow()
	a.S.TakeMissingUsers()
	gone := a.EvictMembers()
	for i := range 600 {
		if id := fmt.Sprintf("U0DMP%06d", i); slices.Contains(gone, id) {
			t.Fatalf("the pass let %s go (open DM %d of 600)", id, i)
		}
	}
	if _, ok := a.S.RawUser("USELF"); !ok {
		t.Fatal("the viewer was evicted")
	}
	if n, _ := a.S.MembersStats(); n != 601 {
		t.Errorf("%d members left, want the 600 sidebar people and the viewer", n)
	}
	a.snapshotNow()
	if ids := a.S.TakeMissingUsers(); len(ids) != 0 {
		t.Fatalf("the snapshot after the pass asked for %d members", len(ids))
	}
	// Slack's cacheEviction debug hook still lets everyone go
	a.S.SetMembersSizeForDebug(1, 1)
	a.EvictMembers()
	a.S.SetMembersSizeForDebug(-1, -1)
	if n, _ := a.S.MembersStats(); n != 1 {
		t.Errorf("the debug sizes left %d members, want only the viewer", n)
	}
}
