package pluginconf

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

func write(t *testing.T, path, s string) {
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

func opened(t *testing.T, path string) *Store {
	t.Helper()
	s := Open(path)
	t.Cleanup(s.Close)
	return s
}

func set(k, v string) func(Block) { return func(b Block) { b[k] = json.RawMessage(v) } }

func TestPathFor(t *testing.T) {
	for dir, want := range map[string]string{
		filepath.Join("home", "taut"):  filepath.Join("home", "plugins.json"),
		filepath.Join("home", "slick"): filepath.Join("home", "plugins.json"),
		filepath.Join("home", "001"):   filepath.Join("home", "001", "plugins.json"),
	} {
		if got := PathFor(dir); got != want {
			t.Errorf("PathFor(%q) = %q, want %q", dir, got, want)
		}
	}
}

// The file's format: prefixed keys, sorted, indented, one trailing
// newline, unknown top-level keys kept.
func TestFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	write(t, path, `{"note":"kept","plugins":{}}`)
	s := opened(t, path)
	for _, e := range []struct{ sys, id, k, v string }{
		{Taut, "Zed", "enabled", "true"}, {Slick, "Example", "label", `"<b>"`}, {Slick, "Example", "enabled", "false"},
	} {
		if err := s.Edit(e.sys, e.id, set(e.k, e.v)); err != nil {
			t.Fatal(err)
		}
	}
	const want = `{
  "note": "kept",
  "plugins": {
    "slick/Example": {
      "enabled": false,
      "label": "<b>"
    },
    "taut/Zed": {
      "enabled": true
    }
  }
}
`
	if got := read(t, path); got != want || s.Text() != want {
		t.Errorf("file\n%s\nwant\n%s", got, want)
	}
	// a plugin's settings, emptied, go from the file
	if err := s.Remove(Slick, "Example"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); strings.Contains(got, "Example") || !strings.Contains(got, "taut/Zed") {
		t.Errorf("after Remove:\n%s", got)
	}
}

// An edit that couldn't be written changes nothing, and works again later.
func TestFailedEditCanBeRetried(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", FileName)
	s := opened(t, path)
	if err := s.Edit(Taut, "p", set("enabled", "true")); err != nil {
		t.Fatal(err)
	}
	kept := read(t, path)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil { // a folder is in its place
		t.Fatal(err)
	}
	if s.Edit(Taut, "p", set("enabled", "false")) == nil || s.Remove(Taut, "p") == nil {
		t.Fatal("expected write failures")
	}
	if got := string(s.Block(Taut, "p")["enabled"]); got != "true" {
		t.Fatalf("a failed edit changed the value to %q", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	write(t, path, kept)
	if err := s.Edit(Taut, "p", set("enabled", "false")); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); !strings.Contains(got, `"enabled": false`) {
		t.Fatalf("the retry saved\n%s", got)
	}
}

// Everyone in the process has one Store, so two systems' edits at once
// all land.
func TestSharedConcurrentEdits(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	a, b := opened(t, path), opened(t, path)
	if a != b {
		t.Fatal("two stores for one file")
	}
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(2)
		go func() { defer wg.Done(); _ = a.Edit(Taut, fmt.Sprint("p", i), set("enabled", "true")) }()
		go func() { defer wg.Done(); _ = b.Edit(Slick, fmt.Sprint("p", i), set("enabled", "false")) }()
	}
	wg.Wait()
	_, plugins, err := parse([]byte(read(t, path)))
	if err != nil || len(plugins) != 40 {
		t.Fatalf("%d of 40 plugins saved (%v)", len(plugins), err)
	}
}

// A change on disk is read before an edit is written, and reaches the
// watchers; the store's own edits don't.
func TestOutsideEdits(t *testing.T) {
	old := pollEvery
	pollEvery = 5 * time.Millisecond
	t.Cleanup(func() { pollEvery = old })
	path := filepath.Join(t.TempDir(), FileName)
	s := opened(t, path)
	stop, told := make(chan struct{}), make(chan string, 8)
	s.Watch(stop, func() { told <- string(s.Block(Slick, "Other")["enabled"]) })
	if err := s.Edit(Taut, "Mine", set("enabled", "true")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-told:
		t.Fatal("told about the store's own edit")
	case <-time.After(50 * time.Millisecond):
	}
	write(t, path, `{"plugins":{"taut/Mine":{"enabled":true},"slick/Other":{"enabled":true}}}`)
	if err := s.Edit(Taut, "Mine", set("size", "3")); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); !strings.Contains(got, "slick/Other") || !strings.Contains(got, `"size": 3`) {
		t.Errorf("an edit lost what was on disk:\n%s", got)
	}
	select {
	case v := <-told:
		if v != "true" {
			t.Errorf("the watcher saw %q", v)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the watcher wasn't told")
	}

	// a file that isn't JSON keeps the last good settings and is left alone
	write(t, path, `{"plugins": {`)
	if s.Edit(Taut, "Mine", set("size", "4")) == nil || s.Err() == nil {
		t.Error("an edit went over a broken file")
	}
	if got := read(t, path); got != `{"plugins": {` {
		t.Errorf("the broken file became\n%s", got)
	}
	if string(s.Block(Slick, "Other")["enabled"]) != "true" {
		t.Error("a broken file dropped the settings in use")
	}
	if s.Text() != `{"plugins": {` {
		t.Errorf("the editor would show %q", s.Text())
	}
	close(stop)
}

// A program that saves in place leaves the file empty for a moment. Read
// then, it isn't "no settings": an edit would save itself alone over every
// other plugin's, and the plugins would fall back to their defaults.
func TestEmptiedFileKeepsSettings(t *testing.T) {
	old := pollEvery
	pollEvery = 5 * time.Millisecond
	t.Cleanup(func() { pollEvery = old })
	path := filepath.Join(t.TempDir(), FileName)
	s := opened(t, path)
	const both = `{"plugins":{"taut/One":{"enabled":true},"slick/Two":{"enabled":true}}}`
	write(t, path, both)
	if err := s.Refresh(); err != nil {
		t.Fatal(err)
	}
	stop, told := make(chan struct{}), make(chan string, 64)
	defer close(stop)
	s.Watch(stop, func() { told <- string(s.Block(Slick, "Two")["enabled"]) })
	select { // the write above
	case <-told:
	case <-time.After(10 * time.Second):
		t.Fatal("the watcher wasn't told of the first settings")
	}

	write(t, path, "")
	if s.Edit(Taut, "One", set("size", "3")) == nil || s.Err() == nil {
		t.Error("an edit was written over an emptied file")
	}
	if got := read(t, path); got != "" {
		t.Errorf("the emptied file became\n%s", got)
	}
	if got := string(s.Block(Slick, "Two")["enabled"]); got != "true" {
		t.Errorf("the emptied file changed a setting in use to %q", got)
	}
	select {
	case v := <-told:
		t.Errorf("the watcher was told of an emptied file, and saw %q", v)
	case <-time.After(50 * time.Millisecond):
	}

	// the rest of the save arrives
	write(t, path, both)
	if err := s.Edit(Taut, "One", set("size", "3")); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); !strings.Contains(got, "slick/Two") || !strings.Contains(got, `"size": 3`) {
		t.Errorf("the edit after it saved\n%s", got)
	}

	// left empty, Preferences' editor writes the settings back
	text := s.Text()
	write(t, path, "")
	if err := s.Replace([]byte(text), func(string, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); got != text {
		t.Errorf("the editor's Save left\n%s", got)
	}
}

// Replace is Preferences' editor: all of it is good, or nothing is saved.
func TestReplace(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	s := opened(t, path)
	if err := s.Edit(Taut, "Gone", set("enabled", "true")); err != nil { // no longer installed
		t.Fatal(err)
	}
	before := read(t, path)
	known := func(system, id string) bool { return Key(system, id) == "taut/One" || Key(system, id) == "slick/Two" }
	for text, want := range map[string]string{
		``:                                       "expected a JSON object",
		`[]`:                                     "expected a JSON object",
		`null`:                                   "expected a JSON object",
		`{}`:                                     `expected a "plugins" object`,
		`{"plugins":[]}`:                         `expected a "plugins" object`,
		`{"plugins":{"One":{}}}`:                 `plugin key "One" must include a platform prefix (e.g. taut/One)`,
		`{"plugins":{"other/One":{}}}`:           `must include a platform prefix`,
		`{"plugins":{"taut/Two":{}}}`:            `unknown plugin "taut/Two"`,
		`{"plugins":{"taut/One":true}}`:          `plugin "taut/One" must be an object`,
		`{"plugins":{"taut/One":{"enabled":1}}}`: `"enabled" must be true or false`,
		`{"plugins":{"taut/One":{}`:              "unexpected end",
	} {
		if err := s.Replace([]byte(text), known); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Replace(%s): %v, want %q", text, err, want)
		}
	}
	if got := read(t, path); got != before {
		t.Fatalf("a refused save wrote\n%s", got)
	}
	if err := s.Replace([]byte(`{"plugins":{"taut/One":{"enabled":true},"slick/Two":{"enabled":false},"taut/Gone":{"enabled":true}}}`), known); err != nil {
		t.Fatal(err)
	}
	if string(s.Block(Slick, "Two")["enabled"]) != "false" || string(s.Block(Taut, "One")["enabled"]) != "true" {
		t.Errorf("saved %s", s.Text())
	}
	// it mends a broken file, which nothing else writes
	write(t, path, "{")
	if err := s.Replace([]byte(`{"plugins":{"taut/One":{}}}`), known); err != nil || s.Err() != nil {
		t.Errorf("mending: %v, %v", err, s.Err())
	}
}

func TestMigrate(t *testing.T) {
	home := t.TempDir()
	taut, slick := filepath.Join(home, "taut", "config.json"), filepath.Join(home, "slick", "settings.json")
	write(t, taut, `{"plugins":{"One":{"enabled":true,"size":4}},"other":1}`)
	write(t, slick, `{"theme":"nord","importedThemes":{"imported:x":{"name":"x"}},"pluginWorkspaces":{"Two":["T0SAMPLE01"]},"plugins":{"Two":{"enabled":true}}}`)
	if err := Migrate(home); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, FileName)
	s := opened(t, path)
	if string(s.Block(Taut, "One")["size"]) != "4" || string(s.Block(Slick, "Two")["enabled"]) != "true" {
		t.Errorf("moved %s", s.Text())
	}
	if got := read(t, taut); strings.Contains(got, "plugins") || !strings.Contains(got, `"other": 1`) {
		t.Errorf("taut/config.json is left with %s", got)
	}
	var left map[string]json.RawMessage
	if err := json.Unmarshal([]byte(read(t, slick)), &left); err != nil || len(left) != 3 || left["theme"] == nil || left["importedThemes"] == nil || left["pluginWorkspaces"] == nil {
		t.Errorf("slick/settings.json is left with %v (%v)", left, err)
	}
	// again: nothing to do, and later edits stay
	if err := s.Edit(Slick, "Two", set("enabled", "false")); err != nil {
		t.Fatal(err)
	}
	now := read(t, path)
	if err := Migrate(home); err != nil || read(t, path) != now {
		t.Errorf("a second run (%v) wrote\n%s", err, read(t, path))
	}
	// nowhere to migrate from, nothing written
	empty := t.TempDir()
	if err := Migrate(empty); err != nil {
		t.Fatal(err)
	}
	if es, _ := os.ReadDir(empty); len(es) != 0 {
		t.Errorf("a fresh config folder got %v", es)
	}
}

// "Run Slick plugins" off becomes each Slick plugin off, one with no
// settings of its own included; the flag goes.
func TestMigrateSlickOff(t *testing.T) {
	home := t.TempDir()
	settings := filepath.Join(home, "slick", "settings.json")
	write(t, settings, `{"enabled":false,"plugins":{"On":{"enabled":true,"size":2},"Off":{"enabled":false}}}`)
	write(t, filepath.Join(home, "slick", "plugins", "ByDefault.js"), "x")
	write(t, filepath.Join(home, "slick", "plugins", "ByDefault.main.js"), "x")
	write(t, filepath.Join(home, "taut", "config.json"), `{"plugins":{"Taut":{"enabled":true}}}`)
	if err := Migrate(home); err != nil {
		t.Fatal(err)
	}
	s := opened(t, filepath.Join(home, FileName))
	if n := len(s.Blocks(Slick)); n != 3 {
		t.Errorf("%d Slick plugins moved: %s", n, s.Text())
	}
	for id, b := range s.Blocks(Slick) {
		if string(b["enabled"]) != "false" {
			t.Errorf("%s is still on", id)
		}
	}
	if string(s.Block(Slick, "On")["size"]) != "2" || string(s.Block(Taut, "Taut")["enabled"]) != "true" {
		t.Errorf("moved %s", s.Text())
	}
	if _, err := os.Stat(settings); !os.IsNotExist(err) {
		t.Errorf("settings.json is left with %s", read(t, settings))
	}
}

// An old file that can't be read is left as it is, and stops nothing else.
func TestMigrateBrokenFile(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "taut", "config.json"), `{"plugins":`)
	write(t, filepath.Join(home, "slick", "settings.json"), `{"plugins":{"Two":{"enabled":true}}}`)
	if err := Migrate(home); err == nil || !strings.Contains(err.Error(), "taut/config.json") {
		t.Errorf("error %v", err)
	}
	if got := read(t, filepath.Join(home, "taut", "config.json")); got != `{"plugins":` {
		t.Errorf("the broken file became %q", got)
	}
	if s := opened(t, filepath.Join(home, FileName)); string(s.Block(Slick, "Two")["enabled"]) != "true" {
		t.Errorf("Slick's weren't moved: %s", s.Text())
	}
}
