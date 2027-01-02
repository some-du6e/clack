package richview

import (
	"runtime"
	"testing"
	"time"
	"weak"

	"gioui.org/layout"
	"gioui.org/op"

	"github.com/some-du6e/clack/internal/ui/slackc"
)

// rootBridge notes the root each row was given.
type rootBridge struct {
	clickBridge
	roots []uint64
}

func (b *rootBridge) Render(root uint64, _ string, _ []byte) { b.roots = append(b.roots, root) }

// A message body drawn inside a plugin's tree doesn't keep the tree once the
// plugin's root is gone. Each body held the element it was last laid out in,
// and through it the tree, its boxes and their View: every message drawn in a
// session kept its plugins' trees.
func TestBodyLetsPluginTreeGo(t *testing.T) {
	b := &rootBridge{}
	slackc.SetBridge(b)
	slackc.SetPatched([]string{"ScopeRow"})
	slackc.SetStyle("test:scope", `.x-scope .p-rich_text_section { color: #ff0000 }`)
	t.Cleanup(func() {
		slackc.RemoveStyle("test:scope")
		slackc.Reset()
		slackc.SetBridge(nil)
	})
	st := newTestStyle()
	bodies := map[string]*View{"one": New(doc(para(txt("first body"))), Options{}), "two": New(doc(para(txt("second body"))), Options{})}
	trees := map[string]weak.Pointer[slackc.Node]{}
	ops := new(op.Ops)
	draw := func() {
		ops.Reset()
		gtx := testGtx(ops, 400)
		slackc.Frame(gtx)
		for _, k := range []string{"one", "two"} { // the second's element takes the first's places on the CSS stack
			slackc.Render(gtx, "ScopeRow", slackc.Props{"$key": k}, func(gtx layout.Context, p slackc.Props) layout.Dimensions {
				if e, ok := slackc.PropChildren(p); ok {
					trees[k] = weak.Make(e.Nodes[0])
				}
				row := rowDef.Enter(gtx, 0, 0)
				defer row.Leave()
				return bodies[k].Layout(gtx, st, &recHandler{})
			})
		}
	}
	draw()
	if len(b.roots) != 2 {
		t.Fatalf("%d roots rendered, want 2", len(b.roots))
	}
	for i, root := range b.roots {
		k := string(rune('1' + i))
		if err := slackc.Deliver(root, []byte(`[{"t":"div","k":1`+k+`,"p":{"className":"x-scope"},"c":[{"t":"@","n":"ScopeRow","k":2`+k+`,"c":[{"t":"span","k":3`+k+`}]}]}]`)); err != nil {
			t.Fatal(err)
		}
	}
	draw()
	draw()
	if len(trees) != 2 || trees["one"].Value() == nil {
		t.Fatal("the rows weren't drawn in their plugin's trees")
	}
	red := false
	bodies["one"].Runs(func(r Run) { red = red || r.Color.R == 0xff && r.Color.G == 0 })
	if !red {
		t.Error("the plugin's rule didn't reach the body")
	}
	if n := slackc.RemountKeyed("one"); n != 1 {
		t.Fatalf("unmounted %d rows, want 1", n)
	}
	for dl := time.Now().Add(5 * time.Second); trees["one"].Value() != nil && time.Now().Before(dl); {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	if trees["one"].Value() != nil {
		t.Error("the body still holds the unmounted tree")
	}
	runtime.KeepAlive(bodies)
}
