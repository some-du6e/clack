package popups

import (
	"encoding/json"
	"image"
	"sync"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/ui/slackc"
)

type gifSwitchBridge struct {
	mu      sync.Mutex
	renders []gifRenderCall
}

type gifRenderCall struct {
	root  uint64
	name  string
	props map[string]any
}

func (b *gifSwitchBridge) Render(root uint64, name string, props []byte) {
	var p map[string]any
	_ = json.Unmarshal(props, &p)
	b.mu.Lock()
	b.renders = append(b.renders, gifRenderCall{root: root, name: name, props: p})
	b.mu.Unlock()
}

func (b *gifSwitchBridge) RenderFn(uint64, int64, []byte)              {}
func (b *gifSwitchBridge) Unmount(uint64)                              {}
func (b *gifSwitchBridge) Dispatch(int64, []byte)                      {}
func (b *gifSwitchBridge) Call(int64, []byte, func([]byte, error))     {}
func (b *gifSwitchBridge) SetRects(map[int64][4]float32)               {}
func (b *gifSwitchBridge) SetViewport(float32, float32, float32, bool) {}

func (b *gifSwitchBridge) last() gifRenderCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.renders) == 0 {
		return gifRenderCall{}
	}
	return b.renders[len(b.renders)-1]
}

// TestGifProviderSwitchKeepsQuery verifies that switching between BetterGifs's
// custom providers (Tenor/KLIPY) and Slack's native Giphy view (<Original>)
// preserves the user's typed search query in both directions, without letting
// the Favorites tab clobber it.
func TestGifProviderSwitchKeepsQuery(t *testing.T) {
	h := mkHost(t)
	br := &gifSwitchBridge{}
	slackc.SetBridge(br)
	slackc.SetPatched([]string{"GifPicker"})
	t.Cleanup(func() {
		slackc.SetPatched(nil)
		slackc.SetBridge(nil)
	})

	p := NewEmojiPickerAt(h, image.Pt(400, 700), nil)
	p.setGifMode(true)
	p.gif.started = true // no network fetch needed

	var ops op.Ops
	now := time.Unix(2000, 0)
	frame := func() {
		ops.Reset()
		now = now.Add(20 * time.Millisecond)
		gtx := layout.Context{
			Ops:         &ops,
			Now:         now,
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(1000, 800)),
		}
		p.Layout(gtx)
	}

	// 1. Mount GifPicker on Tenor with user query "synth cat".
	frame()
	r1 := br.last()
	if r1.root == 0 || r1.name != "GifPicker" {
		t.Fatalf("expected GifPicker render, got %+v", r1)
	}
	tenorTree := []byte(`[{"t":"div","k":1,"p":{"className":"slick-bg"},"c":[{"t":"input","k":2,"p":{"type":"search","aria-label":"Search GIFs on Tenor","value":"synth cat"}}]}]`)
	if err := slackc.Deliver(r1.root, tenorTree); err != nil {
		t.Fatal(err)
	}
	frame()
	if p.gif.pluginQuery != "synth cat" || !p.gif.pluginSeen {
		t.Fatalf("pluginQuery = %q (seen=%v), want %q", p.gif.pluginQuery, p.gif.pluginSeen, "synth cat")
	}

	// 2. Switch provider Tenor -> Giphy (<Original>): native search adopts "synth cat".
	giphyTree := []byte(`[{"t":"div","k":1,"p":{"className":"slick-bg"},"c":[{"t":"@","n":"GifPicker","k":3,"p":{"emojiSearchQuery":""}}]}]`)
	if err := slackc.Deliver(r1.root, giphyTree); err != nil {
		t.Fatal(err)
	}
	frame()
	if got := p.gif.ed.Text(); got != "synth cat" || p.gif.typed != "synth cat" {
		t.Fatalf("after Tenor->Giphy: ed=%q typed=%q, want %q", got, p.gif.typed, "synth cat")
	}

	// 3. Edit Giphy search to "synth dog", toggle Favorites and back: must stay "synth dog".
	p.gif.ed.SetText("synth dog")
	p.gif.typed = "synth dog"
	frame()
	favTree := []byte(`[{"t":"div","k":1,"p":{"className":"slick-bg"},"c":[{"t":"input","k":4,"p":{"type":"search","aria-label":"Search favorite GIFs","value":""}}]}]`)
	if err := slackc.Deliver(r1.root, favTree); err != nil {
		t.Fatal(err)
	}
	frame()
	if err := slackc.Deliver(r1.root, giphyTree); err != nil {
		t.Fatal(err)
	}
	frame()
	if got := p.gif.ed.Text(); got != "synth dog" {
		t.Fatalf("after Giphy->Favorites->Giphy: ed=%q, want %q", got, "synth dog")
	}

	// 4. Switch provider Giphy -> Tenor (whose stale input still holds "synth cat"):
	// EmojiPicker must remount GifPicker with emojiSearchQuery="synth dog".
	if err := slackc.Deliver(r1.root, tenorTree); err != nil {
		t.Fatal(err)
	}
	frame() // detects transition and bumps keyGen
	frame() // mounts new root with updated emojiSearchQuery
	r2 := br.last()
	if r2.root == r1.root {
		t.Fatalf("expected fresh GifPicker root on Giphy->Tenor switch, still root %d", r2.root)
	}
	if got, _ := r2.props["emojiSearchQuery"].(string); got != "synth dog" {
		t.Fatalf("remounted emojiSearchQuery = %q, want %q", got, "synth dog")
	}
}
