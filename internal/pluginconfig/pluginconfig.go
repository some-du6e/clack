// Package pluginconfig is plugins.json, the one file both of Clack's plugin
// systems keep their plugins' settings in:
//
//	{"plugins": {"taut/<id>":  {"enabled": true, "<option>": …},
//	             "slick/<id>": {"enabled": true, "<setting>": …}}}
//
// A Store is that file, held once per process however many Taut and Slick
// instances are open on it, so a switch in Preferences, the JSON editor and
// an edit on disk all go through one lock and none writes back over another.
// Open first moves the entries out of the files the two systems kept before
// (migrate.go).
package pluginconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// FileName is the file's name in Clack's config folder.
const FileName = "plugins.json"

// The systems a key is prefixed with.
const (
	Taut  = "taut"
	Slick = "slick"
)

// Block is one plugin's settings: "enabled" and the options that are set.
type Block = map[string]json.RawMessage

// Key is system's plugin id in the file.
func Key(system, id string) string { return system + "/" + id }

// Store is an open plugins.json. All methods are safe for concurrent use.
type Store struct {
	files Files

	mu      sync.Mutex
	raw     []byte // the file as last read or written; nil: there is none
	mod     time.Time
	size    int64
	root    map[string]json.RawMessage // every top-level key but plugins
	plugins map[string]Block
	err     error // why the file on disk can't be used; plugins is the last good state
	unsaved bool  // plugins has migrated entries that couldn't be written
	gen     uint64
	told    uint64 // the gen the watchers last heard of
	legacy  map[string]error

	watchers map[*watcher]struct{}
	stop     chan struct{} // the poll's, while there are watchers
}

type watcher struct{ f func() }

var (
	openMu sync.Mutex
	opened = map[string]*Store{}
)

// Open is the process's Store for f.Config, up to date with the disk, after
// moving any entries the two systems' old files hold into it.
func Open(f Files) *Store {
	if abs, err := filepath.Abs(f.Config); err == nil {
		f.Config = abs
	}
	openMu.Lock()
	s := opened[f.Config]
	if s == nil {
		s = &Store{files: f, plugins: map[string]Block{}, legacy: map[string]error{}, watchers: map[*watcher]struct{}{}}
		opened[f.Config] = s
	}
	openMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.read()
	s.migrate()
	return s
}

// OpenFor is Open for the system whose folder is dir (FilesFor).
func OpenFor(system, dir string) *Store { return Open(FilesFor(system, dir)) }

// Path is the file's absolute path.
func (s *Store) Path() string { return s.files.Config }

// Err is why the file can't be read (nil when it can). Edits are refused
// until it's fixed, on disk or with Replace.
func (s *Store) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// LegacyErr is why system's old file couldn't be moved into this one.
func (s *Store) LegacyErr(system string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.legacy[system]
}

// Moved reports whether plugins.json has all that system's old file had, so
// what's left there of its plugins can go.
func (s *Store) Moved(system string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.unsaved && s.legacy[system] == nil
}

// Gen changes with the file's contents.
func (s *Store) Gen() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gen
}

// Text is the file's text, or an empty one's when there is none.
func (s *Store) Text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.raw != nil {
		return string(s.raw)
	}
	b, _ := encode(s.root, s.plugins)
	return string(b)
}

// Block is a copy of a plugin's settings, nil when none are saved.
func (s *Store) Block(system, id string) Block {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.plugins[Key(system, id)])
}

// Blocks are copies of every saved block of a system's plugins, by id.
func (s *Store) Blocks(system string) map[string]Block {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]Block{}
	for k, b := range s.plugins {
		if id, ok := strings.CutPrefix(k, system+"/"); ok {
			out[id] = maps.Clone(b)
		}
	}
	return out
}

// Edit applies fn to a plugin's block (made when missing) over what's on
// disk now, and writes the file when that changed something. An emptied
// block goes. A failed write changes nothing.
func (s *Store) Edit(system, id string, fn func(b Block)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.read()
	if s.err != nil {
		return fmt.Errorf("%s can't be written until it's fixed: %w", FileName, s.err)
	}
	key := Key(system, id)
	before, existed := s.plugins[key]
	b := maps.Clone(before)
	if b == nil {
		b = Block{}
	}
	fn(b)
	same := maps.EqualFunc(before, b, func(a, b json.RawMessage) bool { return bytes.Equal(a, b) })
	if same && (len(b) > 0 || !existed) {
		return nil
	}
	next := maps.Clone(s.plugins)
	if len(b) == 0 {
		delete(next, key)
	} else {
		next[key] = b
	}
	return s.write(s.root, next)
}

// Remove forgets a removed plugin's settings, the copy a migration kept of
// its system's old file included.
func (s *Store) Remove(system, id string) error {
	s.DropCopy(system)
	return s.Edit(system, id, func(b Block) { clear(b) })
}

// DropCopy deletes the copy a migration kept of system's old file: it has
// something that shouldn't outlive its place there (a removed plugin's
// settings, a secret).
func (s *Store) DropCopy(system string) {
	if old := s.files.old(system); old != "" {
		_ = os.Remove(old + migratedSuffix)
	}
}

// Replace writes text, what the JSON editor holds, as the file. It refuses
// anything it would have to drop or guess at: installed has the keys of the
// installed plugins, and one that is neither installed nor in the file
// already is an error, as is one without its system's prefix.
func (s *Store) Replace(text string, installed map[string]bool) error {
	root, plugins, err := decode([]byte(text))
	if err != nil {
		return err
	}
	if plugins == nil {
		return errors.New(`expected a "plugins" object`)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.read()
	for _, k := range slices.Sorted(maps.Keys(plugins)) {
		system, _, ok := strings.Cut(k, "/")
		if !ok {
			return fmt.Errorf("plugin key %q must include a platform prefix (e.g. %s)", k, Key(Taut, k))
		}
		if _, saved := s.plugins[k]; !saved && ((system != Taut && system != Slick) || !installed[k]) {
			return fmt.Errorf("unknown plugin %q", k)
		}
		if on, ok := plugins[k]["enabled"]; ok {
			var v bool
			if json.Unmarshal(on, &v) != nil || string(bytes.TrimSpace(on)) == "null" {
				return fmt.Errorf("plugin %q: \"enabled\" must be true or false", k)
			}
		}
	}
	return s.write(root, plugins)
}

// EnsureFile is Path once there is a file at it to show.
func (s *Store) EnsureFile() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.read()
	if s.raw != nil {
		return s.files.Config, nil
	}
	return s.files.Config, s.write(s.root, s.plugins)
}

// Refresh takes in an edit made on disk, and returns Err.
func (s *Store) Refresh() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fi, err := os.Stat(s.files.Config); err == nil && s.raw != nil && fi.ModTime().Equal(s.mod) && fi.Size() == s.size {
		return s.err
	}
	s.read()
	return s.err
}

// ---- watching ----

// watchEvery is how often the file is looked at for edits on disk.
const watchEvery = 2 * time.Second

// Watch calls f, off the caller's goroutine, after the settings changed:
// here, in the other system, in the JSON editor or on disk. The file is
// polled only while someone watches. The result stops it.
func (s *Store) Watch(f func()) (unwatch func()) {
	w := &watcher{f}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.watchers) == 0 {
		s.told = s.gen
		s.stop = make(chan struct{})
		go s.poll(s.stop)
	}
	s.watchers[w] = struct{}{}
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.watchers[w]; !ok {
			return
		}
		delete(s.watchers, w)
		if len(s.watchers) == 0 {
			close(s.stop)
		}
	}
}

func (s *Store) poll(stop <-chan struct{}) {
	t := time.NewTicker(watchEvery)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			s.tell()
		}
	}
}

// tell runs the watchers when the settings changed since they last ran.
func (s *Store) tell() {
	_ = s.Refresh()
	s.mu.Lock()
	if s.gen == s.told {
		s.mu.Unlock()
		return
	}
	s.told = s.gen
	ws := slices.Collect(maps.Keys(s.watchers))
	s.mu.Unlock()
	for _, w := range ws {
		s.mu.Lock()
		_, on := s.watchers[w]
		s.mu.Unlock()
		if on {
			w.f()
		}
	}
}

// ---- the file ----

// read takes in the file as it is on disk. One that can't be used leaves
// the settings as they were and sets err. s.mu is held.
func (s *Store) read() {
	b, err := os.ReadFile(s.files.Config)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if s.raw != nil || s.err != nil {
			s.raw, s.root, s.plugins, s.err = nil, nil, map[string]Block{}, nil
			s.unsaved = false
			s.gen++
		}
		return
	case err != nil:
		if s.err == nil {
			s.gen++
		}
		s.raw, s.err = nil, err // decoded again once it reads
		return
	}
	if fi, err := os.Stat(s.files.Config); err == nil {
		s.mod, s.size = fi.ModTime(), fi.Size()
	}
	if s.raw != nil && bytes.Equal(b, s.raw) {
		return
	}
	s.raw = b
	s.gen++
	root, plugins, err := decode(b)
	if err != nil {
		s.err = err
		return
	}
	if plugins == nil {
		plugins = map[string]Block{}
	}
	s.root, s.plugins, s.err, s.unsaved = root, plugins, nil, false
}

// write saves the settings and takes them as current. s.mu is held.
func (s *Store) write(root map[string]json.RawMessage, plugins map[string]Block) error {
	b, err := encode(root, plugins)
	if err != nil {
		return err
	}
	if err := writeAtomic(s.files.Config, b); err != nil {
		return err
	}
	s.raw, s.root, s.plugins, s.err, s.unsaved = b, root, plugins, nil, false
	s.gen++
	if fi, err := os.Stat(s.files.Config); err == nil {
		s.mod, s.size = fi.ModTime(), fi.Size()
	}
	return nil
}

// decode reads the file's format; plugins is nil when it has none listed.
func decode(b []byte) (map[string]json.RawMessage, map[string]Block, error) {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")) // Notepad's byte order mark
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil, nil
	}
	if !json.Valid(b) {
		var v any
		return nil, nil, json.Unmarshal(b, &v)
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(b, &root) != nil || root == nil {
		return nil, nil, errors.New("expected a JSON object")
	}
	raw, ok := root["plugins"]
	if !ok {
		return root, nil, nil
	}
	delete(root, "plugins")
	var entries map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil || entries == nil {
		return nil, nil, errors.New(`expected a "plugins" object`)
	}
	if k := repeatedKey(raw); k != "" {
		return nil, nil, fmt.Errorf("plugin %q is listed twice", k)
	}
	plugins := make(map[string]Block, len(entries))
	for _, k := range slices.Sorted(maps.Keys(entries)) {
		var block Block
		if json.Unmarshal(entries[k], &block) != nil || block == nil {
			return nil, nil, fmt.Errorf("plugin %q must be an object", k)
		}
		plugins[k] = block
	}
	return root, plugins, nil
}

// repeatedKey is a key object lists more than once: JSON keeps the last
// and would lose the others without a word.
func repeatedKey(object json.RawMessage) string {
	d := json.NewDecoder(bytes.NewReader(object))
	_, _ = d.Token() // {
	seen := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		k, ok := t.(string)
		if err != nil || !ok {
			return ""
		}
		if seen[k] {
			return k
		}
		seen[k] = true
		var skip json.RawMessage
		if d.Decode(&skip) != nil {
			return ""
		}
	}
	return ""
}

// encode is the file's text: indented, the plugins sorted, and "enabled"
// before a plugin's other settings.
func encode(root map[string]json.RawMessage, plugins map[string]Block) ([]byte, error) {
	var b bytes.Buffer
	object := func(keys []string, value func(k string) error) error {
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := encodeKey(&b, k); err != nil {
				return err
			}
			b.WriteByte(':')
			if err := value(k); err != nil {
				return err
			}
		}
		b.WriteByte('}')
		return nil
	}
	top := append([]string{"plugins"}, slices.Sorted(maps.Keys(root))...)
	err := object(top, func(k string) error {
		if k != "plugins" {
			b.Write(root[k])
			return nil
		}
		return object(slices.Sorted(maps.Keys(plugins)), func(k string) error {
			block := plugins[k]
			keys := slices.SortedFunc(maps.Keys(block), func(x, y string) int {
				if (x == "enabled") != (y == "enabled") {
					if x == "enabled" {
						return -1
					}
					return 1
				}
				return strings.Compare(x, y)
			})
			return object(keys, func(k string) error { b.Write(block[k]); return nil })
		})
	})
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, b.Bytes(), "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// encodeKey writes k as a JSON string without escaping <, > and &.
func encodeKey(w *bytes.Buffer, k string) error {
	e := json.NewEncoder(w)
	e.SetEscapeHTML(false)
	if err := e.Encode(k); err != nil {
		return err
	}
	w.Truncate(w.Len() - 1) // Encode's newline
	return nil
}

func writeAtomic(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	err = f.Chmod(0o600)
	if _, werr := io.Copy(f, bytes.NewReader(b)); err == nil {
		err = werr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}
