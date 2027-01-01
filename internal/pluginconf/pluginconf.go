// Package pluginconf is plugins.json, the one settings file Clack's two
// plugin systems share:
//
//	{"plugins": {"slick/<id>": {"enabled": true, …}, "taut/<id>": {…}}}
//
// Taut and Slick hold the same Store, so an edit made by either, by
// Preferences or in a text editor reaches both. Every edit reads the file
// again under the store's lock before it writes, so no edit is lost to
// another; a file that isn't valid JSON is never written over by one
// (Replace, the Preferences editor's Save, is how it is mended).
//
// Until this file existed Taut kept its plugins in taut/config.json and
// Slick in slick/settings.json; migrate.go moves them here.
package pluginconf

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// FileName is the file's name in Clack's config folder.
const FileName = "plugins.json"

// The key prefixes, pluginlib's system names.
const (
	Taut  = "taut"
	Slick = "slick"
)

// pollEvery is how often a watched file's modification time is read
// (tests shorten it).
var pollEvery = 2 * time.Second

// errEmptied is Err while a file that had settings has nothing in it.
var errEmptied = errors.New("the file is empty")

// Key is a plugin's key in the file.
func Key(system, id string) string { return system + "/" + id }

// PathFor is the plugins.json of a system's own folder: beside
// <config>/taut and <config>/slick, or inside a folder with another name
// (one a test made for one system alone).
func PathFor(dir string) string {
	switch filepath.Base(dir) {
	case Taut, Slick:
		return filepath.Join(filepath.Dir(dir), FileName)
	}
	return filepath.Join(dir, FileName)
}

// Block is one plugin's saved settings, by key.
type Block = map[string]json.RawMessage

// Store is one plugins.json. Its methods are safe for concurrent use and
// never call out while they hold the lock.
type Store struct {
	path string
	refs int // open's, under openMu

	mu      sync.Mutex
	raw     []byte // the file as last read or written; nil: there is none
	root    map[string]json.RawMessage
	plugins map[string]Block
	err     error // why the file can't be read; plugins are the last good ones
	mod     time.Time
	size    int64
	// outside: the file changed other than through this Store, and the
	// watchers haven't been told yet
	outside  bool
	watchers []watcher
	polling  bool

	gen atomic.Uint64
}

type watcher struct {
	stop <-chan struct{}
	fn   func()
}

var (
	openMu sync.Mutex
	open   = map[string]*Store{}
)

// Open is the Store of the file at path, shared by everyone in the process
// who has it open (a workspace switch overlaps two Tauts). Close it when
// done.
func Open(path string) *Store {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	openMu.Lock()
	defer openMu.Unlock()
	s := open[path]
	if s == nil {
		s = &Store{path: path, root: map[string]json.RawMessage{}, plugins: map[string]Block{}}
		open[path] = s
	}
	s.refs++
	s.mu.Lock()
	first := s.refs == 1
	s.refreshLocked()
	if first {
		s.outside = false // nobody has an older copy to be told about
	}
	s.mu.Unlock()
	return s
}

// Close gives up one Open.
func (s *Store) Close() {
	openMu.Lock()
	defer openMu.Unlock()
	if s.refs--; s.refs == 0 && open[s.path] == s {
		delete(open, s.path)
	}
}

// Path is the file's absolute path.
func (s *Store) Path() string { return s.path }

// Gen moves whenever the settings do.
func (s *Store) Gen() uint64 { return s.gen.Load() }

// Err is why the file can't be read, nil when it can (or isn't there).
func (s *Store) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Text is the file as it is, or what an empty one would be.
func (s *Store) Text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.raw == nil {
		b, _ := encode(nil, nil)
		return string(b)
	}
	return string(s.raw)
}

// Refresh reads the file again if it changed on disk.
func (s *Store) Refresh() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()
	return s.err
}

func (s *Store) refreshLocked() {
	b, err := os.ReadFile(s.path)
	s.statLocked()
	switch {
	case errors.Is(err, os.ErrNotExist):
		if s.raw == nil && s.err == nil {
			return
		}
		s.raw, s.root, s.plugins, s.err = nil, map[string]json.RawMessage{}, map[string]Block{}, nil
	case err != nil:
		s.err = err
		return
	case s.raw != nil && bytes.Equal(b, s.raw):
		// the same bytes, whether they parsed or not; a read that failed
		// before this one no longer stands in the way
		if _, _, perr := parse(b); perr == nil {
			s.err = nil
		}
		return
	case len(bytes.TrimSpace(b)) == 0 && len(bytes.TrimSpace(s.raw)) > 0:
		// a program saving in place empties the file before it writes it:
		// not settings, so the ones in use stay, nobody is told, and no
		// edit is written over what is on its way. Deleting the file is how
		// the settings are dropped.
		s.err = errEmptied
		return
	default:
		s.raw = b
		root, plugins, perr := parse(b)
		if perr != nil {
			s.err = perr
		} else {
			s.root, s.plugins, s.err = root, plugins, nil
		}
	}
	s.outside = true
	s.gen.Add(1)
}

// statLocked notes the file's modification time and size, for the poll.
func (s *Store) statLocked() {
	s.mod, s.size = time.Time{}, 0
	if fi, err := os.Stat(s.path); err == nil {
		s.mod, s.size = fi.ModTime(), fi.Size()
	}
}

// parse reads a plugins.json; an empty file is an empty one.
func parse(b []byte) (map[string]json.RawMessage, map[string]Block, error) {
	root := map[string]json.RawMessage{}
	plugins := map[string]Block{}
	if len(bytes.TrimSpace(b)) == 0 {
		return root, plugins, nil
	}
	if err := json.Unmarshal(b, &root); err != nil {
		var typ *json.UnmarshalTypeError
		if errors.As(err, &typ) {
			return nil, nil, errors.New("expected a JSON object")
		}
		return nil, nil, err
	}
	if root == nil { // null
		return nil, nil, errors.New("expected a JSON object")
	}
	raw, ok := root["plugins"]
	if !ok {
		return root, plugins, nil
	}
	var blocks map[string]json.RawMessage
	if err := json.Unmarshal(raw, &blocks); err != nil || blocks == nil {
		return nil, nil, errors.New(`expected a "plugins" object`)
	}
	for _, key := range slices.Sorted(maps.Keys(blocks)) {
		var b Block
		if err := json.Unmarshal(blocks[key], &b); err != nil || b == nil {
			return nil, nil, fmt.Errorf("plugin %q must be an object", key)
		}
		plugins[key] = b
	}
	delete(root, "plugins")
	return root, plugins, nil
}

// encode writes the file: indented, its keys sorted.
func encode(root map[string]json.RawMessage, plugins map[string]Block) ([]byte, error) {
	out := make(map[string]any, len(root)+1)
	for k, v := range root {
		out[k] = v
	}
	if plugins == nil {
		plugins = map[string]Block{}
	}
	out["plugins"] = plugins
	return marshal(out)
}

func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // people read this file
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// saveLocked writes plugins and, only once that worked, holds them.
func (s *Store) saveLocked(root map[string]json.RawMessage, plugins map[string]Block, sync bool) error {
	b, err := encode(root, plugins)
	if err != nil {
		return err
	}
	if s.err == nil && s.raw != nil && bytes.Equal(b, s.raw) {
		return nil
	}
	if err := writeFileAtomic(s.path, b, sync); err != nil {
		return err
	}
	s.raw, s.root, s.plugins, s.err = b, root, plugins, nil
	s.statLocked()
	s.gen.Add(1)
	return nil
}

// Block is a copy of a plugin's saved settings, nil when it has none.
func (s *Store) Block(system, id string) Block {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.plugins[Key(system, id)])
}

// Blocks is a copy of a system's saved settings, by plugin id.
func (s *Store) Blocks(system string) map[string]Block {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]Block{}
	for key, b := range s.plugins {
		if id, ok := strings.CutPrefix(key, system+"/"); ok {
			out[id] = maps.Clone(b)
		}
	}
	return out
}

// Edit applies fn to a plugin's settings (empty when it has none) and
// saves them. Settings left empty go from the file.
func (s *Store) Edit(system, id string, fn func(b Block)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refreshLocked(); s.err != nil {
		return fmt.Errorf("%s can't be written until it's fixed: %w", FileName, s.err)
	}
	key := Key(system, id)
	before, existed := s.plugins[key]
	b := maps.Clone(before)
	if b == nil {
		b = Block{}
	}
	fn(b)
	if (len(b) > 0 || !existed) && maps.EqualFunc(before, b, func(x, y json.RawMessage) bool { return bytes.Equal(x, y) }) {
		return nil
	}
	next := maps.Clone(s.plugins)
	if len(b) == 0 {
		delete(next, key)
	} else {
		next[key] = b
	}
	return s.saveLocked(s.root, next, false)
}

// Remove drops a plugin's settings.
func (s *Store) Remove(system, id string) error {
	return s.Edit(system, id, func(b Block) { clear(b) })
}

// Replace saves text as the whole file: Preferences' editor. known reports
// the plugins that are installed; a key that is neither one of them nor in
// the file already is refused, so a typo never saves as a setting nothing
// reads. Nothing is written unless all of it is good.
func (s *Store) Replace(text []byte, known func(system, id string) bool) error {
	root, plugins, err := parse(text)
	if err != nil {
		return err
	}
	if !json.Valid(text) { // an emptied editor
		return errors.New("expected a JSON object")
	}
	var probe map[string]json.RawMessage
	_ = json.Unmarshal(text, &probe)
	if _, ok := probe["plugins"]; !ok {
		return errors.New(`expected a "plugins" object`)
	}
	keys := slices.Sorted(maps.Keys(plugins))
	installed := map[string]bool{}
	for _, key := range keys { // before the lock: known takes the systems' own
		if system, id, ok := strings.Cut(key, "/"); ok && id != "" && (system == Taut || system == Slick) {
			installed[key] = known(system, id)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()
	for _, key := range keys {
		here, ok := installed[key]
		if !ok {
			return fmt.Errorf("plugin key %q must include a platform prefix (e.g. taut/%s)", key, strings.Trim(key, "/"))
		}
		if _, had := s.plugins[key]; !had && !here {
			return fmt.Errorf("unknown plugin %q", key)
		}
		if on, ok := plugins[key]["enabled"]; ok {
			var v *bool
			if json.Unmarshal(on, &v) != nil || v == nil {
				return fmt.Errorf("plugin %q: \"enabled\" must be true or false", key)
			}
		}
	}
	return s.saveLocked(root, plugins, false)
}

// Ensure writes the file if there is none yet (to show it in a file
// manager).
func (s *Store) Ensure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refreshLocked(); s.raw != nil || s.err != nil {
		return nil
	}
	return s.saveLocked(s.root, s.plugins, false)
}

// Watch calls fn, on the store's own goroutine, after the file changes
// other than through this Store, until stop closes. One poll serves every
// watcher and ends with the last of them.
func (s *Store) Watch(stop <-chan struct{}, fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.watchers = append(s.watchers, watcher{stop, fn})
	if !s.polling {
		s.polling = true
		go s.poll()
	}
}

func (s *Store) poll() {
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for range tick.C {
		s.mu.Lock()
		s.watchers = slices.DeleteFunc(s.watchers, func(w watcher) bool {
			select {
			case <-w.stop:
				return true
			default:
				return false
			}
		})
		if len(s.watchers) == 0 {
			s.polling = false
			s.mu.Unlock()
			return
		}
		mod, size := s.mod, s.size
		if s.statLocked(); !s.mod.Equal(mod) || s.size != size {
			s.refreshLocked()
		}
		tell := s.outside
		s.outside = false
		ws := slices.Clone(s.watchers)
		s.mu.Unlock()
		if !tell {
			continue
		}
		for _, w := range ws {
			select {
			case <-w.stop:
			default:
				w.fn()
			}
		}
	}
}

// writeFileAtomic replaces path (0600: plugin settings can be private).
// sync has it on the disk itself when it returns.
func writeFileAtomic(path string, data []byte, sync bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	err = f.Chmod(0o600)
	if _, werr := f.Write(data); err == nil {
		err = werr
	}
	if err == nil && sync {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}
