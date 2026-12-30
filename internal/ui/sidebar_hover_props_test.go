package ui

import (
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/io/pointer"

	"github.com/some-du6e/clack/internal/taut"
	"github.com/some-du6e/clack/internal/ui/slackc"
)

// sbHoverPlugin patches the sidebar row's component name and draws it
// unchanged.
func sbHoverPlugin(id, name string) string {
	return strings.NewReplacer("ReactionSlick", id, `"Reaction"`, `"`+name+`"`).Replace(svReactionPlugin)
}

// sentProps records the components Go renders in JS, with their props.
type sentProps struct {
	*taut.Bridge
	mu   sync.Mutex
	sent []string // "name props"
}

func (b *sentProps) add(name string, props []byte) {
	b.mu.Lock()
	b.sent = append(b.sent, name+" "+string(props))
	b.mu.Unlock()
}

func (b *sentProps) Render(root uint64, name string, props []byte) {
	b.add(name, props)
	b.Bridge.Render(root, name, props)
}

func (b *sentProps) RenderIn(root, parent uint64, k int64, name string, props []byte) {
	b.add(name, props)
	b.Bridge.RenderIn(root, parent, k, name, props)
}

// take returns the renders sent since the last take.
func (b *sentProps) take() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.sent
	b.sent = nil
	return out
}

// The pointer crossing the sidebar renders no row's plugins again
// (ChatTabs patches ConnectedChannel): the suffix's displayAsHovered, the
// only prop that says a row is hovered, goes out only while a plugin
// patches the suffix, and then it does.
func TestSidebarHoverRendersNoRowPlugin(t *testing.T) {
	e := newSVIn(t, "")
	e.installCode("RowSlick", sbHoverPlugin("RowSlick", "ConnectedChannel"))
	e.until(5*time.Second, "ConnectedChannel patched", func() bool { return slackc.Patched("ConnectedChannel") })
	b := &sentProps{Bridge: e.a.Taut().Bridge()}
	slackc.SetBridge(b)

	settled := func() {
		t.Helper()
		quiet := 0
		e.until(8*time.Second, "the rows settled", func() bool {
			if len(b.take()) > 0 || e.tree(`"n":"ConnectedChannel"`, svRandom) == "" {
				quiet = 0
				return false
			}
			quiet++
			return quiet > 10
		})
	}
	cross := func() (sent []string) {
		t.Helper()
		for _, ch := range []string{svRandom, ttGen, svDM, svRandom} {
			p, ok := e.rowPos(ch)
			if !ok {
				t.Fatalf("no sidebar row for %s", ch)
			}
			e.clock += time.Second
			e.rt.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: e.clock})
			for i := 0; i < 4; i++ {
				e.frame()
			}
			hov := false
			for i := range e.a.sidebar.rows {
				if r := &e.a.sidebar.rows[i]; r.kind == sbConv && r.key == ch {
					btn := r.btn
					if btn == nil {
						btn = e.a.clicks.get("sbr." + r.key)
					}
					hov = btn.Hovered()
				}
			}
			if !hov {
				t.Fatalf("the pointer on %s's row doesn't hover it: the test checks nothing", ch)
			}
		}
		for _, s := range b.take() {
			if name, _, _ := strings.Cut(s, " "); name == "ConnectedChannel" || name == "BaseChannelSuffix" {
				sent = append(sent, s)
			}
		}
		return sent
	}

	settled()
	if sent := cross(); len(sent) != 0 {
		t.Errorf("the pointer crossing rows rendered %d of their components in JS again, first %.300s", len(sent), sent[0])
	}

	e.installCode("SuffixSlick", sbHoverPlugin("SuffixSlick", "BaseChannelSuffix"))
	e.until(5*time.Second, "BaseChannelSuffix patched", func() bool { return slackc.Patched("BaseChannelSuffix") })
	settled()
	on := false
	for _, s := range cross() {
		on = on || strings.Contains(s, `"displayAsHovered":true`)
	}
	if !on {
		t.Error("a plugin patching BaseChannelSuffix is never told its row is hovered")
	}
}
