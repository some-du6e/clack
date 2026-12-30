// SPDX-License-Identifier: Unlicense OR MIT

package metal

// Clack patch 73 (CLACK_PATCHES.md §73): what a frame let go of, for a
// later frame to take. A scroll brings paths and pictures in and takes as
// many out in every frame, and each was a Metal allocation and its release.

const (
	// how much the released buffers and textures may hold
	freeBufferBytes  = 4 << 20
	freeTextureBytes = 16 << 20
	// freeFrames is how many frames one waits to be taken
	freeFrames = 120
)

// freeList holds released resources by what a new one is made with (key).
// It is plain Go, so its tests run anywhere.
type freeList[K comparable] struct {
	free  []freeRes[K] // the longest released first
	bytes int64
	max   int64             // 0: it takes nothing (its device is gone)
	drop  func(ref uintptr) // releases one for good
}

type freeRes[K comparable] struct {
	key   K
	ref   uintptr
	bytes int64
	at    uint64 // the frame it was released in
}

// take hands out a resource made with k, the last one released.
func (l *freeList[K]) take(k K) (uintptr, bool) {
	for i := len(l.free) - 1; i >= 0; i-- {
		if r := l.free[i]; r.key == k {
			l.free = append(l.free[:i], l.free[i+1:]...)
			l.bytes -= r.bytes
			return r.ref, true
		}
	}
	return 0, false
}

// put takes over a resource released in frame at.
func (l *freeList[K]) put(k K, ref uintptr, bytes int64, at uint64) {
	if bytes > l.max {
		l.drop(ref)
		return
	}
	l.free = append(l.free, freeRes[K]{key: k, ref: ref, bytes: bytes, at: at})
	l.bytes += bytes
	n := 0
	for l.bytes > l.max {
		l.bytes -= l.free[n].bytes
		n++
	}
	l.dropFirst(n)
}

// age drops the resources nothing took for freeFrames frames.
func (l *freeList[K]) age(now uint64) {
	n := 0
	for n < len(l.free) && now-l.free[n].at > freeFrames {
		l.bytes -= l.free[n].bytes
		n++
	}
	l.dropFirst(n)
}

// clear drops them all.
func (l *freeList[K]) clear() {
	l.bytes = 0
	l.dropFirst(len(l.free))
	l.free = nil
}

// dropFirst drops the first n, already taken off bytes.
func (l *freeList[K]) dropFirst(n int) {
	if n == 0 {
		return
	}
	for _, r := range l.free[:n] {
		l.drop(r.ref)
	}
	l.free = append(l.free[:0], l.free[n:]...)
}

// bufferClass is the size a pooled buffer of size bytes is made with: the
// next power of two, so paths of about the same size share buffers.
func bufferClass(size int) int {
	c := 8192
	for c < size {
		c *= 2
	}
	return c
}
