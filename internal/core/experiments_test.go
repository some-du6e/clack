package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

func strp(s string) *string { return &s }

func waitExperimentsEvent(t *testing.T, evs <-chan Event) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-evs:
			if ev.Type == "experiments" {
				return
			}
		case <-deadline:
			t.Fatal("no experiments event")
		}
	}
}

// TestExperimentReadsListed keeps ExperimentReads (what Taut shows the
// Experiments plugins) in step with the experiment checks in Clack's code.
func TestExperimentReadsListed(t *testing.T) {
	read := regexp.MustCompile(`(?:\bExperiment|\bexperiment|\.exp|\bf\.on|\bf\.exp)\("([a-z0-9_]+)"\)`)
	constRe := regexp.MustCompile(`\bExp[A-Z]\w*\s*=\s*"([a-z0-9_]+)"`)
	found := map[string]string{}
	root := filepath.Join("..")
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, re := range []*regexp.Regexp{read, constRe} {
			for _, m := range re.FindAllStringSubmatch(string(b), -1) {
				found[m[1]] = p
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, r := range ExperimentReads() {
		listed[r.Name] = true
		if len(r.Groups) == 0 {
			t.Errorf("%s lists no groups", r.Name)
		}
	}
	var missing, stale []string
	for name, p := range found {
		if !listed[name] {
			missing = append(missing, name+" ("+p+")")
		}
	}
	for name := range listed {
		if _, ok := found[name]; !ok {
			stale = append(stale, name)
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) > 0 {
		t.Errorf("checked in code but not in experimentReads: %v", missing)
	}
	if len(stale) > 0 {
		t.Errorf("in experimentReads but no code reads them: %v", stale)
	}
}

// accountExperiments reads testdata/account_experiments.json: the test
// account's experiments.getByUser groups (names and groups only), as
// recorded on the date in "captured". Refresh it with one read-only call
// (docs/EXPERIMENTS.md, "Method") and fix what the tests below print.
func accountExperiments(t *testing.T) (captured string, groups map[string]string) {
	t.Helper()
	b, err := os.ReadFile("testdata/account_experiments.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Captured    string            `json:"captured"`
		Assignments map[string]string `json:"assignments"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Assignments) == 0 {
		t.Fatal("testdata/account_experiments.json lists no assignments")
	}
	return f.Captured, f.Assignments
}

// driftTable formats rows of (experiment, Clack, account) with "-" for
// not assigned.
func driftTable(head string, rows [][3]string) string {
	sort.Slice(rows, func(i, j int) bool { return rows[i][0] < rows[j][0] })
	var b strings.Builder
	fmt.Fprintf(&b, "%-60s %-14s %s\n", "experiment", head, "account")
	for _, r := range rows {
		c, a := r[1], r[2]
		if c == "" {
			c = "-"
		}
		if a == "" {
			a = "-"
		}
		fmt.Fprintf(&b, "%-60s %-14s %s\n", r[0], c, a)
	}
	return b.String()
}

// TestDefaultExperimentsMatchAccount: the groups every check reads before
// experiments.getByUser answers (with no disk cache) are the account's,
// for every experiment Clack reads and every default it keeps. An
// experiment the account isn't in has no default (Slack's null).
func TestDefaultExperimentsMatchAccount(t *testing.T) {
	captured, acct := accountExperiments(t)
	names := map[string]bool{}
	for _, r := range ExperimentReads() {
		names[r.Name] = true
	}
	for n := range defaultExperimentGroups {
		names[n] = true
	}
	var drift [][3]string
	for n := range names {
		if d, a := defaultExperimentGroups[n], acct[n]; d != a {
			drift = append(drift, [3]string{n, d, a})
		}
	}
	if len(drift) > 0 {
		t.Errorf("core's defaultExperimentGroups differ from the account's assignments of %s:\n%s", captured, driftTable("default", drift))
	}
	want := sidebarExp{
		filterDormant: acct["filter_dormant_channels"] == "on",
		improveMute:   acct["improve_mute_pref"] == "on",
		dmRecency:     acct["dm_recency_sort_rollout"] == "without_edu" || acct["dm_recency_sort_rollout"] == "with_edu",
		dmHistory:     acct["programmable_sidebar_dm_history"] == "on",
	}
	if defaultSidebarExp != want {
		t.Errorf("defaultSidebarExp %+v, the account's groups give %+v", defaultSidebarExp, want)
	}
}

// TestFakeslackExperimentsMatchAccount: fakeslack's experiments.getByUser
// gives no experiment a group the account doesn't have. It may leave
// some out (tests force those), and it prints them.
func TestFakeslackExperimentsMatchAccount(t *testing.T) {
	captured, acct := accountExperiments(t)
	fake := fakeslack.AccountExperimentGroups()
	var drift, missing [][3]string
	for n, g := range fake {
		if acct[n] != g {
			drift = append(drift, [3]string{n, g, acct[n]})
		}
	}
	for _, r := range ExperimentReads() {
		if _, ok := fake[r.Name]; !ok && acct[r.Name] != "" {
			missing = append(missing, [3]string{r.Name, "", acct[r.Name]})
		}
	}
	if len(drift) > 0 {
		t.Errorf("fakeslack's experiments.getByUser differs from the account's assignments of %s:\n%s", captured, driftTable("fakeslack", drift))
	}
	if len(missing) > 0 {
		t.Logf("experiments Clack reads that fakeslack leaves unassigned (the account's of %s):\n%s", captured, driftTable("fakeslack", missing))
	}
}

// The enterprise.prefs.get boot starts once it's done (Boot's go
// LoadEnterprisePrefs) and one asked while it was out come back in either
// order, and the older answer, boot's, put the org's prefs as it read them
// back over the newer ones: popups' TestMessageMenuFlagRowLikeSlack drew
// "Flag this message…" after content review went off (push ci 45351365915
// on oneko-data-images), and TestFlagMessageDialogLikeSlack found it off
// before it went on. The fake takes boot's answer as the call comes in
// (content review on) and holds it until a call made after it has
// answered (off); the newer answer stays.
func TestEnterprisePrefsLaterCallWins(t *testing.T) {
	ctx := context.Background()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	fs.SetEnterpriseLockedPrefs(map[string]any{"content_review_enabled": true})
	held, release := make(chan struct{}), make(chan struct{})
	var first, released sync.Once
	letGo := func() { released.Do(func() { close(release) }) }
	t.Cleanup(letGo)
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		if method != "enterprise.prefs.get" {
			return nil, false
		}
		var out any
		boot := false
		first.Do(func() { boot, out = true, fs.Answer(method, form) })
		if !boot {
			return nil, false
		}
		close(held)
		<-release
		return out, true
	})
	a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("boot asked for no enterprise prefs")
	}
	fs.SetEnterpriseLockedPrefs(map[string]any{})
	if err := a.LoadEnterprisePrefs(ctx); err != nil {
		t.Fatal(err)
	}
	if a.ContentReviewEnabled() {
		t.Fatal("control: the later call's answer (content review off) didn't go in")
	}
	letGo() // boot's answer, from before, comes back now
	for dl := time.Now().Add(500 * time.Millisecond); time.Now().Before(dl); time.Sleep(5 * time.Millisecond) {
		if a.ContentReviewEnabled() {
			t.Fatal("boot's enterprise.prefs.get, answered after a call made later, put the org's older prefs back (content review on again)")
		}
	}
}

func TestExperimentReadsExperiments(t *testing.T) {
	t.Run("ForcedExperimentGroupsOverServer", func(t *testing.T) {
		// "Active only" hides dormant channels under filter_dormant_channels
		// (TestActiveOnlyHidesDormantChannels); forcing the group changes the
		// sidebar at once, and clearing it restores the server's.
		a := rulesApp(t, store.Prefs{SidebarBehavior: "hide_inactive_channels"})
		evs, stop := a.Subscribe()
		defer stop()
		rec := json.RawMessage(`{"experiment_id":"1","type":"user","group":"on","trigger":"launch_user","exposure_id":"2","log_exposures":false}`)
		a.setExperimentAssignments(map[string]slack.ExperimentAssignment{
			"filter_dormant_channels": {Group: "on", Raw: rec},
			"improve_mute_pref":       {Group: "on"},
		})
		waitExperimentsEvent(t, evs)
		if got := sectionsByType(a)["channels"]; got != "C1,C3,C5" {
			t.Fatalf("server groups: channels %s", got)
		}

		a.SetExperimentGroups(map[string]*string{"filter_dormant_channels": strp("off")})
		waitExperimentsEvent(t, evs)
		if got := a.Experiment("filter_dormant_channels"); got != "off" {
			t.Errorf("forced group %q", got)
		}
		if got := sectionsByType(a)["channels"]; got != "C1,C3,C5,C2" {
			t.Errorf("forced off: channels %s (the dormant channel should be back)", got)
		}
		// Slack's experiments store keeps the server's record; forcing is a layer over it
		if got := string(a.ExperimentAssignments()["filter_dormant_channels"]); got != string(rec) {
			t.Errorf("server record changed: %s", got)
		}
		if f := a.ForcedExperiments(); len(f) != 1 || f["filter_dormant_channels"] != "off" {
			t.Errorf("forced %v", f)
		}

		// "" reads as not assigned (Slack's null)
		a.SetExperimentGroup("improve_mute_pref", "")
		if got := a.Experiment("improve_mute_pref"); got != "" {
			t.Errorf("unassigned reads %q", got)
		}

		a.ClearExperimentGroup("filter_dormant_channels")
		a.ClearExperimentGroup("improve_mute_pref")
		if got := sectionsByType(a)["channels"]; got != "C1,C3,C5" {
			t.Errorf("cleared: channels %s", got)
		}
		if f := a.ForcedExperiments(); len(f) != 0 {
			t.Errorf("forced after clearing %v", f)
		}

		// forced groups outlive experiments.getByUser answering again
		a.SetExperimentGroup("clack_test_experiment", "treatment")
		a.setExperiments(map[string]string{"filter_dormant_channels": "on"})
		if got := a.Experiment("clack_test_experiment"); got != "treatment" {
			t.Errorf("forced group lost on reload: %q", got)
		}
	})

	t.Run("ForcedExperimentBeforeServerKeepsDefaults", func(t *testing.T) {
		a := rulesApp(t, store.Prefs{})
		a.mu.Lock()
		a.expServer, a.expGroups, a.exp = nil, nil, nil // before experiments.getByUser answers
		a.mu.Unlock()
		a.SetExperimentGroup("reskin_custom_responses", "off")
		if a.Experiment("reskin_custom_responses") != "off" || a.Experiment("filter_dormant_channels") != "on" {
			t.Errorf("forcing before the server answered lost the defaults: %q %q", a.Experiment("reskin_custom_responses"), a.Experiment("filter_dormant_channels"))
		}
		if a.ExperimentAssignments() != nil {
			t.Error("no server records before experiments.getByUser")
		}
	})
}

func TestMpdmCustomNameFollowsExperiments(t *testing.T) {
	a := rulesApp(t, store.Prefs{})
	custom := json.RawMessage(`{"has_custom_mpdm_name":true}`)
	a.S.PutConv(slack.Conversation{ID: "G1", Name: "Design crew", IsMPIM: true, Properties: custom})
	a.S.PutConv(slack.Conversation{ID: "G2", Name: "Partners", IsMPIM: true, IsExtShared: true, Properties: custom})
	a.S.PutConv(slack.Conversation{ID: "G3", Name: "mpdm-ann--bob--cat-1", IsMPIM: true})
	a.setExperiments(map[string]string{"mpdm_naming": "on"})
	if n, ok := a.MpdmCustomName("G1"); !ok || n != "Design crew" {
		t.Errorf("renamed group DM: %q %v", n, ok)
	}
	if _, ok := a.MpdmCustomName("G2"); ok {
		t.Error("a Slack Connect group DM needs sc_mpdm_naming too")
	}
	if _, ok := a.MpdmCustomName("G3"); ok {
		t.Error("a group DM nobody renamed keeps its member list")
	}
	a.SetExperimentGroup("sc_mpdm_naming", "on")
	if n, ok := a.MpdmCustomName("G2"); !ok || n != "Partners" {
		t.Errorf("Slack Connect with sc_mpdm_naming: %q %v", n, ok)
	}
	a.SetExperimentGroup("mpdm_naming", "off") // e.g. an Experiments plugin override
	if _, ok := a.MpdmCustomName("G1"); ok {
		t.Error("mpdm_naming off still names the group DM")
	}
}

func TestExperimentsBehavior(t *testing.T) {
	// TestCachedExperimentsBeforeServer: the disk cache's groups (Slack's
	// persisted experiments store) replace the defaults whole until
	// experiments.getByUser answers; the answer replaces them and is kept for
	// the next start, and a cache read that lands after it changes nothing.
	t.Run("CachedExperimentsBeforeServer", func(t *testing.T) {
		a, f := testApp(t)
		a.S.SetExperimentGroups(map[string]string{"channel_header_with_agents": "off"})
		a.installCachedExperiments()
		if g := a.Experiment("channel_header_with_agents"); g != "off" {
			t.Errorf("cached group %q, want off", g)
		}
		if g := a.Experiment("filter_dormant_channels"); g != "" {
			t.Errorf("a default (%q) read through the cached assignments", g)
		}
		if a.sidebarExperiments().filterDormant {
			t.Error("the sidebar rules kept a default the cache doesn't have")
		}

		f.reply["experiments.getByUser"] = `{"ok":true,"assignments":{"filter_dormant_channels":{"group":"on"}}}`
		as, err := a.C.ExperimentAssignments(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if p := f.last("experiments.getByUser"); p.Get("ssb_platform") != slack.SSBPlatform(runtime.GOOS) || p.Get("ssb_release_channel") != "prod" {
			t.Errorf("experiments.getByUser asked with %v, want Slack desktop's ssb_platform and ssb_release_channel", p)
		}
		a.setExperimentAssignments(as)
		if g := a.Experiment("channel_header_with_agents"); g != "" {
			t.Errorf("the cached group outlived the server's answer: %q", g)
		}
		if got := a.S.CachedExperimentGroups(); len(got) != 1 || got["filter_dormant_channels"] != "on" {
			t.Errorf("groups kept for the next start: %v", got)
		}
		a.S.SetExperimentGroups(map[string]string{"channel_header_with_agents": "on"})
		a.installCachedExperiments()
		if g := a.Experiment("channel_header_with_agents"); g != "" {
			t.Errorf("a cache read after the answer overrode it: %q", g)
		}
	})

	// feature_access_policies_updated before the first read merges into the
	// persisted answer: the policies it leaves out keep their cached values,
	// for this launch and the next.
	t.Run("FeatureEventBeforeFirstReadMerges", func(t *testing.T) {
		a, _ := testApp(t)
		a.S.SetFeatureAccess(map[string]bool{FeatureUserGroupsManage: true, "agent_tasks__write": true})
		a.installCachedFeatures()
		b, _ := json.Marshal(map[string]any{"type": "feature_access_policies_updated",
			"feature_access_policies": map[string]any{"agent_tasks__write": map[string]any{"is_enabled": false}}})
		a.onFeatureAccessUpdated(b)
		_ = slack.Event{}
		if !a.FeatureAccess(FeatureUserGroupsManage) || a.FeatureAccess("agent_tasks__write") {
			t.Errorf("after the event: user_groups__manage %v, agent_tasks__write %v", a.FeatureAccess(FeatureUserGroupsManage), a.FeatureAccess("agent_tasks__write"))
		}
		if c, ok := a.S.CachedFeatureAccess(FeatureUserGroupsManage); !ok || !c {
			t.Errorf("the event dropped user_groups__manage from the persisted answer: %v %v", c, ok)
		}
	})
}

// The featureAccess store is persisted and answers merge into it: a failed
// first features.access.policies.list (offline launch, a 5xx) leaves last
// launch's answer in place, and the read is tried again soon, not in an
// hour.
func TestFeatureAccessFailedFirstReadKeepsCache(t *testing.T) {
	a, f := testApp(t)
	f.reply["features.access.policies.list"] = `{"ok":false,"error":"internal_error"}`
	a.S.SetFeatureAccess(map[string]bool{FeatureUserGroupsManage: true})
	a.installCachedFeatures()
	a.loadFeatures(context.Background())
	on, known := a.FeatureState(FeatureUserGroupsManage)
	if !on || !known {
		t.Errorf("after a failed first read: on %v, known %v; want the cached answer", on, known)
	}
	wait := time.Until(a.featureRetryAt())
	if wait <= 0 || wait > time.Minute {
		t.Errorf("the next read is %v away, want about 30 s", wait)
	}
	if c, ok := a.S.CachedFeatureAccess(FeatureUserGroupsManage); !ok || !c {
		t.Errorf("the failed read changed the persisted answer: %v %v", c, ok)
	}
}
