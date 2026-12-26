package taut

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"

	"github.com/some-du6e/clack/internal/pluginconfig"
)

// configFile is Taut's plugins in plugins.json (internal/pluginconfig), with
// Taut's semantics: a plugin's block holds only the options someone set.
// Defaults are filled in when the plugin's config is resolved (in JS, with
// its checks), and secrets never go here (secrets.json).
type configFile struct{ store *pluginconfig.Store }

func openConfig(dir string) *configFile {
	return &configFile{pluginconfig.OpenFor(pluginconfig.Taut, dir)}
}

// block returns a copy of the saved block for id (nil when there is none).
func (c *configFile) block(id string) map[string]json.RawMessage {
	return c.store.Block(pluginconfig.Taut, id)
}

// edit applies fn to id's block (created if missing) and writes the file
// when something changed. An emptied block is removed.
func (c *configFile) edit(id string, fn func(b map[string]json.RawMessage)) error {
	return c.store.Edit(pluginconfig.Taut, id, fn)
}

func (c *configFile) remove(id string) error {
	return c.store.Remove(pluginconfig.Taut, id)
}

// err is why the settings can't be read, or Taut's old config.json moved in.
func (c *configFile) err() error {
	if err := c.store.Err(); err != nil {
		return err
	}
	return c.store.LegacyErr(pluginconfig.Taut)
}

// jsonEqual compares two JSON values semantically.
func jsonEqual(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	return reflect.DeepEqual(x, y)
}

// ---- metadata cache: settings and boot work without starting JS ----

type metaCache struct {
	Hash string `json:"hash"`
	Meta *Meta  `json:"meta"`
}

func metaPath(dir, id string) string { return filepath.Join(dir, "plugins", id+".meta.json") }

func readMeta(dir, id, hash string) *Meta {
	b, err := os.ReadFile(metaPath(dir, id))
	if err != nil {
		return nil
	}
	var mc metaCache
	if json.Unmarshal(b, &mc) != nil || mc.Hash != hash || mc.Meta == nil || mc.Meta.ID != id {
		return nil
	}
	return mc.Meta
}

func writeMeta(dir, id, hash string, m *Meta) error {
	b, err := json.MarshalIndent(metaCache{Hash: hash, Meta: m}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(metaPath(dir, id), b, 0o600)
}
