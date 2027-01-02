package slackc

import (
	"slices"

	"gioui.org/layout"
)

// PartRoots are the patched roots one part of a frame drew, for a pane drawn
// again from its last ops (ui's kept panes): they still count as drawn, or
// the sweep would unmount them under it. outer are the ones it was drawn
// inside of.
type PartRoots struct{ roots, outer []drawnRoot }

// drawnRoot is a patched root and the tree it was drawn with (nil: its native
// alone, JS's answer still out).
type drawnRoot struct {
	in   *inst
	tree *[]*Node
}

var (
	// partRoots is where the roots drawn now are noted (UI goroutine).
	partRoots *PartRoots
	// drawing are the roots whose trees are being laid out now, outermost
	// first (UI goroutine).
	drawing []drawnRoot
)

// BeginPart notes the roots drawn until EndPart in p. One at a time.
func BeginPart(p *PartRoots) {
	p.Clear()
	p.outer = append(p.outer, drawing...)
	partRoots = p
}

// EndPart ends BeginPart's part.
func EndPart() { partRoots = nil }

// Same reports whether every root of p is still the one drawn for its
// component and has the tree it was drawn with, and p would be drawn inside
// the same trees as before.
func (p *PartRoots) Same() bool {
	for _, r := range p.roots {
		if insts[r.in.key] != r.in || r.in.tree.Load() != r.tree {
			return false
		}
	}
	return slices.Equal(p.outer, drawing)
}

// Clear drops every recorded root reference so an off-screen kept pane
// does not pin unmounted instances in memory.
func (p *PartRoots) Clear() {
	clear(p.roots)
	clear(p.outer)
	p.roots, p.outer = p.roots[:0], p.outer[:0]
}

// Redrawn counts p's roots as drawn in the frame at t.
func (p *PartRoots) Redrawn(gtx layout.Context) {
	t := now(gtx)
	for _, r := range p.roots {
		r.in.drawn(t)
	}
}

// StackKey identifies the elements around what is laid out now, and their
// styles: the same key, the same inherited CSS.
func StackKey() uint64 {
	_, _, k := stackParent()
	return k
}
