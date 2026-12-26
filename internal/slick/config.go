package slick

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/some-du6e/clack/internal/pluginconf"
)

// settings.json is what stays Slick's own of its settings file
// (src/app/configStore.ts): everything but the plugins.
//
//	{"theme": "nord",                 "" (Slack's), "custom" (custom CSS only), a bundled id, or "imported:<uuid>"
//	 "importedThemes": {"imported:…": {…theme json…}},
//	 "pluginWorkspaces": {"<id>": null | ["T…", "E…"]}}
//
// The plugins' switches and settings are in plugins.json, which Slick
// shares with Taut (internal/pluginconf); a settings.json from Slick's
// desktop app can still be dropped in, and its plugins move there at the
// next start (MigrateSlick). Unknown top-level keys are kept when Clack
// writes the file back.

type storedConfig struct {
	raw              map[string]json.RawMessage
	Theme            string
	ImportedThemes   map[string]json.RawMessage
	PluginWorkspaces map[string]json.RawMessage
}

func newStoredConfig() *storedConfig {
	return &storedConfig{raw: map[string]json.RawMessage{}, ImportedThemes: map[string]json.RawMessage{}, PluginWorkspaces: map[string]json.RawMessage{}}
}

func loadConfig(path string) (*storedConfig, error) {
	c := newStoredConfig()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return c, nil
	}
	if err := json.Unmarshal(b, &c.raw); err != nil {
		return newStoredConfig(), err
	}
	if v, ok := c.raw["theme"]; ok {
		_ = json.Unmarshal(v, &c.Theme)
	}
	if v, ok := c.raw["importedThemes"]; ok {
		var m map[string]json.RawMessage
		if json.Unmarshal(v, &m) == nil {
			for k, t := range m {
				if strings.HasPrefix(k, "imported:") && validTheme(t) {
					c.ImportedThemes[k] = t
				}
			}
		}
	}
	if v, ok := c.raw["pluginWorkspaces"]; ok {
		_ = json.Unmarshal(v, &c.PluginWorkspaces)
		if c.PluginWorkspaces == nil {
			c.PluginWorkspaces = map[string]json.RawMessage{}
		}
	}
	return c, nil
}

// theme applies Slick's renamed themes.
func (c *storedConfig) theme() string {
	if c.Theme == "ultraviolet" {
		return "catppuccin-mocha"
	}
	return c.Theme
}

func (c *storedConfig) save(path string) error {
	out := map[string]any{}
	for k, v := range c.raw {
		out[k] = v
	}
	if c.Theme != "" {
		out["theme"] = c.Theme
	} else {
		delete(out, "theme")
	}
	if len(c.ImportedThemes) > 0 {
		out["importedThemes"] = c.ImportedThemes
	} else {
		delete(out, "importedThemes")
	}
	if len(c.PluginWorkspaces) > 0 {
		out["pluginWorkspaces"] = c.PluginWorkspaces
	} else {
		delete(out, "pluginWorkspaces")
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(b, '\n'), 0o600)
}

// pluginStore is Slick's half of plugins.json: each plugin's switch
// ("enabled") and stored settings.
type pluginStore struct {
	*pluginconf.Store
	// blocks are the settings decoded, as of gen (Slick.mu)
	blocks map[string]map[string]any
	gen    uint64
}

func openPluginStore(dir string) *pluginStore {
	return &pluginStore{Store: pluginconf.Open(pluginconf.PathFor(dir))}
}

// stored is plugin id's settings, nil when it has none. Read only.
func (s *Slick) storedLocked(id string) map[string]any {
	c := s.conf
	if g := c.Gen(); c.blocks == nil || g != c.gen {
		c.blocks, c.gen = map[string]map[string]any{}, g
		for id, b := range c.Blocks(pluginconf.Slick) {
			m := make(map[string]any, len(b))
			for k, raw := range b {
				var v any
				if json.Unmarshal(raw, &v) == nil {
					m[k] = v
				}
			}
			c.blocks[id] = m
		}
	}
	return c.blocks[id]
}

// settingsText is settings.json as Slick itself writes it, the plugins
// back in it: what a plugin reading Slick's settings expects.
func (s *Slick) settingsText() string {
	root := map[string]any{}
	readJSONFile(s.path("settings.json"), &root)
	if root == nil {
		root = map[string]any{}
	}
	root["plugins"] = s.conf.Blocks(pluginconf.Slick)
	b, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(b)
}

// workspaces is pluginWorkspaces[id]: nil = every workspace, [] = none.
func (c *storedConfig) workspaces(id string) []string {
	raw, ok := c.PluginWorkspaces[id]
	if !ok || string(raw) == "null" {
		return nil
	}
	var list []any
	if json.Unmarshal(raw, &list) != nil {
		return []string{}
	}
	out := []string{}
	seen := map[string]bool{}
	for _, x := range list {
		if s, ok := x.(string); ok && workspaceID.MatchString(s) && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Chmod(mode); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
