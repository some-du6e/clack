package imgcache

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/imgcache/webptest"
	"golang.org/x/image/webp"
)

func TestWebP(t *testing.T) {
	t.Run("AnimWebPIndex", testAnimWebPIndex)
	t.Run("AnimWebPCompose", testAnimWebPCompose)
	t.Run("AnimWebPLossyAlpha", testAnimWebPLossyAlpha)
	t.Run("UndecodableIsFinal", testUndecodableIsFinal)
	t.Run("DrawnLoadsJumpTheQueue", testDrawnLoadsJumpTheQueue)
	t.Run("DecodeAnimWebPFirstFrame", testDecodeAnimWebPFirstFrame)
	t.Run("WebPSizeReadsHeaderOnly", testWebPSizeReadsHeaderOnly)
	t.Run("WebPFrameSizeMustMatchRect", testWebPFrameSizeMustMatchRect)
	t.Run("WebPFrameBoundsChecked", testWebPFrameBoundsChecked)
	t.Run("WebPStillInnerSizeChecked", testWebPStillInnerSizeChecked)
	t.Run("WebPStillAlphaFlagLossless", testWebPStillAlphaFlagLossless)
	t.Run("WebPStillsDecode", testWebPStillsDecode)
}

// Animated WebP (webpanim.go). Synthetic files only (webptest, and the
// x/image test picture in testdata/): nothing here comes from Slack.
var (
	wRed    = color.NRGBA{255, 0, 0, 255}
	wBlueH  = color.NRGBA{0, 0, 255, 128}
	wGreenH = color.NRGBA{0, 255, 0, 128}
)

// synthWebP: an 8×8 canvas; frame 0 red over rows 0–5 only (50 ms),
// frame 1 a half-transparent blue 4×4 at (2,2) blended over it and
// disposed of (0 ms: 100 ms), frame 2 a half-transparent green 4×4 at
// (0,4) that replaces what's under it (200 ms). libwebp (Pillow 10.2)
// composes it to the pixels testAnimWebPCompose wants.
func synthWebP(loop int) []byte {
	f1 := webptest.Solid(2, 2, 4, 4, 0, wBlueH)
	f1.Dispose = true
	f2 := webptest.Solid(0, 4, 4, 4, 200, wGreenH)
	f2.NoBlend = true
	return webptest.Anim(8, 8, loop, webptest.Solid(0, 0, 8, 6, 50, wRed), f1, f2)
}

func nearRGBA(a, b color.RGBA, tol int) bool {
	d := func(x, y uint8) bool { return int(x)-int(y) <= tol && int(y)-int(x) <= tol }
	return d(a.R, b.R) && d(a.G, b.G) && d(a.B, b.B) && d(a.A, b.A)
}

func testAnimWebPIndex(t *testing.T) {
	data := synthWebP(0)
	if !isAnimWebP(data) || !isAnim(data) || isGIF(data) {
		t.Fatal("the synthetic file isn't seen as an animated WebP")
	}
	// the bug: x/image/webp reads only stills, and this used to be all
	// imgcache tried
	if _, err := Decode(data); err == nil {
		t.Log("x/image/webp decodes animated WebP now: webpanim.go may be simpler")
	}
	ix, err := testIndexAnim(data)
	if err != nil {
		t.Fatal(err)
	}
	if !ix.webp || ix.w != 8 || ix.h != 8 || len(ix.frames) != 3 || ix.loop != 0 || ix.prev {
		t.Fatalf("index %dx%d, %d frames, loop %d (webp %v, prev %v)", ix.w, ix.h, len(ix.frames), ix.loop, ix.webp, ix.prev)
	}
	for i, want := range []struct {
		r     image.Rectangle
		delay time.Duration
		blend bool
		disp  byte
	}{
		{image.Rect(0, 0, 8, 6), 50 * time.Millisecond, true, 0},
		{image.Rect(2, 2, 6, 6), 100 * time.Millisecond, true, gif.DisposalBackground},
		{image.Rect(0, 4, 4, 8), 200 * time.Millisecond, false, 0},
	} {
		f := ix.frames[i]
		if f.r != want.r || f.delay != want.delay || f.blend != want.blend || f.disp != want.disp {
			t.Errorf("frame %d: %v %v blend %v disp %d, want %+v", i, f.r, f.delay, f.blend, f.disp, want)
		}
		if f.n <= 0 || f.data+f.n > len(data) || string(data[f.data:f.data+4]) != "VP8L" {
			t.Errorf("frame %d's chunks at %d+%d", i, f.data, f.n)
		}
	}
	// WebP counts passes; gifIndex's loop is GIF's repetitions
	for passes, want := range map[int]int{0: 0, 1: -1, 2: 1, 5: 4} {
		if ix, err := testIndexWebP(synthWebP(passes)); err != nil || ix.loop != want {
			t.Errorf("loop count %d: indexed %v (%v), want %d", passes, ix, err, want)
		}
	}
	if ix, err := testIndexWebP(data[:len(data)-5]); err != nil || len(ix.frames) != 3 { // the last frame cut short
		t.Errorf("cut short: %v", err)
	}
	if _, err := testIndexWebP(webptest.Anim(8, 8, 0)); err == nil {
		t.Error("an animation of no frames indexed")
	}
	if _, err := testIndexWebP(webptest.Anim(20000, 8, 0, webptest.Solid(0, 0, 8, 8, 50, wRed))); !errors.Is(err, ErrTooBig) {
		t.Errorf("a 20000px canvas: %v, want ErrTooBig", err)
	}
}

// testAnimWebPCompose: each frame is composed as libwebp composes it
// (blend, no-blend, dispose to transparent), and the second pass starts
// from an empty canvas.
func testAnimWebPCompose(t *testing.T) {
	data := synthWebP(0)
	ix, err := testIndexWebP(data)
	if err != nil {
		t.Fatal(err)
	}
	red := color.RGBA{255, 0, 0, 255}
	mix := color.RGBA{127, 0, 128, 255} // blue at 50% over red (libwebp: 126, 0, 127)
	green := color.RGBA{0, 128, 0, 128} // premultiplied
	none := color.RGBA{}
	want := []map[image.Point]color.RGBA{
		{{0, 0}: red, {7, 5}: red, {0, 7}: none, {7, 7}: none, {3, 3}: red, {2, 4}: red},
		{{0, 0}: red, {1, 1}: red, {3, 3}: mix, {5, 5}: mix, {2, 5}: mix, {6, 6}: none, {7, 3}: red, {1, 5}: red},
		{{0, 0}: red, {3, 3}: none, {5, 5}: none, {5, 3}: none, {2, 5}: green, {1, 7}: green, {3, 7}: green, {2, 4}: green, {7, 3}: red, {6, 7}: none},
	}
	d := testDecoder(t, ix, data)
	for pass := 0; pass < 2; pass++ {
		for i, px := range want {
			if got := d.next1(); got != i || d.werr != nil {
				t.Fatalf("pass %d: composed frame %d (%v), want %d", pass, got, d.werr, i)
			}
			for p, w := range px {
				if g := d.canvas.RGBAAt(p.X, p.Y); !nearRGBA(g, w, 2) {
					t.Errorf("pass %d frame %d: pixel %v %v, want %v", pass, i, p, g, w)
				}
			}
		}
	}
}

// testAnimWebPLossyAlpha: a lossy (VP8) frame with an ALPH chunk, the
// kind :explodes: is made of, decodes through x/image as a still with
// that alpha, at its offset; a VP8 frame without ALPH is opaque and,
// not blended, replaces its rectangle only.
func testAnimWebPLossyAlpha(t *testing.T) {
	still, err := os.ReadFile("testdata/blue-purple-pink.lossy.webp")
	if err != nil {
		t.Fatal(err)
	}
	if string(still[12:16]) != "VP8 " {
		t.Fatalf("testdata isn't a simple lossy WebP: %q", still[12:16])
	}
	vp8 := still[12:] // the VP8 chunk, header and all
	m, err := webp.Decode(bytes.NewReader(still))
	if err != nil {
		t.Fatal(err)
	}
	ycc := m.(*image.YCbCr)
	w, h := ycc.Rect.Dx(), ycc.Rect.Dy() // 150×100
	plane := make([]byte, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			plane[y*w+x] = byte(x * 255 / (w - 1)) // transparent at the left edge, opaque at the right
		}
	}
	alph := webptest.Chunk("ALPH", append([]byte{0}, plane...)) // uncompressed, unfiltered
	data := webptest.Anim(w+10, h+10, 0,
		webptest.Frame{X: 10, Y: 4, W: w, H: h, DurMS: 70, Chunks: [][]byte{alph, vp8}},
		webptest.Frame{X: 0, Y: 0, W: w, H: h, DurMS: 30, NoBlend: true, Chunks: [][]byte{vp8}},
	)
	ix, err := testIndexWebP(data)
	if err != nil {
		t.Fatal(err)
	}
	ref := image.NewRGBA(image.Rect(0, 0, w, h)) // the frame alone, premultiplied
	draw.Draw(ref, ref.Rect, &image.NYCbCrA{YCbCr: *ycc, A: plane, AStride: w}, image.Point{}, draw.Src)
	opaque := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(opaque, opaque.Rect, ycc, image.Point{}, draw.Src)

	d := testDecoder(t, ix, data)
	d.next1()
	if d.werr != nil {
		t.Fatal(d.werr)
	}
	for _, p := range []image.Point{{0, 0}, {1, 50}, {75, 50}, {149, 99}, {100, 3}} {
		if g, want := d.canvas.RGBAAt(10+p.X, 4+p.Y), ref.RGBAAt(p.X, p.Y); !nearRGBA(g, want, 1) {
			t.Errorf("frame 0 at %v: %v, want %v", p, g, want)
		}
	}
	if g := d.canvas.RGBAAt(5, 50); g != (color.RGBA{}) {
		t.Errorf("left of frame 0: %v, want transparent", g)
	}
	if g := d.canvas.RGBAAt(10+75, 4+50); g.A == 0 || g.A == 255 {
		t.Errorf("frame 0's middle has alpha %d, want the plane's ~128", g.A)
	}
	d.next1()
	if d.werr != nil {
		t.Fatal(d.werr)
	}
	for _, p := range []image.Point{{0, 0}, {75, 50}, {149, 99}} {
		if g, want := d.canvas.RGBAAt(p.X, p.Y), opaque.RGBAAt(p.X, p.Y); !nearRGBA(g, want, 1) {
			t.Errorf("frame 1 at %v: %v, want %v", p, g, want)
		}
	}
	if g, want := d.canvas.RGBAAt(155, 60), ref.RGBAAt(145, 56); !nearRGBA(g, want, 1) { // past frame 1: frame 0 stays
		t.Errorf("frame 0 under frame 1's right: %v, want %v", g, want)
	}
}

// TestAnimWebPEmojiPlays is :explodes:: a custom emoji that's an
// animated WebP behind a .png URL loads (it was a blank tile, fetched
// again every minute), its still is the first frame, it plays at the
// emoji's size and streams when it's large, and with animations off it
// stays the still.
func TestAnimWebPEmojiPlays(t *testing.T) {
	u := "https://emoji.slack-edge.com/T1/explodes/0123456789abcdef.png"
	var big []webptest.Frame // 400×400, 4 frames: 2.5 MB of frames, past animKeepBytes
	for i, c := range []color.NRGBA{wRed, {0, 0, 255, 255}, {0, 255, 0, 255}, {9, 9, 9, 255}} {
		f := webptest.Solid(0, 0, 400, 400, 60, c)
		f.NoBlend = i%2 == 1
		big = append(big, f)
	}
	ub := "https://emoji.slack-edge.com/T1/big/0123456789abcdef.png"
	c, _ := gifCache(t, map[string][]byte{u: synthWebP(0), ub: webptest.Anim(400, 400, 0, big...)})

	e := readyEntry(t, c, u, 44)
	if e.frames != 3 || !c.IsAnimation(u, 44) || c.Failed(u, 44) {
		t.Fatalf("entry: %d frames, animation %v, failed %v", e.frames, c.IsAnimation(u, 44), c.Failed(u, 44))
	}
	if g := e.px[0].RGBAAt(0, 0); g != (color.RGBA{255, 0, 0, 255}) { // 8×8 isn't scaled up
		t.Errorf("the still's top left is %v, want frame 0's red", g)
	}
	if g := e.px[0].RGBAAt(0, 7); g.A != 0 {
		t.Errorf("the still's bottom left is %v, want transparent (frame 0 stops at row 6)", g)
	}
	if seen := drawFor(c, u, 44, animSettle+700*time.Millisecond); len(seen) < 4 {
		t.Errorf("%d distinct frames drawn in 850 ms, want it to play", len(seen))
	}
	readyEntry(t, c, ub, 0)
	if seen := drawFor(c, ub, 0, animSettle+600*time.Millisecond); len(seen) < 4 {
		t.Errorf("the large one: %d distinct frames drawn in 750 ms, want it to stream", len(seen))
	}
	if p := playerOf(c, ub, 0); p == nil || p.keep {
		t.Errorf("the large one's player %+v, want a streaming one", p)
	}
	c.SetAnimate(false)
	if seen := drawFor(c, u, 44, 400*time.Millisecond); len(seen) != 1 || seen[0] != e.op {
		t.Errorf("animations off: %d frames drawn, want the still only", len(seen))
	}
}

// Bytes that arrive whole and don't decode are a final failure: no retry
// is scheduled (nothing repaints for it), Get never fetches them again,
// and the idle sweep keeps the failure. A network error still retries.
func testUndecodableIsFinal(t *testing.T) {
	brokenAnim := synthWebP(0)
	if i := bytes.Index(brokenAnim, []byte("VP8L")); i > 0 {
		brokenAnim = append([]byte(nil), brokenAnim...)
		brokenAnim[i+8] = 0 // the first frame's VP8L signature
	}
	stillJunk := []byte("RIFF\x1a\x00\x00\x00WEBPVP8 \x0e\x00\x00\x00junkjunkjunkjk")
	files := map[string][]byte{
		"https://emoji.slack-edge.com/T1/a/0.png": brokenAnim,
		"https://emoji.slack-edge.com/T1/b/0.png": pngBytes(48, 48)[:60], // cut off after its header
		"https://emoji.slack-edge.com/T1/c/0.png": stillJunk,
	}
	var calls atomic.Int32
	inval := make(chan struct{}, 16)
	c := New(func(_ context.Context, u string) ([]byte, error) {
		calls.Add(1)
		if b, ok := files[u]; ok {
			return b, nil
		}
		return nil, errors.New("read tcp: connection reset by peer")
	}, "", func() { inval <- struct{}{} })
	for u := range files {
		c.Get(u, 44)
		waitInval(t, inval, u, 5*time.Second)
		k := key{u, 44}
		c.mu.Lock()
		f, ok := c.failed[k]
		c.mu.Unlock()
		if !ok || !f.final || !c.Failed(u, 44) {
			t.Fatalf("%s: failure %+v (%v), want a final one", u, f, ok)
		}
		c.mu.Lock()
		f.retry = time.Now().Add(-time.Hour) // long past any backoff
		c.failed[k] = f
		c.mu.Unlock()
		n := calls.Load()
		for i := 0; i < 3; i++ {
			if _, ok := c.Get(u, 44); ok {
				t.Fatalf("%s: ready", u)
			}
		}
		if c.Pending() != 0 || calls.Load() != n {
			t.Errorf("%s fetched again after its final failure", u)
		}
	}
	c.mu.Lock()
	wake := c.wake.at
	c.mu.Unlock()
	if !wake.IsZero() {
		t.Errorf("a repaint is scheduled at %v for failures that never retry", wake)
	}
	c.sweep(time.Now().Add(time.Hour).UnixMilli())
	c.mu.Lock()
	kept := len(c.failed)
	c.mu.Unlock()
	if kept != len(files) {
		t.Errorf("the sweep dropped final failures: %d left of %d", kept, len(files))
	}
	// a network error isn't final: it retries
	net := "https://emoji.slack-edge.com/T1/net/0.png"
	c.Get(net, 44)
	waitInval(t, inval, "the network error", 5*time.Second)
	c.mu.Lock()
	f := c.failed[key{net, 44}]
	c.mu.Unlock()
	if f.final || f.retry.IsZero() {
		t.Errorf("a network error's failure %+v, want a retry", f)
	}

	if got := retryAfter(1, undecodable(errors.New("png: invalid format"))); got != RetryPermanent {
		t.Errorf("an undecodable image retries after %v", got)
	}
	for _, err := range []error{image.ErrFormat, ErrTooBig, fmt.Errorf("x: %w", ErrTooBig)} {
		if errors.Is(undecodable(err), ErrUndecodable) {
			t.Errorf("%v made final", err)
		}
	}
}

// An image drawn again while it waits (it's on screen) loads before the
// rest of its lane's queue (what the picker or the last channel left
// there), unless it hasn't been drawn for animGrace by its turn; every
// queued image still loads, once.
func testDrawnLoadsJumpTheQueue(t *testing.T) {
	release := make(chan struct{})
	started := make(chan string, 1000)
	c := New(func(_ context.Context, u string) ([]byte, error) {
		started <- u
		<-release
		return pngBytes(8, 8), nil
	}, "", nil)
	url := func(i int) string {
		return fmt.Sprintf("https://emoji.slack-edge.com/T1/e%04d/0123456789abcdef.png", i)
	}
	next := func(what string) string {
		t.Helper()
		select {
		case u := <-started:
			return u
		case <-time.After(30 * time.Second):
			t.Fatalf("%s: no load started", what)
			return ""
		}
	}
	const n = 200
	for i := 0; i < n; i++ {
		c.Get(url(i), 16) // asked once each: a fast scroll
	}
	for k := 0; k < laneWorkers; k++ {
		next("the first loads")
	}
	stale, on := url(100), url(500)
	c.Get(stale, 16) // drawn again, then scrolled away
	c.Get(on, 16)    // queued at the back...
	c.Get(on, 16)    // ...and drawn again: on screen
	c.mu.Lock()
	w := c.waiting[key{stale, 16}]
	w.asked -= 2 * animGrace.Milliseconds()
	c.waiting[key{stale, 16}] = w
	c.mu.Unlock()

	release <- struct{}{}
	if u := next("the freed worker's load"); u != on {
		t.Fatalf("the freed worker loaded %s, want the one on screen (%s)", u, on)
	}
	release <- struct{}{}
	if u := next("the next load"); u != url(laneWorkers) {
		t.Fatalf("then %s, want the queue's head %s (the stale one waits its turn)", u, url(laneWorkers))
	}
	close(release)
	seen := map[string]int{}
	for k := laneWorkers + 2; k < n+1; k++ {
		seen[next("the rest")]++
	}
	for u, k := range seen {
		if k != 1 {
			t.Errorf("%s loaded %d times", u, k)
		}
	}
	if seen[stale] != 1 {
		t.Errorf("the stale one loaded %d times, want once at its turn", seen[stale])
	}
	for dl := time.Now().Add(5 * time.Second); c.Pending() > 0 && time.Now().Before(dl); time.Sleep(10 * time.Millisecond) {
	}
	c.mu.Lock()
	left := len(c.waiting)
	c.mu.Unlock()
	if c.Pending() != 0 || left != 0 {
		t.Errorf("%d pending, %d waiting after the queue drained", c.Pending(), left)
	}
}

// An animated WebP decodes (DecodeBudget: a copy of the image, Copy
// Image) to its first frame on its canvas, as playback draws it first and
// Chromium's copyImageAt copies the frame shown: synthWebP's red over
// rows 0-5, the rest clear.
func testDecodeAnimWebPFirstFrame(t *testing.T) {
	var img image.Image
	err := WithBudget(context.Background(), func(b *Budget) error {
		var err error
		img, err = DecodeBudget(synthWebP(0), MaxPixels, MaxSide, b)
		return err
	})
	if err != nil {
		t.Fatalf("an animated WebP doesn't decode: %v", err)
	}
	if img.Bounds().Size() != image.Pt(8, 8) {
		t.Fatalf("decoded %v, want the 8x8 canvas", img.Bounds().Size())
	}
	at := func(x, y int) color.RGBA {
		r, g, b, a := img.At(x, y).RGBA()
		return color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), uint8(a >> 8)}
	}
	for p, want := range map[image.Point]color.RGBA{{0, 0}: {255, 0, 0, 255}, {7, 5}: {255, 0, 0, 255}, {3, 3}: {255, 0, 0, 255}, {0, 7}: {}, {7, 7}: {}} {
		if g := at(p.X, p.Y); !nearRGBA(g, want, 2) {
			t.Errorf("pixel %v %v, want %v", p, g, want)
		}
	}
	if _, err := decodeWithinSide(synthWebP(0), 4); err == nil {
		t.Error("an 8x8 animation decoded under a 4px side limit")
	}
}

// decodeWithinSide is DecodeBudget with a side limit of side px.
func decodeWithinSide(data []byte, side int) (image.Image, error) {
	var img image.Image
	err := WithBudget(context.Background(), func(b *Budget) error {
		var err error
		img, err = DecodeBudget(data, side*side, side, b)
		return err
	})
	return img, err
}

// WebP image bytes are untrusted (any workspace member can upload a
// custom emoji), and x/image allocates a frame's pixels from the
// bitstream's own 14-bit size fields before it reads them: a ~30-byte
// VP8L chunk claiming 16384×16384 fills 1 GiB, a lossy VP8 one ~400 MB.
// Here a crafted bomb is rejected by its header, with no large allocation
// and no decode, as libwebp's demux rejects it (a frame's picture must be
// its ANMF rectangle's size, the rectangle must lie in the canvas, and a
// VP8X still's picture must be the canvas's size). Synthetic files only.
// allocBytes is how many bytes f allocates (TotalAlloc delta): a header
// bomb that decoded would allocate hundreds of MB, one rejected cheaply
// only kilobytes.
func allocBytes(f func()) uint64 {
	var a, b runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	f()
	runtime.GC()
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc
}

// loadBytesAlloc runs the cache's real decode entry (loadImage, which
// drives Decode for stills and the frame compose for animations) on data,
// and reports how many bytes it allocated and the error. A size or
// structure bomb must be rejected cheaply; a decode of the claimed size
// would allocate hundreds of MB.
func loadBytesAlloc(data []byte) (uint64, error) {
	c := &Cache{
		fetch: func(context.Context, string) ([]byte, error) { return data, nil },
		ctx:   context.Background(),
	}
	k := key{url: "https://files.slack.com/x.webp", size: 16} // not DiskOK: memory only
	var err error
	n := allocBytes(func() { _, _, _, _, _, err = c.loadImage(k) })
	return n, err
}

func vp8lChunk(w, h int) []byte {
	return webptest.Chunk("VP8L", webptest.VP8LSolid(w, h, color.NRGBA{1, 2, 3, 255}))
}

// webpSize reads only the picture's header, never its pixels.
func testWebPSizeReadsHeaderOnly(t *testing.T) {
	// a lossless picture claiming 16384², a lossy one claiming 16383²
	if w, h, ok := webpSize(vp8lChunk(16384, 16384), true); !ok || w != 16384 || h != 16384 {
		t.Errorf("VP8L header: %d×%d ok=%v, want 16384×16384", w, h, ok)
	}
	vp8 := webptest.Chunk("VP8 ", webptest.VP8Header(16383, 16383, 16))
	if w, h, ok := webpSize(vp8, false); !ok || w != 16383 || h != 16383 {
		t.Errorf("VP8 header: %d×%d ok=%v, want 16383×16383", w, h, ok)
	}
	// rubbish, a truncated header, a lossy frame that isn't a key frame
	for _, bad := range [][]byte{
		webptest.Chunk("VP8L", []byte("junk")),
		webptest.Chunk("VP8L", []byte{0x2f, 0}),
		webptest.Chunk("VP8 ", []byte{1, 0, 0, 0x9d, 0x01, 0x2a, 1, 0, 1, 0, 0, 0, 0, 0, 0, 0}),
	} {
		lossless := string(bad[:4]) == "VP8L"
		if _, _, ok := webpSize(bad, lossless); ok {
			t.Errorf("a bad %s picture passed webpSize", bad[:4])
		}
	}
}

// A frame whose picture header claims a larger size than its ANMF
// rectangle is rejected before x/image allocates the claimed size.
// Measured across the real decode entry (loadImage): the frame-size guard
// lives in both indexWebP and drawWebP, so the allocation stays small even
// though the pictures claim 16384².
func testWebPFrameSizeMustMatchRect(t *testing.T) {
	bombs := map[string][]byte{
		"VP8L 16384² in a 1×1 frame": webptest.Anim(1, 1, 0,
			webptest.Frame{X: 0, Y: 0, W: 1, H: 1, DurMS: 50, Chunks: [][]byte{vp8lChunk(16384, 16384)}}),
		"VP8 16383² in a 1×1 frame": webptest.Anim(1, 1, 0,
			webptest.Frame{X: 0, Y: 0, W: 1, H: 1, DurMS: 50, Chunks: [][]byte{webptest.Chunk("VP8 ", webptest.VP8Header(16383, 16383, 16))}}),
	}
	for name, data := range bombs {
		n, err := loadBytesAlloc(data)
		if n > 16<<20 {
			t.Errorf("%s: decoding allocated %d bytes (a decode of the claimed size, not the 1×1 frame)", name, n)
		}
		if err == nil {
			t.Errorf("%s: decoded instead of being rejected", name)
		}
	}
}

// A frame whose rectangle isn't fully inside the canvas is rejected
// (libwebp's CheckFrameBounds), so it can't compose past the canvas.
func testWebPFrameBoundsChecked(t *testing.T) {
	for _, f := range []webptest.Frame{
		webptest.Solid(0, 0, 4, 4, 50, color.NRGBA{255, 0, 0, 255}), // 4×4 past a 2×2 canvas
		webptest.Solid(2, 0, 2, 2, 50, color.NRGBA{255, 0, 0, 255}), // offset past the right edge
	} {
		if _, err := testIndexWebP(webptest.Anim(2, 2, 0, f)); err == nil {
			t.Errorf("a frame at %v past the 2×2 canvas was indexed", image.Rect(f.X, f.Y, f.X+f.W, f.Y+f.H))
		}
	}
	// a frame flush with the canvas is in bounds
	if _, err := testIndexWebP(webptest.Anim(4, 4, 0, webptest.Solid(0, 0, 4, 4, 50, color.NRGBA{0, 255, 0, 255}))); err != nil {
		t.Errorf("a frame filling the canvas: %v", err)
	}
}

// A still VP8X WebP whose inner picture header claims a larger size than
// the VP8X canvas is rejected before decoding (libwebp's
// ParseHeadersInternal checks the picture against the canvas): the canvas,
// which the gating sees, is a real bound on the decode.
func testWebPStillInnerSizeChecked(t *testing.T) {
	bomb := webptest.Still(2, 2, 0, vp8lChunk(16384, 16384)) // 2×2 canvas, 16384² inner
	var err error
	if n := allocBytes(func() { _, err = Decode(bomb) }); n > 16<<20 {
		t.Errorf("decoding allocated %d bytes for a 2×2 canvas with a 16384² inner picture", n)
	}
	if err == nil {
		t.Error("a VP8X still with an oversized inner picture decoded")
	}
	lossy := webptest.Still(2, 2, 0, webptest.Chunk("VP8 ", webptest.VP8Header(16383, 16383, 16)))
	if n := allocBytes(func() { _, err = Decode(lossy) }); n > 16<<20 {
		// without the canvas check, x/image's VP8 DecodeFrame calls ensureImg
		// (~400 MB for 16383²) before it fails parsing the garbage body
		t.Errorf("decoding allocated %d bytes for a 2×2 canvas with a 16383² inner lossy picture", n)
	}
	if err == nil {
		t.Error("a VP8X still with an oversized inner lossy picture decoded")
	}
}

// A legitimate lossless still with alpha and metadata is RIFF/WEBP/VP8X
// (ALPHA_FLAG)/…/VP8L, because libwebp's mux sets ALPHA_FLAG for any
// image with alpha, VP8L included. x/image refuses VP8L under the alpha
// flag, so imgcache rewraps the inner picture as a still of its own and
// decodes it, as Chromium shows it.
func testWebPStillAlphaFlagLossless(t *testing.T) {
	vp8l := webptest.Chunk("VP8L", webptest.VP8LSolid(8, 8, color.NRGBA{10, 20, 30, 128}))
	iccp := webptest.Chunk("ICCP", []byte("icc profile"))
	exif := webptest.Chunk("EXIF", []byte("exif"))
	// ALPHA_FLAG + ICCP + EXIF around a VP8L (its own alpha): the real shape
	data := webptest.Still(8, 8, 0x10|0x20|0x08, iccp, vp8l, exif)
	if _, err := webp.Decode(bytes.NewReader(data)); err == nil {
		t.Skip("x/image/webp decodes VP8L under the alpha flag now: the rewrap may be unnecessary")
	}
	m, err := Decode(data)
	if err != nil {
		t.Fatalf("a VP8X+ALPHA_FLAG+VP8L still: %v (Chromium and Slack show it)", err)
	}
	if b := m.Bounds(); b.Dx() != 8 || b.Dy() != 8 {
		t.Fatalf("decoded %v, want 8×8", b)
	}
	if g, ok := m.(*image.NRGBA); !ok {
		t.Errorf("decoded %T, want *image.NRGBA", m)
	} else if p := g.NRGBAAt(0, 0); p != (color.NRGBA{10, 20, 30, 128}) {
		t.Errorf("pixel %v, want the VP8L's {10 20 30 128}", p)
	}
}

// Valid still WebP of every shape this package rewraps still decodes to
// the same image: a simple VP8L, a simple lossy VP8, and a VP8X lossy
// still with alpha (the x/image test picture's chunks).
func testWebPStillsDecode(t *testing.T) {
	simpleL := webptest.Simple(vp8lChunk(5, 5))
	if m, err := Decode(simpleL); err != nil || m.Bounds() != image.Rect(0, 0, 5, 5) {
		t.Errorf("simple VP8L: %v %v", err, m.Bounds())
	}
	still, err := os.ReadFile("testdata/blue-purple-pink.lossy.webp")
	if err != nil {
		t.Fatal(err)
	}
	ref, err := webp.Decode(bytes.NewReader(still)) // x/image, directly
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(still) // through the rewrap
	if err != nil {
		t.Fatalf("simple lossy VP8: %v", err)
	}
	if got.Bounds() != ref.Bounds() {
		t.Errorf("lossy VP8: %v, want %v", got.Bounds(), ref.Bounds())
	}
	for _, p := range []image.Point{{0, 0}, {75, 50}, {149, 99}} {
		gr, _, _, _ := got.At(p.X, p.Y).RGBA()
		rr, _, _, _ := ref.At(p.X, p.Y).RGBA()
		if gr != rr {
			t.Errorf("lossy VP8 at %v: red %d, want %d", p, gr>>8, rr>>8)
		}
	}
	// a VP8X with ALPH + VP8 (the lossy chunk under an alpha flag): the
	// ALPH is wrapped back in
	vp8 := still[12:] // the VP8 chunk of the simple file
	alph := webptest.Chunk("ALPH", append([]byte{0}, make([]byte, 150*100)...))
	ext := webptest.Still(150, 100, 0x10, alph, vp8)
	if m, err := Decode(ext); err != nil {
		t.Errorf("VP8X+ALPH+VP8 still: %v", err)
	} else if _, ok := m.(*image.NYCbCrA); !ok {
		t.Errorf("VP8X+ALPH+VP8 decoded %T, want *image.NYCbCrA", m)
	}
}
