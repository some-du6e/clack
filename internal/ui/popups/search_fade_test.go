package popups

import (
	"image"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// A clipped card's body fades out over its last 40% (the clipped class's
// mask-image: linear-gradient(#000 60%, #0000)): what starts under the
// 60% line is dimmed, not gone. A report showed a line and a quote there
// covered whole: an empty gap above "... Show more". The bug report draws
// the frame again at 2x, and Gio's gradients didn't scale (Gio patch 69).
func TestSearchClippedBodyFades(t *testing.T) {
	const word, ts = "zqfade", "1762516400.000100"
	e := srNewEnv(t, true)
	ch := e.fs.ChannelIDs()[0]
	text := func(s string) map[string]any { return map[string]any{"type": "text", "text": s} }
	el := func(kind, s string) map[string]any {
		return map[string]any{"type": kind, "elements": []any{text(s)}}
	}
	filler := strings.Repeat("filler words to make this long. ", 30)
	e.fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method != "search.modules.messages" || !strings.Contains(f.Get("query"), word) {
			return nil, false
		}
		m := map[string]any{"ts": ts, "user": fakeslack.SelfID, "iid": "I" + ts, "text": word,
			"blocks": []any{map[string]any{"type": "rich_text", "elements": []any{
				el("rich_text_section", "one\n\ntwo\ntwo\n\nMMMMMMMMMMMMMMMMMMMMMM\n"),
				el("rich_text_quote", filler),
				el("rich_text_section", "\n"+filler)}}}}
		return map[string]any{"ok": true, "items": []any{map[string]any{"channel": map[string]any{"id": ch, "name": "general", "is_channel": true},
			"messages": []any{m}}}, "pagination": map[string]any{"total_count": 1, "page": 1, "page_count": 1}}, true
	})
	t.Cleanup(func() { e.fs.SetHook(nil) })
	v, d := srView(t, e, word, true)
	d.until(t, "the card", func() bool { return len(v.cards) == 1 })
	for _, tc := range []struct {
		name    string
		lay, up int // laid out at lay px per dp, drawn up times that
	}{{"1x", 1, 1}, {"2x", 2, 1}, {"report", 1, 2}} {
		px := tc.lay * tc.up
		size := image.Pt(900*px, 420*px)
		var ops op.Ops
		bg := rgb(0x222529)
		for range 3 {
			ops.Reset()
			gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: float32(tc.lay), PxPerSp: float32(tc.lay)},
				Constraints: layout.Exact(size.Div(tc.up)), Now: time.Now()}
			slackc.Frame(gtx)
			paint.Fill(&ops, bg)
			tr := op.Affine(f32.AffineId().Scale(f32.Point{}, f32.Pt(float32(tc.up), float32(tc.up)))).Push(&ops)
			v.cardNative(gtx, e.h.th, ColorsFor(e.h.th), 0, size.X/tc.up, "Sender", "", nil)
			tr.Pop()
		}
		c := v.cards[0]
		if !scClipped(c) {
			t.Fatal("the body isn't clipped")
		}
		img := pixeltest.Render(t, size.X, size.Y, &ops)
		if dir := os.Getenv("SEARCH_SHOTS_DIR"); dir != "" {
			if f, err := os.Create(filepath.Join(dir, "search-card-fade-"+tc.name+".png")); err == nil {
				png.Encode(f, img)
				f.Close()
			}
		}
		// the brightest pixel of each row of the body
		top, h := 35*px, scBodyH(c)*tc.up
		peak := make([]int, h)
		for y := range h {
			for x := 61 * px; x < 500*px; x++ {
				peak[y] = max(peak[y], int(img.RGBAAt(x, top+y).G))
			}
		}
		most := func(a, b int) (m int) {
			for _, p := range peak[a*h/100 : b*h/100] {
				m = max(m, p)
			}
			return m
		}
		full, start, end := most(0, 55), most(65, 80), most(96, 100)
		t.Logf("%s: h %d, peaks: above the fade %d, 65-80%% %d, the last 4%% %d", tc.name, h, full, start, end)
		if start < int(bg.G)+30 || start >= full {
			t.Errorf("%s: the fade's first half peaks at %d (background %d, text %d), want dimmed text", tc.name, start, bg.G, full)
		}
		if end >= start {
			t.Errorf("%s: the fade's end peaks at %d, its start at %d", tc.name, end, start)
		}
	}
}
