package theme

import (
	"fmt"
	"image"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

// The label cache is bounded by the bytes its entries hold as well as by
// count: a stream of distinct labels keeps each generation in budget.
func TestLabelCacheByteBudget(t *testing.T) {
	sh := NewShaperFor(false)
	defer ForgetShaper(sh)
	lc := labelCacheFor(sh)
	gtx := layout.Context{
		Ops:         new(op.Ops),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(2000, 200)},
	}
	rotated := false
	for i := 0; i < 3000; i++ {
		gtx.Ops.Reset()
		drawText(gtx, sh, LabelOpts{Font: Font(Regular), Size: 15, MaxLines: 1},
			fmt.Sprintf("The quick brown fox %d jumps over the lazy dog %d times", i, i*7), 0)
		lc.mu.Lock()
		rotated = rotated || lc.prev != nil
		over := lc.bytes > maxLabelCacheBytes && len(lc.m) > 1
		lc.mu.Unlock()
		if over {
			t.Fatalf("label %d: a generation holds %d bytes, budget %d", i, lc.bytes, maxLabelCacheBytes)
		}
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	sum := 0
	for _, e := range lc.m {
		sum += e.bytes
	}
	if sum != lc.bytes {
		t.Errorf("the cache counts %d bytes, its labels hold %d", lc.bytes, sum)
	}
	if !rotated {
		t.Errorf("3000 labels (%d bytes in the current generation) never rotated the cache", lc.bytes)
	}
}
