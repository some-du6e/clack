package pluginconf

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
)

// Migrate moves the plugin settings under home (Clack's config folder)
// from the files Taut and Slick each kept into plugins.json. cmd/clack
// runs it before slick.StartupSwitches reads which plugins are on; Taut
// and Slick run their own half again as they start. Once moved there is
// nothing left to do.
func Migrate(home string) error {
	s := Open(filepath.Join(home, FileName))
	defer s.Close()
	return errors.Join(s.MigrateTaut(filepath.Join(home, Taut)), s.MigrateSlick(filepath.Join(home, Slick)))
}

// MigrateTaut moves dir/config.json's plugins into the store.
func (s *Store) MigrateTaut(dir string) error {
	path := filepath.Join(dir, "config.json")
	root, err := readLegacy(path)
	if err != nil || root == nil {
		return err
	}
	raw, ok := root["plugins"]
	if !ok {
		return nil
	}
	var blocks map[string]Block
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return errors.New(`taut/config.json: "plugins" must be an object`)
	}
	if err := s.adopt(Taut, blocks); err != nil {
		return err
	}
	delete(root, "plugins")
	return writeLegacy(path, root)
}

// MigrateSlick moves dir/settings.json's plugins into the store and drops
// Slick's global switch. Preferences no longer has one: when it was off,
// each plugin (the settings' and the installed files', which may be on by
// default) is turned off instead. The theme, the imported themes and the
// workspace choices stay where they are.
func (s *Store) MigrateSlick(dir string) error {
	path := filepath.Join(dir, "settings.json")
	root, err := readLegacy(path)
	if err != nil || root == nil {
		return err
	}
	rawPlugins, hasPlugins := root["plugins"]
	rawOn, hasOn := root["enabled"]
	if !hasPlugins && !hasOn {
		return nil
	}
	blocks := map[string]Block{}
	var each map[string]json.RawMessage
	if hasPlugins && json.Unmarshal(rawPlugins, &each) == nil {
		for id, raw := range each {
			var b Block
			if json.Unmarshal(raw, &b) == nil && b != nil { // Slick ignored the rest too
				blocks[id] = b
			}
		}
	}
	on := true
	if hasOn {
		_ = json.Unmarshal(rawOn, &on)
	}
	if !on {
		for id, b := range s.Blocks(Slick) {
			if _, ok := blocks[id]; !ok {
				blocks[id] = b
			}
		}
		files, _ := filepath.Glob(filepath.Join(dir, "plugins", "*.js"))
		for _, f := range files {
			id := strings.TrimSuffix(filepath.Base(f), ".js")
			if _, ok := blocks[id]; !ok && !strings.HasSuffix(id, ".main") {
				blocks[id] = Block{}
			}
		}
		for _, b := range blocks {
			b["enabled"] = json.RawMessage("false")
		}
	}
	if err := s.adopt(Slick, blocks); err != nil {
		return err
	}
	delete(root, "plugins")
	delete(root, "enabled")
	return writeLegacy(path, root)
}

// adopt saves blocks over the system's own. The old file wins for a
// plugin both have: it is only there again when something wrote it since
// (an older Clack, or a Slick or Taut settings file dropped in).
func (s *Store) adopt(system string, blocks map[string]Block) error {
	if len(blocks) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refreshLocked(); s.err != nil {
		return fmt.Errorf("%s can't be written until it's fixed: %w", FileName, s.err)
	}
	next := maps.Clone(s.plugins)
	for id, b := range blocks {
		if len(b) > 0 {
			next[Key(system, id)] = b
		}
	}
	return s.saveLocked(s.root, next, true) // the old file loses them next
}

// readLegacy is an old settings file's keys, nil when there is none.
func readLegacy(path string) (map[string]json.RawMessage, error) {
	name := filepath.Base(filepath.Dir(path)) + "/" + filepath.Base(path)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(b, &root); err != nil {
		return nil, fmt.Errorf("%s isn't JSON: %w", name, err)
	}
	return root, nil
}

// writeLegacy saves what stays in an old settings file, or removes one
// with nothing left in it.
func writeLegacy(path string, root map[string]json.RawMessage) error {
	if len(root) == 0 {
		return os.Remove(path)
	}
	b, err := marshal(root)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, b, false)
}
