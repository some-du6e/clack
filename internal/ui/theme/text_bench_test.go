package theme

import (
	"image"
	"image/color"
	"testing"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"
)

func BenchmarkDrawTextCached(b *testing.B) {
	sh := text.NewShaper(text.NoSystemFonts(), text.WithCollection(gofont.Collection()))
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(400, 100)},
	}
	opts := LabelOpts{
		Font:     font.Font{},
		Size:     15,
		MaxLines: 1,
		Color:    color.NRGBA{R: 0x1d, G: 0x1c, B: 0x1d, A: 0xff},
	}
	const sample = "#general — Welcome to the Hack Club Slack workspace!"
	// Warm the cache once.
	DrawText(gtx, sh, opts, sample)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ops.Reset()
		DrawText(gtx, sh, opts, sample)
	}
}

func BenchmarkDrawTextUncached(b *testing.B) {
	sh := text.NewShaper(text.NoSystemFonts(), text.WithCollection(gofont.Collection()))
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(400, 100)},
	}
	opts := LabelOpts{
		Font:     font.Font{},
		Size:     15,
		MaxLines: 1,
		Color:    color.NRGBA{R: 0x1d, G: 0x1c, B: 0x1d, A: 0xff},
	}
	const sample = "#general — Welcome to the Hack Club Slack workspace!"
	lc := labelCacheFor(sh)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lc.mu.Lock()
		clear(lc.m)
		lc.bytes = 0
		lc.mu.Unlock()
		ops.Reset()
		DrawText(gtx, sh, opts, sample)
	}
}
