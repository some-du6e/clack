package ui

import (
	"fmt"
	"testing"

	"github.com/some-du6e/clack/internal/ui/canvasview"
)

// Synthetic fixtures only.

func TestNoteDeliveryDoesNotLeakRootsAfterReveal(t *testing.T) {
	a := &App{}
	a.noteDelivery(101)
	a.noteDelivery(102)
	count := func() int {
		n := 0
		a.rv.roots.Range(func(_, _ any) bool { n++; return true })
		return n
	}
	if n := count(); n != 2 {
		t.Fatalf("before reveal: roots = %d, want 2", n)
	}

	// Reveal finishes when there is no blocker (no login, no data).
	if a.revealFrame() {
		t.Fatalf("expected revealFrame to complete")
	}
	if n := count(); n != 0 {
		t.Fatalf("after reveal: roots = %d, want 0 (cleared)", n)
	}

	for r := uint64(200); r < 300; r++ {
		a.noteDelivery(r)
	}
	if n := count(); n != 0 {
		t.Fatalf("post-reveal deliveries leaked %d entries into rv.roots", n)
	}
	if a.rv.deliveries.Load() != 102 {
		t.Fatalf("deliveries = %d, want 102", a.rv.deliveries.Load())
	}
}

func TestCanvasTabCacheBounded(t *testing.T) {
	c := &canvasTabCache{views: map[string]*canvasview.View{}}
	for i := 0; i < maxCanvasTabs+5; i++ {
		key := fmt.Sprintf("C%02d/F%02d", i, i)
		c.views[key] = &canvasview.View{}
		c.touch(key)
	}
	if len(c.views) != maxCanvasTabs || len(c.order) != maxCanvasTabs {
		t.Fatalf("cache size = %d/%d, want %d", len(c.views), len(c.order), maxCanvasTabs)
	}
	if _, ok := c.views["C00/F00"]; ok {
		t.Fatalf("expected oldest canvas tab C00/F00 to be evicted")
	}
	newest := fmt.Sprintf("C%02d/F%02d", maxCanvasTabs+4, maxCanvasTabs+4)
	if _, ok := c.views[newest]; !ok {
		t.Fatalf("expected newest canvas tab %s to remain", newest)
	}
}
