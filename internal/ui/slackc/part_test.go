package slackc

import (
	"fmt"
	"image"
	"testing"

	"gioui.org/layout"
)

// A part of a frame stands while the trees it drew, and the ones it was drawn
// inside of, are the same: another root's new tree is none of its business.
func TestPartRootsSame(t *testing.T) {
	b := guardEnv(t, "Outer", "Inner", "Other")
	var trees, whole int
	prev := CurrentEnv()
	e := prev
	e.TreeChanged, e.Invalidate = func() { trees++ }, func() { whole++ }
	Init(e)
	t.Cleanup(func() { Init(prev) })

	var part PartRoots
	var checks []bool // Same at each draw of the part in the frame
	leaf := func(_ *int, gtx layout.Context, _ Props) layout.Dimensions {
		return layout.Dimensions{Size: image.Pt(20, 10)}
	}
	props := func(*int) Props { return Props{"$key": "k"} }
	frame := func() bool {
		gtx := testGtx(400, 400)
		LockFrame()
		defer UnlockFrame()
		Frame(gtx)
		checks = checks[:0]
		Component(gtx, "Outer", new(int), props, func(_ *int, gtx layout.Context, _ Props) layout.Dimensions {
			checks = append(checks, part.Same())
			BeginPart(&part)
			d := Component(gtx, "Inner", new(int), props, leaf)
			EndPart()
			return d
		})
		Component(gtx, "Other", new(int), props, leaf)
		if len(checks) == 0 {
			t.Fatal("the part wasn't drawn")
		}
		// a tree drawn for the first time draws its natives again once it
		// knows their sizes: the pane asks at the first (keptPane.at)
		return checks[0]
	}
	k := 100
	deliver := func(name string) {
		t.Helper()
		k += 2
		if err := Deliver(b.last(name), []byte(fmt.Sprintf(`[{"t":"div","k":%d,"c":[{"t":"@","n":%q,"k":%d}]}]`, k, name, k+1))); err != nil {
			t.Fatal(err)
		}
	}
	frame()
	deliver("Outer")
	frame()
	deliver("Inner")
	deliver("Other")
	frame()
	if !frame() {
		t.Fatal("nothing came and the part's roots aren't the same")
	}
	trees, whole = 0, 0
	deliver("Other")
	if trees != 1 || whole != 0 {
		t.Errorf("a component's tree: %d TreeChanged, %d Invalidate; want the first alone", trees, whole)
	}
	if !frame() {
		t.Error("another root's tree changed the part")
	}
	for _, name := range []string{"Inner", "Outer"} {
		deliver(name)
		if frame() {
			t.Errorf("%s has a new tree and the part's roots are the same (%v)", name, checks)
		}
		if frame(); !frame() {
			t.Errorf("%s's tree is drawn and the part's roots still aren't the same", name)
		}
	}
}
