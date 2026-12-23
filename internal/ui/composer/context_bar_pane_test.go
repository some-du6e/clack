package composer

import (
	"image"
	"testing"
	"time"
)

// ownBar is OwlMode in an owl thread: BaseContextBarV2 draws a bar of the
// plugin's own instead of its Original, under a patched InputContainer.
const ownBar = `(() => {
const TautPlugin = globalThis.TautPlugin
class OwnBar extends TautPlugin {
  static id = 'OwnBar'
  static pluginName = 'Own Bar'
  static description = 'replaces the context bar (test)'
  static authors = ['test']
  static defaultConfig = { enabled: true }
  start() {
    const R = globalThis.React
    this.api.patchComponent('InputContainer', (Original) => (props) => R.createElement(Original, { ...props }))
    this.api.patchComponent('BaseContextBarV2', () => () =>
      R.createElement('div', { className: 'p-context_bar_v2' }, 'synthetic bar'))
  }
  stop() {}
}
return OwnBar
})()`

// A plugin's own context bar leaves no BaseContextBarV2 slot in the pane's
// children. It is still the bar: inside the thread's 16px margins, right
// over the box.
func TestPluginContextBarOverThreadBox(t *testing.T) {
	g := newTBRig(t, tbCase{name: "own context bar", thread: true, plugins: []string{ownBar},
		patched: []string{"InputContainer"}}, 500)
	deadline := time.Now().Add(10 * time.Second)
	for !g.c.barDrawn || g.c.top <= 0 {
		if time.Now().After(deadline) {
			g.e.dumpTrees()
			t.Fatalf("no context bar over the box: drawn %v, top %d", g.c.barDrawn, g.c.top)
		}
		g.frame()
		time.Sleep(5 * time.Millisecond)
	}
	g.settle()
	if b := g.c.BoxRect().Sub(g.c.Origin); b.Min.X != 16 || b.Max.X != 500-16 || b.Min.Y != g.c.top {
		t.Errorf("box %v under a bar ending at %d, want x %v", b, g.c.top, image.Pt(16, 500-16))
	}
}
