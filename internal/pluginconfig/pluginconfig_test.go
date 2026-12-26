package pluginconfig

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func put(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// forget is a new process: the next Open reads the disk afresh.
func forget(f Files) {
	openMu.Lock()
	delete(opened, f.Config)
	openMu.Unlock()
}

func set(k, v string) func(Block) { return func(b Block) { b[k] = json.RawMessage(v) } }

// Both systems' old files move into one plugins.json: sorted, "enabled"
// first, Slick's own keys left where they were, and an off Slick becoming
// every one of its plugins off, the installed ones its file didn't list too.
func TestMigrate(t *testing.T) {
	dir := t.TempDir()
	f := Home(dir)
	put(t, f.TautConfig, `{"plugins":{"Zed":{"speed":3,"enabled":true},"Alpha":{"note":"a<b"}}}`)
	put(t, f.SlickSettings, `{"enabled":false,"theme":"nord","importedThemes":{"imported:x":{}},"pluginWorkspaces":{"Beta":["T0TEST"]},"later":1,"plugins":{"Beta":{"enabled":true,"color":"red"}}}`)
	put(t, filepath.Join(f.SlickPlugins, "Unlisted.js"), "")
	put(t, filepath.Join(f.SlickPlugins, "Unlisted.main.js"), "")
	s := OpenFor(Slick, filepath.Join(dir, "slick"))
	const want = `{
  "plugins": {
    "slick/Beta": {
      "enabled": false,
      "color": "red"
    },
    "slick/Unlisted": {
      "enabled": false
    },
    "taut/Alpha": {
      "note": "a<b"
    },
    "taut/Zed": {
      "enabled": true,
      "speed": 3
    }
  }
}
`
	if got := read(t, f.Config); got != want || s.Text() != want {
		t.Fatalf("plugins.json:\n%s\nwant\n%s", got, want)
	}
	if exists(f.TautConfig) || !exists(f.TautConfig+migratedSuffix) {
		t.Error("config.json wasn't set aside as its copy")
	}
	var left map[string]json.RawMessage
	if err := json.Unmarshal([]byte(read(t, f.SlickSettings)), &left); err != nil {
		t.Fatal(err)
	}
	if len(left) != 4 || left["plugins"] != nil || left["enabled"] != nil || string(left["theme"]) != `"nord"` || left["pluginWorkspaces"] == nil || left["importedThemes"] == nil || left["later"] == nil {
		t.Errorf("settings.json after: %v", left)
	}
	// one Store for both systems, and a second start moves nothing
	if OpenFor(Taut, filepath.Join(dir, "taut")) != s {
		t.Error("Taut and Slick have a Store each")
	}
	if err := s.Edit(Slick, "Beta", set("enabled", "true")); err != nil {
		t.Fatal(err)
	}
	forget(f)
	if s = Open(f); string(s.Block(Slick, "Beta")["enabled"]) != "true" {
		t.Error("the next start turned a plugin off again")
	}
	// a settings.json dropped in later has the last word on its plugins only
	put(t, f.SlickSettings, `{"theme":"nord","plugins":{"Beta":{"enabled":true,"color":"blue"}}}`)
	forget(f)
	s = Open(f)
	if string(s.Block(Slick, "Beta")["color"]) != `"blue"` || string(s.Block(Taut, "Zed")["speed"]) != "3" {
		t.Errorf("after a dropped-in settings.json: %s", s.Text())
	}
	// removing a plugin leaves no copy of its settings
	if err := s.Remove(Slick, "Beta"); err != nil {
		t.Fatal(err)
	}
	if exists(f.SlickSettings+migratedSuffix) || s.Block(Slick, "Beta") != nil {
		t.Error("a removed plugin's settings are still on disk")
	}
}

// An old file that can't be read stays as it is, says why, and moves once
// it's fixed. One that moved but couldn't be cleaned up isn't moved twice.
func TestMigrateBrokenAndHalfDone(t *testing.T) {
	f := Home(t.TempDir())
	put(t, f.TautConfig, `{"plugins": `)
	put(t, f.SlickSettings, `{"plugins":{"Beta":{"enabled":true}}}`)
	s := Open(f)
	if s.LegacyErr(Taut) == nil || s.Moved(Taut) || !s.Moved(Slick) || read(t, f.TautConfig) != `{"plugins": ` {
		t.Fatalf("a broken config.json: error %v", s.LegacyErr(Taut))
	}
	if s.Block(Slick, "Beta") == nil {
		t.Error("Taut's broken file held back Slick's")
	}
	put(t, f.TautConfig, `{"plugins":{"Zed":{"enabled":true}}}`)
	if s = Open(f); s.LegacyErr(Taut) != nil || s.Block(Taut, "Zed") == nil {
		t.Errorf("fixed, it still didn't move: %v", s.LegacyErr(Taut))
	}
	// the copy was made, the old file stayed, and the plugin changed since
	put(t, f.TautConfig, read(t, f.TautConfig+migratedSuffix))
	if err := s.Edit(Taut, "Zed", set("enabled", "false")); err != nil {
		t.Fatal(err)
	}
	if s = Open(f); string(s.Block(Taut, "Zed")["enabled"]) != "false" || exists(f.TautConfig) {
		t.Error("a file that had moved already was moved again")
	}
	// plugins.json there first: without a copy the old file only fills in
	g := Home(t.TempDir())
	put(t, g.Config, `{"plugins":{"taut/Zed":{"enabled":false}}}`)
	put(t, g.TautConfig, `{"plugins":{"Zed":{"enabled":true},"New":{"enabled":true}}}`)
	if s = Open(g); string(s.Block(Taut, "Zed")["enabled"]) != "false" || s.Block(Taut, "New") == nil {
		t.Errorf("merged into an existing plugins.json: %s", s.Text())
	}
}

// Migrated entries that can't be written stay in the old file.
func TestMigrateUnwritable(t *testing.T) {
	f := Home(t.TempDir())
	const old = `{"plugins":{"Beta":{"enabled":true}}}`
	put(t, f.SlickSettings, old)
	if err := os.MkdirAll(filepath.Join(f.Config, "in the way"), 0o700); err != nil {
		t.Fatal(err)
	}
	s := Open(f)
	if s.Err() == nil || read(t, f.SlickSettings) != old {
		t.Fatalf("error %v, settings.json %s", s.Err(), read(t, f.SlickSettings))
	}
	if err := os.RemoveAll(f.Config); err != nil {
		t.Fatal(err)
	}
	if s = Open(f); s.Err() != nil || s.Block(Slick, "Beta") == nil {
		t.Errorf("once it can be written: %v, %s", s.Err(), s.Text())
	}
}

// The JSON editor's save refuses what it would have to drop, and changes
// nothing when it does.
func TestReplaceRefuses(t *testing.T) {
	f := Home(t.TempDir())
	put(t, f.Config, `{"plugins":{"taut/Gone":{"enabled":false},"taut/Zed":{"enabled":true}},"keep":1}`)
	s := Open(f)
	installed := map[string]bool{"taut/Zed": true, "slick/Beta": true, "other/Odd": true}
	before := s.Text()
	for text, want := range map[string]string{
		`{"plugins": `:                             "unexpected end",
		`[]`:                                       "expected a JSON object",
		`null`:                                     "expected a JSON object",
		`{}`:                                       `expected a "plugins" object`,
		``:                                         `expected a "plugins" object`,
		`{"plugins":[]}`:                           `expected a "plugins" object`,
		`{"plugins":{"Zed":{}}}`:                   `plugin key "Zed" must include a platform prefix (e.g. taut/Zed)`,
		`{"plugins":{"taut/Zed":true}}`:            `plugin "taut/Zed" must be an object`,
		`{"plugins":{"taut/Typo":{}}}`:             `unknown plugin "taut/Typo"`,
		`{"plugins":{"other/Odd":{}}}`:             `unknown plugin "other/Odd"`,
		`{"plugins":{"taut/Zed":{"enabled":"y"}}}`: `"enabled" must be true or false`,
		`{"plugins":{"taut/Zed":{},"taut/Zed":{}}}`: "listed twice",
	} {
		if err := s.Replace(text, installed); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", text, err, want)
		}
	}
	if s.Text() != before || read(t, f.Config) != before {
		t.Fatalf("a refused save changed the file: %s", s.Text())
	}
	// an uninstalled plugin that was in the file may stay
	if err := s.Replace(`{"keep":1,"plugins":{"taut/Gone":{"enabled":true},"slick/Beta":{"enabled":true}}}`, installed); err != nil {
		t.Fatal(err)
	}
	if s.Block(Taut, "Zed") != nil || s.Block(Slick, "Beta") == nil || !strings.Contains(s.Text(), `"keep": 1`) {
		t.Errorf("saved %s", s.Text())
	}
	// and it's how a broken file gets fixed, which edits alone can't
	put(t, f.Config, `{"plugins": oops`)
	if s.Refresh() == nil || s.Edit(Taut, "Zed", set("enabled", "true")) == nil || read(t, f.Config) != `{"plugins": oops` {
		t.Fatal("an edit wrote over a broken file")
	}
	if s.Block(Slick, "Beta") == nil {
		t.Error("a broken file lost the settings in use")
	}
	if err := s.Replace(`{"plugins":{"taut/Zed":{"enabled":true}}}`, installed); err != nil || s.Err() != nil {
		t.Errorf("fixing it in the editor: %v, %v", err, s.Err())
	}
}

// Edits from both systems and the disk at once: none is lost (run with
// -race in CI).
func TestConcurrentEdits(t *testing.T) {
	f := Home(t.TempDir())
	s := Open(f)
	var wg sync.WaitGroup
	for i := range 20 {
		for _, system := range []string{Taut, Slick} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := Open(f).Edit(system, fmt.Sprint("P", i), set("enabled", "true")); err != nil {
					t.Error(err)
				}
				_, _ = s.Text(), s.Blocks(system)
			}()
		}
	}
	wg.Wait()
	forget(f)
	if s = Open(f); len(s.Blocks(Taut)) != 20 || len(s.Blocks(Slick)) != 20 {
		t.Fatalf("%d Taut and %d Slick blocks, want 20 each", len(s.Blocks(Taut)), len(s.Blocks(Slick)))
	}
	// an edit on disk since is kept by the next one here
	put(t, f.Config, `{"plugins":{"taut/Hand":{"enabled":true}}}`)
	if err := s.Edit(Slick, "Beta", set("enabled", "true")); err != nil {
		t.Fatal(err)
	}
	if s.Block(Taut, "Hand") == nil || s.Block(Slick, "Beta") == nil || s.Block(Taut, "P1") != nil {
		t.Errorf("after a hand edit: %s", s.Text())
	}
}

// Every watcher hears of a change made here or on disk, once, and none
// after it stops.
func TestWatch(t *testing.T) {
	f := Home(t.TempDir())
	s := Open(f)
	a, b := make(chan struct{}, 9), make(chan struct{}, 9)
	stopA, stopB := s.Watch(func() { a <- struct{}{} }), s.Watch(func() { b <- struct{}{} })
	defer stopB()
	s.tell()
	if len(a)+len(b) != 0 {
		t.Fatal("told of nothing")
	}
	put(t, f.Config, `{"plugins":{"taut/Hand":{"enabled":true}}}`)
	for _, c := range []chan struct{}{a, b} {
		select {
		case <-c:
		case <-time.After(20 * time.Second):
			t.Fatal("a watcher didn't hear of an edit on disk")
		}
	}
	stopA()
	stopA() // twice is fine
	if err := s.Edit(Slick, "Beta", set("enabled", "true")); err != nil {
		t.Fatal(err)
	}
	s.tell()
	select {
	case <-b:
	case <-time.After(20 * time.Second):
		t.Fatal("the other watcher stopped too")
	}
	if len(a) != 0 {
		t.Error("a stopped watcher was told")
	}
}
