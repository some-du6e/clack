package slackc

import "gioui.org/layout"

// PartRoots are the patched roots one part of a frame drew, for a pane drawn
// again from its last ops (ui's kept panes): they still count as drawn, or
// the sweep would unmount them under it.
type PartRoots struct{ ins []*inst }

// partRoots is where the roots drawn now are noted (UI goroutine).
var partRoots *PartRoots

// BeginPart notes the roots drawn until EndPart in p. One at a time.
func BeginPart(p *PartRoots) {
	clear(p.ins)
	p.ins = p.ins[:0]
	partRoots = p
}

// EndPart ends BeginPart's part.
func EndPart() { partRoots = nil }

// Mounted reports whether every root of p is still the one drawn for its
// component.
func (p *PartRoots) Mounted() bool {
	for _, in := range p.ins {
		if insts[in.key] != in {
			return false
		}
	}
	return true
}

// Clear drops every recorded root reference so an off-screen kept pane
// does not pin unmounted instances in memory.
func (p *PartRoots) Clear() {
	clear(p.ins)
	p.ins = nil
}

// Redrawn counts p's roots as drawn in the frame at t.
func (p *PartRoots) Redrawn(gtx layout.Context) {
	t := now(gtx)
	for _, in := range p.ins {
		in.drawn(t)
	}
}

// StackKey identifies the elements around what is laid out now, and their
// styles: the same key, the same inherited CSS.
func StackKey() uint64 {
	_, _, k := stackParent()
	return k
}
