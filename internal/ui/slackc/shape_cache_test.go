package slackc

import (
	"fmt"
	"testing"

	"gioui.org/font"
	"golang.org/x/image/math/fixed"

	"github.com/some-du6e/clack/internal/ui/theme"
)

func TestShapeCacheEmboldenedAndBounded(t *testing.T) {
	sh := theme.NewShaperFor(false)
	t.Cleanup(func() { theme.ForgetShaper(sh) })

	k := faceKey{sh: sh, f: theme.Font(font.Normal), size: fixed.I(15)}
	w := word(k, "synthetic")
	ep, ok := w.emboldenedOf(sh, 0.45)
	if !ok {
		t.Fatal("expected theme.EmboldenedShape to succeed for Lato word")
	}
	if ep2, ok2 := w.emboldenedOf(sh, 0.45); !ok2 || ep2 != ep {
		t.Fatal("expected cached emboldened path on repeat call")
	}

	// Filling the word cache with many unique synthetic words must rotate and
	// stay bounded near maxShapedWordBytes rather than growing unboundedly.
	for i := 0; i < 6000; i++ {
		sw := word(k, fmt.Sprintf("word-%05d-synthetic", i))
		sw.emboldenedOf(sh, 0.45)
		if shapeCache.bytes > maxShapedWordBytes+(1<<20) {
			t.Fatalf("shapeCache.bytes = %d, exceeded budget %d", shapeCache.bytes, maxShapedWordBytes)
		}
	}
}

func TestDropRootReleasesRetainedState(t *testing.T) {
	in := &inst{
		root:     newRoot(),
		name:     "SyntheticBox",
		slots:    map[string]int64{},
		view:     NewView(1),
		raw:      []byte(`{"t":"div"}`),
		hmsg:     Props{"text": "synthetic"},
		prefixes: map[string]bool{".x": true},
		pbuf:     []byte(".x"),
		draws:    []drawRec{{clock: &mainClock, frame: 1}},
	}
	nodes := []*Node{{Tag: "div"}}
	in.tree.Store(&nodes)
	rootsMu.Lock()
	roots[in.root] = in
	rootsMu.Unlock()

	dropRoot(in, nil)

	if in.view != nil || in.tree.Load() != nil || in.raw != nil || in.hmsg != nil ||
		in.slots != nil || in.prefixes != nil || in.pbuf != nil || in.draws != nil {
		t.Fatalf("dropRoot left retained references on unmounted inst: %+v", in)
	}
}
