package ui

import (
	"context"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/huddleui"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/workspaces"
)

// Grid fixture: one enterprise user (EU1) in three workspaces of E1, and a
// second person (EU2) in T-B.
var (
	gridA     = WorkspaceAccount{Enterprise: "E1", Team: "T-A", User: "U-A1", EnterpriseUser: "EU1"}
	gridB     = WorkspaceAccount{Enterprise: "E1", Team: "T-B", User: "U-B1", EnterpriseUser: "EU1"}
	gridC     = WorkspaceAccount{Enterprise: "E1", Team: "T-C", User: "U-C1", EnterpriseUser: "EU1"}
	otherUser = WorkspaceAccount{Enterprise: "E1", Team: "T-B", User: "U-B2", EnterpriseUser: "EU2"}
	nonGrid   = WorkspaceAccount{Team: "T-N", User: "U-N1"}
)

func eligible(a WorkspaceAccount) Candidate { return Candidate{Account: a, Eligible: true} }
func muted(a WorkspaceAccount) Candidate    { return Candidate{Account: a, Eligible: false} }

func mustRecipient(t *testing.T, a WorkspaceAccount) Recipient {
	t.Helper()
	r, ok := a.Recipient()
	if !ok {
		t.Fatalf("Recipient(%+v): no identity", a)
	}
	return r
}

func TestWorkspaceAccounts(t *testing.T) {
	t.Run("RecipientUsesEnterpriseUser", testRecipientUsesEnterpriseUser)
	t.Run("RecipientWithoutEnterpriseUserIsOneAccount", testRecipientWithoutEnterpriseUserIsOneAccount)
	t.Run("RecipientNoIdentity", testRecipientNoIdentity)
	t.Run("ShouldShowNoMetadataShowsEligible", testShouldShowNoMetadataShowsEligible)
	t.Run("ShouldShowNonGridIgnoresOwnership", testShouldShowNonGridIgnoresOwnership)
	t.Run("ShouldShowDMsNoTeamMetadata", testShouldShowDMsNoTeamMetadata)
	t.Run("ShouldShowMutedPrimaryDoesNotLose", testShouldShowMutedPrimaryDoesNotLose)
	t.Run("ShouldShowEligiblePrimaryOwns", testShouldShowEligiblePrimaryOwns)
	t.Run("ShouldShowOwnerOrder", testShouldShowOwnerOrder)
	t.Run("ShouldShowNoAccessYieldsOnlyToEligibleOwner", testShouldShowNoAccessYieldsOnlyToEligibleOwner)
	t.Run("ShouldShowNoAccessAnywhereShows", testShouldShowNoAccessAnywhereShows)
	t.Run("ShouldShowCrossUserNeverSuppresses", testShouldShowCrossUserNeverSuppresses)
}

func testRecipientUsesEnterpriseUser(t *testing.T) {
	if mustRecipient(t, gridA) != mustRecipient(t, gridB) {
		t.Error("one enterprise user in two of the org's workspaces has two recipients")
	}
	if mustRecipient(t, gridA) == mustRecipient(t, otherUser) {
		t.Error("two enterprise users share a recipient")
	}
	other := gridA
	other.Enterprise = "E2"
	if mustRecipient(t, gridA) == mustRecipient(t, other) {
		t.Error("the same enterprise user ID under two enterprises shares a recipient")
	}
}

func testRecipientWithoutEnterpriseUserIsOneAccount(t *testing.T) {
	a := WorkspaceAccount{Enterprise: "E1", Team: "T-A", User: "U-X"}
	b := WorkspaceAccount{Enterprise: "E1", Team: "T-B", User: "U-X"}
	if mustRecipient(t, a) == mustRecipient(t, b) {
		t.Error("two teams' accounts without enterprise_user.id share a recipient")
	}
}

func testRecipientNoIdentity(t *testing.T) {
	for _, a := range []WorkspaceAccount{{}, {Enterprise: "E1"}, {Team: "T-A"}} {
		if _, ok := a.Recipient(); ok {
			t.Errorf("Recipient(%+v) ok; want no identity", a)
		}
	}
	if _, ok := (WorkspaceAccount{EnterpriseUser: "EU1"}).Recipient(); !ok {
		t.Error("an enterprise user ID alone has no recipient")
	}
}

// No metadata: ownership is undecided, so an eligible account shows, and an
// ineligible one doesn't. Eligible peers of the same person don't suppress
// it either.
func testShouldShowNoMetadataShowsEligible(t *testing.T) {
	var none ChannelTeams
	if !ShouldShow(eligible(gridA), nil, none) {
		t.Error("no metadata, no peers: eligible account didn't show")
	}
	if !ShouldShow(eligible(gridA), []Candidate{eligible(gridB)}, none) {
		t.Error("no metadata: a peer suppressed an eligible account")
	}
	if ShouldShow(muted(gridA), []Candidate{eligible(gridB)}, none) {
		t.Error("an ineligible account showed")
	}
}

func testShouldShowNonGridIgnoresOwnership(t *testing.T) {
	ch := ChannelTeams{Host: "T-N", Internal: []string{"T-N"}}
	if !ShouldShow(eligible(nonGrid), nil, ch) {
		t.Error("non-Grid eligible account didn't show")
	}
	if ShouldShow(muted(nonGrid), nil, ch) {
		t.Error("non-Grid ineligible account showed")
	}
	// A non-Grid account is never suppressed by a peer.
	peer := WorkspaceAccount{Team: "T-N", User: "U-N1", EnterpriseUser: "EU1"}
	if !ShouldShow(eligible(nonGrid), []Candidate{eligible(peer)}, ch) {
		t.Error("a non-Grid account was suppressed by a peer")
	}
}

func testShouldShowDMsNoTeamMetadata(t *testing.T) {
	// A DM carries no team fields: nothing is suppressed for ownership.
	var dm ChannelTeams
	if !ShouldShow(eligible(gridB), []Candidate{eligible(gridA)}, dm) {
		t.Error("a DM was suppressed for a peer's ownership")
	}
	if !ShouldShow(eligible(gridA), []Candidate{eligible(gridB), eligible(gridC)}, dm) {
		t.Error("a DM was suppressed when all peers were eligible")
	}
	if ShouldShow(muted(gridA), nil, dm) {
		t.Error("an ineligible DM showed")
	}
}

// The primary is muted, so it can't show. The other workspace must still
// show. This was the lost-notification bug.
func testShouldShowMutedPrimaryDoesNotLose(t *testing.T) {
	ch := ChannelTeams{Host: "T-B", Internal: []string{"T-A", "T-B"}}
	peers := []Candidate{muted(gridB)}
	if !ShouldShow(eligible(gridA), peers, ch) {
		t.Error("the muted primary's workspace suppressed the only eligible one")
	}
	if ShouldShow(muted(gridB), []Candidate{eligible(gridA)}, ch) {
		t.Error("the muted primary showed")
	}
}

func testShouldShowEligiblePrimaryOwns(t *testing.T) {
	ch := ChannelTeams{Host: "T-B", Internal: []string{"T-A", "T-B"}}
	peers := []Candidate{eligible(gridB)}
	if ShouldShow(eligible(gridA), peers, ch) {
		t.Error("a non-primary eligible workspace showed beside the eligible primary")
	}
	if !ShouldShow(eligible(gridB), []Candidate{eligible(gridA)}, ch) {
		t.Error("the eligible primary didn't show")
	}
}

func testShouldShowOwnerOrder(t *testing.T) {
	cases := []struct {
		name string
		ch   ChannelTeams
		want WorkspaceAccount
	}{
		{"host over context and internal", ChannelTeams{Context: "T-A", Host: "T-C", Internal: []string{"T-A", "T-B", "T-C"}}, gridC},
		{"context over internal", ChannelTeams{Context: "T-B", Host: "E1", Internal: []string{"T-A", "T-B", "T-C"}}, gridB},
		{"lowest team among internal", ChannelTeams{Context: "T-Z", Host: "E1", Internal: []string{"T-C", "T-B", "T-A"}}, gridA},
	}
	all := []Candidate{eligible(gridA), eligible(gridB), eligible(gridC)}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, c := range all {
				if got := ShouldShow(c, all, tc.ch); got != (c.Account == tc.want) {
					t.Errorf("ShouldShow(%s) = %v, want owner %s", c.Account.Team, got, tc.want.Team)
				}
			}
		})
	}
}

// A workspace without access hands the message to an eligible owner, but
// keeps it when no eligible owner exists.
func testShouldShowNoAccessYieldsOnlyToEligibleOwner(t *testing.T) {
	ch := ChannelTeams{Host: "T-B", Internal: []string{"T-B"}}
	if ShouldShow(eligible(gridA), []Candidate{eligible(gridB)}, ch) {
		t.Error("a workspace without access showed beside an eligible owner")
	}
	if !ShouldShow(eligible(gridA), []Candidate{muted(gridB)}, ch) {
		t.Error("a workspace without access was suppressed by a muted owner")
	}
	if !ShouldShow(eligible(gridA), nil, ch) {
		t.Error("a workspace without access, alone, didn't show")
	}
}

func testShouldShowNoAccessAnywhereShows(t *testing.T) {
	ch := ChannelTeams{Context: "T-Z", Host: "T-Z", Internal: []string{"T-Z"}}
	if !ShouldShow(eligible(gridA), []Candidate{eligible(gridB)}, ch) {
		t.Error("no signed-in workspace has access, yet the message was suppressed")
	}
}

func testShouldShowCrossUserNeverSuppresses(t *testing.T) {
	// otherUser is the host's eligible member, but a different person.
	ch := ChannelTeams{Host: "T-B", Internal: []string{"T-A", "T-B"}}
	if !ShouldShow(eligible(gridA), []Candidate{eligible(otherUser)}, ch) {
		t.Error("another person's eligible workspace suppressed this person's notification")
	}
}

func TestWorkspaceAccountsCases(t *testing.T) {
	t.Run("ShouldShowNoIdentityShows", testShouldShowNoIdentityShows)
	t.Run("ClaimNoIdentityNotDeduped", testClaimNoIdentityNotDeduped)
	t.Run("ReleaseUndoesOwnClaim", testReleaseUndoesOwnClaim)
	t.Run("ReleaseOtherAccountsClaimLeftAlone", testReleaseOtherAccountsClaimLeftAlone)
	t.Run("PurgeAccountRemovesOnlyThatWorkspace", testPurgeAccountRemovesOnlyThatWorkspace)
	t.Run("LedgerHandoffKeepsEntriesAcrossSwitch", testLedgerHandoffKeepsEntriesAcrossSwitch)
	t.Run("LedgerBoundedPerRecipient", testLedgerBoundedPerRecipient)
	t.Run("LedgerDefaultLimit", testLedgerDefaultLimit)
	t.Run("LedgerMixedOpsRace", testLedgerMixedOpsRace)
	t.Run("PlainNotificationFollowsItsAccount", testPlainNotificationFollowsItsAccount)
	t.Run("SameWorkspaceReconnectKeepsRoute", testSameWorkspaceReconnectKeepsRoute)
	t.Run("SameWorkspaceReconnectKeepsHistoryRecents", testSameWorkspaceReconnectKeepsHistoryRecents)
}

func testShouldShowNoIdentityShows(t *testing.T) {
	ch := ChannelTeams{Host: "T-B"}
	if !ShouldShow(eligible(WorkspaceAccount{Enterprise: "E1"}), nil, ch) {
		t.Error("an account without identity was suppressed")
	}
}

func TestAWorkspaceAccounts(t *testing.T) {
	t.Run("AdmitClaimsOnlyAfterEligibility", testAdmitClaimsOnlyAfterEligibility)
	t.Run("AdmitDedupsAcrossOwnWorkspaces", testAdmitDedupsAcrossOwnWorkspaces)
	t.Run("AdmitHandoffAfterSwitch", testAdmitHandoffAfterSwitch)
	t.Run("AdmitOwnerSuppressedRecordsNothing", testAdmitOwnerSuppressedRecordsNothing)
	t.Run("AdmitConcurrentRace", testAdmitConcurrentRace)
	t.Run("AccountSwitchDropsOldWorkspaceRoute", testAccountSwitchDropsOldWorkspaceRoute)
	t.Run("AccountSwitchClearsHistoryRecents", testAccountSwitchClearsHistoryRecents)
}

func testAdmitClaimsOnlyAfterEligibility(t *testing.T) {
	l := NewLedger(10)
	var none ChannelTeams
	if l.Admit(muted(gridA), nil, none, "C1", "1.1") {
		t.Fatal("an ineligible account showed")
	}
	if l.Shown(gridA, "C1", "1.1") {
		t.Fatal("an ineligible account's attempt was recorded")
	}
	// The muted attempt left nothing behind, so an eligible one still shows.
	if !l.Admit(eligible(gridA), nil, none, "C1", "1.1") {
		t.Error("a recorded-nothing attempt blocked the eligible one")
	}
	if l.Admit(eligible(gridA), nil, none, "C1", "1.1") {
		t.Error("the repeat was shown again")
	}
}

func testAdmitDedupsAcrossOwnWorkspaces(t *testing.T) {
	// No metadata: both workspaces are eligible and both decide to show.
	// The ledger lets only the first claim through, for the same person.
	l := NewLedger(10)
	var none ChannelTeams
	if !l.Admit(eligible(gridA), []Candidate{eligible(gridB)}, none, "C-SHARED", "1.1") {
		t.Fatal("first workspace suppressed")
	}
	if l.Admit(eligible(gridB), []Candidate{eligible(gridA)}, none, "C-SHARED", "1.1") {
		t.Error("the same person's second workspace showed the message again")
	}
	if !l.Admit(eligible(otherUser), nil, none, "C-SHARED", "1.1") {
		t.Error("another person's notification was deduplicated")
	}
}

func testAdmitHandoffAfterSwitch(t *testing.T) {
	// Shown through T-A. The person switches to T-B, which is primary now.
	// T-B must not show it again.
	l := NewLedger(10)
	ch := ChannelTeams{Host: "T-B", Internal: []string{"T-A", "T-B"}}
	if !l.Admit(eligible(gridA), []Candidate{muted(gridB)}, ch, "C1", "1.1") {
		t.Fatal("T-A's muted-primary case suppressed")
	}
	if l.Admit(eligible(gridB), []Candidate{eligible(gridA)}, ch, "C1", "1.1") {
		t.Error("switching to the primary re-showed an already shown notification")
	}
	if !HandOff(gridA, gridB) {
		t.Error("HandOff within one person = false")
	}
}

func testAdmitOwnerSuppressedRecordsNothing(t *testing.T) {
	l := NewLedger(10)
	ch := ChannelTeams{Host: "T-B", Internal: []string{"T-A", "T-B"}}
	if l.Admit(eligible(gridA), []Candidate{eligible(gridB)}, ch, "C1", "1.1") {
		t.Fatal("non-owner showed")
	}
	if l.Shown(gridA, "C1", "1.1") {
		t.Error("a suppressed non-owner recorded a claim")
	}
	if !l.Admit(eligible(gridB), []Candidate{eligible(gridA)}, ch, "C1", "1.1") {
		t.Error("the owner couldn't show after a suppressed peer")
	}
}

func testClaimNoIdentityNotDeduped(t *testing.T) {
	l := NewLedger(10)
	for i := 0; i < 2; i++ {
		if !l.Claim(WorkspaceAccount{}, "C1", "1.1") {
			t.Error("an account without identity was deduplicated")
		}
		if !l.Claim(gridA, "", "1.1") || !l.Claim(gridA, "C1", "") {
			t.Error("a notification without channel or ts was deduplicated")
		}
	}
	if l.Shown(gridA, "", "1.1") || l.Shown(WorkspaceAccount{}, "C1", "1.1") {
		t.Error("Shown true for an unidentifiable notification")
	}
}

func testReleaseUndoesOwnClaim(t *testing.T) {
	l := NewLedger(10)
	if !l.Claim(gridA, "C1", "1.1") {
		t.Fatal("first claim suppressed")
	}
	if !l.Release(gridA, "C1", "1.1") {
		t.Fatal("Release of own claim removed nothing")
	}
	if !l.Claim(gridA, "C1", "1.1") {
		t.Error("a released notification can't be shown again")
	}
}

func testReleaseOtherAccountsClaimLeftAlone(t *testing.T) {
	l := NewLedger(10)
	l.Claim(gridA, "C1", "1.1")
	if l.Release(gridB, "C1", "1.1") {
		t.Error("another workspace of the same person released gridA's claim")
	}
	if !l.Shown(gridA, "C1", "1.1") {
		t.Error("the claim is gone after a foreign release")
	}
	if l.Release(WorkspaceAccount{}, "C1", "1.1") || l.Release(gridA, "", "1.1") {
		t.Error("Release with no identity or no channel removed something")
	}
}

func testPurgeAccountRemovesOnlyThatWorkspace(t *testing.T) {
	l := NewLedger(10)
	l.Claim(gridA, "C1", "1.1")
	l.Claim(gridA, "C1", "1.2")
	l.Claim(gridB, "C1", "1.3")
	l.Claim(otherUser, "C1", "1.1")

	if n := l.PurgeAccount(gridA); n != 2 {
		t.Fatalf("PurgeAccount(gridA) removed %d, want 2", n)
	}
	if l.Shown(gridA, "C1", "1.1") || l.Shown(gridA, "C1", "1.2") {
		t.Error("purged entries still shown")
	}
	if !l.Shown(gridB, "C1", "1.3") {
		t.Error("the same person's other workspace lost its claim")
	}
	if !l.Shown(otherUser, "C1", "1.1") {
		t.Error("another person's claim was purged")
	}
	// The purged entry can show again through the other workspace. That
	// errs toward a duplicate, never toward a lost notification.
	if !l.Claim(gridB, "C1", "1.1") {
		t.Error("a purged notification was suppressed")
	}
	if n := l.PurgeAccount(WorkspaceAccount{}); n != 0 {
		t.Errorf("purging an account without identity removed %d", n)
	}
}

func testLedgerHandoffKeepsEntriesAcrossSwitch(t *testing.T) {
	l := NewLedger(10)
	l.Claim(gridA, "C-SHARED", "1.1")
	if !l.Shown(gridB, "C-SHARED", "1.1") {
		t.Error("the shown state didn't reach the same person's other workspace")
	}
	if l.Shown(otherUser, "C-SHARED", "1.1") {
		t.Error("another person sees the first person's shown state")
	}
	if HandOff(gridA, otherUser) {
		t.Error("HandOff across people = true")
	}
	if HandOff(WorkspaceAccount{}, WorkspaceAccount{}) {
		t.Error("two empty accounts hand off")
	}
}

func testLedgerBoundedPerRecipient(t *testing.T) {
	const limit = 3
	l := NewLedger(limit)
	l.Claim(otherUser, "C-OTHER", "9.9")
	for i := 1; i <= limit+1; i++ {
		if !l.Claim(gridA, "C1", fmt.Sprint(i)) {
			t.Fatalf("claim %d suppressed", i)
		}
	}
	if l.Shown(gridA, "C1", "1") {
		t.Error("oldest entry still shown after passing the limit")
	}
	for i := 2; i <= limit+1; i++ {
		if !l.Shown(gridA, "C1", fmt.Sprint(i)) {
			t.Errorf("entry %d dropped too early", i)
		}
	}
	if !l.Shown(otherUser, "C-OTHER", "9.9") {
		t.Error("another recipient's entry was evicted by this one's traffic")
	}
}

func testLedgerDefaultLimit(t *testing.T) {
	l := NewLedger(0)
	for i := 0; i < LedgerLimit; i++ {
		l.Claim(gridA, "C", fmt.Sprint(i))
	}
	if !l.Shown(gridA, "C", "0") {
		t.Fatal("first entry dropped before the default limit")
	}
	l.Claim(gridA, "C", "extra")
	if l.Shown(gridA, "C", "0") {
		t.Error("default limit isn't LedgerLimit")
	}
}

// Several workspaces of one person race to show the same message: exactly one
// wins, and other people's claims aren't blocked. Run with -race.
func testAdmitConcurrentRace(t *testing.T) {
	l := NewLedger(1000)
	var none ChannelTeams
	all := []Candidate{eligible(gridA), eligible(gridB), eligible(gridC), eligible(otherUser)}
	const entries = 200

	var mu sync.Mutex
	wins := make(map[string]int)
	var wg sync.WaitGroup
	for _, self := range all {
		wg.Add(1)
		go func(self Candidate) {
			defer wg.Done()
			for i := 0; i < entries; i++ {
				ts := fmt.Sprint(i)
				if l.Admit(self, all, none, "C-SHARED", ts) {
					mu.Lock()
					key := fmt.Sprintf("%s/%s", self.Account.EnterpriseUser, ts)
					wins[key]++
					mu.Unlock()
				}
			}
		}(self)
	}
	wg.Wait()

	// Two people, one winner each per ts.
	if len(wins) != 2*entries {
		t.Fatalf("%d distinct winners, want %d", len(wins), 2*entries)
	}
	for k, n := range wins {
		if n != 1 {
			t.Errorf("%s won %d times, want 1", k, n)
		}
	}
}

// Claims, releases and purges interleave without a race or a panic.
func testLedgerMixedOpsRace(t *testing.T) {
	l := NewLedger(20)
	accts := []WorkspaceAccount{gridA, gridB, otherUser}
	var wg sync.WaitGroup
	for w := 0; w < 6; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				a := accts[(w+i)%len(accts)]
				ts := fmt.Sprint(i % 15)
				switch i % 4 {
				case 0:
					l.Claim(a, "C1", ts)
				case 1:
					l.Shown(a, "C1", ts)
				case 2:
					l.Release(a, "C1", ts)
				case 3:
					if i%40 == 3 {
						l.PurgeAccount(a)
					}
				}
			}
		}(w)
	}
	wg.Wait()
}

// A toast belongs to the account it was made for (desktopNote.Account: the
// enterprise, team and user IDs). Its click, reply and buttons reach the
// open core only when that account is the open one. Each test opens an
// account, makes a toast, switches to another account, and checks that
// nothing reaches either fake server. Accounts are fake sessions: the fake
// server answers the same way for each, and only the Creds differ.

const (
	wsRouteTeam  = "T0ROUTE001"
	wsRouteGrid  = "E0ROUTE001"
	wsRouteTS    = "1762900000.000100"
	wsRouteReply = "on my way"
)

// wsRouteIdent is the account identity a session's Creds carry. Enterprise
// is "" outside Enterprise Grid.
type wsRouteIdent struct{ Enterprise, Team, User string }

var (
	wsRouteUser1 = wsRouteIdent{Team: wsRouteTeam, User: "U0ROUTE001"} // a plain workspace account
	wsRouteUser2 = wsRouteIdent{Team: wsRouteTeam, User: "U0ROUTE002"} // another user, same team
	wsRouteGridU = wsRouteIdent{Enterprise: wsRouteGrid, Team: wsRouteTeam, User: "U0ROUTE001"}
)

// wsRouteAcct is one fake account session and what its fake server received.
type wsRouteAcct struct {
	fs    *fakeslack.Server
	id    wsRouteIdent
	core  *core.App
	cache string

	mu    sync.Mutex
	posts []wsRoutePost // every chat.postMessage the fake got
}

type wsRoutePost struct{ channel, text string }

func (w *wsRouteAcct) hook(method string, f url.Values) (any, bool) {
	if method == "chat.postMessage" {
		w.mu.Lock()
		w.posts = append(w.posts, wsRoutePost{channel: f.Get("channel"), text: f.Get("text")})
		w.mu.Unlock()
	}
	return nil, false // the fake answers as it normally does
}

// postsTo counts the replies this fake got into channel ch.
func (w *wsRouteAcct) postsTo(ch string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, p := range w.posts {
		if p.channel == ch && p.text == wsRouteReply {
			n++
		}
	}
	return n
}

// newWsRouteAcct starts a fake server for the account id and a session on it.
func newWsRouteAcct(t *testing.T, id wsRouteIdent) *wsRouteAcct {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	w := &wsRouteAcct{fs: fs, id: id}
	w.core = w.newCore(t)
	fs.SetHook(w.hook)
	return w
}

// newCore is a new session on this account, with its own cache, as signing
// in makes one. Its Creds name the account; the fake answers every session.
func (w *wsRouteAcct) newCore(t *testing.T) *core.App {
	t.Helper()
	w.cache = t.TempDir()
	creds := w.fs.Creds()
	creds.Team, creds.UserID, creds.EnterpriseID = w.id.Team, w.id.User, w.id.Enterprise
	if w.id.Enterprise == "" {
		creds.EnterpriseID, creds.EnterpriseToken, creds.EnterpriseURL = "", "", ""
	}
	c := core.New(slack.New(creds), store.New(w.cache))
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// wsRouteOpen makes acct the open account, as a switch does: Attach replaces
// the session's core, and the window and its route carry on.
func wsRouteOpen(t *testing.T, a *App, acct *wsRouteAcct) {
	t.Helper()
	a.Attach(acct.core, acct.cache)
	if a.data != nil {
		a.data.start(a) // the backend's context, as a switch's start makes it
	}
	wsRouteSettle(a, 300*time.Millisecond) // the session's start lands its default route
}

// wsRouteSettle runs the UI's posted work for d, so the reply goroutine and
// the activations' posts land before the checks.
func wsRouteSettle(a *App, d time.Duration) {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		a.drain()
		time.Sleep(10 * time.Millisecond)
	}
}

// wsRouteNewApp is a window-less App with no account attached.
func wsRouteNewApp(t *testing.T) *App {
	t.Helper()
	_, _, a := fakeWorkspaceApp(t)
	return a
}

// wsRouteFire activates a toast the way the shell does, on the UI goroutine.
// It replies to chA and presses button 0 of n.
func wsRouteFire(a *App, n *desktopNote, chA string) {
	a.toastActivated(n, toastActivation{Type: "reply", Channel: chA, MessageID: wsRouteTS, NotificationID: n.ID, Reply: wsRouteReply, Index: -1})
	a.toastActivated(n, toastActivation{Type: "action", Index: 0})
	a.toastActivated(n, toastActivation{Type: "notification", Channel: chA, MessageID: wsRouteTS, NotificationID: n.ID, Index: -1})
}

// wsRouteCrossAccount checks that a toast made for from, activated while to
// is open, reaches nothing: no reply on either fake, no route change, no
// button press. mk opens from and makes its toast.
func wsRouteCrossAccount(t *testing.T, a *App, from, to *wsRouteAcct, mk func() *desktopNote) {
	t.Helper()
	chA := from.fs.ChannelIDs()[0]
	clicked := 0
	n := mk()
	n.Buttons = []noteButton{{Content: "Mark read", Do: func() { clicked++ }}}
	wsRouteOpen(t, a, to)
	before := a.router.Current()

	wsRouteFire(a, n, chA)
	wsRouteSettle(a, 500*time.Millisecond)

	if got := to.postsTo(chA); got != 0 {
		t.Errorf("a reply to the toast of %s posted %d time(s) into the open %s; want none", from.id, got, to.id)
	}
	if got := from.postsTo(chA); got != 0 {
		t.Errorf("a reply to the toast of %s posted %d time(s) while %s was open; want none", from.id, got, to.id)
	}
	if r := a.router.Current(); r != before {
		t.Errorf("the toast of %s moved %s's route to %q; want it kept at %q", from.id, to.id, r, before)
	}
	if clicked != 0 {
		t.Errorf("the toast of %s ran its button %d time(s) while %s was open; want none", from.id, clicked, to.id)
	}
}

// wsRouteSameAccount checks that a toast made for acct activates while acct
// is open (the caller opened it), and that its reply lands in acct's
// workspace.
func wsRouteSameAccount(t *testing.T, a *App, acct *wsRouteAcct, n *desktopNote) {
	t.Helper()
	chA := acct.fs.ChannelIDs()[0]
	clicked := 0
	n.Buttons = []noteButton{{Content: "Mark read", Do: func() { clicked++ }}}
	wsRouteFire(a, n, chA)
	wsRouteSettle(a, 500*time.Millisecond)

	if got := acct.postsTo(chA); got != 1 {
		t.Errorf("the reply to %s's toast posted %d time(s) into %s, want 1", acct.id, got, acct.id)
	}
	if clicked != 1 {
		t.Errorf("%s's toast button ran %d time(s), want 1", acct.id, clicked)
	}
	if r, want := a.router.Current(), Route("c/"+chA+"/m/"+wsRouteTS); r != want {
		t.Errorf("the click on %s's toast opened %q, want %q", acct.id, r, want)
	}
}

func TestToastWorkspaceAccounts(t *testing.T) {
	t.Run("ToastForOtherUserInSameTeamIsNotActivated", testToastForOtherUserInSameTeamIsNotActivated)
	t.Run("ToastForSameUserActivatesAfterReturning", testToastForSameUserActivatesAfterReturning)
	t.Run("ToastFromGridAccountIsNotActivatedOnPlainAccount", testToastFromGridAccountIsNotActivatedOnPlainAccount)
	t.Run("ToastFromPlainAccountIsNotActivatedOnGridAccount", testToastFromPlainAccountIsNotActivatedOnGridAccount)
	t.Run("ToastForSameGridAccountActivates", testToastForSameGridAccountActivates)
	t.Run("ToastFromOpenAccountActivates", testToastFromOpenAccountActivates)
	t.Run("ToastsCarryTheAccountKey", testToastsCarryTheAccountKey)
}

// Two users of one team: a toast for the first user must not reach the
// second user's session. The team is the same, so a team-only check passes
// this case wrongly.
func testToastForOtherUserInSameTeamIsNotActivated(t *testing.T) {
	a := wsRouteNewApp(t)
	u1 := newWsRouteAcct(t, wsRouteUser1)
	u2 := newWsRouteAcct(t, wsRouteUser2)
	wsRouteCrossAccount(t, a, u1, u2, func() *desktopNote {
		wsRouteOpen(t, a, u1)
		return a.messageNote(u1.fs.ChannelIDs()[0], wsRouteTS, "")
	})
}

// The same user, signed in again on a new session, activates its toast.
func testToastForSameUserActivatesAfterReturning(t *testing.T) {
	a := wsRouteNewApp(t)
	u1 := newWsRouteAcct(t, wsRouteUser1)
	u2 := newWsRouteAcct(t, wsRouteUser2)
	wsRouteOpen(t, a, u1)
	n := a.messageNote(u1.fs.ChannelIDs()[0], wsRouteTS, "")
	wsRouteOpen(t, a, u2)

	u1.core = u1.newCore(t) // signing back in makes a new session
	wsRouteOpen(t, a, u1)
	wsRouteSameAccount(t, a, u1, n)
}

// Enterprise Grid: a Grid session and a plain session with the same team and
// user are different accounts (workspaces.Key keeps the enterprise).
func testToastFromGridAccountIsNotActivatedOnPlainAccount(t *testing.T) {
	a := wsRouteNewApp(t)
	grid := newWsRouteAcct(t, wsRouteGridU)
	plain := newWsRouteAcct(t, wsRouteUser1)
	wsRouteCrossAccount(t, a, grid, plain, func() *desktopNote {
		wsRouteOpen(t, a, grid)
		return a.messageNote(grid.fs.ChannelIDs()[0], wsRouteTS, "")
	})
}

func testToastFromPlainAccountIsNotActivatedOnGridAccount(t *testing.T) {
	a := wsRouteNewApp(t)
	grid := newWsRouteAcct(t, wsRouteGridU)
	plain := newWsRouteAcct(t, wsRouteUser1)
	wsRouteCrossAccount(t, a, plain, grid, func() *desktopNote {
		wsRouteOpen(t, a, plain)
		return a.messageNote(plain.fs.ChannelIDs()[0], wsRouteTS, "")
	})
}

// The same Grid account, signed in again: its toast activates.
func testToastForSameGridAccountActivates(t *testing.T) {
	a := wsRouteNewApp(t)
	grid := newWsRouteAcct(t, wsRouteGridU)
	plain := newWsRouteAcct(t, wsRouteUser1)
	wsRouteOpen(t, a, grid)
	n := a.messageNote(grid.fs.ChannelIDs()[0], wsRouteTS, "")
	wsRouteOpen(t, a, plain)

	grid.core = grid.newCore(t)
	wsRouteOpen(t, a, grid)
	wsRouteSameAccount(t, a, grid, n)
}

// Same account, open at the time of the toast: activation works (the normal
// case, which the cross-account checks must not break).
func testToastFromOpenAccountActivates(t *testing.T) {
	a := wsRouteNewApp(t)
	u1 := newWsRouteAcct(t, wsRouteUser1)
	wsRouteOpen(t, a, u1)
	n := a.messageNote(u1.fs.ChannelIDs()[0], wsRouteTS, "")
	wsRouteSameAccount(t, a, u1, n)
}

// Plain notifications (App.Notify and the plain note) follow the account too:
// a plain note made on one account, pressed while another is open, does
// nothing; a plain note made with no account open is never taken.
func testPlainNotificationFollowsItsAccount(t *testing.T) {
	a := wsRouteNewApp(t)
	u1 := newWsRouteAcct(t, wsRouteUser1)
	u2 := newWsRouteAcct(t, wsRouteUser2)
	wsRouteOpen(t, a, u1)
	n := a.plainNote()
	if n.Account != wsRouteUser1.Team+"/"+wsRouteUser1.User {
		t.Fatalf("plain note's account %q, want %q", n.Account, wsRouteUser1.Team+"/"+wsRouteUser1.User)
	}
	clicked := 0
	n.Buttons = []noteButton{{Content: "OK", Do: func() { clicked++ }}}
	wsRouteOpen(t, a, u2)
	a.toastActivated(n, toastActivation{Type: "action", Index: 0})
	wsRouteSettle(a, 100*time.Millisecond)
	if clicked != 0 {
		t.Errorf("a plain note of user1 pressed under user2 ran its button %d time(s), want none", clicked)
	}

	// no account open at all: the note is taken for no account
	none := wsRouteNewApp(t)
	orphan := none.plainNote()
	if orphan.Account != "" {
		t.Errorf("a plain note with no account open has account %q, want \"\"", orphan.Account)
	}
	clicked = 0
	orphan.Buttons = []noteButton{{Content: "OK", Do: func() { clicked++ }}}
	none.toastActivated(orphan, toastActivation{Type: "action", Index: 0})
	if clicked != 0 {
		t.Errorf("a plain note with no account open ran its button %d time(s), want none", clicked)
	}

	// back on its own account, the plain note works
	ran := 0
	n.Buttons = []noteButton{{Content: "OK", Do: func() { ran++ }}}
	u1.core = u1.newCore(t)
	wsRouteOpen(t, a, u1)
	a.toastActivated(n, toastActivation{Type: "action", Index: 0})
	wsRouteSettle(a, 100*time.Millisecond)
	if ran != 1 {
		t.Errorf("the plain note of user1 under user1 ran its button %d time(s), want 1", ran)
	}
}

// Every toast records the account it was made for, and it's the workspaces
// key: enterprise, team and user, with no token or cookie.
func testToastsCarryTheAccountKey(t *testing.T) {
	a := wsRouteNewApp(t)
	grid := newWsRouteAcct(t, wsRouteGridU)
	wsRouteOpen(t, a, grid)
	const gridKey = wsRouteGrid + "/" + wsRouteTeam + "/U0ROUTE001"
	if got := workspaces.Key(grid.core.C.Creds); got != gridKey {
		t.Fatalf("workspaces.Key of the Grid session = %q, want %q", got, gridKey)
	}
	ch := grid.fs.ChannelIDs()[0]
	notes := map[string]*desktopNote{
		"message": a.messageNote(ch, wsRouteTS, ""),
		"plain":   a.plainNote(),
		"huddle":  a.huddleNote(huddleui.Notification{Channel: ch, Title: "Huddle"}),
		"saved":   a.savedNote(&core.SavedItem{ItemType: "message", Channel: ch, TS: wsRouteTS}),
	}
	for kind, n := range notes {
		if n.Account != gridKey {
			t.Errorf("%s note's account %q, want %q", kind, n.Account, gridKey)
		}
		if strings.Contains(n.Account, fakeslack.TeamToken) || strings.Contains(n.Account, fakeslack.OrgToken) || strings.Contains(n.Account, "xoxd") {
			t.Errorf("%s note's account %q holds a secret", kind, n.Account)
		}
	}

	// a session with no user can't name its account: its toasts are taken
	// for no account
	noUser := newWsRouteAcct(t, wsRouteIdent{Team: wsRouteTeam})
	wsRouteOpen(t, a, noUser)
	if got := a.messageNote(ch, wsRouteTS, "").Account; got != "" {
		t.Errorf("a session with no user gave its toast account %q, want \"\"", got)
	}
}

// A channel of the account being left. The new account's workspace has no
// such channel, so any request for it from the new session is the bug.
const wsOldChannel = "C0OLDACCT1"

// seenChannel records which requests named wsOldChannel.
type seenChannel struct {
	mu    sync.Mutex
	hits  []string
	calls []string
}

func (s *seenChannel) hook(method string, f url.Values) (any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, method)
	for _, k := range []string{"channel", "channel_id"} {
		if f.Get(k) == wsOldChannel {
			s.hits = append(s.hits, method)
		}
	}
	return nil, false // fall through to the fake's own answer
}

func (s *seenChannel) snapshot() (hits, calls []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.hits...), append([]string(nil), s.calls...)
}

// Switching accounts must not carry the old account's open route or
// secondary pane into the new account's session: the new backend's start
// reads the router's channel and would request it from the new workspace.
func testAccountSwitchDropsOldWorkspaceRoute(t *testing.T) {
	fsOld, cacheOld, a := fakeWorkspaceApp(t)
	fsNew, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fsNew.Close() })
	cacheNew := t.TempDir()

	// The old account is open on a channel, with a thread beside it.
	a.Attach(core.New(slack.New(fsOld.Creds()), store.New(cacheOld)), cacheOld)
	a.router.Push(Route("c/" + wsOldChannel))
	a.secondary = secondaryState{kind: secThread, channel: wsOldChannel, ts: "1762900000.000100"}

	var seen seenChannel
	fsNew.SetHook(seen.hook)

	// The caller's switch: the new account's session starts the way
	// login.go and Attach start a window's backend.
	a.opts.SwitchAccount = func(c slack.Creds) {
		a.Post(func() {
			nc := core.New(slack.New(c), store.New(cacheNew))
			t.Cleanup(func() { _ = nc.Close() })
			a.Attach(nc, cacheNew)
			if a.data != nil {
				a.data.start(a)
			}
		})
	}
	newCreds := fsNew.Creds()
	newCreds.Team, newCreds.UserID = fakeslack.OtherTeamID, "U0OTHER0001" // another workspace, not the fake's own
	a.switchAccount(newCreds)

	// Let the new session's start run its first requests.
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, calls := seen.snapshot()
		if len(calls) > 0 || time.Now().After(deadline) {
			break
		}
		a.drain()
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	a.drain()

	hits, calls := seen.snapshot()
	if len(calls) == 0 {
		t.Fatal("the new account's session made no requests; the check proves nothing")
	}
	if len(hits) > 0 {
		t.Errorf("the new account requested the old account's channel %s: %v", wsOldChannel, hits)
	}
	if ch := a.router.Current().Channel(); ch == wsOldChannel {
		t.Errorf("route after switch is %q; the new account still shows the old channel", a.router.Current())
	}
	if a.secondary.kind != secNone {
		t.Errorf("secondary pane kind %v survived the switch; want none", a.secondary.kind)
	}
}

// The history menu's recents are the old account's places too: after a
// switch to another workspace they're gone, and so is the Clear history mark
// that filters the account's server visits (historyRecents), which belongs
// to the old account.
func testAccountSwitchClearsHistoryRecents(t *testing.T) {
	fs, cache, a := fakeWorkspaceApp(t)
	a.Attach(core.New(slack.New(fs.Creds()), store.New(cache)), cache)
	old := a.data
	t.Cleanup(func() {
		if old != nil {
			<-old.stop()
		}
	})
	a.router.Push(Route("c/" + wsOldChannel))
	a.router.Push(Route("activity"))
	a.router.cleared = time.Unix(1762900000, 0)
	if n := len(a.router.Recents()); n == 0 {
		t.Fatal("no recents before the switch; the check proves nothing")
	}
	a.opts.SwitchAccount = func(slack.Creds) {}
	other := fs.Creds()
	other.Team, other.UserID = fakeslack.OtherTeamID, "U0OTHER0001"
	a.switchAccount(other)
	for _, v := range a.router.Recents() {
		if v.Route == Route("c/"+wsOldChannel) {
			t.Errorf("recents kept the old account's channel after the switch: %+v", a.router.Recents())
			break
		}
	}
	if n := len(a.router.Recents()); n != 0 {
		t.Errorf("recents after the switch: %d entries, want none", n)
	}
	if c := a.router.Cleared(); !c.IsZero() {
		t.Errorf("Clear history mark %v survived the switch; the new account's visits would be hidden", c)
	}
}

// Reconnecting to the workspace already open (same team and user) is not an
// account boundary: the route and the secondary pane stay.
func testSameWorkspaceReconnectKeepsRoute(t *testing.T) {
	fs, cache, a := fakeWorkspaceApp(t)
	a.Attach(core.New(slack.New(fs.Creds()), store.New(cache)), cache)
	old := a.data
	t.Cleanup(func() {
		if old != nil {
			<-old.stop()
		}
	})
	a.router.Push(Route("c/" + wsOldChannel))
	a.secondary = secondaryState{kind: secThread, channel: wsOldChannel, ts: "1762900000.000100"}
	a.opts.SwitchAccount = func(c slack.Creds) {
		a.Post(func() {
			a.Attach(core.New(slack.New(c), store.New(cache)), cache)
		})
	}
	a.switchAccount(fs.Creds())
	wsWait(t, a, "the reconnected session", func() bool { return a.data != nil })
	if got := a.router.Current(); got != Route("c/"+wsOldChannel) {
		t.Errorf("route after same-workspace reconnect = %q, want it kept", got)
	}
	if a.secondary.kind != secThread || a.secondary.channel != wsOldChannel {
		t.Errorf("secondary after same-workspace reconnect = %+v, want the thread kept", a.secondary.kind)
	}
}

// The same workspace keeps its recents and its Clear history mark too.
func testSameWorkspaceReconnectKeepsHistoryRecents(t *testing.T) {
	fs, cache, a := fakeWorkspaceApp(t)
	a.Attach(core.New(slack.New(fs.Creds()), store.New(cache)), cache)
	old := a.data
	t.Cleanup(func() {
		if old != nil {
			<-old.stop()
		}
	})
	a.router.Push(Route("c/" + wsOldChannel))
	mark := time.Unix(1762900000, 0)
	a.router.cleared = mark
	a.opts.SwitchAccount = func(slack.Creds) {}
	a.switchAccount(fs.Creds())
	if n := len(a.router.Recents()); n == 0 {
		t.Error("same-workspace reconnect dropped the recents")
	}
	if c := a.router.Cleared(); !c.Equal(mark) {
		t.Errorf("Clear history mark = %v after same-workspace reconnect, want %v", c, mark)
	}
}

// Reconnecting to the workspace already open (same team and user) is not an

// staleOldTheme is the old workspace's ia_theme (jade). The fake default,
// which the new workspace keeps, is aubergine.
const staleOldTheme = `{"primary":{"palette":"jade"},"highlight1":{"palette":"jade"},"highlight2":{"palette":"aubergine"},"important":{"palette":"jade"},"brightness":6,"sidebarInverted":true,"useCustomHex":false}`

// staleSentinel is a theme no workspace has: an apply of any workspace's
// prefs overwrites it.
const staleSentinel = "stale-sentinel"

func staleQueued(a *App) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.pending)
}

// staleWaitBooted drains posted work until the current session has booted.
func staleWaitBooted(t *testing.T, a *App, what string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for a.data == nil || a.data.booted.IsZero() {
		if time.Now().After(deadline) {
			t.Fatalf("%s: session never booted", what)
		}
		a.drain()
		time.Sleep(10 * time.Millisecond)
	}
}

// staleOldSession attaches and boots the old workspace (ia_theme jade) and
// checks its theme landed.
func staleOldSession(t *testing.T) (*App, *backend) {
	t.Helper()
	fsOld, cacheOld, a := fakeWorkspaceApp(t)
	fsOld.SetPrefs(map[string]any{"ia_theme": staleOldTheme})
	a.Attach(core.New(slack.New(fsOld.Creds()), store.New(cacheOld)), cacheOld)
	old := a.data
	old.start(a)
	staleWaitBooted(t, a, "the old session")
	if a.prefs.AcctTheme != staleOldTheme {
		t.Fatalf("old session theme %q, want the old workspace's; the check proves nothing", a.prefs.AcctTheme)
	}
	return a, old
}

// staleWatchDrain runs the posted work one closure at a time and reports
// whether the theme bad was showing after any of them. The new session's
// own closures apply its theme, so only the old workspace's can show bad.
func staleWatchDrain(a *App, bad string) bool {
	a.mu.Lock()
	p := a.pending
	a.pending = nil
	a.mu.Unlock()
	saw := false
	for _, f := range p {
		f()
		if a.prefs.AcctTheme == bad {
			saw = true
		}
	}
	return saw
}

// staleSwitch ends the old session the way switchAccount does (stop, then
// drop it). The stop's background saves finish before the test's temp
// dirs are removed.
func staleSwitch(t *testing.T, a *App, old *backend) {
	t.Helper()
	done := old.stop()
	a.data = nil
	t.Cleanup(func() { <-done })
}

func TestWorkspaceAccountsBehavior(t *testing.T) {
	t.Run("StaleResnapshotQueuedBeforeSwitchKeepsTheme", testStaleResnapshotQueuedBeforeSwitchKeepsTheme)
	t.Run("StaleOldResnapshotAfterSwitchLeavesNewWorkspaceAlone", testStaleOldResnapshotAfterSwitchLeavesNewWorkspaceAlone)
	t.Run("StaleSubscriptionEventAfterSwitchKeepsTheme", testStaleSubscriptionEventAfterSwitchKeepsTheme)
	t.Run("ThemeRollbackAfterSwitchKeepsNewAccountTheme", testThemeRollbackAfterSwitchKeepsNewAccountTheme)
	t.Run("GradientRollbackAfterSwitchKeepsNewAccountGradients", testGradientRollbackAfterSwitchKeepsNewAccountGradients)
	t.Run("ResnapshotStopsWaitingWhenSessionEnds", testResnapshotStopsWaitingWhenSessionEnds)
}

// A resnapshot queued by the old workspace before the switch and drained
// after it must not apply the old workspace's prefs (its theme) once the
// switch has ended that session.
func testStaleResnapshotQueuedBeforeSwitchKeepsTheme(t *testing.T) {
	a, old := staleOldSession(t)
	time.Sleep(300 * time.Millisecond) // boot's own posts settle (they apply the old theme, while live)
	a.drain()
	a.prefs.AcctTheme = staleSentinel

	old.resnapshot(a) // its apply is posted after 150 ms
	deadline := time.Now().Add(5 * time.Second)
	for staleQueued(a) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the old resnapshot never posted its apply")
		}
		time.Sleep(10 * time.Millisecond)
	}

	staleSwitch(t, a, old)
	a.drain() // the old apply runs after the switch

	if got := a.prefs.AcctTheme; got != staleSentinel {
		t.Errorf("after the switch, the old workspace's queued apply set the theme to %q; want it untouched (%q)", got, staleSentinel)
	}
}

// Once the new workspace is up and settled, an old-backend resnapshot that
// fires after the switch must not change the new session's theme, team, or
// sidebar.
func testStaleOldResnapshotAfterSwitchLeavesNewWorkspaceAlone(t *testing.T) {
	a, old := staleOldSession(t)
	fsNew, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fsNew.Close() })
	cacheNew := t.TempDir()

	staleSwitch(t, a, old)
	a.Attach(core.New(slack.New(fsNew.Creds()), store.New(cacheNew)), cacheNew)
	newSess := a.data
	newSess.start(a)
	t.Cleanup(func() { <-newSess.stop() })
	staleWaitBooted(t, a, "the new session")
	time.Sleep(500 * time.Millisecond) // the new session's own posts settle
	a.drain()

	newTheme := a.prefs.AcctTheme
	newTeam, newConvs := newSess.teamID, len(newSess.m.Convs)
	if newTheme == "" || newTheme == staleOldTheme {
		t.Fatalf("new session theme %q; want the new workspace's own (the check proves nothing)", newTheme)
	}

	old.resnapshot(a)
	time.Sleep(400 * time.Millisecond) // its apply lands after resnapshot's 150 ms
	if staleWatchDrain(a, staleOldTheme) {
		t.Errorf("the old backend's apply set the new session's theme to the old workspace's (%q)", staleOldTheme)
	}
	if got := a.prefs.AcctTheme; got != newTheme {
		t.Errorf("theme %q after the old apply, want the new session's %q", got, newTheme)
	}
	if a.data != newSess {
		t.Fatal("the new session was replaced")
	}
	if a.data.teamID != newTeam {
		t.Errorf("team %q after the old apply, want the new session's %q", a.data.teamID, newTeam)
	}
	if n := len(a.data.m.Convs); n != newConvs {
		t.Errorf("sidebar has %d conversations after the old apply, want %d", n, newConvs)
	}
}

// The event subscription posts each event's handling. A users.prefs event
// the old session got before the switch and drained after it must not
// apply the old workspace's theme.
func testStaleSubscriptionEventAfterSwitchKeepsTheme(t *testing.T) {
	a, old := staleOldSession(t)
	time.Sleep(300 * time.Millisecond) // boot's own posts settle
	a.drain()
	a.prefs.AcctTheme = staleSentinel

	ev := core.Event{Type: "prefs", Prefs: &core.Prefs{IATheme: staleOldTheme}}
	old.post(a, func() { old.handle(a, ev) }) // what the subscription goroutine posts
	staleSwitch(t, a, old)
	a.drain()

	if got := a.prefs.AcctTheme; got != staleSentinel {
		t.Errorf("after the switch, the old workspace's queued event set the theme to %q; want it untouched (%q)", got, staleSentinel)
	}
}

// themeOldSession is staleOldSession with its fake workspace returned, so a
// test can hold and fail its writes.
func themeOldSession(t *testing.T) (*App, *backend, *fakeslack.Server) {
	t.Helper()
	fsOld, cacheOld, a := fakeWorkspaceApp(t)
	fsOld.SetPrefs(map[string]any{"ia_theme": staleOldTheme})
	a.Attach(core.New(slack.New(fsOld.Creds()), store.New(cacheOld)), cacheOld)
	old := a.data
	old.start(a)
	staleWaitBooted(t, a, "the old session")
	return a, old, fsOld
}

// themeNewWorkspace is a second fake workspace; its prefs keep the fake
// defaults unless set.
func themeNewWorkspace(t *testing.T) *fakeslack.Server {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	return fs
}

// holdPrefsSet holds the first users.prefs.set of pref until release, then
// fails it. arrived closes once the write has reached the workspace.
func holdPrefsSet(t *testing.T, fs *fakeslack.Server, pref string) (arrived <-chan struct{}, release func()) {
	t.Helper()
	arr := make(chan struct{})
	rel := make(chan struct{})
	var arrOnce, relOnce sync.Once
	release = func() { relOnce.Do(func() { close(rel) }) }
	t.Cleanup(release)
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		if method != "users.prefs.set" || form.Get("name") != pref {
			return nil, false
		}
		arrOnce.Do(func() { close(arr) })
		<-rel
		return map[string]any{"ok": false, "error": "internal_error"}, true
	})
	t.Cleanup(func() { fs.SetHook(nil) })
	return arr, release
}

// themeSwitchTo ends the old session and boots a settled session on fs.
func themeSwitchTo(t *testing.T, a *App, old *backend, fs *fakeslack.Server) *backend {
	t.Helper()
	staleSwitch(t, a, old)
	cacheNew := t.TempDir()
	nc := core.New(slack.New(fs.Creds()), store.New(cacheNew))
	t.Cleanup(func() { _ = nc.Close() })
	a.Attach(nc, cacheNew)
	sess := a.data
	sess.start(a)
	t.Cleanup(func() { <-sess.stop() })
	staleWaitBooted(t, a, "the new session")
	time.Sleep(500 * time.Millisecond) // the new session's own posts settle
	a.drain()
	return sess
}

// A theme write the old workspace fails after the switch must not put the
// old account's theme back on the new session.
func testThemeRollbackAfterSwitchKeepsNewAccountTheme(t *testing.T) {
	a, old, fsOld := themeOldSession(t)
	fsNew := themeNewWorkspace(t)
	time.Sleep(300 * time.Millisecond)
	a.drain()

	picked, ok := theme.ParseIATheme(`{"primary":{"palette":"ruby"},"highlight1":{"palette":"ruby"},"highlight2":{"palette":"jade"},"important":{"palette":"ruby"},"brightness":6,"sidebarInverted":true,"useCustomHex":false}`)
	if !ok {
		t.Fatal("the test theme did not parse")
	}
	oldAcct := a.acct
	arrived, release := holdPrefsSet(t, fsOld, "ia_theme")
	a.setAccountTheme(picked)
	select {
	case <-arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the theme write never reached the old workspace")
	}

	themeSwitchTo(t, a, old, fsNew)
	newAcct := a.acct
	if reflect.DeepEqual(newAcct, oldAcct) {
		t.Fatal("the new session has the old account's theme; the check proves nothing")
	}

	release()
	time.Sleep(300 * time.Millisecond) // the failed write's rollback, if any, is posted
	a.drain()

	if !reflect.DeepEqual(a.acct, newAcct) {
		t.Errorf("the old workspace's failed theme write changed the new session's account theme (%+v -> %+v); want %+v", newAcct, a.acct, newAcct)
	}
}

// Same for window gradients: the old account's gradients must not come back
// on the new session after its write fails.
func testGradientRollbackAfterSwitchKeepsNewAccountGradients(t *testing.T) {
	a, old, fsOld := themeOldSession(t)
	fsNew := themeNewWorkspace(t)
	fsNew.SetPrefs(map[string]any{"window_background_gradients": false})
	time.Sleep(300 * time.Millisecond)
	a.drain()
	oldGrad := a.acct.gradients

	arrived, release := holdPrefsSet(t, fsOld, "window_background_gradients")
	a.setWindowGradients(!oldGrad)
	select {
	case <-arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the gradients write never reached the old workspace")
	}

	themeSwitchTo(t, a, old, fsNew)
	newGrad := a.acct.gradients
	if newGrad == oldGrad {
		t.Fatal("both workspaces have the same gradients setting; the check proves nothing")
	}

	release()
	time.Sleep(300 * time.Millisecond)
	a.drain()

	if got := a.acct.gradients; got != newGrad {
		t.Errorf("the old workspace's failed gradients write set the new session's gradients to %v, want %v", got, newGrad)
	}
}

// A resnapshot waiting for the sidebar data must give up when its session
// ends: a session that never gets data (the boot never finished) must not
// park a goroutine for good.
func testResnapshotStopsWaitingWhenSessionEnds(t *testing.T) {
	fs, cache, a := fakeWorkspaceApp(t)
	b := newBackend(core.New(slack.New(fs.Creds()), store.New(cache)), cache)
	ctx, cancel := context.WithCancel(context.Background())
	b.ctx, b.cancel = ctx, cancel
	a.data = b // never booted, so DataReady stays open
	t.Cleanup(func() { <-b.stop() })

	b.resnapshot(a)
	time.Sleep(400 * time.Millisecond) // past resnapshot's 150 ms: it now waits for the data
	if b.snapWaiters.Load() == 0 {
		t.Fatal("the resnapshot is not waiting for the data; the check proves nothing")
	}

	// The session ends. Core is not released here (it would release
	// DataReady itself): only the backend's own context ends.
	cancel()
	// a loaded runner can take a while to schedule the woken goroutine
	for end := time.Now().Add(5 * time.Second); b.snapWaiters.Load() > 0 && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	if b.snapWaiters.Load() > 0 {
		t.Error("the resnapshot still waits for the sidebar data after its session ended")
	}
}
