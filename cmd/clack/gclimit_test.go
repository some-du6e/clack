package main

import (
	"runtime"
	"runtime/debug"
	"testing"
	"time"
)

func TestMemoryLimitFor(t *testing.T) {
	const mb = 1 << 20
	for _, c := range []struct {
		live, overhead uint64
		want           int64
	}{
		{60 * mb, 30 * mb, memoryLimit},  // a fresh start: the floor
		{300 * mb, 60 * mb, memoryLimit}, // 510 MB: still the floor
		{470 * mb, 70 * mb, 775 * mb},    // the scale session's idle heap
		{1000 * mb, 100 * mb, 1600 * mb}, // however much is live
	} {
		if got := memoryLimitFor(memoryLimit, c.live, c.overhead); got != c.want {
			t.Errorf("live %d MB, overhead %d MB: limit %d MB, want %d MB", c.live/mb, c.overhead/mb, got/mb, c.want/mb)
		}
	}
}

type gcNode struct {
	next *gcNode
	_    [112]byte
}

// A live heap past the floor must not keep the collector running: with the
// limit fixed there, the same small allocations collect over and over.
func TestMemoryLimitFollowsLiveHeap(t *testing.T) {
	const floor = 64 << 20
	var live *gcNode
	for i := 0; i < 100<<20/128; i++ { // 100 MB live, all of it scanned
		live = &gcNode{next: live}
	}
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(-1))
	defer debug.SetGCPercent(debug.SetGCPercent(defaultGCPercent))

	var sink []byte
	churn := func() uint32 { // 32 MB of garbage over half a second or so
		runtime.GC()
		time.Sleep(50 * time.Millisecond) // the limit's goroutine reads the collection
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		for i := 0; i < 512; i++ {
			sink = make([]byte, 64<<10)
			time.Sleep(time.Millisecond)
		}
		runtime.ReadMemStats(&b)
		return b.NumGC - a.NumGC
	}

	debug.SetMemoryLimit(floor)
	fixed := churn()
	stop := followMemoryLimit(floor)
	followed := churn()
	stop()
	runtime.KeepAlive(live)
	runtime.KeepAlive(sink)
	t.Logf("collections over 32 MB of garbage: fixed limit %d, following %d", fixed, followed)
	if fixed < 4 {
		t.Fatalf("the fixed limit collected %d times: the test no longer reaches the limit", fixed)
	}
	if followed > 2 {
		t.Fatalf("%d collections with the limit following the live heap, want 2 at most", followed)
	}
}
