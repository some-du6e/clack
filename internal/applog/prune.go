package applog

import (
	"os"
	"path/filepath"
	"sort"
	"time"
)

// PruneFiles deletes the files in dir that match and are older than
// keepAge, then the oldest until the rest fit in keepMax bytes; keep (the
// file just written) always stays. Files rank by modification time, not
// by name: a name is local wall time, which a DST fall-back or a westward
// zone change turns back, so the newest file could sort below older ones
// and go first.
func PruneFiles(dir, keep string, match func(name string) bool, keepAge time.Duration, keepMax int64) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type rep struct {
		name string
		size int64
		mod  time.Time
	}
	var reps []rep
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !match(n) {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		reps = append(reps, rep{n, fi.Size(), fi.ModTime()})
	}
	// newest first; a clock set back can still date keep before older
	// reports, which is why keep is exempt rather than first
	sort.Slice(reps, func(i, j int) bool {
		if !reps[i].mod.Equal(reps[j].mod) {
			return reps[i].mod.After(reps[j].mod)
		}
		return reps[i].name > reps[j].name
	})
	keep = filepath.Base(keep)
	var total int64
	for _, r := range reps {
		total += r.size
		if r.name != keep && (time.Since(r.mod) > keepAge || total > keepMax) {
			_ = os.Remove(filepath.Join(dir, r.name))
		}
	}
}
