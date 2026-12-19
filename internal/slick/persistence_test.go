package slick

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFailedSettingsEditDoesNotLeakIntoNextSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	c, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	s := &Slick{dir: dir, cfg: c, plugins: map[string]*plugin{"p": {}}}
	if err := s.store("p", "enabled", true); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if s.store("p", "enabled", false) == nil || s.SetTheme("nord") == nil || s.SetGlobalEnabled(t.Context(), false) == nil || s.SetWorkspaces(t.Context(), "p", []string{}) == nil {
		t.Fatal("expected write failures")
	}
	if !s.cfg.globallyEnabled() || s.cfg.Theme != "" || s.cfg.Plugins["p"]["enabled"] != true || s.cfg.workspaces("p") != nil {
		t.Fatal("failed edits changed active settings")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := s.store("p", "another", true); err != nil {
		t.Fatal(err)
	}
	saved, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Plugins["p"]["enabled"] != true || saved.Plugins["p"]["another"] != true {
		t.Fatalf("saved %v", saved.Plugins)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatalf("temporary settings files left behind: %v (%v)", files, err)
	}
}
