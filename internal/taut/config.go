package taut

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"

	"github.com/some-du6e/clack/internal/pluginconf"
)

// tautConfig is Taut's half of plugins.json (internal/pluginconf), with
// Taut's semantics: a plugin's block holds only the options someone set.
// Defaults are filled in when the plugin's config is resolved (in JS, with
// its checks) and secrets never go here (secrets.json).
type tautConfig struct{ *pluginconf.Store }

// block returns a copy of the saved block for id (nil when there is none).
func (c tautConfig) block(id string) map[string]json.RawMessage {
	return c.Block(pluginconf.Taut, id)
}

// edit applies fn to id's block (created if missing) and writes the file
// when something changed. An emptied block is removed.
func (c tautConfig) edit(id string, fn func(b map[string]json.RawMessage)) error {
	return c.Edit(pluginconf.Taut, id, fn)
}

func (c tautConfig) remove(id string) error { return c.Remove(pluginconf.Taut, id) }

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
