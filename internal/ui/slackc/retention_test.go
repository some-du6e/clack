package slackc

import (
	"testing"

	"github.com/some-du6e/clack/internal/ui/slackc/css"
)

// hostedUnder counts cached native elements whose ancestry reaches v.
func hostedUnder(v *View) int {
	nsMu.Lock()
	defer nsMu.Unlock()
	n := 0
	for _, m := range []map[nsKey]*nativeStyle{nsCache, nsPrev} {
		for _, ns := range m {
			if ns.el.view == v {
				n++
			}
		}
	}
	return n
}

// A cached native element under a view's box holds that box, and through
// it the tree and the View: a restyle (every new tree) and a Close drop it.
func TestNativeStylesLetViewsGo(t *testing.T) {
	defer func() { stack = stack[:0] }()
	SetStyle("test:retention", `.c-outer .c-inner { color: red }`)
	defer RemoveStyle("test:retention")
	g := ctx()
	outer, inner := Class("c-outer"), Class("c-inner")
	v := NewView(9100)
	draw := func(key uint64) {
		b := &box{v: v, kind: kElem, n: &Node{T: "div"}}
		st := css.Initial(cssEnv().Fg)
		pushHost(b, &st, 0, key)
		o := outer.Enter(g, 0, 0)
		i := inner.Enter(g, 0, 0) // nested: reaches the box through outer
		i.Leave()
		o.Leave()
		popHost()
	}
	draw(9100)
	if n := hostedUnder(v); n != 2 {
		t.Fatalf("%d cached elements under the view, want 2", n)
	}
	v.restyle()
	if n := hostedUnder(v); n != 0 {
		t.Errorf("after a restyle: %d cached elements still hold the old tree", n)
	}
	draw(9101)
	v.Close()
	if n := hostedUnder(v); n != 0 {
		t.Errorf("after Close: %d cached elements still hold the view", n)
	}
}

// A view that never restyles doesn't grow its list without bound.
func TestNativeStylesHostedBounded(t *testing.T) {
	v := NewView(9102)
	defer v.dropHosted()
	nsMu.Lock()
	for i := 0; i < 3*maxNativeStyles; i++ {
		v.host(nsKey{parent: uint64(i)})
	}
	n := len(v.hosted)
	nsMu.Unlock()
	if n > maxNativeStyles {
		t.Errorf("%d keys listed, want at most %d", n, maxNativeStyles)
	}
}

// A new tree keeps a replaced sub scope's address (its pointer tag), not
// the boxes it laid out.
func TestReplacedSubScopeReleasesBoxes(t *testing.T) {
	v := NewView(9103)
	host := &box{v: v, kind: kElem, n: &Node{T: "div", K: 7}}
	sc := v.sub(subKey{b: host, kind: 1}, host, nil)
	sc.boxes = []*box{{v: v}}
	sc.root.lk = sc.boxes
	v.setTree(nil)
	if sc.boxes != nil || sc.root.lk != nil || sc.host != nil {
		t.Error("the replaced tree's scope still holds its boxes")
	}
	if got := v.sub(subKey{b: host, kind: 1}, host, nil); got != sc {
		t.Error("the new tree's scope isn't at the old one's address")
	}
}
