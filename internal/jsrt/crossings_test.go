package jsrt

import (
	"strings"
	"testing"
)

// The events that say the pointer crossed a box go no further than the
// lookup when nothing on the node's path handles their type; whatever does
// handle one still hears it, wherever on the path it is and however it was
// attached, and :hover follows the pointer either way.
func TestCrossingEventsReachWhoListens(t *testing.T) {
	r := newTest(t)
	rec := newRecv()
	renderJS(t, r, r.NewRoot(rec.cb(t)), `
globalThis.got = [];
globalThis.hear = (n) => (ev) => { got.push(n + ' ' + ev.type) };
React.createElement('div', { className: 'outer', onMouseOver: hear('react'), onPointerEnterCapture: hear('react capture') },
  React.createElement('b', { className: 'inner' }, 'x'))`)
	ns := rec.next(t)
	by := func(class string) int {
		n := find(ns, func(n node) bool { return n.P["className"] == class })
		if n == nil || n.K == 0 {
			t.Fatalf("no .%s in %+v", class, ns)
		}
		return n.K
	}
	outer, inner := by("outer"), by("inner")
	send := func(k int, types ...string) string {
		t.Helper()
		for _, typ := range types {
			r.DispatchEvent(k, []byte(`{"type":"`+typ+`","clientX":4,"clientY":4,"buttons":0,"target":{},"rects":{}}`))
		}
		return evalString(t, r, `got.splice(0).join(', ')`)
	}
	all := []string{"mouseleave", "pointerleave", "mouseout", "mouseover", "mouseenter", "pointerenter"}

	if got, want := send(inner, all...), "react mouseover"; got != want {
		t.Errorf("on the inner node React's props heard %q, want %q", got, want)
	}
	if got, want := send(outer, all...), "react mouseover, react capture pointerenter"; got != want {
		t.Errorf("on the outer node React's props heard %q, want %q", got, want)
	}
	if got := evalString(t, r, `String(document.querySelector('.outer') === null) + ' ' + __jr.byK(`+itoa(outer)+`).matches(':hover')`); !strings.HasSuffix(got, "true") {
		t.Errorf("the node the pointer entered isn't :hover: %s", got)
	}

	for _, c := range []struct{ name, on, off, want string }{
		{"window", `window.addEventListener('mouseout', f)`, `window.removeEventListener('mouseout', f)`, "l mouseout"},
		{"window capture", `window.addEventListener('mouseleave', f, true)`, `window.removeEventListener('mouseleave', f, true)`, "l mouseleave"},
		{"document", `document.addEventListener('pointerout', f)`, `document.removeEventListener('pointerout', f)`, "l pointerout"},
		{"a property", `__jr.byK(K).onmouseleave = f`, `__jr.byK(K).onmouseleave = null`, "l mouseleave"},
		{"the node", `__jr.byK(K).addEventListener('pointerleave', f)`, `__jr.byK(K).removeEventListener('pointerleave', f)`, "l pointerleave"},
	} {
		js := func(s string) {
			evalString(t, r, `globalThis.f ??= hear('l'); `+strings.ReplaceAll(s, "(K)", "("+itoa(inner)+")")+`; ''`)
		}
		types := []string{"mouseleave", "pointerleave", "mouseout", "pointerout"}
		js(c.on)
		if got := send(inner, types...); got != c.want {
			t.Errorf("a listener on %s heard %q, want %q", c.name, got, c.want)
		}
		js(c.off)
		if got := send(inner, types...); got != "" {
			t.Errorf("a listener taken off %s heard %q", c.name, got)
		}
	}
}
