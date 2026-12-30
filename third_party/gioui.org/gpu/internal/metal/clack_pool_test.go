// SPDX-License-Identifier: Unlicense OR MIT

package metal

import (
	"slices"
	"testing"
)

func TestClackFreeList(t *testing.T) {
	var dropped []uintptr
	l := freeList[int]{max: 100, drop: func(r uintptr) { dropped = append(dropped, r) }}
	check := func(what string, bytes int64, free int, want ...uintptr) {
		t.Helper()
		if l.bytes != bytes || len(l.free) != free || !slices.Equal(dropped, want) {
			t.Errorf("%s: %d bytes in %d resources, dropped %v; want %d in %d, dropped %v", what, l.bytes, len(l.free), dropped, bytes, free, want)
		}
		dropped = nil
	}
	if _, ok := l.take(1); ok {
		t.Error("an empty list handed something out")
	}
	l.put(1, 11, 30, 1)
	l.put(2, 21, 30, 2)
	l.put(1, 12, 30, 3)
	check("three put", 90, 3)
	if r, ok := l.take(1); !ok || r != 12 {
		t.Errorf("took %d, %v; want the last released of its kind, 12", r, ok)
	}
	if _, ok := l.take(3); ok {
		t.Error("took a kind never put")
	}
	check("one taken", 60, 2)
	l.put(3, 31, 60, 4) // over by 20: the oldest goes
	check("over the limit", 90, 2, 11)
	l.put(4, 41, 101, 4)
	check("bigger than the limit", 90, 2, 41)
	l.age(2 + freeFrames)
	check("not old yet", 90, 2)
	l.age(3 + freeFrames)
	check("one too old", 60, 1, 21)
	l.clear()
	check("cleared", 0, 0, 31)
	for _, c := range []struct{ size, class int }{{4097, 8192}, {8192, 8192}, {8193, 16384}, {100000, 131072}} {
		if got := bufferClass(c.size); got != c.class {
			t.Errorf("bufferClass(%d) = %d, want %d", c.size, got, c.class)
		}
	}
}
