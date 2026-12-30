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

// Go is told of every listener the tree it gets doesn't list, so a pointer
// crossing nothing listens to can wait for the next frame: the window's and
// document's, the ones on a root's container, and a script asking for :hover.
func TestCrossingListenersGoCantSee(t *testing.T) {
	r := newTest(t)
	rec := newRecv()
	renderJS(t, r, r.NewRoot(rec.cb(t)), `React.createElement('b', { className: 'inner' }, 'x')`)
	rec.next(t)
	for _, c := range []struct{ typ, on, off string }{
		{"mouseover", `window.addEventListener('mouseover', f)`, `window.removeEventListener('mouseover', f)`},
		{"mouseleave", `document.addEventListener('mouseleave', f)`, `document.removeEventListener('mouseleave', f)`},
		{"mouseout", `window.onmouseout = f`, `window.onmouseout = null`},
		{"pointerover", `document.onpointerover = f`, `document.onpointerover = null`},
		{"pointerenter", `box.addEventListener('pointerenter', f)`, `box.removeEventListener('pointerenter', f)`},
		{"mouseenter", `box.onmouseenter = f`, `box.onmouseenter = null`},
	} {
		js := func(s string) {
			evalString(t, r, `globalThis.f ??= () => {}; globalThis.box ??= document.querySelector('.inner')?.parentNode ?? [...__jr.roots.values()][0]; `+s+`; ''`)
		}
		if r.WantsEvent(c.typ) {
			t.Errorf("%s: heard before anything listens", c.typ)
		}
		js(c.on)
		if !r.WantsEvent(c.typ) {
			t.Errorf("%s: Go doesn't know %s", c.typ, c.on)
		}
		js(c.off)
		if r.WantsEvent(c.typ) {
			t.Errorf("%s: still heard after %s", c.typ, c.off)
		}
	}
	if r.WantsEvent(":hover") {
		t.Error("a script asked for :hover before any did")
	}
	evalString(t, r, `String(document.querySelector(':hover'))`)
	if !r.WantsEvent(":hover") {
		t.Error("a script asked for :hover and Go doesn't know")
	}
}
