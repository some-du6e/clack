package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// A heap that stays high gets one profile, not one every 10 minutes, and one
// more each time it has grown by a quarter.
func TestHeapDumpsOnlyWhatGrew(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	d := &heapDumps{dir: t.TempDir(), now: func() time.Time { return now }}
	files := func() int {
		es, err := os.ReadDir(d.dir)
		if err != nil {
			t.Fatal(err)
		}
		return len(es)
	}
	day := func(live uint64) {
		for range 24 * 6 {
			now = now.Add(10 * time.Minute)
			d.see(live)
		}
	}
	day(299 << 20)
	if n := files(); n != 0 {
		t.Fatalf("%d profiles with 299 MiB live", n)
	}
	day(320 << 20)
	if n := files(); n != 1 {
		t.Errorf("a day with 320 MiB live left %d profiles, want 1", n)
	}
	day(390 << 20) // not a quarter more
	if n := files(); n != 1 {
		t.Errorf("390 MiB after 320 made %d profiles, want 1", n)
	}
	d.see(410 << 20)
	if n := files(); n != 2 {
		t.Errorf("410 MiB after 320 made %d profiles, want 2", n)
	}
	now = now.Add(time.Minute)
	if d.see(900 << 20); files() != 2 {
		t.Error("a profile a minute after the last")
	}
}

// What is in the folder is held to a week and dumpKeepBytes, the oldest
// going first; the newest and every other file stay.
func TestHeapDumpsPruned(t *testing.T) {
	d := &heapDumps{dir: t.TempDir(), now: time.Now}
	mk := func(name string, size int64, age time.Duration) string {
		p := filepath.Join(d.dir, name)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(p, size); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
		return p
	}
	mk("clack.log", 5<<20, 30*24*time.Hour)
	mk("heap-old.pprof", 1<<10, 8*24*time.Hour)
	mk("heap-a.pprof", 4<<20, 3*time.Hour)
	mk("heap-b.pprof", 4<<20, 2*time.Hour)
	keep := mk("heap-c.pprof", 4<<20, time.Hour)
	d.prune(keep)
	es, err := os.ReadDir(d.dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range es {
		got = append(got, e.Name())
	}
	if want := []string{"clack.log", "heap-b.pprof", "heap-c.pprof"}; !slices.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
}
