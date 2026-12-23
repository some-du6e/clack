package ui

// Adjacent custom emoji in the header topic touch, as Slack's do: .c-emoji
// is its size (16px, emojiSize SMALL, in the topic) with no margin, so
// tiles drawn to join up join. Synthetic emoji and images.

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

func TestHeaderTopicEmojiTouch(t *testing.T) {
	e := modelEmojiEnv(t)
	e.settle(100 * time.Millisecond) // the shaper

	tile := color.NRGBA{0x6c, 0x4a, 0xd8, 0xff}
	src := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for i := 0; i < len(src.Pix); i += 4 {
		copy(src.Pix[i:], []byte{tile.R, tile.G, tile.B, tile.A})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	e.a.images = imgcache.New(func(context.Context, string) ([]byte, error) { return buf.Bytes(), nil }, "", nil)

	const url = "https://emoji.test/tile.png"
	em := richtext.Span{Kind: richtext.Emoji, ID: "tile", URL: url}
	conv := &convInfo{TopicSpans: []richtext.Span{em, em, em}}

	for _, scale := range []float32{1, 1.25} {
		var ops op.Ops
		const w, h = 200, 40
		gtx := layout.Context{Ops: &ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
			Constraints: layout.Exact(image.Pt(w, h))}
		es := topicEmojiSize(gtx)
		e.until("the tile's image", 5*time.Second, func() bool {
			_, ok := e.a.images.Get(url, es)
			return ok
		})
		if got := e.a.headerTopicWidth(gtx, conv); got != 3*es {
			t.Errorf("at %vx: three emoji measure %dpx, want %d", scale, got, 3*es)
		}
		bg := color.NRGBA{0xff, 0xff, 0xff, 0xff}
		paint.FillShape(&ops, bg, clip.Rect{Max: image.Pt(w, h)}.Op())
		e.a.inlineSpansEmoji(gtx, conv.TopicSpans, 13, es, color.NRGBA{A: 0xff}, h)
		img := pixeltest.Render(t, w, h, &ops)
		for x := 0; x < 3*es; x++ {
			c := img.RGBAAt(x, h/2)
			if d := int(c.G) - int(tile.G); d < -24 || d > 24 {
				t.Errorf("at %vx: a gap in the emoji run at x %d: %v", scale, x, c)
				break
			}
		}
	}
}
