package main

import (
	"runtime"
	"runtime/debug"
	"runtime/metrics"
)

// The soft memory limit follows what's live.
//
// A fixed limit has a cliff: once the live heap and the runtime's own
// overhead reach it, every collection ends with the next one already due,
// and the collector runs nonstop on up to half the CPU. With the limit
// fixed at 512 MiB, perf.yml's scale session (400 to 460 MB live) collected
// 418 times on Windows while it opened 40 channels, 12 times with the limit
// following (run 52353730878, the same tree but for this file). An idle
// window does it too when that much stays live: 174% of a core on
// 2026-12-19 (run 50432007880), before c160f7e5b let dead plugin views go.
//
// So memoryLimit is only the floor. After each collection the limit is set
// to leave the heap room to grow by half of what that collection found
// live, whatever its size: near the floor the collector still runs sooner
// than GOGC alone would have it, and it never runs because of memory that
// it can't free.

// memoryLimitFor is the soft limit, floor at least, for a heap with live
// bytes marked and overhead bytes of the runtime's memory that hold no heap
// objects (span fragmentation, stacks, the runtime's structures).
func memoryLimitFor(floor, live, overhead uint64) int64 {
	return int64(max(floor, overhead+live+live/2))
}

// limitStep: a limit this close to the one set is left alone.
const limitStep = 8 << 20

// limitSamples are the figures memoryLimitFor's arguments come from, in
// this order.
func limitSamples() []metrics.Sample {
	return []metrics.Sample{
		{Name: "/gc/heap/live:bytes"},                 // marked by the last collection
		{Name: "/memory/classes/total:bytes"},         // all the runtime mapped
		{Name: "/memory/classes/heap/released:bytes"}, // … of it, given back to the OS
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/heap/free:bytes"},
	}
}

// limitOverhead is s's memory that counts toward the limit and holds no
// heap objects, as the runtime's memoryLimitHeapGoal reckons it. The
// figures are read one by one while the heap moves: never below 0.
func limitOverhead(s []metrics.Sample) uint64 {
	total := s[1].Value.Uint64()
	rest := s[2].Value.Uint64() + s[3].Value.Uint64() + s[4].Value.Uint64()
	if rest >= total {
		return 0
	}
	return total - rest
}

// followMemoryLimit sets the soft limit to floor and keeps it where
// memoryLimitFor says after every collection, until stop (tests).
// SetMemoryLimit and metrics.Read don't stop the world.
func followMemoryLimit(floor int64) (stop func()) {
	debug.SetMemoryLimit(floor)
	ran := make(chan struct{}, 1)
	quit, done := make(chan struct{}), make(chan struct{})
	afterEachGC(func() bool {
		select {
		case <-quit:
			return false
		case ran <- struct{}{}:
		default: // one is waiting; it reads the newest figures
		}
		return true
	})
	go func() {
		defer close(done)
		s := limitSamples()
		set := floor
		for {
			select {
			case <-quit:
				return
			case <-ran:
			}
			metrics.Read(s)
			if !allUint64(s) {
				return // a runtime without these metrics: the floor stays
			}
			l := memoryLimitFor(uint64(floor), s[0].Value.Uint64(), limitOverhead(s))
			if d := l - set; d > limitStep || d < -limitStep || l == floor && d != 0 {
				debug.SetMemoryLimit(l)
				set = l
			}
		}
	}()
	return func() {
		close(quit)
		<-done
	}
}

// gcSentinel is garbage at every collection (afterEachGC). It holds a
// pointer so it isn't batched with other tiny objects.
type gcSentinel struct{ f func() bool }

// afterEachGC runs f after every collection until f says false, on the
// runtime's finalizer goroutine: f must not block.
func afterEachGC(f func() bool) {
	var again func(*gcSentinel)
	again = func(s *gcSentinel) {
		if s.f() {
			runtime.SetFinalizer(s, again)
		}
	}
	runtime.SetFinalizer(&gcSentinel{f: f}, again)
}
