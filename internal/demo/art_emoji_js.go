//go:build js && wasm

package demo

import (
	"bytes"
	"image"
	"image/png"
	"math"
	"sync"
	"syscall/js"

	xdraw "golang.org/x/image/draw"

	"github.com/some-du6e/clack/internal/emoji"
)

// standardDrawn is unused on js/wasm: every standard emoji is rasterized
// through the browser's native system emoji font instead of procedural
// vector drawings.
var standardDrawn []string

const sysEmojiScratch = 96

var (
	sysEmojiMu     sync.Mutex
	sysEmojiCtx    js.Value
	sysEmojiBuf    []byte
	sysEmojiFailed bool
)

func initSystemEmojiCanvas() js.Value {
	if sysEmojiCtx.Truthy() || sysEmojiFailed {
		return sysEmojiCtx
	}
	doc := js.Global().Get("document")
	if !doc.Truthy() {
		sysEmojiFailed = true
		return js.Undefined()
	}
	canvas := doc.Call("createElement", "canvas")
	if !canvas.Truthy() {
		sysEmojiFailed = true
		return js.Undefined()
	}
	canvas.Set("width", sysEmojiScratch)
	canvas.Set("height", sysEmojiScratch)
	ctx := canvas.Call("getContext", "2d", map[string]any{"willReadFrequently": true})
	if !ctx.Truthy() {
		sysEmojiFailed = true
		return js.Undefined()
	}
	ctx.Set("font", `56px "Apple Color Emoji", "Segoe UI Emoji", "Noto Color Emoji", "Twemoji Mozilla", "EmojiOne Color", sans-serif`)
	ctx.Set("textAlign", "center")
	ctx.Set("textBaseline", "middle")
	sysEmojiCtx = ctx
	sysEmojiBuf = make([]byte, sysEmojiScratch*sysEmojiScratch*4)
	return sysEmojiCtx
}

// drawStandardEmoji rasterizes a standard emoji using the browser's native
// system emoji font (Apple Color Emoji, Segoe UI Emoji, Noto Color Emoji),
// cropped and centered into a px×px PNG. Falls back to fallbackEmoji only
// when the host environment draws no pixels for the code point.
func drawStandardEmoji(_, stem string, px int) []byte {
	px = min(max(px, 8), maxPx)
	if b := drawSystemEmoji(stem, px); len(b) > 0 {
		return b
	}
	c := newCV(px, px, float64(px)/100)
	fallbackEmoji(c, stem)
	return c.png()
}

func drawSystemEmoji(stem string, px int) []byte {
	ch := emoji.UnicodeFromStem(stem)
	if ch == "" {
		return nil
	}
	sysEmojiMu.Lock()
	defer sysEmojiMu.Unlock()

	ctx := initSystemEmojiCanvas()
	if !ctx.Truthy() {
		return nil
	}
	ctx.Call("clearRect", 0, 0, sysEmojiScratch, sysEmojiScratch)
	ctx.Call("fillText", ch, sysEmojiScratch/2, sysEmojiScratch/2)
	data := ctx.Call("getImageData", 0, 0, sysEmojiScratch, sysEmojiScratch).Get("data")
	if !data.Truthy() {
		return nil
	}
	js.CopyBytesToGo(sysEmojiBuf, data)

	minX, minY := sysEmojiScratch, sysEmojiScratch
	maxX, maxY := -1, -1
	for y := 0; y < sysEmojiScratch; y++ {
		row := y * sysEmojiScratch * 4
		for x := 0; x < sysEmojiScratch; x++ {
			if sysEmojiBuf[row+x*4+3] > 0 {
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxX < minX || maxY < minY {
		return nil
	}

	bw, bh := maxX-minX+1, maxY-minY+1
	pad := max(px/16, 2)
	maxSide := max(px-2*pad, 1)
	scale := float64(maxSide) / float64(max(bw, bh))
	if scale > 1.2 {
		scale = 1.2
	}
	dw := max(1, int(math.Round(float64(bw)*scale)))
	dh := max(1, int(math.Round(float64(bh)*scale)))
	ox := (px - dw) / 2
	oy := (px - dh) / 2

	src := &image.NRGBA{
		Pix:    sysEmojiBuf,
		Stride: sysEmojiScratch * 4,
		Rect:   image.Rect(0, 0, sysEmojiScratch, sysEmojiScratch),
	}
	dst := image.NewNRGBA(image.Rect(0, 0, px, px))
	xdraw.CatmullRom.Scale(dst, image.Rect(ox, oy, ox+dw, oy+dh), src, image.Rect(minX, minY, maxX+1, maxY+1), xdraw.Src, nil)

	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&out, dst); err != nil {
		return nil
	}
	return out.Bytes()
}
