package richview

import (
	"context"
	"errors"
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/imgcache/webptest"
	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

func TestInlineImagesAndGlyphs(t *testing.T) {
	t.Run("TouchingEmojiHitEdge", testTouchingEmojiHitEdge)
}

// GIFs (animated.go). Synthetic documents only.

// gifImages is an imgcache stand-in: every image ready, the URLs in
// anim animated GIFs (playing while animations are on), and the calls
// counted.
type gifImages struct {
	anim  map[string]bool
	gets  map[string]int
	plays map[string]int
	img   paint.ImageOp
}

func newGIFImages(anim ...string) *gifImages {
	a := &gifImages{anim: map[string]bool{}, gets: map[string]int{}, plays: map[string]int{},
		img: paint.NewImageOp(image.NewRGBA(image.Rect(0, 0, 480, 270)))}
	for _, u := range anim {
		a.anim[u] = true
	}
	return a
}

func (a *gifImages) Get(url string, px int) (paint.ImageOp, bool) { a.gets[url]++; return a.img, true }
func (a *gifImages) Animated(url string, px int) bool {
	return a.anim[url] && !uipref.Get().NoAnimations
}
func (a *gifImages) IsAnimation(url string, px int) bool { return a.anim[url] }
func (a *gifImages) GetPlaying(url string, px int) (paint.ImageOp, bool) {
	a.plays[url]++
	return a.img, true
}

const (
	gifThumb = "https://files.slack.com/files-tmb/T1-F1-x/party_480.gif"
	gifStill = "https://files.slack.com/files-tmb/T1-F1-x/party_deanimate.png"
	pngThumb = "https://files.slack.com/files-tmb/T1-F2-x/shot_720.png"
)

func gifDoc() (rt.Doc, *rt.File) {
	f := &rt.File{ID: "F1", Name: "party.gif", Mime: "image/gif", Type: "gif", Mode: "hosted", IsImage: true, OrigW: 498, OrigH: 280,
		Thumb: &rt.Image{URL: gifThumb, W: 480, H: 270}, Still: &rt.Image{URL: gifStill, W: 498, H: 280}, Deanimate: true}
	g := &rt.File{ID: "F2", Name: "shot.png", Mime: "image/png", Type: "png", Mode: "hosted", IsImage: true, OrigW: 1200, OrigH: 700,
		Thumb: &rt.Image{URL: pngThumb, W: 720, H: 420}}
	return doc(rt.Block{Kind: rt.FileBlock, File: f}, para(txt("and")), rt.Block{Kind: rt.FileBlock, File: g}), f
}

// TestAnimatedImageDrawnEveryFrame: a GIF tile far larger than 160px is
// drawn from the cache at every frame (its frame due now), not frozen in
// the recording; a still image stays recorded.
func TestAnimatedImageDrawnEveryFrame(t *testing.T) {
	uipref.Reset()
	d, _ := gifDoc()
	ai := newGIFImages(gifThumb)
	hs := newHarness(d, &recHandler{})
	hs.w = 700
	hs.st.Images = ai
	hs.frame()
	hs.frame()
	if len(hs.v.liveImgs) != 1 || hs.v.d.imgs[hs.v.liveImgs[0]].url != gifThumb {
		t.Fatalf("live images %v, want the GIF's tile", hs.v.liveImgs)
	}
	if im := hs.v.d.imgs[hs.v.liveImgs[0]]; max(im.r.Dx(), im.r.Dy()) <= 160 || im.px <= 160 {
		t.Fatalf("the GIF tile is %v at %dpx", im.r, im.px)
	}
	g, s := ai.gets[gifThumb], ai.gets[pngThumb]
	for i := 0; i < 5; i++ {
		hs.frame()
	}
	if got := ai.gets[gifThumb] - g; got != 5 {
		t.Errorf("5 frames drew the GIF %d times", got)
	}
	if got := ai.gets[pngThumb] - s; got != 0 {
		t.Errorf("5 frames drew the recorded PNG %d times", got)
	}
}

// TestStillPlayButtonAndExpand is Accessibility > "Allow animations" off:
// the GIF file draws its deanimated still (recorded), as
// PlayPauseAnimations with Slack's Play button; a click plays the
// animated thumb through GetPlaying, another stops it; hovering the tile
// shows its FileActions at top 8, right 8 (gallery_v3), Expand between
// Download and More actions, and Expand opens the file.
func TestStillPlayButtonAndExpand(t *testing.T) {
	uipref.Set(store.Prefs{NoAnimations: true})
	defer uipref.Reset()
	d, f := gifDoc()
	ai := newGIFImages(gifThumb)
	h := &recHandler{}
	hs := newHarness(d, h)
	hs.w = 700
	hs.st.Images = ai
	hs.frame()
	tile := hs.v.d.imgs[0]
	if tile.url != gifStill || tile.play || len(hs.v.liveImgs) != 0 {
		t.Fatalf("animations off: the tile draws %q (play %v, live %v), want the still", tile.url, tile.play, hs.v.liveImgs)
	}
	expands := 0
	for _, b := range hs.v.d.bars {
		for _, bt := range b.btns {
			if bt.act == FileExpand {
				expands++
			}
		}
	}
	if len(hs.v.d.plays) != 1 || expands != 1 || len(hs.v.d.expands) != 0 {
		t.Fatalf("%d play buttons, %d Expand buttons (%d attachment ones); want one each (the PNG has neither)", len(hs.v.d.plays), expands, len(hs.v.d.expands))
	}
	mid := tile.r.Min.Add(tile.r.Max).Div(2)
	p := f32.Pt(float32(mid.X), float32(mid.Y))
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
	if hs.v.playAt(hs.st, p) != 0 {
		t.Fatal("no PlayPauseAnimations under the tile's middle")
	}

	// FileActions: top 8, right 8, while the tile is hovered: Download
	// (28px, 2px after it), Expand (32px), More actions (28px)
	var acts []FileAction
	var btn image.Rectangle
	for _, r := range hs.v.FileActionRects() {
		acts = append(acts, r.Action)
		if r.Action == FileExpand {
			btn = r.R
		}
	}
	card := hs.v.d.bars[0].card
	group, rs := hs.v.barRects(0)
	if len(acts) != 3 || acts[0] != FileDownload || acts[1] != FileExpand || acts[2] != FileMore {
		t.Fatalf("the tile's buttons %v, want Download, Expand, More actions", acts)
	}
	if group.Max.X != card.Max.X-8 || group.Min.Y != card.Min.Y+8 || btn.Dx() != 32 || rs[0].Dx() != 28 || rs[1].Min.X != rs[0].Max.X+2 || rs[2].Dx() != 28 {
		t.Errorf("group %v buttons %v in tile %v", group, rs, card)
	}
	bp := f32.Pt(float32(btn.Min.X+btn.Dx()/2), float32(btn.Min.Y+btn.Dy()/2))
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: bp})
	if bar, b, ok := hs.v.barAt(bp); !ok || bar != 0 || hs.v.d.bars[0].btns[b].act != FileExpand {
		t.Fatal("no Expand under the pointer")
	}
	hs.send(press(bp, time.Second), release(bp, time.Second+20*time.Millisecond))
	if len(h.files) != 1 || h.files[0] != f || hs.v.playing[gifThumb] {
		t.Fatalf("Expand opened %d files (playing %v)", len(h.files), hs.v.playing[gifThumb])
	}

	// a click on the still plays it
	hs.send(press(p, 2*time.Second), release(p, 2*time.Second+20*time.Millisecond))
	hs.frame()
	tile = hs.v.d.imgs[0]
	if !hs.v.playing[gifThumb] || tile.url != gifThumb || !tile.play || len(hs.v.liveImgs) != 1 {
		t.Fatalf("after a click: playing %v, the tile draws %q (play %v, live %v)", hs.v.playing[gifThumb], tile.url, tile.play, hs.v.liveImgs)
	}
	n := ai.plays[gifThumb]
	hs.frame()
	hs.frame()
	if ai.plays[gifThumb]-n != 2 {
		t.Errorf("playing: 2 frames called GetPlaying %d times", ai.plays[gifThumb]-n)
	}
	if len(h.files) != 1 {
		t.Errorf("the click opened the file too (%d)", len(h.files))
	}
	// and another stops it
	hs.send(press(p, 3*time.Second), release(p, 3*time.Second+20*time.Millisecond))
	hs.frame()
	if hs.v.playing[gifThumb] || hs.v.d.imgs[0].url != gifStill {
		t.Errorf("after a second click: playing %v, drawing %q", hs.v.playing[gifThumb], hs.v.d.imgs[0].url)
	}
}

// TestAttachmentStillPlays: an attachment's GIF has the Play button once
// its decoded image says it animates (Slack asks its proxy for
// x-slack-animated), and none for a still image.
func TestAttachmentStillPlays(t *testing.T) {
	uipref.Set(store.Prefs{NoAnimations: true})
	defer uipref.Reset()
	const gifURL, pngURL = "https://media.example.test/cat.gif", "https://media.example.test/cat.png"
	for _, c := range []struct {
		url  string
		anim bool
	}{{gifURL, true}, {pngURL, false}} {
		ai := newGIFImages(gifURL)
		a := &rt.Attachment{Image: &rt.Image{URL: c.url, W: 480, H: 270}}
		hs := newHarness(doc(rt.Block{Kind: rt.AttachmentBlock, Att: a}), &recHandler{})
		hs.w = 700
		hs.st.Images = ai
		hs.frame()
		if len(hs.v.d.plays) != 1 {
			t.Fatalf("%s: %d play controls", c.url, len(hs.v.d.plays))
		}
		im := hs.v.d.imgs[hs.v.d.plays[0].img]
		mid := im.r.Min.Add(im.r.Max).Div(2)
		p := f32.Pt(float32(mid.X), float32(mid.Y))
		if on := hs.v.playAt(hs.st, p) == 0; on != c.anim {
			t.Errorf("%s: play button %v, want %v", c.url, on, c.anim)
		}
	}
}

// A message emoji whose image fails to load: Slack's rich-text Emoji keeps
// the broken <img alt=":name:"> (no shouldFallbackOnLoadError), and
// Chromium draws its broken image icon at the top left of the emoji's 22px
// box (brokenimage.go). Clack drew nothing: a blank gap. Synthetic URL,
// drawn headlessly (Mesa on CI).

func TestFailedEmojiDrawsBrokenImageLikeSlack(t *testing.T) {
	const u = "https://emoji.slack-edge.com/T1/gone/0123456789abcdef.png"
	c := imgcache.New(func(_ context.Context, url string) ([]byte, error) {
		return nil, errors.New("synthetic: 404")
	}, "", nil)
	d := doc(para(txt("before "), rt.Span{Kind: rt.Emoji, ID: "gone", Text: ":gone:", URL: u}, txt(" after")))
	hs := &harness{st: newTestStyle(), v: New(d, Options{}), h: &recHandler{}, w: 400}
	hs.st.Images = c
	hs.frame()
	fi := -1
	for i := range hs.v.d.frags {
		if f := &hs.v.d.frags[i]; f.kind == fImage && f.url == u {
			fi = i
		}
	}
	if fi < 0 {
		t.Fatal("no image frag for the emoji")
	}
	f := hs.v.d.frags[fi]
	for dl := time.Now().Add(10 * time.Second); !c.Failed(u, f.size); time.Sleep(10 * time.Millisecond) {
		hs.frame()
		if time.Now().After(dl) {
			t.Fatal("the emoji's load never failed: the case tests nothing")
		}
	}
	for i := 0; i < 3; i++ {
		hs.frame()
	}
	img := pixeltest.Render(t, hs.w, 100, &hs.ops)
	x0, y0 := int(f.x+0.5), f.y
	bg := img.RGBAAt(hs.w-5, y0+f.size/2) // past the text: the background
	ink := 0
	for y := y0; y < y0+f.size; y++ {
		for x := x0; x < x0+f.size; x++ {
			p := img.RGBAAt(x, y)
			if d := max(absI(int(p.R)-int(bg.R)), absI(int(p.G)-int(bg.G)), absI(int(p.B)-int(bg.B))); d > 24 {
				ink++
			}
		}
	}
	// Chromium's icon (a page with a torn corner and a picture) inks a
	// good part of its 16x16 square
	if ink < 30 {
		t.Errorf("the failed emoji's %dpx box has %d inked pixels: an empty gap, where Slack shows the broken image icon", f.size, ink)
	}
	// the icon sits at the box's top left: its bottom rows are empty
	for y := y0 + 17; y < y0+f.size; y++ {
		for x := x0; x < x0+f.size; x++ {
			p := img.RGBAAt(x, y)
			if d := max(absI(int(p.R)-int(bg.R)), absI(int(p.G)-int(bg.G)), absI(int(p.B)-int(bg.B))); d > 24 {
				t.Errorf("ink at (%d,%d), under the 16px icon at the box's top", x-x0, y-y0)
				return
			}
		}
	}
}

func absI(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// A custom emoji in a message whose image is an animated WebP behind a
// .png URL (Slack serves :explodes: that way) draws its image through the
// real cache: it loads, the view stops waiting on it and draws it live
// (it plays). Before, the decode failed, the cache fetched it again every
// minute, and the emoji was a blank 22px gap that only its tooltip
// (from the emoji's name) gave away. Synthetic image only.
func TestCustomEmojiAnimatedWebPDraws(t *testing.T) {
	const u = "https://emoji.slack-edge.com/T1/explodes/0123456789abcdef.png"
	data := webptest.Anim(32, 32, 0,
		webptest.Solid(0, 0, 32, 32, 70, color.NRGBA{255, 80, 0, 255}),
		webptest.Solid(8, 8, 16, 16, 30, color.NRGBA{255, 220, 0, 200}))
	c := imgcache.New(func(_ context.Context, url string) ([]byte, error) {
		if url == u {
			return data, nil
		}
		return nil, errors.New("no such image")
	}, "", nil)
	d := doc(para(txt("boom "), rt.Span{Kind: rt.Emoji, ID: "explodes", Text: ":explodes:", URL: u}))
	hs := &harness{st: newTestStyle(), v: New(d, Options{}), h: &recHandler{}, w: 400}
	hs.st.Images = c
	hs.frame()
	fi := -1
	for i := range hs.v.d.frags {
		if f := &hs.v.d.frags[i]; f.kind == fImage && f.url == u {
			fi = i
		}
	}
	if fi < 0 {
		t.Fatal("no image frag for the custom emoji")
	}
	size := hs.v.d.frags[fi].size
	for dl := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		hs.frame()
		if _, ok := c.Get(u, size); ok {
			break
		}
		if c.Failed(u, size) || time.Now().After(dl) {
			t.Fatalf("the emoji never loaded (failed: %v)", c.Failed(u, size))
		}
	}
	for i := 0; i < 3; i++ {
		hs.frame()
	}
	if !c.IsAnimation(u, size) {
		t.Error("the emoji isn't an animation")
	}
	for _, p := range hs.v.pending {
		if p == ^int32(fi) {
			t.Fatal("the view still waits on the loaded emoji")
		}
	}
	live := false
	for _, i := range hs.v.live {
		live = live || int(i) == fi
	}
	if !live {
		t.Errorf("the emoji isn't drawn live (live %v): it wouldn't play", hs.v.live)
	}
}

// Message text (and every richview surface: topics, attachments, Block
// Kit text) draws a plain 😱 as Slack's emoji image on the app's own
// shaper: no .notdef and no system-font glyph (theme.StartTofuScan).
func TestEmojiTofuScan(t *testing.T) {
	st := NewStyle(theme.NewShaper(), noImages{}, LightPalette())
	stop := theme.StartTofuScan()
	v := layoutAt(st, doc(para(txt("message text 😱 then 🦜 unique 41c9"))), Options{}, 400)
	sc := stop()
	if sc.Glyphs == 0 {
		t.Fatal("no glyphs shaped")
	}
	if sc.Notdef > 0 || sc.Fallback > 0 {
		t.Errorf("%d .notdef and %d system-font glyphs", sc.Notdef, sc.Fallback)
	}
	var urls []string
	for _, f := range v.d.frags {
		if f.kind == fImage {
			urls = append(urls, f.url)
		}
	}
	if j := strings.Join(urls, " "); !strings.Contains(j, "1f631") || !strings.Contains(j, "1f99c") {
		t.Errorf("emoji images %q, want 1f631 and 1f99c", urls)
	}
}

// Consecutive emoji touch, as Slack's do: .c-emoji is its size (22px,
// 32px for jumbomoji) with no margin, so custom emoji tiles drawn to join
// up (stretchy ones) join. Clack gave every emoji 1px on each side, and a
// modal's preview of stretchy tiles showed a thin seam between each two
// (Karim, #clack 2026-11-22, Windows at 125%). Synthetic images.

// emojiFrags are v's image frags, in order.
func emojiFrags(v *View) []*frag {
	var out []*frag
	for i := range v.d.frags {
		if f := &v.d.frags[i]; f.kind == fImage && !strings.HasPrefix(f.url, iconURL) {
			out = append(out, f)
		}
	}
	return out
}

// drawnRect is f's image as view.go draws it (whole pixels).
func drawnRect(f *frag) image.Rectangle {
	x := int(f.x + 0.5)
	return image.Rect(x, f.y, x+f.size, f.y+f.size)
}

// TestEmojiRunsTouch: four emoji in a row draw edge to edge, each image
// starting where the one before it ends, medium and jumbo, at 100% and
// 125%, for custom emoji and for unicode ones in text.
func TestEmojiRunsTouch(t *testing.T) {
	st := newTestStyle()
	em := func(n string) rt.Span { return rt.Span{Kind: rt.Emoji, ID: n, URL: "https://emoji.test/" + n + ".png"} }
	for _, c := range []struct {
		name  string
		d     rt.Doc
		scale float32
	}{
		{"custom", doc(para(em("a"), em("b"), em("c"), em("d"))), 1},
		{"custom at 125%", doc(para(em("a"), em("b"), em("c"), em("d"))), 1.25},
		{"jumbo", rt.Doc{Blocks: []rt.Block{para(em("a"), em("b"), em("c"), em("d"))}, Jumbo: true}, 1},
		{"jumbo at 125%", rt.Doc{Blocks: []rt.Block{para(em("a"), em("b"), em("c"), em("d"))}, Jumbo: true}, 1.25},
		{"unicode in text", doc(para(txt("🟢🟢🟢🟢"))), 1.25},
	} {
		v := New(c.d, Options{})
		v.relayout(st, 600, c.scale, c.scale)
		fs := emojiFrags(v)
		if len(fs) != 4 {
			t.Fatalf("%s: %d emoji frags, want 4", c.name, len(fs))
		}
		for i := 1; i < len(fs); i++ {
			prev, cur := drawnRect(fs[i-1]), drawnRect(fs[i])
			if cur.Min.X != prev.Max.X || cur.Min.Y != prev.Min.Y {
				t.Errorf("%s: emoji %d drawn at %v, emoji %d at %v: want them touching (Slack's .c-emoji has no margin)", c.name, i-1, prev, i, cur)
			}
		}
	}
}

// tileImages serves every image as one tile: a bar across its whole width
// from 3/8 to 5/8 of its height on a transparent ground.
type tileImages struct{ img paint.ImageOp }

func (t tileImages) Get(string, int) (paint.ImageOp, bool) { return t.img, true }

var tileBar = color.NRGBA{0x6c, 0x4a, 0xd8, 0xff}

func barTile(n int) *image.NRGBA {
	im := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := n * 3 / 8; y < n*5/8; y++ {
		for x := 0; x < n; x++ {
			im.SetNRGBA(x, y, tileBar)
		}
	}
	return im
}

// TestStretchyEmojiNoSeam: a jumbo run of six tiles whose bars run edge
// to edge draws one unbroken bar at 125%: along the bar's middle row,
// every pixel from the first tile's left edge to the last one's right
// edge is the bar's colour, never the panel's showing through a seam.
func TestStretchyEmojiNoSeam(t *testing.T) {
	st := newTestStyle()
	st.Images = tileImages{img: paint.NewImageOp(barTile(64))}
	pal := st.Palette
	var spans []rt.Span
	for i := 0; i < 6; i++ {
		spans = append(spans, rt.Span{Kind: rt.Emoji, ID: "stretchy-m", URL: "https://emoji.test/stretchy-m.png"})
	}
	v := New(rt.Doc{Blocks: []rt.Block{para(spans...)}, Jumbo: true}, Options{})
	const scale = 1.25
	const w, h, pad = 520, 120, 16
	var ops op.Ops
	paint.FillShape(&ops, pal.Panel, clip.Rect{Max: image.Pt(w, h)}.Op())
	tr := op.Offset(image.Pt(pad, pad)).Push(&ops)
	gtx := layout.Context{Ops: &ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
		Constraints: layout.Exact(image.Pt(w-2*pad, h-2*pad))}
	v.Layout(gtx, st, &recHandler{})
	tr.Pop()
	fs := emojiFrags(v)
	if len(fs) != 6 {
		t.Fatalf("%d emoji frags, want 6", len(fs))
	}
	first, last := drawnRect(fs[0]), drawnRect(fs[len(fs)-1])
	img := pixeltest.Render(t, w, h, &ops)
	y := pad + first.Min.Y + first.Dy()/2
	near := func(c color.RGBA, want color.NRGBA) bool {
		d := func(a, b uint8) int { return max(int(a)-int(b), int(b)-int(a)) }
		return d(c.R, want.R) <= 24 && d(c.G, want.G) <= 24 && d(c.B, want.B) <= 24
	}
	var seams []int
	for x := pad + first.Min.X; x < pad+last.Max.X; x++ {
		if c := img.RGBAAt(x, y); !near(c, tileBar) {
			seams = append(seams, x)
		}
	}
	if len(seams) > 0 {
		t.Errorf("the tiles' bar breaks at x %v on row %d (want one bar from x %d to %d)", seams, y, pad+first.Min.X, pad+last.Max.X)
	}
}

// testTouchingEmojiHitEdge: where two emoji touch, the pixel column they
// share is one emoji's in every hit test, the one drawn there: a double
// click on it (wordAtPoint) takes that emoji whole, and HitAt names it.
// Chromium hit-tests half-open boxes, so a shared edge belongs to the box
// that starts there. fragRect's whole-pixel floor and ceiling held the
// column in both frags, and a double click took the emoji before it
// (review of bk-modal-spacing, 2026-11-22). Synthetic images.
func testTouchingEmojiHitEdge(t *testing.T) {
	st := newTestStyle()
	em := func(n string) rt.Span { return rt.Span{Kind: rt.Emoji, ID: n, URL: "https://emoji.test/" + n + ".png"} }
	const scale = 1.25
	// the run has to start at a fractional x below .5: then the column the
	// next emoji is drawn from is the one both whole-pixel rects held
	var v *View
	var fs []*frag
	for _, lead := range []string{"a", "ab", "abc", "i", "il", "w", "wa", "x", "xy", "m", "mn", "ok", "Hi", "go", "it"} {
		v = New(doc(para(txt(lead), em("a"), em("b"), em("c"), em("d"))), Options{})
		v.relayout(st, 600, scale, scale)
		if fs = emojiFrags(v); len(fs) != 4 {
			t.Fatalf("%q: %d emoji frags, want 4", lead, len(fs))
		}
		if fr := fs[0].x - float32(int(fs[0].x)); fr > 0.05 && fr < 0.45 {
			break
		}
		fs = nil
	}
	if fs == nil {
		t.Fatal("no lead text put the emoji run at x + .05 to x + .45, where the shared column can be told apart")
	}
	for k := 0; k+1 < len(fs); k++ {
		c := drawnRect(fs[k+1]).Min.X // emoji k+1 is drawn from here
		y := float32(fs[k].y + fs[k].size/2)
		for _, pr := range []struct {
			x    float32
			want *frag
		}{{float32(c) + 0.5, fs[k+1]}, {float32(c) - 0.5, fs[k]}} {
			p := f32.Pt(pr.x, y)
			if a, b := v.wordAtPoint(p); a != pr.want.p0 || b != pr.want.p1 {
				t.Errorf("a double click at x %.1f (emoji %d drawn from x %d) selects %d-%d, want the emoji drawn there, %d-%d", pr.x, k+1, c, a, b, pr.want.p0, pr.want.p1)
			}
			if h := v.HitAt(p); h.EmojiURL != pr.want.url {
				t.Errorf("HitAt x %.1f (emoji %d drawn from x %d): %q, want %q, the emoji drawn there", pr.x, k+1, c, h.EmojiURL, pr.want.url)
			}
		}
	}
}

// A style's NativeEmojiGap (a canvas's, on a Mac) is the margin-right of
// Quip's native glyph span, span.emoji.emoji-in-canvas: 4px at 1x in
// Chrome ([@media (resolution<=1x)] body.mac.chrome), after each standard
// emoji, typed or by :name:. A custom emoji is an <img> with no margin, and
// at 2x the span has none. Synthetic images.

func TestNativeEmojiGap(t *testing.T) {
	st := newTestStyle()
	st.NativeEmojiGap = 4
	em := func(n string) rt.Span { return rt.Span{Kind: rt.Emoji, ID: n, URL: "https://emoji.test/" + n + ".png"} }
	for _, c := range []struct {
		name  string
		d     rt.Doc
		scale float32
		gap   int
	}{
		{"typed standard emoji at 1x", doc(para(txt("🟢🟢🟢"))), 1, 4},
		{"standard :name: emoji at 1x", doc(para(em("smile"), em("smile"), em("smile"))), 1, 4},
		{"custom emoji at 1x", doc(para(em("party-cat"), em("party-cat"), em("party-cat"))), 1, 0},
		{"typed standard emoji at 2x", doc(para(txt("🟢🟢🟢"))), 2, 0},
		{"standard :name: emoji at 2x", doc(para(em("smile"), em("smile"), em("smile"))), 2, 0},
	} {
		v := New(c.d, Options{})
		v.relayout(st, 600, c.scale, c.scale)
		fs := emojiFrags(v)
		if len(fs) != 3 {
			t.Fatalf("%s: %d emoji frags, want 3", c.name, len(fs))
		}
		for i := 1; i < len(fs); i++ {
			if got := drawnRect(fs[i]).Min.X - drawnRect(fs[i-1]).Max.X; got != c.gap {
				t.Errorf("%s: %dpx after emoji %d, want %d", c.name, got, i-1, c.gap)
			}
		}
	}
}

// A message list whose last message is pending (Options.Dim: drawn in an
// opacity layer), then in the same frame a full-window opaque fill (a
// modal backdrop a theme makes opaque, the lightbox panel in a small
// window) and a dialog card on it. Gio v0.10.3 kept the dimmed body's
// opacity layer after the opaque fill discarded its ops, and its renderer
// panicked indexing past them ("index out of range [609] with length 135",
// alpha.18 on macOS). third_party/gioui.org/CLACK_PATCHES.md has the fix.
func TestDimmedViewUnderOpaqueFill(t *testing.T) {
	st := NewStyle(themeShaper(), noImages{}, LightPalette())
	const w, h = 420, 160
	var ops op.Ops
	paint.FillShape(&ops, st.Palette.Panel, clip.Rect{Max: image.Pt(w, h)}.Op())
	sent := layoutAt(st, codeDoc(t), Options{}, w)
	sent.Layout(testGtx(&ops, w), st, &recHandler{})
	pending := layoutAt(st, codeDoc(t), Options{Dim: true}, w)
	off := op.Offset(image.Pt(0, 40)).Push(&ops)
	pending.Layout(testGtx(&ops, w), st, &recHandler{})
	off.Pop()

	gtx := layout.Context{Ops: &ops, Constraints: layout.Exact(image.Pt(w, h))}
	backdrop := color.NRGBA{R: 0x1d, G: 0x1c, B: 0x1d, A: 0xff}
	theme.Fill(gtx, image.Rect(0, 0, w, h), backdrop)
	card := image.Rect(100, 100, 320, 150)
	theme.Fill(gtx, card, st.Palette.Panel)

	img := pixeltest.Render(t, w, h, &ops) // unpatched Gio panics here
	if n := pixeltest.Count(img, image.Rect(0, 0, w, 90), backdrop, 2); n != w*90 {
		t.Errorf("%d of %d px above the card are the backdrop: the covered messages show through", n, w*90)
	}
	if n := pixeltest.Count(img, card, st.Palette.Panel, 2); n != card.Dx()*card.Dy() {
		t.Errorf("dialog card: %d of %d px", n, card.Dx()*card.Dy())
	}
}
