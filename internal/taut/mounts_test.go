package taut

import (
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/jsrt"
)

// Roots rendered while JS is busy render together in one task: each gets
// its own tree, a portal the context around its host node, and a root
// rendered twice only its newest props. A render queued after something
// else JS sees stays behind it.
func TestMountsShareATask(t *testing.T) {
	h := newHarness(t)
	h.js(`globalThis.__drew = []; globalThis.__order = []
		const Ctx = React.createContext('none')
		api.patchComponent('MessageWrapper', (O) => (p) => React.createElement(Ctx.Provider, { value: 'from the wrapper' }, React.createElement(O, p)))
		api.patchComponent('MessageSender', (O) => (p) => { __order.push('sender'); return React.createElement('div', { title: React.useContext(Ctx) }, React.createElement(O, p)) })
		api.patchComponent('MessageText', (O) => (p) => { __drew.push(p.label); return React.createElement(O, p) }); return 1`)
	const parent, portal, text, late, bad = 7001, 7002, 7003, 7004, 7005
	native := findNative(h.render(parent, "MessageWrapper", map[string]any{"label": "row"}), "MessageWrapper")
	k, _ := native["k"].(float64)
	if k == 0 {
		t.Fatalf("no host node in %v", native)
	}
	r, b := h.rt(), h.tt.Bridge()

	tasks := make(chan string, 256)
	jsrt.SetTaskHook(func(x jsrt.TaskRun) {
		if strings.Contains(x.Name, "mountIn") || strings.Contains(x.Name, "renderMounts") {
			select {
			case tasks <- x.Name:
			default:
			}
		}
	})
	defer jsrt.SetTaskHook(nil)
	busy := func(queue func()) { // queue runs while the JS thread is held
		gate, held := make(chan struct{}), make(chan struct{})
		r.rt.Post(func(*jsrt.Ctx) { close(held); <-gate })
		<-held
		queue()
		close(gate)
	}
	ran := func() (n int) {
		if err := r.rt.Do(func(*jsrt.Ctx) error { return nil }); err != nil {
			t.Fatal(err)
		}
		for {
			select {
			case <-tasks:
				n++
			default:
				return n
			}
		}
	}

	busy(func() {
		b.RenderIn(portal, parent, int64(k), "MessageSender", []byte(`{"label":"nested"}`))
		b.Render(text, "MessageText", []byte(`{"label":"old"}`))
		b.Render(text, "MessageText", []byte(`{"label":"new"}`))
	})
	eventually(t, renderWait(), "both trees", func() bool { return h.rawTree(portal) != nil && h.rawTree(text) != nil })
	if n := ran(); n != 1 {
		t.Errorf("three renders queued together ran as %d tasks, want 1", n)
	}
	if s := string(h.rawTree(portal)); !strings.Contains(s, "from the wrapper") || !strings.Contains(s, `"label":"nested"`) {
		t.Errorf("the portal's tree lacks the wrapper's context or its props: %s", s)
	}
	var drew []string
	h.jsInto(`return __drew`, &drew)
	if len(drew) != 1 || drew[0] != "new" {
		t.Errorf("a root rendered twice before JS got to it drew %v, want only its newest props", drew)
	}

	// something JS sees came between: the second render doesn't pass it
	h.js(`__order.length = 0; return 1`)
	ran()
	busy(func() {
		b.Render(text, "MessageText", []byte(`{"label":"before"}`))
		r.rt.Post(func(js *jsrt.Ctx) {
			_, _ = js.Global().Get("__order").Get("push").CallThis(js.Global().Get("__order"), "between")
		})
		b.Render(late, "MessageSender", []byte(`{"label":"late"}`))
	})
	eventually(t, renderWait(), "the late tree", func() bool { return h.rawTree(late) != nil })
	if n := ran(); n != 2 {
		t.Errorf("renders with a task between them ran as %d tasks, want 2", n)
	}
	var order []string
	h.jsInto(`return __order`, &order)
	if len(order) < 2 || order[0] != "between" {
		t.Errorf("ran in the order %v, want what was queued between the renders first", order)
	}

	// props that don't parse cost only their own root
	busy(func() {
		b.Render(bad, "MessageText", []byte(`{"label":`))
		b.Render(text, "MessageText", []byte(`{"label":"beside a bad one"}`))
	})
	eventually(t, renderWait(), "the render beside the bad one", func() bool { return strings.Contains(string(h.rawTree(text)), "beside a bad one") })
	time.Sleep(50 * time.Millisecond)
	if s := h.rawTree(bad); s != nil {
		t.Errorf("the root with bad props drew %s", s)
	}
}

// A task takes a bounded share of a frame's renders, so the user's input
// waits behind a few at most.
func TestMountTasksAreBounded(t *testing.T) {
	h := newHarness(t)
	h.js(`api.patchComponent('MessageText', (O) => (p) => React.createElement(O, p)); return 1`)
	r, b := h.rt(), h.tt.Bridge()
	gate, held := make(chan struct{}), make(chan struct{})
	r.rt.Post(func(*jsrt.Ctx) { close(held); <-gate })
	<-held
	const n = 3*mountsPerTask + 1
	before := r.rt.NewestTask()
	for i := uint64(0); i < n; i++ {
		b.Render(7100+i, "MessageText", []byte(`{"label":"x"}`))
	}
	if got := r.rt.NewestTask() - before; got != 4 {
		t.Errorf("%d renders queued %d tasks, want 4", n, got)
	}
	r.rt.Post(func(*jsrt.Ctx) {}) // the last task above has room left: nothing joins it past this
	before = r.rt.NewestTask()
	big := []byte(`{"label":"` + strings.Repeat("y", mountBytesPerTask-1000) + `"}`)
	b.Render(7201, "MessageText", big)
	b.Render(7202, "MessageText", big)
	if got := r.rt.NewestTask() - before; got != 2 {
		t.Errorf("two renders with %d bytes of props each queued %d tasks, want 2", len(big), got)
	}
	close(gate)
	eventually(t, renderWait(), "every tree", func() bool {
		for i := uint64(0); i < n; i++ {
			if h.rawTree(7100+i) == nil {
				return false
			}
		}
		return h.rawTree(7201) != nil && h.rawTree(7202) != nil
	})
}
