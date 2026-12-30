package popups

import (
	"bytes"
	"compress/lzw"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// The viewer, Copy Image and the GIF picker under imgcache's decode memory:
// an original too big to decode is replaced by the file's largest Slack
// thumbnail (shown; copied, and toasted as a smaller copy) only for that
// reason, never for a slow download or encode; and the picker's GIFs decode
// in the small lane, their first gifAnimMaxFrames frames only, kept frames
// charged. Synthetic images; no network, no clipboard.

// progressiveJPEG is a complete, valid progressive JPEG of w×h at 4:4:4:
// a quantization table, a DC Huffman table of one 1-bit code, one DC scan
// in which every block's difference is 0 (one 0 bit a block), and EOI (as
// imgcache's decfixtures_test.go builds it, which decodes it). At 6000×6000
// its decode holds the 108 MB image and 72 MB of int16 coefficients a
// component: past imgcache.MaxDecode at the second component, so it's
// ErrOverCap; with room, it would decode to a flat grey 6000×6000.
func progressiveJPEG(w, h int) []byte {
	seg := func(marker byte, payload []byte) []byte {
		n := len(payload) + 2
		return append([]byte{0xff, marker, byte(n >> 8), byte(n)}, payload...)
	}
	out := []byte{0xff, 0xd8}
	dqt := make([]byte, 65)
	for i := 1; i < 65; i++ {
		dqt[i] = 1
	}
	out = append(out, seg(0xdb, dqt)...)
	sof := []byte{8, byte(h >> 8), byte(h), byte(w >> 8), byte(w), 3}
	for i := 0; i < 3; i++ {
		sof = append(sof, byte(i+1), 0x11, 0)
	}
	out = append(out, seg(0xc2, sof)...)
	dht := make([]byte, 18)
	dht[1] = 1 // one code of length 1, for category 0
	out = append(out, seg(0xc4, dht)...)
	out = append(out, seg(0xda, []byte{3, 1, 0, 2, 0, 3, 0, 0, 0, 0})...)
	blocks := ((w + 7) / 8) * ((h + 7) / 8) * 3
	out = append(out, make([]byte, (blocks+7)/8)...)
	return append(out, 0xff, 0xd9)
}

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

const (
	testOrig  = "https://files.slack.com/files-pri/T1-F1/photo.jpg"
	testThumb = "https://files.slack.com/files-tmb/T1-F1-abc/photo_1024.png"
)

// TestLightboxShowsThumbnailForOverCapOriginal: a valid photo whose
// original needs more decode memory than an image may have opens in the
// viewer as its largest Slack thumbnail, never "This image couldn't be
// loaded", and stays that way once the original has failed. The original
// is a complete progressive JPEG: without the cap it would decode, and the
// viewer would show it (2048 px) instead; without the thumbnail standing in,
// the viewer would show nothing.
func TestLightboxShowsThumbnailForOverCapOriginal(t *testing.T) {
	data := map[string][]byte{testOrig: progressiveJPEG(6000, 6000), testThumb: testPNG(t, 1024, 768)}
	imgs := imgcache.New(func(_ context.Context, u string) ([]byte, error) {
		if b, ok := data[u]; ok {
			return b, nil
		}
		return nil, errors.New("404")
	}, "", nil)
	file := &richtext.File{ID: "F1", Name: "photo.jpg", Mime: "image/jpeg", IsImage: true, URL: testOrig,
		Thumb: &richtext.Image{URL: testThumb, W: 1024, H: 768, Proxy: true}}
	it := lbItem{img: *file.Thumb, file: file}
	if it.displayURL() != testOrig {
		t.Fatalf("the viewer shows %s, want the original", it.displayURL())
	}
	for end := time.Now().Add(60 * time.Second); !imgs.Failed(testOrig, 0); time.Sleep(15 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the over-cap original neither loaded nor failed in 60 s")
		}
		img, ok, msg := lbShown(imgs, it)
		if msg == "This image couldn't be loaded" {
			t.Fatal("the viewer reported the photo as not loadable; its thumbnail should stand in")
		}
		if ok && img.Size() != image.Pt(1024, 768) {
			t.Fatalf("the viewer shows a %v image, want the 1024×768 thumbnail (the original is past the decode memory)", img.Size())
		}
	}
	var shown paint.ImageOp
	ok, msg := false, ""
	for end := time.Now().Add(30 * time.Second); !ok && time.Now().Before(end); time.Sleep(15 * time.Millisecond) {
		shown, ok, msg = lbShown(imgs, it)
	}
	if !ok || shown.Size() != image.Pt(1024, 768) || msg != "" {
		t.Fatalf("once the original failed the viewer shows ok=%v %v %q, want the 1024×768 thumbnail", ok, shown.Size(), msg)
	}
}

// copyFake serves copyFetch from data (a delay per URL first, ctx
// permitting; failF's error instead, for a URL it has one for) and records
// what copyWrite is given (failing with failW for an image of the size it
// names).
type copyFake struct {
	data   map[string][]byte
	delay  map[string]time.Duration
	failF  map[string]error
	failW  map[image.Point]error
	mu     sync.Mutex
	copied []image.Rectangle
}

func (f *copyFake) install(t *testing.T) {
	prevF, prevW := copyFetch, copyWrite
	t.Cleanup(func() { copyFetch, copyWrite = prevF, prevW })
	copyFetch = func(ctx context.Context, _ Host, u string, _ bool) ([]byte, error) {
		select {
		case <-time.After(f.delay[u]):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if err := f.failF[u]; err != nil {
			return nil, err
		}
		if b, ok := f.data[u]; ok {
			return b, nil
		}
		return nil, errors.New("http 404")
	}
	copyWrite = func(ctx context.Context, img image.Image, charge func(int64) error) error {
		if err := f.failW[img.Bounds().Size()]; err != nil {
			return err
		}
		if err := charge(4 * int64(img.Bounds().Dx()) * int64(img.Bounds().Dy())); err != nil {
			return err
		}
		f.mu.Lock()
		f.copied = append(f.copied, img.Bounds())
		f.mu.Unlock()
		return nil
	}
}

func TestGIFPickerFiles(t *testing.T) {
	t.Run("copyImageOverCapCopiesThumbnail", testCopyImageOverCapCopiesThumbnail)
	t.Run("copyImageSlowOriginalIsCopied", testCopyImageSlowOriginalIsCopied)
	t.Run("copyImageNoStandInForOtherFailures", testCopyImageNoStandInForOtherFailures)
	t.Run("gIFPickerDecodeBudgeted", testGIFPickerDecodeBudgeted)
	t.Run("gIFPickerSmallLane", testGIFPickerSmallLane)
	t.Run("gIFPickerCloseReleasesFrames", testGIFPickerCloseReleasesFrames)
	t.Run("gIFPickerTabHideReleases", testGIFPickerTabHideReleases)
	t.Run("gIFPickerIdleSweep", testGIFPickerIdleSweep)
	t.Run("gIFPickerBusyRetries", testGIFPickerBusyRetries)
	t.Run("copyImageFakeslack", testCopyImageFakeslack)
	t.Run("copyImageLocal", testCopyImageLocal)
}

// testCopyImageOverCapCopiesThumbnail: Copy image on a photo whose
// original Clack can't decode within the decode memory copies the file's
// largest thumbnail in its place and says so (smaller); with no thumbnail
// the original's reason (over the cap) is what's reported.
func testCopyImageOverCapCopiesThumbnail(t *testing.T) {
	f := &copyFake{data: map[string][]byte{testOrig: progressiveJPEG(6000, 6000), testThumb: testPNG(t, 1024, 768)}}
	f.install(t)
	smaller, err := copyImageWork(context.Background(), nil, testOrig, testThumb, true)
	if err != nil || !smaller {
		t.Fatalf("Copy image of an over-cap original: smaller=%v %v, want the thumbnail copied, as a smaller copy", smaller, err)
	}
	if len(f.copied) != 1 || f.copied[0] != image.Rect(0, 0, 1024, 768) {
		t.Errorf("copied %v, want only the 1024×768 thumbnail", f.copied)
	}
	f.copied = nil
	smaller, err = copyImageWork(context.Background(), nil, testOrig, "", true)
	if !errors.Is(err, imgcache.ErrTooBig) || smaller || len(f.copied) != 0 {
		t.Errorf("the original alone: smaller=%v copied %v, %v; want ErrTooBig and nothing copied", smaller, f.copied, err)
	}
}

// testCopyImageSlowOriginalIsCopied: an original that fits but takes
// longer than 8 s to download is still the one copied, with the whole of
// the copy's time (run's 15 s), never its thumbnail. With a cut-off for
// the original, the thumbnail would be copied and toasted as the image.
func testCopyImageSlowOriginalIsCopied(t *testing.T) {
	if testing.Short() {
		t.Skip("waits 9 s")
	}
	f := &copyFake{
		data:  map[string][]byte{testOrig: testPNG(t, 3000, 2000), testThumb: testPNG(t, 1024, 683)},
		delay: map[string]time.Duration{testOrig: 9 * time.Second},
	}
	f.install(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second) // as run gives it
	defer cancel()
	smaller, err := copyImageWork(ctx, nil, testOrig, testThumb, true)
	if err != nil || smaller {
		t.Fatalf("a 9 s original: smaller=%v %v, want the original copied", smaller, err)
	}
	if len(f.copied) != 1 || f.copied[0] != image.Rect(0, 0, 3000, 2000) {
		t.Errorf("copied %v, want only the 3000×2000 original", f.copied)
	}
}

// testCopyImageNoStandInForOtherFailures: a copy whose original fails for
// a reason that isn't the original itself (its download fails, its
// clipboard helper fails, it times out) reports that failure and copies
// nothing in its place, though the thumbnail would copy: the thumbnail
// stands in only for an original Clack can't decode or download at all.
func testCopyImageNoStandInForOtherFailures(t *testing.T) {
	orig, thumb := testPNG(t, 300, 200), testPNG(t, 100, 66)
	for _, c := range []struct {
		name string
		fake *copyFake
		ctx  time.Duration
	}{
		{name: "download fails", fake: &copyFake{failF: map[string]error{testOrig: errors.New("core: Fetch: http 500")}}},
		{name: "clipboard helper fails", fake: &copyFake{failW: map[image.Point]error{{300, 200}: errors.New("xclip: exit status 1")}}},
		{name: "times out", fake: &copyFake{delay: map[string]time.Duration{testOrig: time.Hour}}, ctx: 300 * time.Millisecond},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := c.fake
			f.data = map[string][]byte{testOrig: orig, testThumb: thumb}
			f.install(t)
			ctx := context.Background()
			if c.ctx > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, c.ctx)
				defer cancel()
			}
			smaller, err := copyImageWork(ctx, nil, testOrig, testThumb, true)
			if err == nil || smaller || len(f.copied) != 0 {
				t.Errorf("smaller=%v copied %v, %v; want the original's failure and nothing copied", smaller, f.copied, err)
			}
		})
	}
}

// TestStandInReasons: the reasons a thumbnail may stand in for an original,
// and none else.
func TestStandInReasons(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{imgcache.ErrOverCap, true},
		{imgcache.ErrTooBig, true},
		{fmt.Errorf("decode: %w", image.ErrFormat), true},
		{fmt.Errorf("core: Fetch: file over 64 MB: %w", slack.ErrTooLarge), true},
		{context.DeadlineExceeded, false},
		{context.Canceled, false},
		{fmt.Errorf("%w (after %w)", imgcache.ErrTooBig, context.DeadlineExceeded), false},
		{imgcache.ErrBusy, false},
		{imgcache.ErrUndecodable, false},
		{errors.New("core: Fetch: http 500"), false},
	} {
		if got := standIn(c.err); got != c.want {
			t.Errorf("standIn(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}

// manyFrameGIF is a GIF of frames frames, each the whole w×h screen of
// colour 0, its LZW data a few KB a frame: what a 12 MB GIF of thousands
// of big frames is made of.
func manyFrameGIF(w, h, frames int) []byte {
	var lz bytes.Buffer
	lw := lzw.NewWriter(&lz, lzw.LSB, 2)
	lw.Write(make([]byte, w*h))
	lw.Close()
	var sub []byte
	for p := lz.Bytes(); len(p) > 0; {
		n := min(255, len(p))
		sub = append(sub, byte(n))
		sub = append(sub, p[:n]...)
		p = p[n:]
	}
	sub = append(sub, 0)
	out := []byte("GIF89a")
	out = append(out, byte(w), byte(w>>8), byte(h), byte(h>>8), 0x80, 0, 0) // a 2-colour global table
	out = append(out, 0, 0, 0, 255, 255, 255)
	for i := 0; i < frames; i++ {
		out = append(out, 0x21, 0xf9, 4, 0, 5, 0, 0, 0) // 50 ms
		out = append(out, 0x2c, 0, 0, 0, 0, byte(w), byte(w>>8), byte(h), byte(h>>8), 0)
		out = append(out, 2)
		out = append(out, sub...)
	}
	return append(out, 0x3b)
}

func allocBytes(f func()) uint64 {
	var a, b runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	f()
	runtime.GC()
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc
}

func serveGIF(t *testing.T, data []byte) {
	gifAnims.mu.Lock()
	prev := gifAnims.fetch
	gifAnims.fetch = func(context.Context, string) ([]byte, error) { return data, nil }
	gifAnims.mu.Unlock()
	t.Cleanup(func() { gifAnims.mu.Lock(); gifAnims.fetch = prev; gifAnims.mu.Unlock() })
}

// testGIFPickerDecodeBudgeted: the picker decodes a GIF of 400 1024×1024
// frames (420 MB of frames as stdlib's DecodeAll decoded them) through the
// budgeted decoder, its first gifAnimMaxFrames only, and the frames it
// keeps stay charged to the decode memory until it lets them go.
func testGIFPickerDecodeBudgeted(t *testing.T) {
	serveGIF(t, manyFrameGIF(1024, 1024, 400))
	var d gifDecoded
	var err error
	alloc := allocBytes(func() { d, err = gifAnimDecode("https://media.giphy.com/media/x/200w.gif", 64) })
	if err != nil {
		t.Fatalf("decoding a 400-frame GIF: %v", err)
	}
	defer d.keep.Release()
	if len(d.frames) != gifAnimMaxFrames {
		t.Errorf("%d frames, want the first %d", len(d.frames), gifAnimMaxFrames)
	}
	if alloc > 220<<20 {
		t.Errorf("the picker allocated %d bytes for a GIF it shows %d frames of (every frame is ~420 MB)", alloc, gifAnimMaxFrames)
	}
	if want := int64(4 * 64 * 64 * len(d.frames)); d.keep.Used() != want || d.bytes != int(want) {
		t.Errorf("the kept frames are charged %d (%d counted), want %d", d.keep.Used(), d.bytes, want)
	}
}

// testGIFPickerSmallLane: a preview whose decode and frames pass the small
// threshold (8 MiB) doesn't wait for the big-decode slot: a big decode
// holding it (a lightbox original, a Copy image) doesn't hold the picker up.
func testGIFPickerSmallLane(t *testing.T) {
	serveGIF(t, manyFrameGIF(200, 200, 60)) // 60 frames of 198 px: 9.4 MB composed
	big := imgcache.NewBudget()
	defer big.Release()
	if err := big.Charge(16 << 20); err != nil { // past the small threshold: it holds the slot
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		d, err := gifAnimDecode("https://media.giphy.com/media/y/200w.gif", 198)
		d.keep.Release()
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("the preview with the big slot held: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the GIF picker's preview waited for the big-decode slot")
	}
}

// gifKeys draws every key of keys (gifAnimGet, as the GIF tab's tiles do)
// every 20 ms until all are ready or d passes, and reports whether they
// were.
func gifKeys(urls []string, px int, d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		ready := 0
		for _, u := range urls {
			if _, ok := gifAnimGet(nil, u, px, time.Now()); ok {
				ready++
			}
		}
		if ready == len(urls) {
			return true
		}
	}
	return false
}

func gifKept() (n, kept int) {
	gifAnims.mu.Lock()
	defer gifAnims.mu.Unlock()
	return len(gifAnims.m), gifAnims.kept
}

// photo48MP is a valid 48 MP (8064×6048) baseline 4:2:0 JPEG: a phone
// photo, 73 MB to decode.
func photo48MP(t *testing.T) []byte {
	t.Helper()
	m := image.NewYCbCr(image.Rect(0, 0, 8064, 6048), image.YCbCrSubsampleRatio420)
	for i := range m.Y {
		m.Y[i] = byte(i)
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, m, &jpeg.Options{Quality: 75}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// testGIFPickerCloseReleasesFrames: the GIF tab's kept frames (charged to
// the decode memory as kept, never given back on demand) are let go when
// the picker closes, so a 48 MP photo decodes after it, as on ui. Nine
// 120-frame previews at 2x keep 169 MB: with them still charged, the
// photo's 73 MB doesn't fit what's left of the 224 MiB a decode may hold,
// and it fails busy.
func testGIFPickerCloseReleasesFrames(t *testing.T) {
	t.Cleanup(gifAnimReleaseAll)
	photo := photo48MP(t)
	serveGIF(t, manyFrameGIF(200, 200, 120))
	var urls []string
	for i := 0; i < 9; i++ {
		urls = append(urls, fmt.Sprintf("https://media.giphy.com/media/close%d/200w.gif", i))
		if !gifKeys(urls, 198, 60*time.Second) { // the tiles on screen, as one more loads
			t.Fatalf("the picker's %d previews didn't all load", len(urls))
		}
	}
	if _, kept := gifKept(); kept < 160<<20 {
		t.Fatalf("the open picker keeps %d bytes of frames, want the nine previews' ~169 MB", kept)
	}
	p := &EmojiPicker{}
	p.setGifMode(true) // the GIF tab was shown
	p.gifMode = true
	p.Dismiss()
	if n, kept := gifKept(); n != 0 || kept != 0 {
		t.Fatalf("after the picker closed: %d animations keep %d bytes, want none", n, kept)
	}
	img, err := imgcache.Decode(photo)
	if err != nil {
		t.Fatalf("a 48 MP photo after the GIF picker closed: %v", err)
	}
	if img.Bounds().Dx() != 8064 {
		t.Errorf("decoded %v, want 8064 wide", img.Bounds())
	}
}

// testGIFPickerTabHideReleases: switching the picker from its GIF tab back
// to emoji lets the animations go too.
func testGIFPickerTabHideReleases(t *testing.T) {
	t.Cleanup(gifAnimReleaseAll)
	serveGIF(t, manyFrameGIF(100, 100, 10))
	if !gifKeys([]string{"https://media.giphy.com/media/tab/200w.gif"}, 64, 30*time.Second) {
		t.Fatal("the preview didn't load")
	}
	p := &EmojiPicker{}
	p.setGifMode(true)
	p.setGifMode(false)
	if n, kept := gifKept(); n != 0 || kept != 0 {
		t.Errorf("after the GIF tab hid: %d animations keep %d bytes, want none", n, kept)
	}
}

// testGIFPickerIdleSweep: an animation no tile has drawn for gifAnimIdle is
// let go by the sweep, without the picker closing (an owner that just
// stops drawing it).
func testGIFPickerIdleSweep(t *testing.T) {
	t.Cleanup(gifAnimReleaseAll)
	serveGIF(t, manyFrameGIF(100, 100, 10))
	if !gifKeys([]string{"https://media.giphy.com/media/idle/200w.gif"}, 64, 30*time.Second) {
		t.Fatal("the preview didn't load")
	}
	for end := time.Now().Add(gifAnimIdle * 4); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if n, kept := gifKept(); n == 0 && kept == 0 {
			return
		}
	}
	n, kept := gifKept()
	t.Errorf("%v after it was last drawn, %d animations still keep %d bytes", gifAnimIdle*4, n, kept)
}

// testGIFPickerBusyRetries: a preview the decode memory is too full for
// isn't failed for good: once the memory frees, a later draw loads it and
// it animates. Mark busy previews failed and it never does.
func testGIFPickerBusyRetries(t *testing.T) {
	t.Cleanup(gifAnimReleaseAll)
	serveGIF(t, manyFrameGIF(200, 200, 120)) // 18.8 MB of frames at 198 px: past the reserve
	hold := imgcache.NewKeepBudget()
	if err := hold.Charge(imgcache.MaxDecode); err != nil {
		t.Fatalf("filling the decode memory: %v", err)
	}
	u := "https://media.giphy.com/media/busy/200w.gif"
	k := gifAnimKey{u, 198}
	gifAnimGet(nil, u, 198, time.Now())
	busy := false
	for end := time.Now().Add(30 * time.Second); !busy && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		gifAnimGet(nil, u, 198, time.Now())
		gifAnims.mu.Lock()
		a := gifAnims.m[k]
		busy = a != nil && a.busy && !a.loading
		failed := a != nil && a.failed
		gifAnims.mu.Unlock()
		if failed {
			hold.Release()
			t.Fatal("a preview the decode memory was too full for was failed for good")
		}
	}
	hold.Release()
	if !busy {
		t.Fatal("the preview never found the decode memory busy")
	}
	if !gifKeys([]string{u}, 198, 30*time.Second) {
		t.Fatal("the preview didn't animate once the decode memory freed")
	}
}

// Download location: lbSave writes into DownloadDir when set, and into the
// folder ChooseDownloadDir picks when it asks (Choose location for each
// download: Slack's showOpenDialog with openDirectory, not a save
// dialog); a closed chooser is ErrDownloadCanceled and saves nothing.
func TestDownloadLocation(t *testing.T) {
	t.Cleanup(func() { DownloadDir, ChooseDownloadDir = nil, nil })
	dir := t.TempDir()
	DownloadDir = func() string { return dir }
	p, err := lbSave("report.pdf", "", []byte("%PDF-1.4"))
	if err != nil || filepath.Dir(p) != dir || filepath.Base(p) != "report.pdf" {
		t.Fatalf("into the chosen folder: %q, %v", p, err)
	}
	// asking: the picked folder, under the cleaned name
	picked := t.TempDir()
	ChooseDownloadDir = func() (string, bool, error) { return picked, true, nil }
	p, err = lbSave("../a/b.png", "", []byte("\x89PNG\r\n\x1a\n"))
	if err != nil || filepath.Dir(p) != picked || filepath.Base(p) != "_a_b.png" {
		t.Fatalf("asked: %q, %v", p, err)
	}
	ChooseDownloadDir = func() (string, bool, error) { return "", true, ErrDownloadCanceled }
	if _, err := lbSave("x.txt", "", []byte("x")); err != ErrDownloadCanceled {
		t.Fatalf("closed chooser: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "x.txt")); err == nil {
		t.Error("a closed chooser still saved into the folder")
	}
	// not asking (off, or no chooser): the folder again
	ChooseDownloadDir = func() (string, bool, error) { return "", false, nil }
	if p, err := lbSave("x.txt", "", []byte("x")); err != nil || filepath.Dir(p) != dir {
		t.Fatalf("not asking: %q, %v", p, err)
	}
}

func TestDownloadToastFiles(t *testing.T) {
	t.Run("downloadToastFlow", testDownloadToastFlow)
	t.Run("downloadToastFailedStart", testDownloadToastFailedStart)
	t.Run("downloadToastFastFailureBeforeFirstFrame", testDownloadToastFastFailureBeforeFirstFrame)
}

// Slack's download toast (DownloadToast, DownloadControls) over core's
// streaming download, for a file over the old 64 MB cap: the inverted
// pillow's "{downloaded} of {total} " meta, Pause and Cancel while it
// downloads; Cancel leaves "Canceled" with Retry and no partial file;
// Retry downloads it whole; complete, the single item offers its folder,
// and 10 s later the toast is gone.
func testDownloadToastFlow(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	a := core.New(slack.New(fs.Creds()), store.New(""))
	t.Cleanup(func() { a.Downloads().CancelAll() })
	dir := t.TempDir()
	DownloadDir = func() string { return dir }
	t.Cleanup(func() { DownloadDir = nil })
	th := theme.New(false)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	h := &tzHost{a: a, th: th, im: imgcache.New(noFetch, "", nil)}

	const size = 80 << 20
	sf := fs.AddBigFile("F0TOASTEXE1", fakeslack.BigFile{Name: "game_scarlett_master.exe", Size: size, HoldAt: 10 << 20})
	f := richtext.File{ID: sf.ID, Name: sf.Name, Title: sf.Title, Type: "exe", PrettyType: "Windows Application", Size: size, Mode: "hosted",
		URL: sf.URLPrivate, Download: sf.URLPrivateDownload, Permalink: sf.Permalink}
	if !StartDownload(h, &f) {
		t.Fatal("StartDownload refused a hosted file")
	}
	ds := a.Downloads()
	if got := ds.Active(); len(got) != 1 || got[0] != sf.ID {
		t.Fatalf("the toast's list is %v", got)
	}
	if d, _ := ds.Get(sf.ID); !strings.Contains(d.URL, "/download/") || !strings.Contains(d.URL, "origin_team="+fakeslack.TeamID) {
		t.Errorf("downloading %s, want url_private_download with origin_team (getFileDownloadUrl)", d.URL)
	}
	wait := func(what string, ok func() bool) {
		t.Helper()
		end := time.Now().Add(30 * time.Second)
		for !ok() {
			if time.Now().After(end) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	wait("the held body", func() bool { d, _ := ds.Get(sf.ID); return d.Received == 10<<20 })

	var toast DownloadToast
	var r input.Router
	now := time.Now()
	frame := func() {
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1200, 800)), Now: now, Source: r.Source()}
		toast.Layout(gtx, h)
		r.Frame(gtx.Ops)
	}
	frame()
	if rc := toast.Rect(); rc.Empty() || rc.Max != image.Pt(1180, 780) || rc.Dx() != 350 {
		t.Errorf("the toast is %v, want 350 wide at the bottom right, 20px in", toast.Rect())
	}
	it := toast.items[sf.ID]
	d, _ := ds.Get(sf.ID)
	s := dlShown{state: d.State, received: d.Received, total: d.Total, progress: d.Progress()}
	if got := dlMeta(&f, s, false); got != "10 MB of 84 MB Windows Application" {
		t.Errorf("the pillow's meta reads %q", got)
	}
	if got := linkLabels(toast.actionButtons(it, s)); got != "Pause,Cancel" {
		t.Errorf("controls while downloading: %s", got)
	}

	// Cancel: the stream stops, the partial file goes, and the item says
	// Canceled with Retry
	it.cancel.Click()
	frame()
	wait("the cancel", func() bool { _, ok := ds.Get(sf.ID); return !ok })
	frame()
	if names := dirList(t, dir); len(names) != 0 {
		t.Errorf("after Cancel the folder holds %v", names)
	}
	if !it.canceled {
		t.Fatal("the cancelled item isn't Canceled")
	}
	if got := linkLabels(toast.actionButtons(it, dlShown{state: core.DownloadCancelled})); got != "Canceled,Retry" {
		t.Errorf("controls after Cancel: %s", got)
	}

	// Retry: the whole file, then the item completes
	fs.ReleaseBigFile(sf.ID)
	it.retry.Click()
	frame()
	wait("the retried download", func() bool { d, _ := ds.Get(sf.ID); return d.State == core.DownloadCompleted })
	frame()
	d, _ = ds.Get(sf.ID)
	if st, err := os.Stat(filepath.Join(dir, "game_scarlett_master.exe")); err != nil || st.Size() != size || d.Path != filepath.Join(dir, "game_scarlett_master.exe") {
		t.Fatalf("the retried download: %v (%v), at %s", st, err, d.Path)
	}
	if it.canceled || it.removeAt.IsZero() {
		t.Errorf("complete: canceled %v, removal timer %v", it.canceled, it.removeAt)
	}
	if got := dlMeta(&f, dlShown{state: core.DownloadCompleted}, true); got != "Open file" {
		t.Errorf("a hovered complete pillow reads %q, want getActionText's Open file", got)
	}

	// 10 s on (activeDownloadRemoveTimeout), the item and the toast go
	now = now.Add(11 * time.Second)
	frame()
	if got := ds.Active(); len(got) != 0 {
		t.Errorf("after the removal timeout the toast's list is %v", got)
	}
	frame()
	if !toast.Rect().Empty() {
		t.Errorf("the toast still draws at %v with nothing in it", toast.Rect())
	}
	// the Downloads list still has it (View all downloads)
	if l := ds.List(); len(l) != 1 || l[0].ID != sf.ID || l[0].State != core.DownloadCompleted {
		t.Errorf("the downloads list is %+v", l)
	}
}

// A download that never starts (here a file the server doesn't have)
// leaves the store, and the toast says Canceled with Retry, as
// DownloadToastItem's componentDidUpdate does for a not_started download
// that's removed: never an error text.
func testDownloadToastFailedStart(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	a := core.New(slack.New(fs.Creds()), store.New(""))
	t.Cleanup(func() { a.Downloads().CancelAll() })
	dir := t.TempDir()
	DownloadDir = func() string { return dir }
	t.Cleanup(func() { DownloadDir = nil })
	th := theme.New(false)
	h := &tzHost{a: a, th: th, im: imgcache.New(noFetch, "", nil)}
	f := richtext.File{ID: "F0GONE0001", Name: "gone.exe", Type: "exe", Mode: "hosted",
		Download: fs.URL + "files-pri/" + fakeslack.TeamID + "-F0GONE0001/download/gone.exe"}
	var toast DownloadToast
	var r input.Router
	frame := func() {
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1200, 800)), Now: time.Now(), Source: r.Source()}
		toast.Layout(gtx, h)
		r.Frame(gtx.Ops)
	}
	// the folder waits until the toast has seen the download not_started
	gate := make(chan struct{})
	ChooseDownloadDir = func() (string, bool, error) { <-gate; return dir, true, nil }
	t.Cleanup(func() { ChooseDownloadDir = nil })
	StartDownload(h, &f)
	frame() // the item seen not_started
	if it := toast.items[f.ID]; it == nil || it.prev.State != core.DownloadNotStarted {
		t.Fatalf("the toast's first look: %+v", toast.items[f.ID])
	}
	close(gate)
	end := time.Now().Add(10 * time.Second)
	for {
		if _, ok := a.Downloads().Get(f.ID); !ok {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the failed download is still listed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	frame()
	it := toast.items[f.ID]
	if it == nil || !it.canceled {
		t.Fatalf("a download that never started: item %+v, want Canceled", it)
	}
	if toast.Rect().Empty() {
		t.Error("the toast hid the failed download at once")
	}
	if len(h.toastList()) != 0 {
		t.Errorf("a failed download toasted %q", h.toastList())
	}
}

// If a download fails before the first UI frame ever draws (no folder-chooser
// delay), the toast must still render "Canceled" with Retry and the file's
// name, rather than silently dropping the item; retrying another fast failure
// must also return to Canceled instead of sticking at 0%.
func testDownloadToastFastFailureBeforeFirstFrame(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	a := core.New(slack.New(fs.Creds()), store.New(""))
	t.Cleanup(func() { a.Downloads().CancelAll() })
	dir := t.TempDir()
	DownloadDir = func() string { return dir }
	t.Cleanup(func() { DownloadDir = nil })
	th := theme.New(false)
	h := &tzHost{a: a, th: th, im: imgcache.New(noFetch, "", nil)}
	f := richtext.File{ID: "F0FASTFAIL", Name: "fastfail.exe", Type: "exe", Mode: "hosted",
		Download: fs.URL + "files-pri/" + fakeslack.TeamID + "-F0FASTFAIL/download/fastfail.exe"}
	StartDownload(h, &f)
	// Wait for the 404 to remove the download BEFORE frame 1 ever runs.
	waitGone := func() {
		t.Helper()
		end := time.Now().Add(10 * time.Second)
		for {
			if _, ok := a.Downloads().Get(f.ID); !ok {
				return
			}
			if time.Now().After(end) {
				t.Fatal("the failed download is still listed")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitGone()

	var toast DownloadToast
	var r input.Router
	frame := func() {
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1200, 800)), Now: time.Now(), Source: r.Source()}
		toast.Layout(gtx, h)
		r.Frame(gtx.Ops)
	}
	frame()
	it := toast.items[f.ID]
	if it == nil || !it.canceled || it.file.Name != "fastfail.exe" {
		t.Fatalf("fast failure before frame 1: item %+v, want Canceled with file name", it)
	}
	if toast.Rect().Empty() {
		t.Fatal("fast failure before frame 1 rendered no toast")
	}

	// Retry also failing before the next frame must return to Canceled, not hang retrying.
	it.retry.Click()
	frame()
	waitGone()
	frame()
	if !it.canceled || it.retrying {
		t.Fatalf("fast-failing retry: canceled=%v retrying=%v, want canceled=true retrying=false", it.canceled, it.retrying)
	}
}

func TestConvertFilesize(t *testing.T) {
	for n, want := range map[int64]string{0: "0 bytes", 999: "999 B", 1000: "1 kB", 1499: "1 kB", 1500: "2 kB", 10 << 20: "10 MB", 80 << 20: "84 MB", 5e9: "5 GB"} {
		if got := ConvertFilesize(n); got != want {
			t.Errorf("ConvertFilesize(%d) = %q, want %q", n, got, want)
		}
	}
}

func noFetch(context.Context, string) ([]byte, error) { return nil, errors.New("no network in tests") }

func linkLabels(ls []dlLink) string {
	var out []string
	for _, l := range ls {
		out = append(out, l.label)
	}
	return strings.Join(out, ",")
}

func dirList(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

// viewerHost records the media viewer's opens.
type viewerHost struct {
	*tzHost
	viewed []string
}

func (h *viewerHost) OpenLightbox(img richtext.Image, _ core.Message) {
	h.viewed = append(h.viewed, img.URL)
}

// OpenFileCard is what the surfaces with no viewer of their own (search
// cards, Block Kit, the email and work object panes) do with a file
// card's click (the review of 93ab723be: images and audio lost theirs):
// an image opens the media viewer on its original; an .exe or zip
// downloads in the app; a PDF, audio, a post, an email or a huddle
// transcript opens its page (Clack has no viewer or details for them);
// an external file opens its own link. OpenFileCardWith with no viewer
// sends the image to its page too.
func TestOpenFileCardActions(t *testing.T) {
	const page = "https://x.slack.com/files/U1/F1/x"
	thumb := &richtext.Image{URL: "https://files.slack.com/files-tmb/T1-F1/x_360.png", W: 360, H: 240}
	for _, c := range []struct {
		name string
		f    richtext.File
		want string // "view:<url>", "download", "open:<url>", ""
	}{
		{"image", richtext.File{Type: "png", Mime: "image/png", Mode: "hosted", IsImage: true, Thumb: thumb, URL: "https://files.slack.com/files-pri/T1-F1/x.png"}, "view:https://files.slack.com/files-pri/T1-F1/x.png"},
		{"exe", richtext.File{Type: "exe", Mime: "application/x-msdownload", Mode: "hosted", Download: "https://files.slack.com/files-pri/T1-F1/download/x.exe"}, "download"},
		{"zip", richtext.File{Type: "zip", Mime: "application/zip", Mode: "hosted"}, "download"},
		{"pdf", richtext.File{Type: "pdf", Mime: "application/pdf", Mode: "hosted", Size: 1 << 20}, "open:" + page},
		{"audio", richtext.File{Type: "mp3", Mime: "audio/mpeg", Mode: "hosted", IsAudio: true}, "open:" + page},
		{"post", richtext.File{Type: "space", Mode: "space"}, "open:" + page},
		{"email", richtext.File{Type: "email", Mode: "email"}, "open:" + page},
		{"huddle transcript", richtext.File{Type: "huddle_transcript", Mode: "huddle_transcript"}, "open:" + page},
		{"gdrive", richtext.File{Type: "gdoc", Mode: "external", IsExternal: true, ExternalType: "gdrive", URL: "https://docs.google.com/d/1"}, "open:https://docs.google.com/d/1"},
	} {
		f := c.f
		f.ID, f.Name, f.Permalink = "F1", "x", page
		h := &viewerHost{tzHost: &tzHost{th: theme.New(false)}}
		var got []string
		open := func(u string) { got = append(got, "open:"+u) }
		OpenFileCardWith(&f, open, func(*richtext.File) { got = append(got, "download") }, func(f *richtext.File) bool { return ViewFile(h, f) })
		for _, u := range h.viewed {
			got = append(got, "view:"+u)
		}
		if strings.Join(got, ",") != c.want {
			t.Errorf("%s: %v, want %s", c.name, got, c.want)
		}
	}
	// no viewer here (Slack Kit before the shell's): the image's page
	img := richtext.File{ID: "F1", Type: "png", Mime: "image/png", Mode: "hosted", IsImage: true, Thumb: thumb, Permalink: page}
	var got []string
	OpenFileCardWith(&img, func(u string) { got = append(got, u) }, nil, nil)
	if len(got) != 1 || got[0] != page {
		t.Errorf("an image with no viewer opened %v, want its page", got)
	}
}

// The review of c38b91b8, again: an audio file's Download is the upload,
// url_private_download (getFileDownloadUrl), never the aac rendition its
// player plays nor url_private; a file without url_private_download
// downloads nothing ("No download URL").
func TestAudioDownloadIsTheUpload(t *testing.T) {
	h, a, base := downloadHost(t)
	audio := &richtext.File{ID: "F0AUD01", Name: "standup.mp3", IsAudio: true, Mode: "hosted",
		URL:      base + "files-pri/T1-F0AUD01/standup.mp3",
		Download: base + "files-pri/T1-F0AUD01/download/standup.mp3",
		MediaURL: base + "files-tmb/T1-F0AUD01-x/standup_audio.mp4"}
	if !StartDownload(h, audio) {
		t.Fatal("no download for an audio file with url_private_download")
	}
	d, _ := a.Downloads().Get(audio.ID)
	if !strings.HasPrefix(d.URL, audio.Download) || strings.Contains(d.URL, "files-tmb") {
		t.Errorf("an audio file downloads %q, want url_private_download %q", d.URL, audio.Download)
	}
	if StartDownload(h, &richtext.File{ID: "F0AUD02", IsAudio: true, URL: audio.URL, MediaURL: audio.MediaURL}) {
		t.Error("a file with no url_private_download started a download")
	}
}

// downloadHost is a popups host over fakeslack whose downloads wait at
// the folder chooser until the test ends (nothing is fetched), and the
// fake's base URL.
func downloadHost(t *testing.T) (*tzHost, *core.App, string) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	a := core.New(slack.New(fs.Creds()), store.New(""))
	gate := make(chan struct{})
	dir := t.TempDir()
	ChooseDownloadDir = func() (string, bool, error) { <-gate; return dir, true, nil }
	t.Cleanup(func() {
		close(gate)
		a.Downloads().CancelAll()
		ChooseDownloadDir = nil
	})
	return &tzHost{a: a, th: theme.New(false), im: imgcache.New(noFetch, "", nil)}, a, fs.URL
}

// The file menu with a signed-in core (fakeslack, synthetic): Slack's
// media-gallery templates (buildFileContextMenuItems) with Save for later
// on every file and Delete file on the viewer's own image and video
// files; the writes go out as Slack's saveFile / removeFile
// (saved.add / saved.delete {item_type: file, item_id}) and
// DeleteFileDialog's files.delete {file}.

func TestFileMenuLaterAndDelete(t *testing.T) {
	srv, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	fs := core.New(slack.New(srv.Creds()), store.New(""))
	ctx0, cancel0 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel0()
	fs.EnsureUsers(ctx0, []string{fakeslack.SelfID, fakeslack.ProfileID})
	if u, ok := fs.S.User(fakeslack.SelfID); ok {
		fs.S.Self = *u
	}
	h := &tzHost{a: fs, th: theme.New(false)}
	var mu sync.Mutex
	calls := map[string]url.Values{}
	srv.SetHook(func(method string, f url.Values) (any, bool) {
		switch method {
		case "saved.add", "saved.delete", "files.delete":
			mu.Lock()
			calls[method] = f
			mu.Unlock()
			return map[string]any{"ok": true}, true
		}
		return nil, false
	})
	at := image.Pt(100, 100)
	self := fakeslack.SelfID
	m := core.Message{Channel: "C1", TS: "1700000000.000100", User: self}
	img := &richtext.File{ID: "F1", Name: "a.png", IsImage: true, User: self, URL: "https://files.slack.com/a.png", Permalink: "https://x.slack.com/files/U/F1/a.png"}
	if got := ctxLabels(NewFileMenu(h, at, m, img)); got != "Download|-|Share file…|Copy link|Copy image|Save for later|-|Open in[Open in browser,Open in new tab]|-|Delete file" {
		t.Errorf("own image file menu %q", got)
	}
	vid := &richtext.File{ID: "F2", Name: "a.mp4", IsVideo: true, User: self, URL: "https://files.slack.com/a.mp4", Permalink: "https://x.slack.com/files/U/F2/a.mp4"}
	if got := ctxLabels(NewFileMenu(h, at, m, vid)); got != "Download|Share file…|Copy link|Save for later|-|Open in[Open in browser,Open in thread,Open in new window]|-|Delete file" {
		t.Errorf("own video file menu %q", got)
	}
	// Slack's "other" template has no Delete file, own or not
	pdf := &richtext.File{ID: "F3", Name: "a.pdf", Type: "pdf", User: self, URL: "https://files.slack.com/a.pdf", Permalink: "https://x.slack.com/files/U/F3/a.pdf"}
	if got := ctxLabels(NewFileMenu(h, at, m, pdf)); got != "Share file…|Copy link|Download|Save for later" {
		t.Errorf("pdf file menu %q", got)
	}
	// someone else's image: no Delete file
	other := *img
	other.User = fakeslack.ProfileID
	if got := ctxLabels(NewFileMenu(h, at, core.Message{Channel: "C1", TS: "1.2", User: fakeslack.ProfileID}, &other)); got != "Download|-|Share file…|Copy link|Copy image|Save for later|-|Open in[Open in browser,Open in new tab]" {
		t.Errorf("another person's image menu %q", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := fs.SaveFile(ctx, "F1"); err != nil {
		t.Fatal(err)
	}
	got := func(method string) url.Values {
		mu.Lock()
		defer mu.Unlock()
		return calls[method]
	}
	if p := got("saved.add"); p.Get("item_type") != "file" || p.Get("item_id") != "F1" || p.Has("ts") {
		t.Errorf("saved.add %v", p)
	}
	if got := ctxLabels(NewFileMenu(h, at, m, pdf)); got != "Share file…|Copy link|Download|Save for later" {
		t.Errorf("an unsaved file reads Save for later: %q", got)
	}
	f1 := *pdf
	f1.ID = "F1"
	if got := ctxLabels(NewFileMenu(h, at, m, &f1)); got != "Share file…|Copy link|Download|Remove from Later" {
		t.Errorf("saved file menu %q", got)
	}
	if err := fs.UnsaveFile(ctx, "F1"); err != nil {
		t.Fatal(err)
	}
	if p := got("saved.delete"); p.Get("item_type") != "file" || p.Get("item_id") != "F1" {
		t.Errorf("saved.delete %v", p)
	}
	if fs.FileSaved("F1") {
		t.Error("still saved after Remove from Later")
	}
	if err := fs.DeleteFile(ctx, "F2"); err != nil {
		t.Fatal(err)
	}
	if p := got("files.delete"); p.Get("file") != "F2" || len(p) != 2 { // file + token
		t.Errorf("files.delete %v", p)
	}
}

// gifHovered is whether item k's tile reads hovered.
func gifHovered(g *gifPanel, k int) bool { return g.tile(g.items[k]).Hovered() }

// gifLanded is what the grid does when results land (gifSearch's answer).
func gifLanded(g *gifPanel) { g.pruneTiles() }

// A GIF tile pressed while the grid changes (thread-header-hover-2, the
// lost-click sweep): Slack's GifPicker keys each GifListItem by its GIF,
// so a tile held while the next page lands keeps its click, and one held
// while a new search's results land is gone with its GIF (the release is
// over another element: no pick). Clack's tiles were a slice by index: a
// page grew it past its capacity and moved every tile's Clickable (Gio
// routes a press by its handler's address: the release went nowhere), and
// a new search left the held Clickable under another GIF, which the
// release then picked. Synthetic GIFs, no fetch.

func synthGifs(prefix string, n int) []Gif {
	out := make([]Gif, n)
	for i := range out {
		id := fmt.Sprintf("%s%02d", prefix, i)
		out[i] = Gif{ID: id, Title: "synthetic " + id, URL: "https://media.invalid/" + id + "/giphy.webp",
			Preview: "https://media.invalid/" + id + "/200w.webp", Still: "https://media.invalid/" + id + "/200w_s.gif", W: 200, H: 200}
	}
	return out
}

func TestGifTileClickSurvivesGridChanges(t *testing.T) {
	for _, tc := range []struct {
		name string
		land func(g *gifPanel)
		want string // the GIF the release picks ("" none)
	}{
		{"the next page lands", func(g *gifPanel) {
			g.items = append(g.items, synthGifs("pageTwo", 9)...)
			gifLanded(g)
		}, "pageOne00"},
		{"a new search's results land", func(g *gifPanel) {
			g.items = append(g.items[:0], synthGifs("search", 3)...)
			gifLanded(g)
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := hcEnv(t)
			var picked []string
			p := NewEmojiPickerAt(h, image.Pt(400, 700), nil)
			p.SetGifHandler(func(g Gif) { picked = append(picked, g.ID) })
			p.setGifMode(true)
			g := &p.gif
			g.started = true // synthetic results, no fetch
			g.items = synthGifs("pageOne", 3)
			gifLanded(g)
			var rt input.Router
			ops := new(op.Ops)
			frame := func() {
				ops.Reset()
				gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1000, 800)),
					Now: time.Now(), Source: rt.Source()}
				p.Layout(gtx)
				rt.Frame(ops)
			}
			for i := 0; i < 3; i++ {
				frame()
			}
			// the first tile: the point where its button reads hovered
			first := g.items[0]
			var at f32.Point
			found := false
			r := p.Rect()
			clk := time.Second
			for y := r.Min.Y; y < r.Max.Y && !found; y += 12 {
				for x := r.Min.X; x < r.Max.X && !found; x += 12 {
					clk += time.Millisecond
					q := f32.Pt(float32(x), float32(y))
					rt.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: q, Time: clk})
					frame()
					if gifHovered(g, 0) {
						at, found = q, true
					}
				}
			}
			if !found {
				t.Fatalf("no point over the first GIF's tile in the picker %v", r)
			}
			frame()
			rt.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at, Time: clk + 10*time.Millisecond})
			frame()
			tc.land(g)
			frame()
			frame()
			rt.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at, Time: clk + 110*time.Millisecond})
			frame()
			frame()
			got := ""
			if len(picked) > 0 {
				got = picked[0]
			}
			if got != tc.want {
				t.Errorf("%s while %s was down: the release picked %q, want %q (Slack keys each GifListItem by its GIF)", tc.name, first.ID, got, tc.want)
			}
		})
	}
}

// File names come from the sender (file.name, image titles, URL paths):
// saving must stay inside Downloads and never make an executable.
func testLightboxSaveNames(t *testing.T) {
	for in, want := range map[string]string{
		"../../.bashrc":          "_.._.bashrc",
		`..\..\AppData\evil.bat`: `_.._AppData_evil.bat`,
		"/etc/passwd":            "_etc_passwd",
		"C:\\Windows\\x.dll":     "C__Windows_x.dll",
		"..":                     "",
		" . ":                    "",
		"a\x00b\nc":              "a_b_c",
		"CON":                    "_CON",
		"nul.txt":                "_nul.txt",
		"com1.tar.gz":            "_com1.tar.gz",
		"console.txt":            "console.txt",
		"CON.png":                "_CON.png",
		"photo.png":              "photo.png",
		"trailing dots...":       "trailing dots",
		"\u202egnp.exe":          "_gnp.exe", // bidi override would show it as "exe.png"
		strings.Repeat("é", 150): strings.Repeat("é", 100),
	} {
		got := lbCleanName(in)
		if got != want {
			t.Errorf("lbCleanName(%q) = %q, want %q", in, got, want)
		}
		if strings.ContainsAny(got, `/\`) {
			t.Errorf("lbCleanName(%q) = %q keeps a separator", in, got)
		}
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dl := filepath.Join(home, "Downloads")
	for _, name := range []string{"../../evil.sh", "/tmp/x", "..", "", "CON", "a/../../b.png", "   ", "\x00\x01", "CON.png"} {
		p, err := lbSave(name, "https://files.slack.com/files-pri/T1-F1/../../x.sh", []byte("#!/bin/sh\necho hi\n"))
		if err != nil {
			t.Fatalf("lbSave(%q): %v", name, err)
		}
		if filepath.Dir(p) != dl {
			t.Errorf("lbSave(%q) wrote %s, outside %s", name, p, dl)
		}
		if runtime.GOOS != "windows" {
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatalf("stat %s: %v", p, err)
			}
			if fi.Mode().Perm()&0o111 != 0 {
				t.Errorf("lbSave(%q): mode %v (must not be executable)", name, fi.Mode())
			}
		}
	}

	// An existing file, or a symlink planted under the name, is never
	// overwritten or followed.
	target := filepath.Join(home, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, filepath.Join(dl, "link.png")); err != nil {
			t.Fatal(err)
		}
		p, err := lbSaveIn(dl, "link.png", "", []byte("new"))
		if err != nil || filepath.Base(p) != "link (1).png" {
			t.Errorf("symlink name: %q %v", p, err)
		}
		if b, _ := os.ReadFile(target); string(b) != "keep" {
			t.Error("symlink target overwritten")
		}
	}
}

// Animated GIFs load directly only from Giphy (what gif.search returns);
// look-alike hosts don't count.
func TestGifAnimURLHost(t *testing.T) {
	for _, u := range []string{
		"https://evil.example/giphy.com/x.gif",
		"https://giphy.com.evil.io/media/x/200w.webp",
		"https://evilgiphy.com/x.gif",
		"http://media.giphy.com/media/x/200w.gif",
		"https://169.254.169.254/giphy.com/x.gif",
		"https://evil.example/?giphy.com/x.gif",
	} {
		if got := gifAnimURL(Gif{Preview: u}); got != "" {
			t.Errorf("gifAnimURL(%q) = %q, want refused", u, got)
		}
	}
	if got := gifAnimURL(Gif{Preview: "https://media2.giphy.com/media/abc/200w.webp?cid=1"}); got != "https://media2.giphy.com/media/abc/200w.gif?cid=1" {
		t.Errorf("gifAnimURL(giphy) = %q", got)
	}
	if got := gifAnimURL(Gif{Preview: "https://giphy.com/x.gif"}); got != "https://giphy.com/x.gif" {
		t.Errorf("gifAnimURL(giphy.com) = %q", got)
	}
}

func testShareSectionQueuedPickerKeys(t *testing.T) {
	target := shareTarget{user: "U1"}
	m := &ShareSectionModal{chips: []*shareChip{{t: target}}, match: []shareTarget{target}}
	m.pickerKey(key.NameTab)
	m.pickerKey(key.NameTab)
	m.pickerKey(key.NameDownArrow)
	m.pickerKey(key.NameUpArrow)
	m.pickerKey(key.NameDeleteBackward)
	m.pickerKey(key.NameDeleteBackward)
	if len(m.chips) != 0 || len(m.match) != 0 {
		t.Fatal("queued navigation restored cleared picker state")
	}
}

func testShareSectionClearingQueryDropsRemoteRecipients(t *testing.T) {
	m := &ShareSectionModal{query: "alice", remote: []shareTarget{{user: "U1", lower: "alice"}}}
	m.refilter(false)
	if len(m.match) != 0 || len(m.remote) != 0 {
		t.Fatal("old directory results still selectable with an empty query")
	}
}

// videoDownloadOf is what the video menu's Download saves.
func videoDownloadOf(f *richtext.File) *richtext.File { return videoDownload(f) }
