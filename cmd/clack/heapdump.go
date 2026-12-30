package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"time"

	"github.com/some-du6e/clack/internal/applog"
)

// Heap profiles of a session with a lot live, in the log folder, so a leak
// that takes a day to show can be read without restarting under CLACK_PPROF.
//
// Written every 10 minutes for as long as the heap stayed high, and never
// deleted, they filled the folder: a session with 300 MiB live, which a few
// long channels are, left 144 a day. One that shows nothing new isn't
// written now, and what is there is held to dumpKeepAge and dumpKeepBytes.
const (
	dumpHeap      = 300 << 20        // the live heap that is worth a profile
	dumpGap       = 10 * time.Minute // the least time between two
	dumpKeepAge   = 7 * 24 * time.Hour
	dumpKeepBytes = 10 << 20
)

type heapDumps struct {
	dir  string // "": nowhere to keep them
	at   time.Time
	last uint64 // the live heap of the last one written
	now  func() time.Time
}

func newHeapDumps() *heapDumps {
	dir, err := applog.Dir()
	if err != nil {
		dir = ""
	}
	return &heapDumps{dir: dir, now: time.Now}
}

// due reports whether a heap with live bytes gets a profile: the first over
// dumpHeap, then each a quarter over the last one's, dumpGap apart.
func (d *heapDumps) due(live uint64) bool {
	return d.dir != "" && live >= dumpHeap && live >= d.last+d.last/4 && (d.at.IsZero() || d.now().Sub(d.at) >= dumpGap)
}

// see writes a profile if live is due one.
func (d *heapDumps) see(live uint64) {
	if !d.due(live) {
		return
	}
	d.at, d.last = d.now(), live
	path := filepath.Join(d.dir, "heap-"+d.at.Format("20060102-150405")+".pprof")
	if err := writeHeapProfile(path); err != nil {
		log.Printf("mem: no heap profile: %v", err)
		return
	}
	d.prune(path)
	log.Printf("mem: live Go heap %.1f MiB; wrote heap profile %s", float64(live)/(1<<20), path)
}

func writeHeapProfile(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	err = pprof.WriteHeapProfile(f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// prune holds the folder's heap profiles to their limits; keep, the one just
// written, stays.
func (d *heapDumps) prune(keep string) {
	if d.dir != "" {
		applog.PruneFiles(d.dir, keep, isHeapDump, dumpKeepAge, dumpKeepBytes)
	}
}

func isHeapDump(name string) bool {
	return strings.HasPrefix(name, "heap-") && strings.HasSuffix(name, ".pprof")
}
