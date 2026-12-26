package pluginconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"strings"
)

// Before plugins.json, Taut's settings were in taut/config.json and
// Slick's in slick/settings.json, both as {"plugins": {"<id>": {…}}}.
// Slick's file also holds its theme and workspaces, which stay there, and
// had an "enabled" switch for all of Slick, which is gone.

// Files are where plugins.json and the files it replaces live. An empty
// path is a file that can't exist.
type Files struct {
	Config        string // plugins.json
	TautConfig    string // Taut's config.json
	SlickSettings string // Slick's settings.json
	SlickPlugins  string // Slick's plugins folder
}

// Home are the Files of a Clack config folder.
func Home(dir string) Files {
	return Files{
		Config:        filepath.Join(dir, FileName),
		TautConfig:    filepath.Join(dir, Taut, "config.json"),
		SlickSettings: filepath.Join(dir, Slick, "settings.json"),
		SlickPlugins:  filepath.Join(dir, Slick, "plugins"),
	}
}

// FilesFor are the Files of the system whose folder is dir: its parent's,
// shared with the other system, when dir is <config folder>/taut or
// <config folder>/slick, else ones of its own inside dir.
func FilesFor(system, dir string) Files {
	if filepath.Base(dir) == system {
		return Home(filepath.Dir(dir))
	}
	f := Files{Config: filepath.Join(dir, FileName)}
	if system == Slick {
		f.SlickSettings, f.SlickPlugins = filepath.Join(dir, "settings.json"), filepath.Join(dir, "plugins")
	} else {
		f.TautConfig = filepath.Join(dir, "config.json")
	}
	return f
}

// old is the path of system's old file.
func (f Files) old(system string) string {
	if system == Slick {
		return f.SlickSettings
	}
	return f.TautConfig
}

// migratedSuffix names the copy kept of an old file as it was.
const migratedSuffix = ".migrated"

// oldFile is what one of the old files has for plugins.json.
type oldFile struct {
	path string
	raw  []byte
	rest map[string]json.RawMessage // what stays in it
	take map[string]Block           // by id
	off  bool                       // Slick as a whole was off
}

// migrate moves the old files' plugins into the Store. Clack takes them out
// of a file it has moved and keeps a copy of it as it was, so a file with a
// copy that has plugins again was written since (a settings.json from
// Slick's own app, or an older Clack), and its entries win. With no copy,
// what plugins.json already says about a plugin stays. s.mu is held.
func (s *Store) migrate() {
	for _, system := range []string{Taut, Slick} {
		path := s.files.old(system)
		delete(s.legacy, system)
		old, err := readOld(system, path)
		if err != nil {
			s.legacy[system] = err
			log.Printf("plugins: %s: %v (its plugins' settings stay there until it's fixed)", path, err)
			continue
		}
		if old == nil || s.err != nil {
			continue
		}
		done, err := os.ReadFile(path + migratedSuffix)
		again := err == nil
		if again && s.raw != nil && bytes.Equal(done, old.raw) {
			old.clean() // moved already, but it couldn't be cleaned up then
			continue
		}
		if old.off {
			for _, id := range installedSlick(s.files.SlickPlugins) {
				if old.take[id] == nil {
					old.take[id] = Block{} // on by default, for all the file says
				}
			}
			for _, b := range old.take {
				b["enabled"] = json.RawMessage("false")
			}
		}
		next := maps.Clone(s.plugins)
		moved := 0
		for id, b := range old.take {
			if _, saved := next[Key(system, id)]; !saved || again {
				next[Key(system, id)] = b
				moved++
			}
		}
		if moved > 0 || s.unsaved {
			if err := s.write(s.root, next); err != nil {
				log.Printf("plugins: moving %s's settings to %s: %v", system, FileName, err)
				s.plugins, s.unsaved = next, true // the old file keeps them for the next start
				s.gen++
				continue
			}
			log.Printf("plugins: moved %d %s plugins' settings to %s", moved, system, FileName)
		}
		old.clean()
	}
}

// readOld reads an old file; nil when it has nothing to move.
func readOld(system, path string) (*oldFile, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	old := &oldFile{path: path, raw: b, take: map[string]Block{}}
	if err := json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), &old.rest); err != nil {
		return nil, fmt.Errorf("%s isn't JSON: %w", filepath.Base(path), err)
	}
	if raw, ok := old.rest["plugins"]; ok {
		var entries map[string]json.RawMessage
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, fmt.Errorf(`%s: "plugins" must be an object`, filepath.Base(path))
		}
		for id, e := range entries {
			var block Block
			if json.Unmarshal(e, &block) == nil && len(block) > 0 {
				old.take[id] = block
			}
		}
		delete(old.rest, "plugins")
	}
	if system == Slick {
		if raw, ok := old.rest["enabled"]; ok {
			var on bool
			old.off = json.Unmarshal(raw, &on) == nil && !on && string(bytes.TrimSpace(raw)) != "null"
			delete(old.rest, "enabled")
		}
	}
	if len(old.take) == 0 && !old.off {
		return nil, nil
	}
	return old, nil
}

// clean keeps a copy of the old file and takes what moved out of it. When
// that fails the copy still says it moved.
func (o *oldFile) clean() {
	err := writeAtomic(o.path+migratedSuffix, o.raw)
	if err == nil {
		if len(o.rest) == 0 {
			err = os.Remove(o.path)
		} else {
			var b []byte
			if b, err = json.MarshalIndent(o.rest, "", "  "); err == nil {
				err = writeAtomic(o.path, append(b, '\n'))
			}
		}
	}
	if err != nil {
		log.Printf("plugins: %s after its plugins moved to %s: %v", o.path, FileName, err)
	}
}

// installedSlick are the ids of the plugins in Slick's plugins folder.
func installedSlick(dir string) []string {
	if dir == "" {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.js"))
	var ids []string
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".js")
		if !strings.HasSuffix(strings.ToLower(id), ".main") && !strings.HasPrefix(id, ".") {
			ids = append(ids, id)
		}
	}
	return ids
}
