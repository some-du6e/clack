package core

import (
	"context"
	"encoding/json"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/frecency"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

const expFrecencyFU = "autocomplete_frequently_used_emojis_frecency"

func TestFrecency(t *testing.T) {
	// The frecency pref round-trips through fakeslack the way Slack's client
	// keeps it: Frequently Used is computed from users.prefs.get's frecency
	// and emoji_use, a recorded use changes the pref at once, is saved with
	// users.prefs.set (the first at once, later ones once per minute), and
	// the 4 h Frequently Used cache holds until the frecency prefs reload.
	t.Run("Fakeslack", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
		defer a.Shutdown()
		now := time.UnixMilli(1_790_000_000_000)
		a.SetFrecencyClock(func() time.Time { return now })
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := a.Boot(ctx); err != nil {
			t.Fatal(err)
		}

		// fakeslack's frecency: +1 ×6, tada ×4, fire ×2; emoji_use fills two
		want := []string{"+1", "tada", "fire", "smile", "eyes"}
		if got := a.FrequentlyUsedEmoji(); !reflect.DeepEqual(got, want) {
			t.Fatalf("Frequently Used = %v, want %v", got, want)
		}

		// a reaction (no text), then the picker with a query
		a.RecordEmojiFrecency("rocket", "")
		c := a.FrecencyCache()
		if r := c.Item("E1f680"); r == nil || r.Count != 1 || !r.Reduced {
			t.Fatalf("rocket record = %+v", r)
		}
		if c.Item("C0GENERAL") == nil {
			t.Fatal("the channel record was dropped")
		}
		saved := func(sub string) bool {
			v, _ := fs.Pref("frecency")
			s, _ := v.(string)
			return strings.Contains(s, sub)
		}
		deadline := time.Now().Add(10 * time.Second)
		for !saved(`"E1f680"`) && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if !saved(`"E1f680"`) || !saved(`"C0GENERAL":{"id":"C0GENERAL","count":12,"visits":[1762540000000]}`) {
			v, _ := fs.Pref("frecency")
			t.Fatalf("users.prefs.set frecency = %v", v)
		}
		// within the minute: held back until the trailing save
		now = now.Add(10 * time.Second)
		a.RecordEmojiFrecency("tada::skin-tone-3", ":TA")
		time.Sleep(100 * time.Millisecond)
		if saved(`"ta":{"id":"E1f389","count":3`) {
			t.Fatal("second save inside the throttle window")
		}
		if r := a.FrecencyCache().Item("E1f389"); r == nil || r.Count != 5 {
			t.Fatalf("tada locally = %+v", r)
		}
		a.FlushFrecency()
		if !saved(`"ta":{"id":"E1f389","count":3`) {
			v, _ := fs.Pref("frecency")
			t.Fatalf("trailing save = %v", v)
		}

		// Slack keeps the computed list for 4 h
		if got := a.FrequentlyUsedEmoji(); !reflect.DeepEqual(got, want) {
			t.Errorf("cached list changed: %v", got)
		}
		// search_frecency "updated": both prefs reloaded, the cache dropped
		if err := a.LoadFrecencyPrefs(ctx); err != nil {
			t.Fatal(err)
		}
		if got, w := a.FrequentlyUsedEmoji(), []string{"+1", "tada", "fire", "rocket", "smile"}; !reflect.DeepEqual(got, w) {
			t.Errorf("after reload = %v, want %v", got, w)
		}
		// expiry: 4 h later it is computed afresh
		a.RecordEmojiFrecency("rocket", "")
		a.RecordEmojiFrecency("rocket", "")
		now = now.Add(frecency.FrequentTTL + time.Minute)
		if got, w := a.FrequentlyUsedEmoji(), []string{"+1", "tada", "rocket", "fire", "smile"}; !reflect.DeepEqual(got, w) { // rocket ×3 passes fire ×2
			t.Errorf("after expiry = %v, want %v", got, w)
		}
		a.FlushFrecency()
		var m map[string]json.RawMessage
		v, _ := fs.Pref("frecency")
		if json.Unmarshal([]byte(v.(string)), &m) != nil || m["E1f680"] == nil {
			t.Errorf("saved frecency isn't the pref object: %v", v)
		}
	})

	t.Run("EmojiFrecencyIDs", func(t *testing.T) {
		for name, want := range map[string]string{
			"+1": "E1f44d", "thumbsup": "E1f44d", ":tada:": "E1f389", "wave::skin-tone-4": "E1f44b",
			"relaxed": "E263a-fe0f", "partyparrot": "Epartyparrot",
		} {
			if got := EmojiFrecencyID(name); got != want {
				t.Errorf("EmojiFrecencyID(%q) = %q, want %q", name, got, want)
			}
		}
		if EmojiFrecencyName("E1f44d-1f3fc") != "+1" || EmojiFrecencyName("Epartyparrot") != "partyparrot" || EmojiFrecencyName("C1") != "" {
			t.Error("EmojiFrecencyName")
		}
	})

	// TestFrecencyLoadedBeforeSaving: whatever the boot's full users.prefs.get
	// carries (here neither frecency nor emoji_use), Clack asks for them on
	// their own (the loadFrecencyPrefs request: prefs=emoji_use,frecency,
	// reason fetch-frecency-prefs) and Frequently Used is the account's. A use
	// recorded before they arrive is never saved over the account's
	// frecency: it waits, and is replayed over Slack's copy once it's in.
	t.Run("LoadedBeforeSaving", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		release := make(chan struct{})
		explicit := make(chan url.Values, 4)
		fs.SetHook(func(method string, form url.Values) (any, bool) {
			if method != "users.prefs.get" {
				return nil, false
			}
			if form.Get("prefs") == "" { // the full map, without the frecency prefs
				return map[string]any{"ok": true, "prefs": map[string]any{"dark_mode": "light"}}, true
			}
			explicit <- form
			<-release
			return nil, false // fakeslack's own answer: the account's prefs
		})
		defer fs.SetHook(nil)
		a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
		defer a.Shutdown()
		now := time.UnixMilli(1_790_000_000_000) // TestFrecencyFakeslack's clock
		a.SetFrecencyClock(func() time.Time { return now })
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		booted := make(chan error, 1)
		go func() { booted <- a.Boot(ctx) }() // the boot's prefs step waits for the fetch
		var form url.Values
		select {
		case form = <-explicit:
		case <-time.After(10 * time.Second):
			t.Fatal("no users.prefs.get for emoji_use,frecency")
		}
		if form.Get("prefs") != "emoji_use,frecency" || form.Get("reason") != "fetch-frecency-prefs" {
			t.Errorf("the fetch's form %v", form)
		}
		// a use while the fetch is out: shown locally, not saved
		a.RecordEmojiFrecency("rocket", "")
		time.Sleep(300 * time.Millisecond)
		if n := fs.CallCount("users.prefs.set"); n != 0 {
			t.Fatalf("%d users.prefs.set before the account's frecency was read", n)
		}
		close(release)
		if err := <-booted; err != nil {
			t.Fatal(err)
		}
		saved := func() string {
			v, _ := fs.Pref("frecency")
			s, _ := v.(string)
			return s
		}
		deadline := time.Now().Add(10 * time.Second)
		for !strings.Contains(saved(), `"E1f680"`) && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		// the account's records kept, rocket added over them
		if s := saved(); !strings.Contains(s, `"E1f680"`) || !strings.Contains(s, `"C0GENERAL"`) || !strings.Contains(s, `"E1f44d"`) {
			t.Fatalf("saved frecency %s: want the account's records with rocket added", s)
		}
		want := []string{"+1", "tada", "fire", "rocket", "smile"}
		if got := a.FrequentlyUsedEmoji(); !reflect.DeepEqual(got, want) {
			t.Errorf("Frequently Used = %v, want %v (the account's, not the defaults)", got, want)
		}
	})

	// TestFrecencyGrid: on Enterprise Grid a full users.prefs.get has
	// frecency "" (and frecency_jumper ""), and the account's frecency is
	// frecency_ent_jumper, which Slack serves as "frecency" to the named
	// loadFrecencyPrefs request. α.48 took the full map's "" as the account's
	// frecency, so with autocomplete_frequently_used_emojis_frecency on
	// (count order over the frecency's emoji records, emoji_use unused)
	// Frequently Used was Slack's five defaults. Now Frequently Used, the
	// jumper's records and the saves all go through the named pref.
	t.Run("Grid", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		fs.UseGridFrecency()
		var mu sync.Mutex
		var gets, sets []url.Values
		fs.SetHook(func(method string, form url.Values) (any, bool) {
			mu.Lock()
			defer mu.Unlock()
			switch method {
			case "users.prefs.get":
				gets = append(gets, form)
			case "users.prefs.set":
				sets = append(sets, form)
			}
			return nil, false
		})
		defer fs.SetHook(nil)
		a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
		defer a.Shutdown()
		now := time.UnixMilli(1_790_000_000_000)
		var clockMu sync.Mutex
		a.SetFrecencyClock(func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return now })
		advance := func(d time.Duration) { clockMu.Lock(); now = now.Add(d); clockMu.Unlock() }
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := a.Boot(ctx); err != nil {
			t.Fatal(err)
		}

		// boot: the full map, then the named fetch, as Slack's fetchDeferredData
		mu.Lock()
		named := 0
		for _, g := range gets {
			if g.Get("prefs") == "emoji_use,frecency" && g.Get("reason") == "fetch-frecency-prefs" {
				named++
			}
		}
		mu.Unlock()
		if named != 1 {
			t.Fatalf("boot sent %d loadFrecencyPrefs requests, want 1 (gets %v)", named, gets)
		}
		if v, _ := fs.Pref("frecency"); v != "" {
			t.Fatalf("fixture: the plain frecency pref = %v, want \"\"", v)
		}

		// the jumper's store: channel, member and menu-action records
		c := a.FrecencyCache()
		for id, n := range map[string]int{"C0GENERAL": 9, "U0FAKE00001": 4, "MAcopy_link": 3, "E1f680": 5} {
			if r := c.Item(id); r == nil || r.Count != n {
				t.Errorf("FrecencyCache %s = %+v, want count %d", id, r, n)
			}
		}
		if h := c.Hits("gen", now)["C0GENERAL"]; h == nil || !h.Exact {
			t.Errorf(`jumper hit for "gen" = %+v`, h)
		}

		// experiment off: the searcher's order (item count), filled up from
		// emoji_use (smile 10, eyes 9, heart 4 → padded with the defaults)
		a.SetExperimentGroup(expFrecencyFU, "off")
		if got, want := a.FrequentlyUsedEmoji(), []string{"rocket", "+1", "thumbs-up", "smile", "eyes"}; !reflect.DeepEqual(got, want) {
			t.Errorf("Frequently Used (off) = %v, want %v", got, want)
		}
		// experiment on (the account's group): bEcp M, the frecency's own emoji
		// records by count (the toned wave folded), then the defaults to 5
		a.SetExperimentGroup(expFrecencyFU, "on")
		wantOn := []string{"rocket", "+1", "wave", "thumbs-up", "slightly_smiling_face"}
		if got := a.FrequentlyUsedEmoji(); !reflect.DeepEqual(got, wantOn) {
			t.Errorf("Frequently Used (on) = %v, want %v", got, wantOn)
		}

		// a later full users.prefs.get (pref_change) keeps the account's
		// frecency instead of the map's ""
		if _, err := a.RefreshPrefs(ctx); err != nil {
			t.Fatal(err)
		}
		if got := a.FrequentlyUsedEmoji(); !reflect.DeepEqual(got, wantOn) {
			t.Errorf("after a full users.prefs.get: %v, want %v", got, wantOn)
		}

		// a pick: users.prefs.set name=frecency, stored as frecency_ent_jumper
		// with every record kept; M follows the use at once
		a.RecordEmojiFrecency("tada", ":ta")
		entSaved := func(sub string) bool {
			v, _ := fs.Pref("frecency_ent_jumper")
			s, _ := v.(string)
			return strings.Contains(s, sub)
		}
		deadline := time.Now().Add(10 * time.Second)
		for !entSaved(`"E1f389"`) && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		for _, sub := range []string{`"E1f389"`, `"ta":{"id":"E1f389"`, `"MAcopy_link"`, `"U0FAKE00001"`, `"Ethumbs-up"`, `"gen":[`} {
			if !entSaved(sub) {
				v, _ := fs.Pref("frecency_ent_jumper")
				t.Fatalf("frecency_ent_jumper after the save lacks %s: %v", sub, v)
			}
		}
		if v, _ := fs.Pref("frecency"); v != "" {
			t.Errorf("the plain frecency pref was written: %v", v)
		}
		mu.Lock()
		if len(sets) == 0 || sets[0].Get("name") != "frecency" {
			t.Errorf("users.prefs.set forms %v, want name=frecency", sets)
		}
		mu.Unlock()
		if got, want := a.FrequentlyUsedEmoji(), []string{"rocket", "+1", "wave", "tada", "thumbs-up"}; !reflect.DeepEqual(got, want) {
			t.Errorf("Frequently Used after tada (on) = %v, want %v", got, want)
		}

		// the jumper records into the same pref: a channel picked for "gen"
		advance(2 * frecencySaveEvery)
		a.RecordFrecency("C0GENERAL", "gen")
		deadline = time.Now().Add(10 * time.Second)
		for !entSaved(`"C0GENERAL":{"id":"C0GENERAL","count":10`) && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if !entSaved(`"C0GENERAL":{"id":"C0GENERAL","count":10`) {
			v, _ := fs.Pref("frecency_ent_jumper")
			t.Fatalf("jumper record not saved to frecency_ent_jumper: %v", v)
		}
		if v, _ := fs.Pref("frecency"); v != "" {
			t.Errorf("the plain frecency pref was written: %v", v)
		}

		// the named fetch (search_frecency "updated") reads it back
		if err := a.LoadFrecencyPrefs(ctx); err != nil {
			t.Fatal(err)
		}
		if r := a.FrecencyCache().Item("C0GENERAL"); r == nil || r.Count != 10 {
			t.Errorf("C0GENERAL after reload = %+v", r)
		}
	})

	// TestFrecencyFullMapIgnored: the full users.prefs.get's frecency never
	// becomes the account's, on any workspace: before the named fetch answers
	// it is dropped, and Frequently Used isn't cached.
	t.Run("FullMapIgnored", func(t *testing.T) {
		a, _ := testApp(t)
		a.setExperiments(map[string]string{})
		a.installPrefs(map[string]json.RawMessage{"frecency": json.RawMessage(`""`), "emoji_use": json.RawMessage(`"{\"smile\":3}"`)})
		if _, ok := a.Pref("frecency"); ok {
			t.Fatal("the full map's frecency was kept")
		}
		if got, want := a.FrequentlyUsedEmoji(), frecency.UsedEmojiFromPref(map[string]float64{"smile": 3}, a.emojiSet(), frecency.FrequentMax, frecency.FrequentMin); !reflect.DeepEqual(got, want) {
			t.Errorf("Frequently Used = %v, want %v", got, want)
		}
		// the named answer wins over a later full map
		a.mergePrefs(map[string]json.RawMessage{"frecency": json.RawMessage(`"{\"E1f680\":{\"id\":\"E1f680\",\"count\":1,\"visits\":[1]}}"`)})
		a.installPrefs(map[string]json.RawMessage{"frecency": json.RawMessage(`""`)})
		if r := a.FrecencyCache().Item("E1f680"); r == nil {
			t.Error("a full map replaced the named frecency")
		}
	})
}

// search.autocomplete.offlineFeatures' priority features (1Fxd
// AutocompleteFeaturesCache): fetched once in the background on first use,
// empty until the answer lands, then kept (an AutocompleteCache, 28 h).
func TestAutocompleteAffinityFetch(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	var calls atomic.Int32
	fs.SetHook(func(method string, _ url.Values) (any, bool) {
		if method != "search.autocomplete.offlineFeatures" {
			return nil, false
		}
		calls.Add(1)
		return map[string]any{"ok": true,
			"user_affinity":        map[string]any{"U0AFFINITY": 0.75, "U0STRING01": "0.5"},
			"channel_priority_90d": map[string]any{"C0PRIORITY": 2.5},
			"top_users":            map[string]any{}}, true
	})
	a := New(slack.New(fs.Creds()), store.New(""))
	users, chans := a.AutocompleteAffinity()
	if len(users) != 0 || len(chans) != 0 {
		t.Fatalf("before the answer: %v %v", users, chans)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		users, chans = a.AutocompleteAffinity()
		if len(users) > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if users["U0AFFINITY"] != 0.75 || users["U0STRING01"] != 0.5 || chans["C0PRIORITY"] != 2.5 {
		t.Fatalf("features: users %v channels %v", users, chans)
	}
	for i := 0; i < 3; i++ {
		a.AutocompleteAffinity()
	}
	time.Sleep(50 * time.Millisecond)
	if n := calls.Load(); n != 1 {
		t.Fatalf("%d offlineFeatures calls, want 1 (cached)", n)
	}
}
