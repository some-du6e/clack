package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/workspaces"
)

func TestAccounts(t *testing.T) {
	t.Run("SignInSwitchAndLateWritesStayInStep", testSignInSwitchAndLateWritesStayInStep)
	t.Run("CommitRollsBackCredsFileWhenSavedSetRefuses", testCommitRollsBackCredsFileWhenSavedSetRefuses)
	t.Run("CommitFailsWhenCredsFileCannotBeWritten", testCommitFailsWhenCredsFileCannotBeWritten)
	t.Run("SwitchFailureRestoresPreviousAccount", testSwitchFailureRestoresPreviousAccount)
	t.Run("SwitchFailureWithNothingLiveShowsSignIn", testSwitchFailureWithNothingLiveShowsSignIn)
	t.Run("MigrationAddsUnknownActiveAndNeverOverwrites", testMigrationAddsUnknownActiveAndNeverOverwrites)
	t.Run("SignOutForgetsOnlyTheActiveAccount", testSignOutForgetsOnlyTheActiveAccount)
	t.Run("SignOutCrashAtEachStepNeverReAddsAccount", testSignOutCrashAtEachStepNeverReAddsAccount)
	t.Run("PendingRecordBlocksStartupReAdd", testPendingRecordBlocksStartupReAdd)
	t.Run("FailedRecoveryKeepsRecord", testFailedRecoveryKeepsRecord)
	t.Run("RecoveryKeepsCredsFileOfAnotherAccount", testRecoveryKeepsCredsFileOfAnotherAccount)
	t.Run("SessionThatNeverGoesLiveLeavesAccountDirAlone", testSessionThatNeverGoesLiveLeavesAccountDirAlone)
	t.Run("WorkspaceNamePrefersEnterpriseURL", testWorkspaceNamePrefersEnterpriseURL)
	t.Run("WorkspaceMetaReadsBootDataFallback", testWorkspaceMetaReadsBootDataFallback)
	t.Run("DiscardRemovesUnusedAccountKey", testDiscardRemovesUnusedAccountKey)
	t.Run("DiscardNeverRemovesSharedLegacyKey", testDiscardNeverRemovesSharedLegacyKey)
	t.Run("DiscardKeepsKeySavedByAnAccount", testDiscardKeepsKeySavedByAnAccount)
	t.Run("DiscardKeepsKeyOfLiveSession", testDiscardKeepsKeyOfLiveSession)
	t.Run("FailedSignInRemovesItsOwnKey", testFailedSignInRemovesItsOwnKey)
	t.Run("RefusedSignInRemovesItsOwnKey", testRefusedSignInRemovesItsOwnKey)
	t.Run("SupersededUnsavedSessionKeyRemoved", testSupersededUnsavedSessionKeyRemoved)
	t.Run("SupersededSavedSessionKeyKept", testSupersededSavedSessionKeyKept)
	t.Run("DropKeyRefusesInUseKey", testDropKeyRefusesInUseKey)
	t.Run("SameKeyReconnectUsesLiveCreds", testSameKeyReconnectUsesLiveCreds)
	t.Run("FreshestPrefersSavedEntryOverCallerCopy", testFreshestPrefersSavedEntryOverCallerCopy)
	t.Run("FreshestPrefersLiveOverCallerCopy", testFreshestPrefersLiveOverCallerCopy)
	t.Run("SwitchRefusedWhenStoreUnavailable", testSwitchRefusedWhenStoreUnavailable)
	t.Run("SwitchRefusedWhenOldAccountCannotBeSaved", testSwitchRefusedWhenOldAccountCannotBeSaved)
	t.Run("SignOutRecordFailureKeepsAccount", testSignOutRecordFailureKeepsAccount)
	t.Run("SignOutFailureReportsAndNextStartFinishes", testSignOutFailureReportsAndNextStartFinishes)
	t.Run("RecoveryFailureDoesNotHideOtherAccount", testRecoveryFailureDoesNotHideOtherAccount)
	t.Run("UnreadableRecordBlocksStartup", testUnreadableRecordBlocksStartup)
	t.Run("ResolveAccountIsExactKeyOnly", testResolveAccountIsExactKeyOnly)
	t.Run("SignOutRemovesOnlyAccountDPoPKey", testSignOutRemovesOnlyAccountDPoPKey)
	t.Run("DPoPKeyRemovedAfterCrashAtForget", testDPoPKeyRemovedAfterCrashAtForget)
	t.Run("PartialSignOutHidesAccountAndRecordsIt", testPartialSignOutHidesAccountAndRecordsIt)
	t.Run("SwitchToPendingAccountIsRefusedAndFinishesSignOut", testSwitchToPendingAccountIsRefusedAndFinishesSignOut)
	t.Run("RetryAfterSavedRemovalFailureFinishes", testRetryAfterSavedRemovalFailureFinishes)
	t.Run("RetryAfterKeyStepFailureRemovesKey", testRetryAfterKeyStepFailureRemovesKey)
	t.Run("UnreadableRecordHidesAllAndRefusesChanges", testUnreadableRecordHidesAllAndRefusesChanges)
	t.Run("CommitSettlesOtherPendingFirst", testCommitSettlesOtherPendingFirst)
	t.Run("FreshSignInOfPendingAccountGoesThrough", testFreshSignInOfPendingAccountGoesThrough)
	t.Run("CrashAtEachStepThenRetryEndsClean", testCrashAtEachStepThenRetryEndsClean)
	t.Run("SwitchOutcomeMessages", testSwitchOutcomeMessages)
	t.Run("TypedSignInWithStuckSignOutGetsSafeError", testTypedSignInWithStuckSignOutGetsSafeError)
	t.Run("SwitchWithUnreadableRecordGetsSafeError", testSwitchWithUnreadableRecordGetsSafeError)
	t.Run("SignOutWithStuckEarlierSignOutGetsSafeError", testSignOutWithStuckEarlierSignOutGetsSafeError)
	t.Run("SettleDetailStaysInLog", testSettleDetailStaysInLog)
}

// These tests drive accountHub with real files (a workspaces store and a
// creds.json in a temp dir). Clients are pasted-session clients built with
// slack.New; nothing here talks to Slack.

var errCrash = errors.New("crash")

func tcreds(n int) slack.Creds {
	return slack.Creds{
		Token:   fmt.Sprintf("xoxc-%d", n),
		Cookie:  fmt.Sprintf("xoxd-%d", n),
		Team:    fmt.Sprintf("T%07d", n),
		UserID:  fmt.Sprintf("U%07d", n),
		TeamURL: fmt.Sprintf("https://team%d.slack.com/", n),
	}
}

func stubBuild(c slack.Creds) session {
	return session{c: slack.New(c), creds: c}
}

// fakeStore is a saved set whose saves can be made to fail.
type fakeStore struct {
	accs   []workspaces.Account
	refuse string // Upsert of this key fails
}

func (f *fakeStore) List() []workspaces.Account {
	return append([]workspaces.Account(nil), f.accs...)
}

func (f *fakeStore) Upsert(c slack.Creds, name string) error {
	id := workspaces.Key(c)
	if id == f.refuse {
		return errors.New("disk full")
	}
	for i := range f.accs {
		if f.accs[i].ID == id {
			f.accs[i] = workspaces.Account{ID: id, Name: name, Creds: c}
			return nil
		}
	}
	f.accs = append(f.accs, workspaces.Account{ID: id, Name: name, Creds: c})
	return nil
}

func (f *fakeStore) Remove(id string) error {
	for i := range f.accs {
		if f.accs[i].ID == id {
			f.accs = append(f.accs[:i], f.accs[i+1:]...)
			return nil
		}
	}
	return nil
}

// noRemove is the real store with deletes refused.
type noRemove struct{ *workspaces.Store }

func (noRemove) Remove(string) error { return errors.New("disk offline") }

type lifecycle struct {
	t      *testing.T
	dir    string
	creds  string
	ws     *workspaces.Store
	hub    *accountHub
	cfgDir string
}

func newLifecycle(t *testing.T) *lifecycle {
	t.Helper()
	dir := t.TempDir()
	ws, err := workspaces.Open(filepath.Join(dir, "workspaces.json"))
	if err != nil {
		t.Fatal(err)
	}
	l := &lifecycle{t: t, dir: dir, creds: filepath.Join(dir, "creds.json"), ws: ws, cfgDir: t.TempDir()}
	l.hub = newAccountHub(l.creds, ws)
	return l
}

// reopen simulates a restart: a new store and hub over the same files.
func (l *lifecycle) reopen(wrap func(*workspaces.Store) accountStore) *accountHub {
	l.t.Helper()
	ws, err := workspaces.Open(filepath.Join(l.dir, "workspaces.json"))
	if err != nil {
		l.t.Fatal(err)
	}
	var st accountStore = ws
	if wrap != nil {
		st = wrap(ws)
	}
	return newAccountHub(l.creds, st)
}

// activeKey is the key creds.json names, "" when the file is absent.
func (l *lifecycle) activeKey() string {
	l.t.Helper()
	c, err := slack.ReadCreds(l.creds)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ""
		}
		l.t.Fatalf("creds.json unreadable: %v", err)
	}
	return workspaces.Key(c)
}

// savedKeys is the saved set's keys, in order.
func savedKeys(accs []workspaces.Account) []string {
	var out []string
	for _, a := range accs {
		out = append(out, a.ID)
	}
	return out
}

func sameKeys(got []string, want ...string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func mustSignIn(t *testing.T, h *accountHub, c slack.Creds) (session, uint64) {
	t.Helper()
	s, gen, err := h.signIn(stubBuild, c, true)
	if err != nil {
		t.Fatalf("sign in %s: %v", workspaces.Key(c), err)
	}
	return s, gen
}

func testSignInSwitchAndLateWritesStayInStep(t *testing.T) {
	l := newLifecycle(t)
	c1, c2 := tcreds(1), tcreds(2)
	s1, g1 := mustSignIn(t, l.hub, c1)
	s2, g2 := mustSignIn(t, l.hub, c2)

	if got := l.activeKey(); got != workspaces.Key(c2) {
		t.Fatalf("creds.json names %q, want the switched-to account", got)
	}
	if !sameKeys(savedKeys(l.ws.List()), workspaces.Key(c1), workspaces.Key(c2)) {
		t.Fatalf("saved set %v: both accounts must survive a switch", savedKeys(l.ws.List()))
	}
	if l.hub.current(g1) || !l.hub.current(g2) {
		t.Fatal("only the newest generation is current")
	}

	// The old client's late rotation saves nothing: not to creds.json, not
	// to its saved entry.
	late := c1
	late.Cookie = "xoxd-1-late"
	if err := l.hub.persist(s1.c)(late); err != nil {
		t.Fatal(err)
	}
	if cur, _ := slack.ReadCreds(l.creds); cur.Cookie != c2.Cookie {
		t.Fatalf("late write from the old client changed creds.json")
	}
	for _, a := range l.ws.List() {
		if a.ID == workspaces.Key(c1) && a.Creds.Cookie != c1.Cookie {
			t.Fatalf("late write changed the old account's saved cookie")
		}
	}

	// The live client's rotation is kept in both places.
	rot := c2
	rot.Cookie = "xoxd-2-rotated"
	if err := l.hub.persist(s2.c)(rot); err != nil {
		t.Fatal(err)
	}
	if cur, _ := slack.ReadCreds(l.creds); cur.Cookie != rot.Cookie {
		t.Fatalf("rotation not written to creds.json")
	}
	for _, a := range l.ws.List() {
		if a.ID == workspaces.Key(c2) && a.Creds.Cookie != rot.Cookie {
			t.Fatalf("rotation not written to the saved entry")
		}
	}

	// A rotation naming another identity is refused.
	if err := l.hub.persist(s2.c)(c1); err != nil {
		t.Fatal(err)
	}
	if got := l.activeKey(); got != workspaces.Key(c2) {
		t.Fatalf("identity guard let %q replace the live account", got)
	}
}

func testCommitRollsBackCredsFileWhenSavedSetRefuses(t *testing.T) {
	dir := t.TempDir()
	ws := &fakeStore{}
	h := newAccountHub(filepath.Join(dir, "creds.json"), ws)
	c1, c2 := tcreds(1), tcreds(2)
	s1, _ := mustSignIn(t, h, c1)
	before, err := os.ReadFile(h.credsPath)
	if err != nil {
		t.Fatal(err)
	}

	ws.refuse = workspaces.Key(c2)
	if _, _, err := h.signIn(stubBuild, c2, true); err == nil {
		t.Fatal("a refused save must fail the switch")
	}
	after, _ := os.ReadFile(h.credsPath)
	if !bytes.Equal(before, after) {
		t.Fatal("creds.json changed although the switch failed (not atomic)")
	}
	if h.liveKey() != workspaces.Key(c1) || h.live != s1.c {
		t.Fatal("the live account changed although the switch failed")
	}
	if len(ws.List()) != 1 {
		t.Fatalf("saved set gained the refused account: %v", savedKeys(ws.List()))
	}
}

func testCommitFailsWhenCredsFileCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	credsDir := filepath.Join(dir, "creds.json")
	if err := os.Mkdir(credsDir, 0o700); err != nil { // a directory where the file goes
		t.Fatal(err)
	}
	ws := &fakeStore{}
	h := newAccountHub(credsDir, ws)
	if _, _, err := h.signIn(stubBuild, tcreds(1), true); err == nil {
		t.Fatal("sign-in must fail when creds.json can't be written")
	}
	if len(ws.List()) != 0 || h.liveKey() != "" {
		t.Fatal("a failed sign-in must save and activate nothing")
	}
}

func testSwitchFailureRestoresPreviousAccount(t *testing.T) {
	ws := &fakeStore{}
	h := newAccountHub(filepath.Join(t.TempDir(), "creds.json"), ws)
	c1, c2 := tcreds(1), tcreds(2)
	mustSignIn(t, h, c1)
	ws.refuse = workspaces.Key(c2)

	s, gen, err := h.switchTo(stubBuild, c2)
	if err == nil {
		t.Fatal("the switch to a refused account must report its error")
	}
	if s.c == nil || h.liveKey() != workspaces.Key(c1) {
		t.Fatal("the previous account must come back after a failed switch")
	}
	if !h.current(gen) {
		t.Fatal("the restored session must be the current generation")
	}
	if cur, _ := slack.ReadCreds(h.credsPath); workspaces.Key(cur) != workspaces.Key(c1) {
		t.Fatal("creds.json must name the restored account")
	}
}

func testSwitchFailureWithNothingLiveShowsSignIn(t *testing.T) {
	ws := &fakeStore{refuse: workspaces.Key(tcreds(1))}
	h := newAccountHub(filepath.Join(t.TempDir(), "creds.json"), ws)
	s, _, err := h.switchTo(stubBuild, tcreds(1))
	if err == nil || s.c != nil {
		t.Fatal("with no previous account, a failed switch returns no session")
	}
	if h.liveKey() != "" {
		t.Fatal("nothing may be live after a failed first sign-in")
	}
}

func testMigrationAddsUnknownActiveAndNeverOverwrites(t *testing.T) {
	l := newLifecycle(t)
	c1 := tcreds(1)
	if err := slack.WriteCreds(l.creds, c1); err != nil {
		t.Fatal(err)
	}
	l.hub.adoptStartup(slack.New(c1), c1)
	if !sameKeys(savedKeys(l.ws.List()), workspaces.Key(c1)) {
		t.Fatalf("migration must add the active account: %v", savedKeys(l.ws.List()))
	}

	// A saved copy that is newer than creds.json is kept as it is.
	newer := c1
	newer.Cookie = "xoxd-1-newer"
	if err := l.ws.Upsert(newer, "team1"); err != nil {
		t.Fatal(err)
	}
	l.hub.adoptStartup(slack.New(c1), c1)
	if got := l.ws.List()[0].Creds.Cookie; got != newer.Cookie {
		t.Fatalf("migration overwrote a saved account with older creds: %q", got)
	}
}

func testSignOutForgetsOnlyTheActiveAccount(t *testing.T) {
	l := newLifecycle(t)
	c1, c2 := tcreds(1), tcreds(2)
	mustSignIn(t, l.hub, c1)
	s2, _ := mustSignIn(t, l.hub, c2)

	if err := l.hub.signOut(); err != nil {
		t.Fatal(err)
	}
	if !sameKeys(savedKeys(l.ws.List()), workspaces.Key(c1)) {
		t.Fatalf("saved set after sign-out: %v; want only the other account", savedKeys(l.ws.List()))
	}
	if l.activeKey() != "" {
		t.Fatal("creds.json must go with the signed-out account")
	}
	if _, err := os.Stat(l.hub.pendingPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the sign-out record must be gone once sign-out completes")
	}
	if l.hub.liveKey() != "" {
		t.Fatal("nothing may be live after sign-out")
	}
	// A late rotation from the signed-out client doesn't bring creds back.
	rot := c2
	rot.Cookie = "xoxd-2-late"
	if err := l.hub.persist(s2.c)(rot); err != nil {
		t.Fatal(err)
	}
	if l.activeKey() != "" {
		t.Fatal("a late write recreated creds.json after sign-out")
	}
}

// A crash at any point in sign-out must not leave the account to come back.
func testSignOutCrashAtEachStepNeverReAddsAccount(t *testing.T) {
	for _, point := range []string{"marker", "creds", "forget", "dpop"} {
		t.Run(point, func(t *testing.T) {
			l := newLifecycle(t)
			c1, c2 := tcreds(1), tcreds(2)
			mustSignIn(t, l.hub, c1)
			mustSignIn(t, l.hub, c2)
			l.hub.step = func(name string) error {
				if name == point {
					return errCrash
				}
				return nil
			}
			if err := l.hub.signOut(); !errors.Is(err, errCrash) {
				t.Fatalf("signOut = %v, want the injected crash", err)
			}

			// restart: recovery first, then startup as main does it
			h2 := l.reopen(nil)
			if err := h2.recoverPending(); err != nil {
				t.Fatalf("recovery: %v", err)
			}
			if cur, err := slack.ReadCreds(l.creds); err == nil {
				h2.adoptStartup(slack.New(cur), cur)
			}

			if !sameKeys(savedKeys(h2.accounts()), workspaces.Key(c1)) {
				t.Fatalf("after crash at %s: saved set %v, want only the other account", point, savedKeys(h2.accounts()))
			}
			if l.activeKey() != "" {
				t.Fatalf("after crash at %s: creds.json still names an account", point)
			}
			if h2.liveKey() != "" {
				t.Fatalf("after crash at %s: the signed-out account came back live", point)
			}
			if _, err := os.Stat(h2.pendingPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("after crash at %s: sign-out record left behind", point)
			}
		})
	}
}

// While a sign-out record is pending, a stale creds.json for the forgotten
// account must not be added back at startup.
func testPendingRecordBlocksStartupReAdd(t *testing.T) {
	l := newLifecycle(t)
	c1, c2 := tcreds(1), tcreds(2)
	mustSignIn(t, l.hub, c1)
	mustSignIn(t, l.hub, c2)
	l.hub.step = func(name string) error {
		if name == "forget" {
			return errCrash
		}
		return nil
	}
	if err := l.hub.signOut(); !errors.Is(err, errCrash) {
		t.Fatalf("signOut = %v, want the injected crash", err)
	}
	// a stale creds.json for c2 is still around (as an old copy could be)
	if err := slack.WriteCreds(l.creds, c2); err != nil {
		t.Fatal(err)
	}
	h2 := l.reopen(nil) // no recovery yet: the record is still pending
	h2.adoptStartup(slack.New(c2), c2)
	if !sameKeys(savedKeys(h2.accounts()), workspaces.Key(c1)) {
		t.Fatalf("startup re-added the forgotten account while its record was pending: %v", savedKeys(h2.accounts()))
	}
}

// If recovery can't delete the saved entry, the record stays for the next
// start, and startup doesn't change the saved set.
func testFailedRecoveryKeepsRecord(t *testing.T) {
	l := newLifecycle(t)
	c1, c2 := tcreds(1), tcreds(2)
	mustSignIn(t, l.hub, c1)
	mustSignIn(t, l.hub, c2)
	l.hub.step = func(name string) error {
		if name == "creds" {
			return errCrash
		}
		return nil
	}
	if err := l.hub.signOut(); !errors.Is(err, errCrash) {
		t.Fatalf("signOut = %v, want the injected crash", err)
	}

	h2 := l.reopen(func(ws *workspaces.Store) accountStore { return noRemove{ws} })
	if err := h2.recoverPending(); err == nil {
		t.Fatal("recovery must report the refused delete")
	}
	if _, err := os.Stat(h2.pendingPath); err != nil {
		t.Fatal("the record must stay for the next start")
	}
	before := savedKeys(h2.accounts())
	h2.adoptStartup(slack.New(c1), c1)
	if after := savedKeys(h2.accounts()); !sameKeys(after, before...) {
		t.Fatalf("startup changed the saved set while recovery was pending: %v -> %v", before, after)
	}
}

// A record that names another account than creds.json keeps creds.json.
func testRecoveryKeepsCredsFileOfAnotherAccount(t *testing.T) {
	l := newLifecycle(t)
	c1, c2 := tcreds(1), tcreds(2)
	mustSignIn(t, l.hub, c2)
	if err := writeSignOut(l.hub.pendingPath, signOutRecord{Key: workspaces.Key(c1)}); err != nil {
		t.Fatal(err)
	}
	if err := slack.WriteCreds(l.creds, c2); err != nil { // signed in as c2 since
		t.Fatal(err)
	}
	h2 := l.reopen(nil)
	if err := h2.recoverPending(); err != nil {
		t.Fatal(err)
	}
	if l.activeKey() != workspaces.Key(c2) {
		t.Fatal("recovery removed creds.json of an account the record doesn't name")
	}
}

func testSessionThatNeverGoesLiveLeavesAccountDirAlone(t *testing.T) {
	l := newLifecycle(t)
	c1 := tcreds(1)
	acct := filepath.Join(l.cfgDir, "acct")
	if err := os.MkdirAll(acct, 0o700); err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(acct, store.SignedOutMark)
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := session{c: slack.New(c1), st: store.New(acct), creds: c1, dir: acct}

	bad := &fakeStore{refuse: workspaces.Key(c1)}
	h := newAccountHub(l.creds, bad)
	if _, err := h.commit(s, true); err == nil {
		t.Fatal("commit must fail for the refused account")
	}
	if _, err := os.Stat(mark); err != nil {
		t.Fatal("a failed commit touched the account's signed-out mark")
	}

	// Once it is live and prepared, the mark is cleared for this sign-in.
	if _, err := newAccountHub(l.creds, &fakeStore{}).commit(s, true); err != nil {
		t.Fatal(err)
	}
	prepareSession(l.cfgDir, s)
	if _, err := os.Stat(mark); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("prepare didn't clear the signed-out mark for a live account")
	}
}

func testWorkspaceNamePrefersEnterpriseURL(t *testing.T) {
	grid := slack.Creds{
		Team:          "T01SUB",
		TeamURL:       "https://sub-class.slack.com/",
		EnterpriseID:  "E01MIT",
		EnterpriseURL: "https://mit.enterprise.slack.com/",
	}
	if got := workspaceName(grid); got != "mit" {
		t.Errorf("workspaceName(grid) = %q, want mit", got)
	}
	if got := workspaceDomain(grid); got != "mit.enterprise.slack.com" {
		t.Errorf("workspaceDomain(grid) = %q, want mit.enterprise.slack.com", got)
	}
	plain := slack.Creds{Team: "T01PLAIN", TeamURL: "https://acme.slack.com/"}
	if got := workspaceName(plain); got != "acme" {
		t.Errorf("workspaceName(plain) = %q, want acme", got)
	}
	if got := workspaceDomain(plain); got != "acme.slack.com" {
		t.Errorf("workspaceDomain(plain) = %q, want acme.slack.com", got)
	}
}

func testWorkspaceMetaReadsBootDataFallback(t *testing.T) {
	croot := t.TempDir()
	creds := slack.Creds{
		Team:          "T01SUB",
		UserID:        "U01ALICE",
		EnterpriseID:  "E01MERCOR",
		EnterpriseURL: "https://mercor.enterprise.slack.com/",
		TeamURL:       "https://sub.slack.com/",
	}
	dir := store.AccountDir(croot, creds.Team, creds.UserID)
	st := store.New(dir)
	if err := st.WriteBootData(&store.BootData{
		Team:       creds.EnterpriseID,
		User:       creds.UserID,
		TeamID:     creds.EnterpriseID,
		TeamName:   "Mercor",
		TeamDomain: "mercor",
		TeamIcon:   "https://avatars.invalid/mercor-88.png",
		Convs:      []slack.Conversation{{ID: "C01GEN", Name: "general"}},
	}); err != nil {
		t.Fatal(err)
	}
	acc := workspaces.Account{ID: workspaces.Key(creds), Name: "mercor", Creds: creds}
	meta := newWorkspaceMeta(croot)
	name, domain, icon := meta.resolve(acc, nil, nil)
	if name != "Mercor" || domain != "mercor.enterprise.slack.com" || icon != "https://avatars.invalid/mercor-88.png" {
		t.Fatalf("resolve = (%q, %q, %q), want (Mercor, mercor.enterprise.slack.com, https://avatars.invalid/mercor-88.png)", name, domain, icon)
	}
}

// DPoP key ownership. A per-account key ("domain:id") belongs to one
// sign-in. It is removed when that sign-in never goes live, or is superseded
// before it is saved, and only then. A key a saved account or the live
// session uses stays, and the legacy shared key ("domain") is never removed.

const (
	keyIDa = "9f2c0e7a4b1d8c3e5f6a7b8c9d0e1f20"
	keyIDb = "0123456789abcdef0123456789abcdef"
)

// accountKeyFile is the file of an account key under dir.
func accountKeyFile(dir, id string) string {
	return filepath.Join(dir, "dpop-keys", "accounts", id+".pem")
}

func writeKeyFile(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func keyExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// withDPoP is c bound to the account key id.
func withDPoP(c slack.Creds, id string) slack.Creds {
	c.DPoP = "slack.com:" + id
	return c
}

// An unsaved session discarded before going live takes its own key with it.
func testDiscardRemovesUnusedAccountKey(t *testing.T) {
	l := newLifecycle(t)
	key := accountKeyFile(l.dir, keyIDa)
	writeKeyFile(t, key)
	l.hub.discard(session{c: slack.New(withDPoP(tcreds(1), keyIDa))})
	if keyExists(key) {
		t.Fatal("a discarded session's unused account key was left behind")
	}
}

// A legacy shared key is never removed, whatever is discarded.
func testDiscardNeverRemovesSharedLegacyKey(t *testing.T) {
	l := newLifecycle(t)
	shared := filepath.Join(l.dir, "dpop-keys", "slack.com.pem")
	writeKeyFile(t, shared)
	c := tcreds(1)
	c.DPoP = "slack.com"
	l.hub.discard(session{c: slack.New(c)})
	if !keyExists(shared) {
		t.Fatal("discarding a session removed the shared legacy DPoP key")
	}
}

// A key a saved account uses stays, even for a session discarded later.
func testDiscardKeepsKeySavedByAnAccount(t *testing.T) {
	l := newLifecycle(t)
	key := accountKeyFile(l.dir, keyIDa)
	writeKeyFile(t, key)
	c1 := withDPoP(tcreds(1), keyIDa)
	if err := l.ws.Upsert(c1, "team1"); err != nil {
		t.Fatal(err)
	}
	l.hub.discard(session{c: slack.New(c1)})
	if !keyExists(key) {
		t.Fatal("a key a saved account uses was removed")
	}
}

// A key the live session uses stays.
func testDiscardKeepsKeyOfLiveSession(t *testing.T) {
	l := newLifecycle(t)
	key := accountKeyFile(l.dir, keyIDa)
	writeKeyFile(t, key)
	c1 := withDPoP(tcreds(1), keyIDa)
	mustSignIn(t, l.hub, c1)
	l.hub.discard(session{c: slack.New(c1)})
	if !keyExists(key) {
		t.Fatal("a key the live session uses was removed")
	}
}

// A sign-in whose save is refused leaves no key behind: its own key was made
// for it alone.
func testFailedSignInRemovesItsOwnKey(t *testing.T) {
	dir := t.TempDir()
	c1 := withDPoP(tcreds(1), keyIDa)
	h := newAccountHub(filepath.Join(dir, "creds.json"), &fakeStore{refuse: workspaces.Key(c1)})
	key := accountKeyFile(dir, keyIDa)
	writeKeyFile(t, key)
	if _, _, err := h.signIn(stubBuild, c1, true); err == nil {
		t.Fatal("sign-in must fail when the save is refused")
	}
	if keyExists(key) {
		t.Fatal("a failed sign-in left its own DPoP key behind")
	}
}

// A sign-in refused before anything is built (bad host) also drops its key.
func testRefusedSignInRemovesItsOwnKey(t *testing.T) {
	dir := t.TempDir()
	c1 := withDPoP(tcreds(1), keyIDa)
	c1.TeamURL = "http://evil.example/"
	h := newAccountHub(filepath.Join(dir, "creds.json"), &fakeStore{})
	key := accountKeyFile(dir, keyIDa)
	writeKeyFile(t, key)
	if _, _, err := h.signIn(stubBuild, c1, true); err == nil {
		t.Fatal("a non-slack.com host must be refused")
	}
	if keyExists(key) {
		t.Fatal("a refused sign-in left its own DPoP key behind")
	}
}

// A session superseded before it was saved: its key goes, the live one's
// stays.
func testSupersededUnsavedSessionKeyRemoved(t *testing.T) {
	l := newLifecycle(t)
	live := withDPoP(tcreds(1), keyIDa)
	mustSignIn(t, l.hub, live)
	ghostKey := accountKeyFile(l.dir, keyIDb)
	writeKeyFile(t, ghostKey)
	superseded := session{c: slack.New(withDPoP(tcreds(2), keyIDb))}
	mustSignIn(t, l.hub, tcreds(3)) // a newer account has taken over
	l.hub.discard(superseded)
	if keyExists(ghostKey) {
		t.Fatal("a superseded session's unsaved key was left behind")
	}
}

// A superseded session whose key was already saved keeps it: the saved
// account still uses it.
func testSupersededSavedSessionKeyKept(t *testing.T) {
	l := newLifecycle(t)
	key := accountKeyFile(l.dir, keyIDa)
	writeKeyFile(t, key)
	s1, _ := mustSignIn(t, l.hub, withDPoP(tcreds(1), keyIDa))
	mustSignIn(t, l.hub, tcreds(2)) // supersedes s1; its saved entry remains
	l.hub.discard(s1)
	if !keyExists(key) {
		t.Fatal("a superseded session's saved key was removed")
	}
	if a, ok := resolveAccount(l.ws.List(), workspaces.Key(tcreds(1))); !ok || a.Creds.DPoP == "" {
		t.Fatal("the saved account lost its key reference")
	}
}

// Removing a key that is in use is never possible through dropKey, even when
// called with the reference directly.
func testDropKeyRefusesInUseKey(t *testing.T) {
	l := newLifecycle(t)
	key := accountKeyFile(l.dir, keyIDb)
	writeKeyFile(t, key)
	c := withDPoP(tcreds(1), keyIDb)
	if err := l.ws.Upsert(c, "team1"); err != nil {
		t.Fatal(err)
	}
	l.hub.dropKey(c.DPoP)
	if !keyExists(key) {
		t.Fatal("dropKey removed a key a saved account uses")
	}
}

// Regressions for the review blockers: same-key reconnect, freshest creds,
// refused switches, sign-out failures, recovery that doesn't hide another
// account, exact-key resolution, and per-account DPoP keys.

// A same-key reconnect signs in with the live account's cookies, not the
// caller's (or the store's) older copy.
func testSameKeyReconnectUsesLiveCreds(t *testing.T) {
	l := newLifecycle(t)
	c1 := tcreds(1)
	mustSignIn(t, l.hub, c1)

	stale := c1
	stale.Cookie = "xoxd-stale"
	s, _, err := l.hub.switchTo(stubBuild, stale)
	if err != nil {
		t.Fatal(err)
	}
	if s.creds.Cookie != c1.Cookie {
		t.Fatalf("reconnect built from stale creds %q; want the live %q", s.creds.Cookie, c1.Cookie)
	}
	if cur, _ := slack.ReadCreds(l.creds); cur.Cookie != c1.Cookie {
		t.Fatal("creds.json was overwritten with stale creds")
	}
}

// Taut's copy never beats the saved entry for an account that isn't live.
func testFreshestPrefersSavedEntryOverCallerCopy(t *testing.T) {
	l := newLifecycle(t)
	c1, c2 := tcreds(1), tcreds(2)
	mustSignIn(t, l.hub, c1)
	mustSignIn(t, l.hub, c2) // c1 is saved, not live

	taut := c1
	taut.Cookie = "xoxd-taut-copy"
	if got := l.hub.freshest(taut); got.Cookie != c1.Cookie {
		t.Fatalf("freshest = %q; want the saved entry %q", got.Cookie, c1.Cookie)
	}
	unknown := tcreds(3)
	if got := l.hub.freshest(unknown); got.Cookie != unknown.Cookie {
		t.Fatal("an account nothing else knows keeps the caller's creds")
	}
}

// For the live account, the live client's cookies win over a stale caller copy.
func testFreshestPrefersLiveOverCallerCopy(t *testing.T) {
	l := newLifecycle(t)
	c1 := tcreds(1)
	mustSignIn(t, l.hub, c1)
	stale := c1
	stale.Cookie = "xoxd-old"
	if got := l.hub.freshest(stale); got.Cookie != c1.Cookie {
		t.Fatalf("freshest = %q; want the live %q", got.Cookie, c1.Cookie)
	}
}

// Without a saved set, a switch away from a live account is refused: its
// cookies would have nowhere to go, and nothing changes.
func testSwitchRefusedWhenStoreUnavailable(t *testing.T) {
	dir := t.TempDir()
	h := newAccountHub(filepath.Join(dir, "creds.json"), nil)
	c1, c2 := tcreds(1), tcreds(2)
	mustSignIn(t, h, c1) // first sign-in has nothing to lose
	if _, _, err := h.signIn(stubBuild, c2, true); !errors.Is(err, errSavedUnavailable) {
		t.Fatalf("switch with no saved set = %v; want refusal", err)
	}
	if h.liveKey() != workspaces.Key(c1) {
		t.Fatal("the live account changed on a refused switch")
	}
	if cur, _ := slack.ReadCreds(h.credsPath); workspaces.Key(cur) != workspaces.Key(c1) {
		t.Fatal("creds.json changed on a refused switch")
	}
}

// If the old account's last cookies can't be saved, the switch is refused,
// not done with the cookies lost.
func testSwitchRefusedWhenOldAccountCannotBeSaved(t *testing.T) {
	ws := &fakeStore{}
	h := newAccountHub(filepath.Join(t.TempDir(), "creds.json"), ws)
	c1, c2 := tcreds(1), tcreds(2)
	mustSignIn(t, h, c1)
	ws.refuse = workspaces.Key(c1)
	if _, _, err := h.signIn(stubBuild, c2, true); err == nil {
		t.Fatal("switch must be refused when the old account can't be saved")
	}
	if h.liveKey() != workspaces.Key(c1) {
		t.Fatal("the live account changed although the old one wasn't saved")
	}
}

// A sign-out whose record can't be written reports the failure and keeps
// the account exactly as it was on disk.
func testSignOutRecordFailureKeepsAccount(t *testing.T) {
	l := newLifecycle(t)
	c1 := tcreds(1)
	mustSignIn(t, l.hub, c1)
	if err := os.Mkdir(l.hub.pendingPath, 0o700); err != nil { // the record can't go here
		t.Fatal(err)
	}
	if err := l.hub.signOut(); err == nil {
		t.Fatal("a sign-out that couldn't start must report it")
	}
	if l.activeKey() != workspaces.Key(c1) || !sameKeys(savedKeys(l.ws.List()), workspaces.Key(c1)) {
		t.Fatal("a failed sign-out changed the account on disk")
	}
}

// A sign-out whose saved entry can't be removed reports the failure, and
// the next start finishes it: the account doesn't come back.
func testSignOutFailureReportsAndNextStartFinishes(t *testing.T) {
	l := newLifecycle(t)
	c1, c2 := tcreds(1), tcreds(2)
	mustSignIn(t, l.hub, c1)
	mustSignIn(t, l.hub, c2)
	h := l.reopen(func(ws *workspaces.Store) accountStore { return noRemove{ws} })
	// the live account must be c2 on this hub
	h.live, h.acct = slack.New(c2), workspaceRef{key: workspaces.Key(c2), name: "team2"}
	if err := h.signOut(); err == nil {
		t.Fatal("a refused saved-entry removal must fail the sign-out")
	}
	if h.liveKey() != "" {
		t.Fatal("the signed-out account must not stay live after a failed sign-out")
	}
	if err := l.reopen(nil).recoverPending(); err != nil {
		t.Fatal(err)
	}
	if !sameKeys(savedKeys(l.ws.List()), workspaces.Key(c1)) {
		t.Fatalf("next start didn't finish the sign-out: %v", savedKeys(l.ws.List()))
	}
	if l.activeKey() != "" {
		t.Fatal("creds.json came back after the sign-out was finished")
	}
}

// A failed recovery for one account doesn't block a valid creds.json for
// another: startup may connect it.
func testRecoveryFailureDoesNotHideOtherAccount(t *testing.T) {
	l := newLifecycle(t)
	c1, c2 := tcreds(1), tcreds(2)
	mustSignIn(t, l.hub, c1)
	mustSignIn(t, l.hub, c2) // creds.json names c2
	if err := writeSignOut(l.hub.pendingPath, signOutRecord{Key: workspaces.Key(c1)}); err != nil {
		t.Fatal(err)
	}
	h := l.reopen(func(ws *workspaces.Store) accountStore { return noRemove{ws} })
	if err := h.recoverPending(); err == nil {
		t.Fatal("the refused removal must be reported")
	}
	if h.blocks(c2) {
		t.Fatal("a pending sign-out for another account blocked a valid creds.json")
	}
	if !h.blocks(c1) {
		t.Fatal("the pending account must stay blocked while its record exists")
	}
	if l.activeKey() != workspaces.Key(c2) {
		t.Fatal("recovery removed creds.json of an account it doesn't name")
	}
}

// An unreadable record blocks startup entirely: nothing is known to be safe.
func testUnreadableRecordBlocksStartup(t *testing.T) {
	l := newLifecycle(t)
	if err := os.WriteFile(l.hub.pendingPath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !l.hub.blocks(tcreds(1)) {
		t.Fatal("an unreadable sign-out record must block startup")
	}
}

// Exact-key resolution only, end to end: the team id of a saved account
// doesn't switch to it.
func testResolveAccountIsExactKeyOnly(t *testing.T) {
	c1, c2 := tcreds(1), tcreds(2)
	sameTeam := c1
	sameTeam.UserID = "U0000099"
	accs := []workspaces.Account{
		{ID: workspaces.Key(c1), Name: "a", Creds: c1},
		{ID: workspaces.Key(c2), Name: "b", Creds: c2},
		{ID: workspaces.Key(sameTeam), Name: "c", Creds: sameTeam},
	}
	if a, ok := resolveAccount(accs, workspaces.Key(c2)); !ok || a.ID != workspaces.Key(c2) {
		t.Fatal("an exact key must resolve")
	}
	for _, id := range []string{"", c1.Team, c2.Team, c2.UserID, "T9999999"} {
		if _, ok := resolveAccount(accs, id); ok {
			t.Fatalf("%q must not resolve: only exact keys do", id)
		}
	}
}

// Sign-out removes the live account's own DPoP key and never the legacy
// shared key.
func testSignOutRemovesOnlyAccountDPoPKey(t *testing.T) {
	l := newLifecycle(t)
	const id = "9f2c0e7a4b1d8c3e5f6a7b8c9d0e1f20"
	accountKey := filepath.Join(l.dir, "dpop-keys", "accounts", id+".pem")
	shared := filepath.Join(l.dir, "dpop-keys", "slack.com.pem")
	for _, p := range []string{accountKey, shared} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("key"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c1 := tcreds(1)
	c1.DPoP = "slack.com:" + id
	mustSignIn(t, l.hub, c1)
	if err := l.hub.signOut(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(accountKey); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("sign-out left the account's own DPoP key behind")
	}
	if _, err := os.Stat(shared); err != nil {
		t.Fatal("sign-out removed the shared legacy DPoP key")
	}
}

// A crash after the account's record is written still removes its DPoP key
// at the next start.
func testDPoPKeyRemovedAfterCrashAtForget(t *testing.T) {
	l := newLifecycle(t)
	const id = "0123456789abcdef0123456789abcdef"
	key := filepath.Join(l.dir, "dpop-keys", "accounts", id+".pem")
	if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	c1 := tcreds(1)
	c1.DPoP = "slack.com:" + id
	mustSignIn(t, l.hub, c1)
	l.hub.step = func(name string) error {
		if name == "forget" {
			return errCrash
		}
		return nil
	}
	if err := l.hub.signOut(); !errors.Is(err, errCrash) {
		t.Fatalf("signOut = %v, want the crash", err)
	}
	if err := l.reopen(nil).recoverPending(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(key); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("recovery left the account's DPoP key behind")
	}
}

// Fail-then-retry sign-out, and what the list and switches show meanwhile.
// Every case runs on real files in a temp dir; only the saved set's removal
// is made to fail (noRemove), or a step is made to stop (step).

// failedSignOut sets up c1 and c2 (c2 live) and signs c2 out on a hub whose
// saved set refuses removals. The sign-out stops after creds.json has gone
// and the record is on disk. It returns the lifecycle and c2's key.
func failedSignOut(t *testing.T) (*lifecycle, string) {
	t.Helper()
	l := newLifecycle(t)
	l.hub = newAccountHub(l.creds, noRemove{l.ws})
	c1, c2 := tcreds(1), tcreds(2)
	mustSignIn(t, l.hub, c1)
	mustSignIn(t, l.hub, c2)
	err := l.hub.signOut()
	if err == nil {
		t.Fatal("a refused saved-account removal must fail the sign-out")
	}
	if !strings.Contains(err.Error(), "didn't finish signing out") {
		t.Fatalf("failure text doesn't say the sign-out is unfinished: %v", err)
	}
	return l, workspaces.Key(c2)
}

// After a failed sign-out: the account is hidden, nothing is live, the
// record exists, and the saved entry is still on disk.
func testPartialSignOutHidesAccountAndRecordsIt(t *testing.T) {
	l, key := failedSignOut(t)
	rec, err := readSignOut(l.hub.pendingPath)
	if err != nil || rec.Key != key {
		t.Fatalf("record = %+v, %v; want the pending account", rec, err)
	}
	if l.activeKey() != "" {
		t.Fatal("creds.json should be gone after the failed sign-out's first step")
	}
	if l.hub.liveKey() != "" {
		t.Fatal("nothing may be live after a failed sign-out")
	}
	visible := savedKeys(l.hub.accounts())
	if !sameKeys(visible, workspaces.Key(tcreds(1))) {
		t.Fatalf("list shows %v; the pending account must be hidden", visible)
	}
	if !sameKeys(savedKeys(l.ws.List()), workspaces.Key(tcreds(1)), key) {
		t.Fatalf("the saved set must still hold the pending account until it is finished: %v", savedKeys(l.ws.List()))
	}
}

// Switching to the pending account is refused (commit settles the sign-out
// first, so the stale copy can't bring the account back), and the
// refusal is the sign-out finishing, not a silent switch.
func testSwitchToPendingAccountIsRefusedAndFinishesSignOut(t *testing.T) {
	l, key := failedSignOut(t)
	h := l.reopen(nil)
	_, _, err := h.switchTo(stubBuild, tcreds(2))
	if !errors.Is(err, errSignedOut) {
		t.Fatalf("switch to the pending account = %v; want refusal", err)
	}
	if h.liveKey() != "" {
		t.Fatal("a refused switch must not make the pending account live")
	}
	if has(l.ws.List(), key) {
		t.Fatal("the refused switch should have finished the pending sign-out")
	}
	if _, err := os.Stat(l.hub.pendingPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the record must be gone once the sign-out is finished")
	}
}

// A retry of Sign out finishes the pending sign-out and reports success only
// once every step is done; a second retry is a no-op.
func testRetryAfterSavedRemovalFailureFinishes(t *testing.T) {
	l, key := failedSignOut(t)
	h := l.reopen(nil)
	if err := h.signOut(); err != nil {
		t.Fatalf("retry = %v; want the sign-out finished", err)
	}
	if has(l.ws.List(), key) {
		t.Fatal("retry didn't remove the pending account")
	}
	if _, err := os.Stat(h.pendingPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("retry left the record behind")
	}
	if !sameKeys(savedKeys(h.accounts()), workspaces.Key(tcreds(1))) {
		t.Fatal("retry removed an account other than the pending one")
	}
	if err := h.signOut(); err != nil {
		t.Fatalf("a second retry must be a no-op, got %v", err)
	}
	if err := h.recoverPending(); err != nil {
		t.Fatalf("recovery after a finished sign-out: %v", err)
	}
}

// A retry after a DPoP-key step that stopped removes the key too.
func testRetryAfterKeyStepFailureRemovesKey(t *testing.T) {
	l := newLifecycle(t)
	key := accountKeyFile(l.dir, keyIDb)
	writeKeyFile(t, key)
	c1, c2 := tcreds(1), withDPoP(tcreds(2), keyIDb)
	mustSignIn(t, l.hub, c1)
	mustSignIn(t, l.hub, c2)
	l.hub.step = func(name string) error {
		if name == "forget" {
			return errCrash
		}
		return nil
	}
	if err := l.hub.signOut(); !errors.Is(err, errCrash) {
		t.Fatalf("signOut = %v; want the stopped step", err)
	}
	if !keyExists(key) {
		t.Fatal("the key must still exist when the sign-out stopped before its step")
	}
	if err := l.reopen(nil).signOut(); err != nil {
		t.Fatalf("retry = %v", err)
	}
	if keyExists(key) {
		t.Fatal("retry left the account's DPoP key behind")
	}
	if !sameKeys(savedKeys(l.ws.List()), workspaces.Key(c1)) {
		t.Fatalf("saved set after retry: %v", savedKeys(l.ws.List()))
	}
}

// A record that can't be read hides every account and refuses switching
// and signing in until it is dealt with.
func testUnreadableRecordHidesAllAndRefusesChanges(t *testing.T) {
	l := newLifecycle(t)
	c1, c2 := tcreds(1), tcreds(2)
	mustSignIn(t, l.hub, c1)
	mustSignIn(t, l.hub, c2)
	if err := os.WriteFile(l.hub.pendingPath, []byte("{garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := l.hub.accounts(); got != nil {
		t.Fatalf("list with an unreadable record = %v; want nothing offered", savedKeys(got))
	}
	if _, _, err := l.hub.switchTo(stubBuild, c1); err == nil {
		t.Fatal("switch must be refused while the record is unreadable")
	}
	if _, _, err := l.hub.signIn(stubBuild, tcreds(3), true); err == nil {
		t.Fatal("sign-in must be refused while the record is unreadable")
	}
	if l.hub.liveKey() != workspaces.Key(c2) {
		t.Fatal("a refused change altered the live account")
	}
}

// A commit of another account settles the pending sign-out first, and then
// goes through.
func testCommitSettlesOtherPendingFirst(t *testing.T) {
	l, key := failedSignOut(t)
	h := l.reopen(nil)
	if _, _, err := h.signIn(stubBuild, tcreds(3), false); err != nil {
		t.Fatalf("switch to another account = %v", err)
	}
	if has(l.ws.List(), key) {
		t.Fatal("the other account's commit left the pending sign-out unfinished")
	}
	if !sameKeys(savedKeys(l.ws.List()), workspaces.Key(tcreds(1)), workspaces.Key(tcreds(3))) {
		t.Fatalf("saved set: %v", savedKeys(l.ws.List()))
	}
	if h.liveKey() != workspaces.Key(tcreds(3)) {
		t.Fatal("the new account isn't live")
	}
}

// A sign-in the user types for the pending account is a new choice: the
// old sign-out finishes, and the account comes back as a fresh sign-in.
func testFreshSignInOfPendingAccountGoesThrough(t *testing.T) {
	l, key := failedSignOut(t)
	h := l.reopen(nil)
	if _, _, err := h.signIn(stubBuild, tcreds(2), true); err != nil {
		t.Fatalf("fresh sign-in = %v", err)
	}
	if !has(l.ws.List(), key) || h.liveKey() != key {
		t.Fatal("the fresh sign-in isn't saved and live")
	}
	if _, err := os.Stat(h.pendingPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the fresh sign-in left the record behind")
	}
}

// A crash at each step of a sign-out, then a retry on a restarted process,
// always ends in the same clean state: the account gone, the others kept,
// no record, no creds, its key removed.
func testCrashAtEachStepThenRetryEndsClean(t *testing.T) {
	for _, point := range []string{"marker", "creds", "forget", "dpop"} {
		t.Run(point, func(t *testing.T) {
			l := newLifecycle(t)
			key := accountKeyFile(l.dir, keyIDb)
			writeKeyFile(t, key)
			c1, c2 := tcreds(1), withDPoP(tcreds(2), keyIDb)
			mustSignIn(t, l.hub, c1)
			mustSignIn(t, l.hub, c2)
			l.hub.step = func(name string) error {
				if name == point {
					return errCrash
				}
				return nil
			}
			if err := l.hub.signOut(); err == nil {
				t.Fatal("the injected crash must fail the sign-out")
			}
			h := l.reopen(nil)
			if err := h.signOut(); err != nil {
				t.Fatalf("retry after crash at %s = %v", point, err)
			}
			if has(l.ws.List(), workspaces.Key(c2)) {
				t.Fatal("the account came back")
			}
			if !sameKeys(savedKeys(l.ws.List()), workspaces.Key(c1)) {
				t.Fatalf("saved set after retry: %v", savedKeys(l.ws.List()))
			}
			if l.activeKey() != "" {
				t.Fatal("creds.json remains")
			}
			if keyExists(key) {
				t.Fatal("the account's DPoP key remains")
			}
			if _, err := os.Stat(h.pendingPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("the record remains")
			}
		})
	}
}

// The outcome line for a failed switch says what the user is left with, and
// never carries the raw error text.
func testSwitchOutcomeMessages(t *testing.T) {
	cases := []struct {
		hadPrev, restored bool
		want              string
	}{
		{true, true, "open again"},
		{true, false, "couldn't be reopened"},
		{false, false, "Sign in to continue"},
	}
	for _, c := range cases {
		got := switchOutcome(c.hadPrev, c.restored)
		if !strings.Contains(got, c.want) {
			t.Fatalf("switchOutcome(%v,%v) = %q; want it to say %q", c.hadPrev, c.restored, got, c.want)
		}
	}
	for _, c := range cases {
		if strings.Contains(switchOutcome(c.hadPrev, c.restored), "creds.json") {
			t.Fatal("the outcome line carries file details")
		}
	}
}

// has reports whether the accounts include key.
func has(accs []workspaces.Account, key string) bool {
	for _, a := range accs {
		if a.ID == key {
			return true
		}
	}
	return false
}

// When an earlier sign-out can't be finished, every sign-in, switch and
// sign-out returns the same safe, actionable error: no OS error, no file
// name, no "sign out again" (the login card has no sign-out to retry).

// unsafeFragments are words the user must never see in that message.
var unsafeFragments = []string{"sign out again", "didn't finish", "signout", "creds.json", "record", "unreadable", "permission", "no such file", "/"}

func assertSafeSettleError(t *testing.T, err error, dir string) {
	t.Helper()
	if !errors.Is(err, errSettleFailed) && err != errSettleFailed {
		t.Fatalf("error = %v; want the safe settle error", err)
	}
	msg := err.Error()
	if msg != errSettleFailed.Error() {
		t.Fatalf("message = %q; want exactly the safe text", msg)
	}
	for _, bad := range unsafeFragments {
		if strings.Contains(strings.ToLower(msg), bad) {
			t.Fatalf("message %q leaks %q", msg, bad)
		}
	}
	if dir != "" && strings.Contains(msg, dir) {
		t.Fatal("message contains a local path")
	}
	if !strings.Contains(msg, "Restart Clack") {
		t.Fatalf("message %q isn't actionable", msg)
	}
}

// A typed sign-in while a sign-out is stuck: the login card gets the safe
// error, and nothing changes (no live account, no file written).
func testTypedSignInWithStuckSignOutGetsSafeError(t *testing.T) {
	l, _ := failedSignOut(t) // c2 stuck: the hub's saved set refuses removals
	_, _, err := l.hub.signIn(stubBuild, tcreds(3), true)
	assertSafeSettleError(t, err, l.dir)
	if l.hub.liveKey() != "" {
		t.Fatal("a refused sign-in made an account live")
	}
	if l.activeKey() != "" {
		t.Fatal("a refused sign-in wrote creds.json")
	}
	if _, err := os.Stat(l.hub.pendingPath); err != nil {
		t.Fatal("the sign-out record must stay for the retry")
	}
}

// A switch while the record is unreadable gets the same safe error.
func testSwitchWithUnreadableRecordGetsSafeError(t *testing.T) {
	l := newLifecycle(t)
	mustSignIn(t, l.hub, tcreds(1))
	if err := os.WriteFile(l.hub.pendingPath, []byte("{garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := l.hub.switchTo(stubBuild, tcreds(2))
	assertSafeSettleError(t, err, l.dir)
	if l.hub.liveKey() != workspaces.Key(tcreds(1)) {
		t.Fatal("a refused switch changed the live account")
	}
}

// A sign-out that can't first finish the earlier one returns the same safe
// error, and the live account stays as it was.
func testSignOutWithStuckEarlierSignOutGetsSafeError(t *testing.T) {
	l, _ := failedSignOut(t)
	// a live account to sign out of (a sign-in can't run while the sign-out is stuck)
	c3 := tcreds(3)
	l.hub.mu.Lock()
	l.hub.live, l.hub.acct = slack.New(c3), workspaceRef{key: workspaces.Key(c3), name: "team3"}
	l.hub.mu.Unlock()
	err := l.hub.signOut()
	assertSafeSettleError(t, err, l.dir)
	if l.hub.liveKey() != workspaces.Key(tcreds(3)) {
		t.Fatal("a refused sign-out froze the live account")
	}
}

// The detail stays out of the message but is still available to the log:
// the settle error from a broken record is not the safe text.
func testSettleDetailStaysInLog(t *testing.T) {
	l := newLifecycle(t)
	if err := os.WriteFile(l.hub.pendingPath, []byte("{garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := l.hub.settleLocked()
	if err == nil || err.Error() == errSettleFailed.Error() {
		t.Fatal("the detail must remain on the internal error, not be replaced silently")
	}
	if strings.Contains(err.Error(), "garbage") {
		t.Fatal("the internal error must not echo record bytes")
	}
}
