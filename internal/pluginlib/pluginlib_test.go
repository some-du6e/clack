package pluginlib

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLibraryBehavior(t *testing.T) {
	t.Run("IndexDownloadAndIntegrity", testIndexDownloadAndIntegrity)
	t.Run("IndexRejectsBadNamesAndSchemes", testIndexRejectsBadNamesAndSchemes)
	t.Run("OfflineFallsBackToCache", testOfflineFallsBackToCache)
	t.Run("StateOf", testStateOf)
}

type fakeRelease struct {
	srv     *httptest.Server
	files   map[string][]byte
	hits    atomic.Int32
	cookies atomic.Int32
}

func newFakeRelease(t *testing.T, files map[string][]byte) *fakeRelease {
	f := &fakeRelease{files: files}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			f.cookies.Add(1)
		}
		name := strings.TrimPrefix(r.URL.Path, "/releases/download/plugins/")
		b, ok := f.files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeRelease) indexURL() string { return f.srv.URL + "/releases/download/plugins/index.json" }

func testIndex(t *testing.T, files map[string][]byte, mutate func(*Index)) []byte {
	ix := Index{Schema: 1, Sources: map[string]Source{
		Taut:  {Name: "Taut", Repo: "https://github.com/jeremy46231/taut", Commit: "abc1234def", License: "GPL-3.0"},
		Slick: {Name: "Slick", Repo: "https://github.com/3kh0/slick", Commit: "0123456789", License: "GPL-3.0"},
	}, Plugins: []Entry{
		{System: Taut, ID: "WhoReacted", Name: "Who Reacted", Description: "avatars", CategoryLabel: "Messages",
			Authors: []Author{{Name: "Jeremy"}}, File: File{File: "taut-WhoReacted.js", SHA256: Hash(files["taut-WhoReacted.js"])}},
		{System: Taut, ID: "AccountSwitcher", Name: "Account Switcher", CategoryLabel: "App",
			File: File{File: "taut-AccountSwitcher.js", SHA256: Hash(files["taut-AccountSwitcher.js"])}},
		{System: Slick, ID: "Oneko", Name: "oneko", CategoryLabel: "Fun", Contributors: []string{"Echo"},
			File: File{File: "slick-oneko.js", SHA256: Hash(files["slick-oneko.js"])},
			Main: &File{File: "slick-oneko.main.js", SHA256: Hash(files["slick-oneko.main.js"])}},
	}}
	if mutate != nil {
		mutate(&ix)
	}
	b, err := json.Marshal(ix)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func bundles() map[string][]byte {
	return map[string][]byte{
		"taut-WhoReacted.js":      []byte("(() => { class WhoReacted {}; return WhoReacted })()"),
		"taut-AccountSwitcher.js": []byte("(() => { class AccountSwitcher {}; return AccountSwitcher })()"),
		"slick-oneko.js":          []byte("// slick-plugin {}\n"),
		"slick-oneko.main.js":     []byte("// slick-main {}\n"),
	}
}

func testIndexDownloadAndIntegrity(t *testing.T) {
	files := bundles()
	files["index.json"] = testIndex(t, files, nil)
	rel := newFakeRelease(t, files)
	dir := t.TempDir()
	l := New(Options{IndexURL: rel.indexURL(), CacheDir: dir})
	if l.Cached() != nil {
		t.Fatal("an index before any fetch")
	}
	ctx := context.Background()
	ix, err := l.Index(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	taut := ix.For(Taut)
	if len(taut) != 2 || taut[0].ID != "AccountSwitcher" || taut[1].ID != "WhoReacted" {
		t.Fatalf("taut entries by category, name: %+v", taut)
	}
	sl := ix.For(Slick)
	if len(sl) != 1 || sl[0].Credit()[0] != "Echo" || taut[1].Credit()[0] != "Jeremy" {
		t.Fatalf("slick entries / credit: %+v", sl)
	}
	code, main, err := l.Download(ctx, sl[0])
	if err != nil || string(code) != string(files["slick-oneko.js"]) || string(main) != string(files["slick-oneko.main.js"]) {
		t.Fatalf("download: %v %q %q", err, code, main)
	}
	if rel.cookies.Load() != 0 {
		t.Error("the library sent cookies or credentials")
	}

	// a fresh index is reused without a request; the cache survives a restart
	before := rel.hits.Load()
	if _, err := l.Index(ctx, false); err != nil || rel.hits.Load() != before {
		t.Errorf("fresh index re-fetched (%v)", err)
	}
	l2 := New(Options{IndexURL: rel.indexURL(), CacheDir: dir})
	if c := l2.Cached(); c == nil || len(c.Plugins) != 3 {
		t.Errorf("cached index after restart: %+v", c)
	}

	// a tampered bundle fails its sha256 check
	files["taut-WhoReacted.js"] = []byte("evil")
	if _, _, err := l.Download(ctx, taut[1]); err == nil || !strings.Contains(err.Error(), "integrity") {
		t.Errorf("tampered bundle: %v", err)
	}
}

func testIndexRejectsBadNamesAndSchemes(t *testing.T) {
	files := bundles()
	files["index.json"] = testIndex(t, files, func(ix *Index) { ix.Plugins[0].File.File = "../creds.json" })
	rel := newFakeRelease(t, files)
	if _, err := New(Options{IndexURL: rel.indexURL()}).Index(context.Background(), true); err == nil {
		t.Error("an index naming ../creds.json was accepted")
	}
	if _, err := New(Options{IndexURL: "http://example.com/index.json"}).Index(context.Background(), true); err == nil || !strings.Contains(err.Error(), "https") {
		t.Errorf("plain http to a remote host: %v", err)
	}
	files["index.json"] = testIndex(t, files, func(ix *Index) { ix.Schema = 2 })
	if _, err := New(Options{IndexURL: rel.indexURL()}).Index(context.Background(), true); err == nil {
		t.Error("an unknown schema was accepted")
	}
}

func testOfflineFallsBackToCache(t *testing.T) {
	files := bundles()
	files["index.json"] = testIndex(t, files, nil)
	rel := newFakeRelease(t, files)
	dir := t.TempDir()
	if _, err := New(Options{IndexURL: rel.indexURL(), CacheDir: dir}).Index(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	rel.srv.Close()
	l := New(Options{IndexURL: rel.indexURL(), CacheDir: dir, MaxAge: time.Nanosecond})
	ix, err := l.Index(context.Background(), false)
	if err != nil || len(ix.Plugins) != 3 {
		t.Errorf("offline: %v %v", ix, err)
	}
}

func testStateOf(t *testing.T) {
	e := Entry{File: File{SHA256: "AA"}, Main: &File{SHA256: "bb"}}
	for _, c := range []struct {
		code, main string
		want       State
	}{{"", "", NotInstalled}, {"aa", "bb", Installed}, {"aa", "", UpdateAvailable}, {"cc", "bb", UpdateAvailable}} {
		if got := StateOf(e, c.code, c.main); got != c.want {
			t.Errorf("StateOf(%q,%q) = %v, want %v", c.code, c.main, got, c.want)
		}
	}
	if StateOf(Entry{File: File{SHA256: "aa"}}, "aa", "") != Installed {
		t.Error("taut entry without main")
	}
}

// Refresh, the Library's self-refresh (Preferences' Plugins pane, the
// window's focus, the hourly check), sends one request at a time, only
// for a copy past maxAge unless forced, and after a failure holds back
// unforced ones: a minute, doubling with each failure in a row up to an
// hour, cleared by a success. A copy on disk is as old as its file. A
// maxAge of 0 makes any copy stale whatever the clock's resolution
// (Windows' monotonic clock moves in timer ticks).
func TestRefreshOneAtATimeWithBackoff(t *testing.T) {
	files := bundles()
	index := testIndex(t, files, nil)
	var hits atomic.Int32
	var failing, holding atomic.Bool
	gate := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if holding.Load() {
			<-gate
		}
		if failing.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write(index)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	l := New(Options{IndexURL: srv.URL + "/index.json", CacheDir: dir})
	answers := make(chan error, 16)
	done := func(_ *Index, err error) { answers <- err }
	answer := func() error {
		t.Helper()
		select {
		case err := <-answers:
			return err
		case <-time.After(30 * time.Second):
			t.Fatal("no answer")
			return nil
		}
	}

	// no copy: a request, and only one while it's out, forced or not
	holding.Store(true)
	if !l.Refresh(time.Hour, false, done) || !l.Refreshing() {
		t.Fatal("no copy, and no request")
	}
	if l.Refresh(time.Hour, false, done) || l.Refresh(time.Hour, true, done) {
		t.Fatal("a second request went out while one was out")
	}
	close(gate)
	if err := answer(); err != nil {
		t.Fatal(err)
	}
	holding.Store(false)
	if l.Refreshing() || hits.Load() != 1 || l.Cached() == nil {
		t.Fatalf("after the answer: refreshing %v, %d requests, index %v", l.Refreshing(), hits.Load(), l.Cached())
	}

	// fresh: nothing goes out unless forced; past maxAge it does
	if l.Refresh(time.Hour, false, done) || hits.Load() != 1 {
		t.Fatal("a fresh copy was fetched again")
	}
	if !l.Refresh(0, false, done) || answer() != nil || hits.Load() != 2 {
		t.Fatal("a copy past maxAge wasn't fetched again")
	}

	// a failure keeps the copy and holds unforced requests back a minute
	failing.Store(true)
	kept := l.Cached()
	if !l.Refresh(0, false, done) || answer() == nil {
		t.Fatal("a failing release answered")
	}
	if l.Cached() != kept || l.backoff != time.Minute || time.Until(l.retryAt) < 50*time.Second {
		t.Fatalf("after a failure: index kept %v, backoff %v, retry in %v", l.Cached() == kept, l.backoff, time.Until(l.retryAt))
	}
	if l.Refresh(0, false, done) || hits.Load() != 3 {
		t.Fatal("an unforced request went out during the backoff")
	}
	// a forced one isn't held back; each failure in a row doubles the
	// wait, to an hour at most
	want := []time.Duration{2, 4, 8, 16, 32, 60, 60}
	for _, m := range want {
		if !l.Refresh(0, true, done) || answer() == nil {
			t.Fatal("a forced request was held back, or a failing release answered")
		}
		if l.backoff != m*time.Minute {
			t.Fatalf("backoff %v, want %v", l.backoff, m*time.Minute)
		}
	}
	// a success clears it
	failing.Store(false)
	if !l.Refresh(0, true, done) || answer() != nil || l.backoff != 0 || !l.retryAt.IsZero() {
		t.Fatalf("after a success: backoff %v, retry at %v", l.backoff, l.retryAt)
	}
	if !l.Refresh(0, false, done) || answer() != nil {
		t.Fatal("an unforced request was still held back after a success")
	}

	// a copy on disk is as old as its file: a new Library (Clack's next
	// start) fetches it again only once that's past maxAge
	p := filepath.Join(dir, "index.json")
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	l2 := New(Options{IndexURL: srv.URL + "/index.json", CacheDir: dir})
	if got := l2.Fetched(); got.Sub(old).Abs() > time.Second {
		t.Errorf("the copy on disk was fetched %v, its file is from %v", got, old)
	}
	n := hits.Load()
	if !l2.Refresh(time.Hour, false, done) || answer() != nil || hits.Load() != n+1 {
		t.Fatal("a copy two hours old wasn't fetched again")
	}
	l3 := New(Options{IndexURL: srv.URL + "/index.json", CacheDir: dir})
	if l3.Refresh(time.Hour, false, done) || hits.Load() != n+1 {
		t.Fatal("a copy just written was fetched again")
	}
}
