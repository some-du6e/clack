package imgcache

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	imagegif "image/gif"
	imagejpeg "image/jpeg"
	"image/png"
	imagepng "image/png"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/imgcache/internal/budget"
)

func TestDecoding(t *testing.T) {
	t.Run("FailedFetchRetriesAndRepaints", testFailedFetchRetriesAndRepaints)
	t.Run("RetryBackoff", testRetryBackoff)
	t.Run("AvatarsDontQueueBehindFiles", testAvatarsDontQueueBehindFiles)
	t.Run("Progressive444PhotoShows", testProgressive444PhotoShows)
	t.Run("OverCapIsFailedNotBusy", testOverCapIsFailedNotBusy)
	t.Run("GrayTRNSChargedAsNRGBA", testGrayTRNSChargedAsNRGBA)
	t.Run("ProgressiveJPEGChargesCoefficients", testProgressiveJPEGChargesCoefficients)
	t.Run("CMYKJPEGChargesBlackPlane", testCMYKJPEGChargesBlackPlane)
	t.Run("JPEGDecoyMarkerChargedByRealSOF", testJPEGDecoyMarkerChargedByRealSOF)
	t.Run("GIFCanvasCharged", testGIFCanvasCharged)
	t.Run("ManyConcurrentDecodesStayUnderCap", testManyConcurrentDecodesStayUnderCap)
	t.Run("BusyDecodeRetryableAndLoadsWhenFreed", testBusyDecodeRetryableAndLoadsWhenFreed)
	t.Run("BusyLoadNotFailed", testBusyLoadNotFailed)
	t.Run("NormalBigImagesDecode", testNormalBigImagesDecode)
	t.Run("UnsupportedFormatRejected", testUnsupportedFormatRejected)
	t.Run("DecodeGIFBudgetedAndCapped", testDecodeGIFBudgetedAndCapped)
}

// waitInval waits for one repaint request.
func waitInval(t *testing.T, ch <-chan struct{}, what string, d time.Duration) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(d):
		t.Fatalf("no repaint for %s within %v", what, d)
	}
}

// A visible avatar whose first fetch fails (a dropped connection) loads by
// itself: the failure schedules a repaint when its retry is due, and the
// surface's next Get fetches again. Before, the failure was only retried
// once something else happened to redraw the window 30 s later, so the
// channel header's facepile could stay grey tiles (Karim, 2026-11-10).
func testFailedFetchRetriesAndRepaints(t *testing.T) {
	var calls atomic.Int32
	inval := make(chan struct{}, 16)
	c := New(func(ctx context.Context, url string) ([]byte, error) {
		if calls.Add(1) == 1 {
			return nil, errors.New("read tcp: connection reset by peer")
		}
		return pngBytes(48, 48), nil
	}, "", func() { inval <- struct{}{} })
	u := "https://ca.slack-edge.com/T1-U1-abc-72"
	if _, ok := c.Get(u, 40); ok {
		t.Fatal("ready before any fetch")
	}
	waitInval(t, inval, "the failure", 5*time.Second)
	if !c.Failed(u, 40) {
		t.Fatal("the failed fetch isn't marked failed")
	}
	if _, ok := c.Get(u, 40); ok {
		t.Fatal("ready after a failed fetch")
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("fetched %d times before the retry was due, want 1", n)
	}
	t0 := time.Now()
	waitInval(t, inval, "the retry", RetryMin+4*time.Second) // nothing else redraws
	if d := time.Since(t0); d < RetryMin/2 {
		t.Fatalf("retry repaint after %v, want about %v", d, RetryMin)
	}
	c.Get(u, 40) // the surface draws again and asks
	waitInval(t, inval, "the retried image", 5*time.Second)
	if _, ok := c.Get(u, 40); !ok {
		t.Fatal("not ready after the retry")
	}
	if c.Failed(u, 40) {
		t.Fatal("still marked failed after loading")
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("fetched %d times, want 2", n)
	}
}

func testRetryBackoff(t *testing.T) {
	net := errors.New("context deadline exceeded")
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second, time.Minute, time.Minute}
	for i, w := range want {
		if got := retryAfter(i+1, net); got != w {
			t.Errorf("retry %d: %v, want %v", i+1, got, w)
		}
	}
	for _, err := range []error{ErrTooBig, fmt.Errorf("decode: %w", ErrBlockedAddr), errors.New("slack: refusing to fetch \"x\"")} {
		if got := retryAfter(1, err); got != RetryPermanent {
			t.Errorf("%v: %v, want %v", err, got, RetryPermanent)
		}
	}
}

// Avatars and emoji have their own fetch lane: eight message images stuck
// on a slow host don't hold an avatar back.
func testAvatarsDontQueueBehindFiles(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	inval := make(chan struct{}, 32)
	c := New(func(ctx context.Context, url string) ([]byte, error) {
		if DiskOK(url) {
			return pngBytes(24, 24), nil
		}
		select { // a message image on a slow connection
		case <-release:
		case <-ctx.Done():
		}
		return nil, errors.New("slow")
	}, "", func() { inval <- struct{}{} })
	for i := 0; i < 12; i++ {
		c.Get(fmt.Sprintf("https://files.slack.com/files-pri/T1-F%d/big.png", i), 0)
	}
	av := "https://avatars.slack-edge.com/2026-01-01/1_abc_72.png"
	c.Get(av, 40)
	deadline := time.After(5 * time.Second)
	for {
		if _, ok := c.Get(av, 40); ok {
			return
		}
		select {
		case <-inval:
		case <-deadline:
			t.Fatal("the avatar waited behind the message images")
		}
	}
}

// Karim, 2026-11-23 (α.146): opening a bot's App pane from its message,
// "the pfp takes a bit to load. should no loading bc it alr there from the
// message". The pane asks for the icon's 192px image, the message drew its
// 72px one: one picture at two sizes. A size the cache doesn't hold yet
// draws at once from the largest size of the same picture it holds, scaled,
// and the exact image loads and replaces it. Synthetic URLs.
func familyPNG(px int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, px, px))
	for i := range img.Pix {
		img.Pix[i] = 0x80
	}
	img.Set(0, 0, color.RGBA{R: 0xff, A: 0xff})
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

func TestFamilySizeDrawsAtOnce(t *testing.T) {
	const (
		small    = "https://avatars.slack-edge.com/2026-11-22/1234567_abcdef0123_72.png"
		big      = "https://avatars.slack-edge.com/2026-11-22/1234567_abcdef0123_512.png"
		stranger = "https://avatars.slack-edge.com/2026-11-22/7654321_fedcba9876_512.png"
		original = "https://avatars.slack-edge.com/2026-11-22/1234567_abcdef0123_original.png"
		pasted   = "https://avatars.slack-edge.com/2026-11-22/1234567_abcdef0123_blurred.png"
	)
	var mu sync.Mutex
	hold := make(chan struct{}) // the larger images' bytes, held
	asked := map[string]int{}
	fetch := func(ctx context.Context, u string) ([]byte, error) {
		mu.Lock()
		asked[u]++
		mu.Unlock()
		if u != small {
			select {
			case <-hold:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return familyPNG(512), nil
		}
		return familyPNG(72), nil
	}
	c := New(fetch, "", nil)
	defer close(hold)
	for dl := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, ok := c.Get(small, 72); ok {
			break
		}
		if time.Now().After(dl) {
			t.Fatal("the 72px image never loaded")
		}
	}
	// the 512px image of the same picture: the 72px one, at once
	if _, ok := c.Get(big, 144); !ok {
		t.Fatal("the 512px size draws nothing on its first Get while the 72px one is held: a loading box")
	}
	for dl := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		mu.Lock()
		n := asked[big]
		mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(dl) {
			t.Fatal("the sharp size was never asked for: the scaled copy would stay")
		}
	}
	// another picture isn't the same picture
	if _, ok := c.Get(stranger, 144); ok {
		t.Error("another picture's 512px image drew from this one's 72px")
	}
	// the full-size viewer's image_original: the picture held, at once
	if _, ok := c.Get(original, 144); !ok {
		t.Error("image_original draws nothing while the 72px size of its picture is held")
	}
	if familyKey(pasted) != "" {
		t.Error("a name that isn't a size counted as one")
	}
	if k := familyKey("https://ca.slack-edge.com/T0SYNTH01-U0SYNTH01-0123abcd-72"); k == "" || k != familyKey("https://ca.slack-edge.com/T0SYNTH01-U0SYNTH01-0123abcd-512") {
		t.Errorf("ca.slack-edge.com's sizes aren't one picture: %q", k)
	}
}

// The sharp size's load fails (a network error): the scaled copy keeps
// drawing, and the exact image is asked for again once its retry is due,
// as for any failed load. Clack kept the scaled copy for good.
func TestFamilyInterimRetriesSharpLoad(t *testing.T) {
	const (
		small = "https://avatars.slack-edge.com/2026-11-22/2345678_abcdef0123_72.png"
		big   = "https://avatars.slack-edge.com/2026-11-22/2345678_abcdef0123_192.png"
	)
	var mu sync.Mutex
	asked := map[string]int{}
	fetch := func(ctx context.Context, u string) ([]byte, error) {
		mu.Lock()
		asked[u]++
		n := asked[u]
		mu.Unlock()
		if u == big && n == 1 {
			return nil, errors.New("synthetic: connection reset")
		}
		if u == big {
			return familyPNG(192), nil
		}
		return familyPNG(72), nil
	}
	c := New(fetch, "", nil)
	for dl := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, ok := c.Get(small, 72); ok {
			break
		}
		if time.Now().After(dl) {
			t.Fatal("the 72px image never loaded")
		}
	}
	if _, ok := c.Get(big, 144); !ok {
		t.Fatal("the 192px size draws nothing while the 72px one is held: the case tests nothing")
	}
	// the surface draws it every frame: its retry is due after RetryMin
	for dl := time.Now().Add(RetryMin + 5*time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, ok := c.Get(big, 144); !ok {
			t.Fatal("the scaled copy stopped drawing after the sharp load failed")
		}
		mu.Lock()
		n := asked[big]
		mu.Unlock()
		if n >= 2 {
			break
		}
		if time.Now().After(dl) {
			t.Fatalf("the sharp size was asked for %d times in %v after it failed: the scaled copy stays for good", n, RetryMin+5*time.Second)
		}
	}
}

// Capacity and liveness of the decode memory for normal images: a big
// progressive photo decodes (and is never shown as failed), an image under
// memory pressure loads once the pressure ends and never spins for good,
// and a retry decodes the bytes it already fetched. Synthetic images only.
// countingCache is a cache (no disk tier) whose fetcher serves data and
// counts the downloads.
func countingCache(data []byte) (*Cache, *atomic.Int64) {
	var n atomic.Int64
	c := New(func(context.Context, string) ([]byte, error) {
		n.Add(1)
		return data, nil
	}, "", nil)
	return c, &n
}

// drawHow is how drawUntil treats Failed: fail the test, return, or keep on.
type drawHow int

const (
	mustNotFail drawHow = iota
	untilFailed
	throughFailed
)

// drawUntil draws (Get) k every few ms, as a window's frames would, until
// it's loaded or d passes, and as how says when Failed is true. It returns
// whether it loaded, and whether Failed was seen.
func drawUntil(t *testing.T, c *Cache, k key, d time.Duration, how drawHow) (loaded, failed bool) {
	t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(15 * time.Millisecond) {
		if _, ok := c.Get(k.url, k.size); ok {
			return true, failed
		}
		if c.Failed(k.url, k.size) {
			failed = true
			switch how {
			case mustNotFail:
				t.Fatalf("%s showed as failed while it should be loading: %+v", k.url, c.failed[k])
			case untilFailed:
				return false, true
			}
		}
	}
	return false, failed
}

// testProgressive444PhotoShows: a 16 MP progressive JPEG at 4:4:4 (the
// kind Photoshop and GIMP write at high quality) opens in the lightbox
// (Get at size 0) as its original, and is never Failed on the way. Its
// decode holds a 48 MB image and, until the image is built, 96 MB of
// coefficients: with them kept as int32 (192 MB) it would pass MaxDecode
// and fail as ErrOverCap.
func testProgressive444PhotoShows(t *testing.T) {
	data := progressiveJPEG(4608, 3456, 3)
	c, fetches := countingCache(data)
	k := key{url: "https://files.slack.com/files-pri/T1-F1/photo.jpg", size: 0}
	loaded, _ := drawUntil(t, c, k, 60*time.Second, mustNotFail)
	if !loaded {
		t.Fatalf("a 16 MP progressive 4:4:4 JPEG didn't load in 60 s (failed: %+v)", c.failed[k])
	}
	if sz, ok := c.Size(k.url, k.size); !ok || sz.X != 2048 {
		t.Errorf("loaded at %v, want the 2048 px lightbox size", sz)
	}
	if n := fetches.Load(); n != 1 {
		t.Errorf("fetched %d times, want 1", n)
	}
}

// TestPressureEndsInALoad: an image whose decode the pool can't cover
// (other holders keep it nearly full) is still loading (never Failed)
// while the pressure is short, and loads once it ends; the busy tries
// decode the bytes the first try fetched. Make ErrBusy final (or drop the
// held bytes) and it never loads (or downloads again each try).
func TestPressureEndsInALoad(t *testing.T) {
	data := pngSolid(1024, 1024, pngRGBA8, false, nil) // 4 MB to decode
	withTestPool(16<<20, func() {
		c, fetches := countingCache(data)
		k := key{url: "https://files.slack.com/files-pri/T1-F2/shot.png", size: 0}
		hold := fill(t, decodePool.Limit()-1<<20) // leaves 1 MB
		go func() {
			time.Sleep(700 * time.Millisecond)
			hold.Release()
		}()
		loaded, _ := drawUntil(t, c, k, 20*time.Second, mustNotFail)
		if !loaded {
			t.Fatalf("the image didn't load once the pressure ended (failed: %+v)", c.failed[k])
		}
		if n := fetches.Load(); n != 1 {
			t.Errorf("fetched %d times across its busy tries, want 1", n)
		}
	})
}

// TestSustainedPressureNoEndlessSpinner: under pressure that doesn't end,
// an image stops being "still loading" after busyTries busy tries (Failed:
// the lightbox shows its thumbnail, a message its placeholder) instead of
// spinning for good, and loads once the pressure ends, with the bytes it
// fetched first.
func TestSustainedPressureNoEndlessSpinner(t *testing.T) {
	data := pngSolid(1024, 1024, pngRGBA8, false, nil)
	withTestPool(16<<20, func() {
		c, fetches := countingCache(data)
		k := key{url: "https://files.slack.com/files-pri/T1-F3/shot.png", size: 0}
		hold := fill(t, decodePool.Limit()-1<<20)
		loaded, failed := drawUntil(t, c, k, 15*time.Second, untilFailed)
		if loaded {
			t.Fatal("the image loaded while the pool stayed full")
		}
		if !failed {
			t.Fatalf("under pressure that doesn't end the image was still loading after 15 s: %+v", c.failed[k])
		}
		if f := c.failed[k]; f.busy || f.final {
			t.Errorf("past its busy tries: %+v, want failed (not busy) and not final", f)
		}
		hold.Release()
		if loaded, _ := drawUntil(t, c, k, 20*time.Second, throughFailed); !loaded {
			t.Fatalf("the image didn't load once the pressure ended: %+v", c.failed[k])
		}
		if n := fetches.Load(); n != 1 {
			t.Errorf("fetched %d times, want 1 (busy tries keep the bytes)", n)
		}
	})
}

// TestBusyRetryDoesntRefetch: a load that fails busy keeps the bytes it
// fetched, and its next try decodes them without downloading again.
// Remove the held bytes and the second load fetches.
func TestBusyRetryDoesntRefetch(t *testing.T) {
	data := pngSolid(512, 512, pngRGBA8, false, nil)
	withTestPool(8<<20, func() {
		c, fetches := countingCache(data)
		k := key{url: "https://files.slack.com/files-pri/T1-F4/a.png", size: 0}
		hold := fill(t, decodePool.Limit())
		c.load(k)
		if f := c.failed[k]; !f.busy {
			t.Fatalf("with the pool held full the load recorded %+v, want busy", f)
		}
		if _, ok := c.held[k]; !ok {
			t.Fatal("a busy load didn't keep its bytes")
		}
		hold.Release()
		c.load(k)
		if _, ok := c.entries[k]; !ok {
			t.Fatalf("the retry didn't load: %+v", c.failed[k])
		}
		if n := fetches.Load(); n != 1 {
			t.Errorf("downloaded %d times for one busy failure and its retry, want 1", n)
		}
		if _, ok := c.held[k]; ok {
			t.Error("the loaded image's bytes are still held")
		}
	})
}

// testOverCapIsFailedNotBusy: a decode needing more than one decode may
// hold fails at once as ErrOverCap (an ErrTooBig, which the lightbox
// shows the file's thumbnail for), not busy, and is not tried again
// shortly.
func testOverCapIsFailedNotBusy(t *testing.T) {
	// a progressive 4:4:4 header of 6000×6000: 108 MB of image and 216 MB
	// of int16 coefficients, past MaxDecode
	data := jpegHeader(6000, 6000, 3, true)
	c, _ := countingCache(data)
	k := key{url: "https://files.slack.com/files-pri/T1-F5/huge.jpg", size: 0}
	c.load(k)
	f, ok := c.failed[k]
	if !ok || f.busy {
		t.Fatalf("an over-cap decode recorded %+v, want a failure that isn't busy", f)
	}
	if !c.Failed(k.url, k.size) {
		t.Error("Failed is false for an over-cap original: the lightbox wouldn't show the thumbnail")
	}
	b := NewBudget()
	defer b.Release()
	if _, err := decodeImage(data, MaxPixels, MaxSide, b); !errors.Is(err, ErrOverCap) || !errors.Is(err, ErrTooBig) {
		t.Errorf("decoding it: %v, want ErrOverCap (an ErrTooBig)", err)
	}
	if d := time.Until(f.retry); d < RetryPermanent/2 {
		t.Errorf("an over-cap original is tried again in %v; the same bytes need the same memory", d)
	}
}

// TestHeldBytesInCacheBudget: a busy load's kept bytes count in the cache's
// byte budget (as its images do), at most 1/heldShare of it, and go when
// the image loads; a file bigger than that share isn't kept (its next try
// downloads it again). So kept bytes can't stack on a full decode pool
// beyond what the cache may hold anyway.
func TestHeldBytesInCacheBudget(t *testing.T) {
	data := pngSolid(512, 512, pngRGBA8, false, nil)
	withTestPool(8<<20, func() {
		c, _ := countingCache(data)
		k := key{url: "https://files.slack.com/files-pri/T1-F6/a.png", size: 0}
		hold := fill(t, decodePool.Limit())
		c.load(k)
		if c.heldBytes != len(data) || c.bytes != len(data) {
			t.Errorf("a busy load's %d kept bytes: held %d, cache bytes %d, want both %d", len(data), c.heldBytes, c.bytes, len(data))
		}
		hold.Release()
		c.load(k)
		e := c.entryLocked(k)
		if e == nil {
			t.Fatalf("the retry didn't load: %+v", c.failed[k])
		}
		if c.heldBytes != 0 || c.bytes != e.n {
			t.Errorf("once loaded: held %d, cache bytes %d, want 0 and the image's %d", c.heldBytes, c.bytes, e.n)
		}
		c.SetLimit(heldShare*len(data) - 1) // its share is now under the file
		hold = fill(t, decodePool.Limit())
		k2 := key{url: "https://files.slack.com/files-pri/T1-F7/b.png", size: 0}
		c.load(k2)
		if _, ok := c.held[k2]; ok || c.heldBytes != 0 {
			t.Errorf("a file past the held share was kept (%d bytes held)", c.heldBytes)
		}
		hold.Release()
	})
}

// The decode-memory guarantee (decmem.go): every decode charges what it
// allocates, where it allocates it, to a Budget drawn from a process-wide
// pool, so what all the decodes in flight hold together never passes the
// pool's limit, and a decode needing more than its budget fails before the
// allocation that doesn't fit rather than allocating it.
//
// Each bomb test decodes a crafted input under a private pool whose limit
// sits between what the decode really allocates and what it would allocate
// if a particular charge were missing, and a plain control of the same
// size that fits. With the charge, the bomb is refused (ErrTooBig) having
// allocated little and the control decodes; remove that one charge and the
// bomb is charged too little, fits the budget and allocates the full
// amount — so the test fails. Nothing here comes from Slack.
// decodeAt decodes data under a fresh private pool of limit bytes, and
// reports the image, how many bytes the decode allocated, and the error.
func decodeAt(data []byte, limit int64, maxPixels, maxSide int) (image.Image, uint64, error) {
	p := budget.NewPool(limit, 0, 0)
	b := budget.New(p, limit)
	defer b.Release()
	var img image.Image
	var err error
	n := allocBytes(func() { img, err = decodeImage(data, maxPixels, maxSide, b) })
	return img, n, err
}

// refused reports whether err is the budget refusing the decode (the same
// bytes always need the same memory): ErrTooBig, not a busy pool.
func refused(err error) bool { return errors.Is(err, ErrTooBig) }

// withTestPool runs f with the package decode pool replaced by one of
// limit bytes (no reserve; every decode past 0 bytes is big, so it takes
// the slot and waits 100 ms for room), so a test can drive the real
// loadImage and Decode under a tight cap. Tests in a package run one at a
// time, so the swap is safe.
func withTestPool(limit int64, f func()) {
	old := decodePool
	decodePool = budget.NewPool(limit, 0, 0)
	decodePool.SetBigWait(100 * time.Millisecond)
	defer func() { decodePool = old }()
	f()
}

// fill holds n bytes of the decode pool as an animation player does (it
// never takes the big slot), until released: memory pressure.
func fill(t testing.TB, n int64) *Budget {
	t.Helper()
	b := budget.NewPlayer(decodePool, n)
	if err := b.Charge(n); err != nil {
		t.Fatalf("filling the decode pool with %d bytes: %v", n, err)
	}
	return b
}

// testGrayTRNSChargedAsNRGBA: a grayscale PNG with a tRNS chunk decodes to
// NRGBA (4 bytes a pixel), not Gray (1), so it must be charged 4×. A budget
// between 1× and 4× refuses it but passes the same image without tRNS.
// Remove the tRNS case from the decoder's per-pixel charge and the budget
// admits it, so it decodes and allocates the 4× image.
func testGrayTRNSChargedAsNRGBA(t *testing.T) {
	const w, h = 4096, 4096 // 16 MP: Gray 16 MB, NRGBA 64 MB
	budgetBytes := int64(32 << 20)
	plain := pngSolid(w, h, pngGray8, false, nil)
	if _, _, err := decodeAt(plain, budgetBytes, MaxPixels, MaxSide); err != nil {
		t.Fatalf("a plain %d×%d grayscale PNG under a %d-byte budget: %v, want it to decode", w, h, budgetBytes, err)
	}
	trns := pngSolid(w, h, pngGray8, false, []byte{0, 0}) // one transparent grey
	_, n, err := decodeAt(trns, budgetBytes, MaxPixels, MaxSide)
	if !refused(err) {
		t.Errorf("a grayscale+tRNS PNG (decodes to NRGBA, 4×): %v, want ErrTooBig", err)
	}
	if n > 8<<20 {
		t.Errorf("the refused decode allocated %d bytes (the 64 MB NRGBA must not be made)", n)
	}
}

// TestInterlaced16BitChargesEveryPass: a 16-bit truecolor PNG decodes to
// RGBA64 (8 bytes a pixel), and interlaced (Adam7) allocates an image per
// pass on top of the full one (each given back once merged, so the peak is
// the full image and its largest pass, half of it). A budget that fits the
// non-interlaced image refuses the interlaced one. Remove the per-pass
// charge and the interlaced image is charged for the full image only,
// fits, and allocates every pass.
func TestInterlaced16BitChargesEveryPass(t *testing.T) {
	const w, h = 1024, 1024 // RGBA64: full 8 MB, its last pass 4 MB more
	budgetBytes := int64(10 << 20)
	plain := pngSolid(w, h, pngRGB16, false, nil)
	if _, _, err := decodeAt(plain, budgetBytes, MaxPixels, MaxSide); err != nil {
		t.Fatalf("a non-interlaced 16-bit PNG under a %d-byte budget: %v, want it to decode", budgetBytes, err)
	}
	inter := pngSolid(w, h, pngRGB16, true, nil)
	_, n, err := decodeAt(inter, budgetBytes, MaxPixels, MaxSide)
	if !refused(err) {
		t.Errorf("an interlaced 16-bit PNG (full image + 7 pass images): %v, want ErrTooBig", err)
	}
	if n > 16<<20 {
		t.Errorf("the refused interlaced decode allocated %d bytes, want well under the full+passes total", n)
	}
}

// testProgressiveJPEGChargesCoefficients: a progressive JPEG allocates a
// block of coefficients for every 8×8 block of each scan component (16
// bytes a pixel per component) as soon as the scan header is parsed. A
// budget that fits the image refuses the progressive coefficients. Remove
// their charge and the decode is charged the image only, fits, and
// allocates the coefficients. (A baseline header of the same size, which
// makes no coefficients, is the control: it gets past the allocation.)
func testProgressiveJPEGChargesCoefficients(t *testing.T) {
	const w, h = 2048, 2048 // YCbCr 4:4:4 image 12.6 MB; DC-scan coeffs (int16) 25 MB
	budgetBytes := int64(24 << 20)
	baseline := jpegHeader(w, h, 3, false)
	if _, _, err := decodeAt(baseline, budgetBytes, MaxPixels, MaxSide); refused(err) {
		t.Fatalf("a baseline %d×%d JPEG header under a %d-byte budget was refused: %v", w, h, budgetBytes, err)
	}
	prog := jpegHeader(w, h, 3, true)
	_, n, err := decodeAt(prog, budgetBytes, MaxPixels, MaxSide)
	if !refused(err) {
		t.Errorf("a progressive JPEG (per-component coefficient blocks): %v, want ErrTooBig", err)
	}
	if n > 24<<20 {
		t.Errorf("the refused progressive decode allocated %d bytes (all 25 MB of coefficients must not be made)", n)
	}
}

// testCMYKJPEGChargesBlackPlane: a 4-component JPEG allocates a full-size
// plane for the fourth (black) component on top of the three-component
// image. A budget that fits a 3-component image of the same size refuses
// the 4-component one. Remove the black plane's charge and it fits and
// allocates the plane.
func testCMYKJPEGChargesBlackPlane(t *testing.T) {
	const w, h = 2048, 2048 // YCbCr 12.6 MB, + black plane 4.2 MB
	budgetBytes := int64(14 << 20)
	three := jpegHeader(w, h, 3, false)
	if _, _, err := decodeAt(three, budgetBytes, MaxPixels, MaxSide); refused(err) {
		t.Fatalf("a 3-component JPEG header under a %d-byte budget was refused: %v", budgetBytes, err)
	}
	four := jpegHeader(w, h, 4, false)
	_, n, err := decodeAt(four, budgetBytes, MaxPixels, MaxSide)
	if !refused(err) {
		t.Errorf("a 4-component JPEG (an extra full plane): %v, want ErrTooBig", err)
	}
	if n > 14<<20 {
		t.Errorf("the refused 4-component decode allocated %d bytes, want under the image+plane total", n)
	}
}

// testJPEGDecoyMarkerChargedByRealSOF: a JPEG with a decoy 1×1 frame
// header hidden in a comment, before the real large frame header, is
// charged (and sized) by the real header — the config reader and the
// decoder are the same parser, which skips the comment. A budget too small
// for the real image refuses it; its allocation stays small. Remove the
// image's charge and the real image is allocated.
func testJPEGDecoyMarkerChargedByRealSOF(t *testing.T) {
	const w, h = 3000, 3000 // real image ≈ 27 MB; the decoy claims 1×1
	data := jpegDecoyHeader(w, h)
	if cfg, _, err := decodeConfig(data); err != nil || cfg.Width != w || cfg.Height != h {
		t.Fatalf("the config read %dx%d (%v); the decoy's 1×1 must not win", cfg.Width, cfg.Height, err)
	}
	_, n, err := decodeAt(data, 8<<20, MaxPixels, MaxSide)
	if !refused(err) {
		t.Errorf("a decoy-marker JPEG under an 8 MB budget: %v, want ErrTooBig (charged by the real 27 MB frame)", err)
	}
	if n > 8<<20 {
		t.Errorf("the refused decode allocated %d bytes (the real image must not be made)", n)
	}
}

// testGIFCanvasCharged: an animated GIF's decoder allocates an RGBA canvas
// of the whole logical screen (4 bytes a pixel). A budget too small for the
// canvas refuses newGIFDecoder; remove its charge and the canvas is
// allocated. Driven through the index and decoder directly, under a private
// budget.
func testGIFCanvasCharged(t *testing.T) {
	const w, h = 3000, 3000 // canvas 4 B/px ≈ 36 MB
	data := bigAnimGIF(t, w, h, 2)
	p := budget.NewPool(8<<20, 0, 0)
	b := budget.New(p, 8<<20)
	defer b.Release()
	ix, err := indexGIF(data, b)
	if err != nil {
		t.Fatalf("indexGIF (the index is small and must fit): %v", err)
	}
	var derr error
	n := allocBytes(func() { _, derr = newGIFDecoder(ix, data, b) })
	if !errors.Is(derr, budget.ErrBudget) {
		t.Errorf("newGIFDecoder of a %d×%d canvas under 8 MB: %v, want ErrBudget", w, h, derr)
	}
	if n > 8<<20 {
		t.Errorf("the refused decoder allocated %d bytes (the 36 MB canvas must not be made)", n)
	}
}

// testManyConcurrentDecodesStayUnderCap: many big decodes at once never
// make the pool hold more than its limit, and all of them finish correctly
// (a decode that can't get its memory now retries, through DecodeWithin's
// WithBudget, until it can). Remove the pool's limit check and the peak
// would run past the cap.
func testManyConcurrentDecodesStayUnderCap(t *testing.T) {
	data := realJPEG(t, 4000, 4000) // 4:2:0 YCbCr ≈ 24 MB each
	decodePool.ResetPeak()
	const n = 32
	var wg sync.WaitGroup
	var ok, bad atomic.Int64
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			img, err := Decode(data)
			if err != nil || img.Bounds().Dx() != 4000 {
				bad.Add(1)
				return
			}
			ok.Add(1)
		}()
	}
	wg.Wait()
	if pk := decodePool.Peak(); pk > DecodeMemory {
		t.Errorf("%d concurrent decodes peaked at %d bytes, over the %d cap", n, pk, DecodeMemory)
	}
	if bad.Load() != 0 {
		t.Errorf("%d of %d concurrent decodes failed", bad.Load(), n)
	}
	if ok.Load() != n {
		t.Errorf("%d of %d concurrent decodes succeeded", ok.Load(), n)
	}
}

// testBusyDecodeRetryableAndLoadsWhenFreed: a decode that can't get its
// memory because other decodes hold the pool fails with ErrBusy, which is
// retryable (not permanent, not undecodable), and the cache records it as
// still-loading rather than failed; once the memory frees, the same bytes
// load.
func testBusyDecodeRetryableAndLoadsWhenFreed(t *testing.T) {
	if permanent(ErrBusy) {
		t.Error("ErrBusy is permanent; a busy pool must be retried")
	}
	if got := undecodable(ErrBusy); !errors.Is(got, ErrBusy) || errors.Is(got, ErrUndecodable) {
		t.Errorf("undecodable(ErrBusy) = %v; a busy decode is not undecodable", got)
	}
	if retryAfter(1, ErrBusy) > RetryBusyMax || retryAfter(1, ErrBusy) <= 0 {
		t.Errorf("retryAfter for a busy decode is %v, want a short retry", retryAfter(1, ErrBusy))
	}

	data := pngSolid(1024, 1024, pngRGBA8, false, nil) // NRGBA 4 MB
	withTestPool(16<<20, func() {
		hold := fill(t, decodePool.Limit())
		// decode directly: the pool is full, so it can't get its memory
		b := NewBudget()
		_, err := decodeImage(data, MaxPixels, MaxSide, b)
		b.Release()
		if !errors.Is(err, ErrBusy) {
			t.Fatalf("a decode with the pool held full: %v, want ErrBusy", err)
		}
		hold.Release()
		b2 := NewBudget()
		defer b2.Release()
		img, err := decodeImage(data, MaxPixels, MaxSide, b2)
		if err != nil {
			t.Fatalf("the decode once the memory freed: %v", err)
		}
		if img.Bounds().Dx() != 1024 {
			t.Errorf("decoded %v, want 1024 wide", img.Bounds())
		}
	})
}

// testBusyLoadNotFailed: a cache load the decode memory is too full for is
// recorded as still-loading (Failed is false) and retried, not a failure.
func testBusyLoadNotFailed(t *testing.T) {
	data := pngSolid(1024, 1024, pngRGBA8, false, nil) // 4 MB
	withTestPool(16<<20, func() {
		c := New(func(_ context.Context, _ string) ([]byte, error) { return data, nil }, "", nil)
		k := key{url: "https://files.slack.com/x.png", size: 0} // not DiskOK: memory only
		hold := fill(t, decodePool.Limit())
		c.load(k)
		if f, ok := c.failed[k]; !ok || !f.busy || f.final {
			t.Errorf("a busy load recorded %+v, want busy and not final", c.failed[k])
		}
		if c.Failed(k.url, k.size) {
			t.Error("Failed reports a busy (still-loading) image as failed")
		}
		hold.Release()
		c.load(k)
		if _, ok := c.entries[k]; !ok {
			t.Error("the image didn't load once the decode memory freed")
		}
		if _, ok := c.failed[k]; ok {
			t.Errorf("a loaded image is still recorded failed: %+v", c.failed[k])
		}
	})
}

// testNormalBigImagesDecode: ordinary large photos and screenshots decode
// through the shared entry points — a 24 MP JPEG, a 24 MP PNG, and the
// lightbox's full-size scale of one — without the budget refusing them.
func testNormalBigImagesDecode(t *testing.T) {
	jpg := realJPEG(t, 6000, 4000) // 24 MP
	img, err := Decode(jpg)
	if err != nil {
		t.Fatalf("a 24 MP JPEG: %v", err)
	}
	if img.Bounds().Dx() != 6000 || img.Bounds().Dy() != 4000 {
		t.Fatalf("decoded %v, want 6000×4000", img.Bounds())
	}
	// the lightbox opens the original scaled to its 2048 px cap
	if err := WithBudget(context.Background(), func(b *Budget) error {
		rgba, err := ScaleBudget(img, 0, b)
		if err != nil {
			return err
		}
		if rgba.Bounds().Dx() != 2048 {
			t.Errorf("scaled to %v, want 2048 wide", rgba.Bounds())
		}
		return nil
	}); err != nil {
		t.Fatalf("scaling a 24 MP photo for the lightbox: %v", err)
	}

	var png bytes.Buffer
	if err := imagepng.Encode(&png, image.NewRGBA(image.Rect(0, 0, 4096, 4096))); err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(png.Bytes()); err != nil { // 16 MP PNG
		t.Fatalf("a 16 MP PNG: %v", err)
	}
}

// testUnsupportedFormatRejected: TIFF (linked into the binary through
// go-text, so image.Decode would decode it unbudgeted) and other formats
// imgcache doesn't decode are rejected as image.ErrFormat, cheaply.
func testUnsupportedFormatRejected(t *testing.T) {
	// a little-endian TIFF header (II*\0) — enough for the sniffer
	tiff := []byte("II\x2a\x00\x08\x00\x00\x00")
	_, n, err := decodeAt(tiff, MaxDecode, MaxPixels, MaxSide)
	if !errors.Is(err, image.ErrFormat) {
		t.Errorf("a TIFF: %v, want image.ErrFormat (imgcache decodes PNG/JPEG/GIF/WebP/BMP only)", err)
	}
	if n > 1<<20 {
		t.Errorf("rejecting a TIFF allocated %d bytes", n)
	}
}

// realJPEG is a valid baseline JPEG of a gradient, w×h, for decode tests.
func realJPEG(t testing.TB, w, h int) []byte {
	t.Helper()
	m := image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420)
	for i := range m.Y {
		m.Y[i] = byte(i)
	}
	var b bytes.Buffer
	if err := imagejpeg.Encode(&b, m, &imagejpeg.Options{Quality: 80}); err != nil {
		t.Fatalf("encoding a %d×%d JPEG: %v", w, h, err)
	}
	return b.Bytes()
}

// bigAnimGIF is an animated GIF of a w×h solid screen (frames of it).
func bigAnimGIF(t testing.TB, w, h, frames int) []byte {
	t.Helper()
	pal := color.Palette{color.RGBA{0, 0, 0, 255}, color.RGBA{255, 255, 255, 255}}
	g := &imagegif.GIF{LoopCount: 0}
	for i := 0; i < frames; i++ {
		g.Image = append(g.Image, image.NewPaletted(image.Rect(0, 0, w, h), pal))
		g.Delay = append(g.Delay, 5)
		g.Disposal = append(g.Disposal, imagegif.DisposalNone)
	}
	var b bytes.Buffer
	if err := imagegif.EncodeAll(&b, g); err != nil {
		t.Fatalf("encoding a %d×%d GIF: %v", w, h, err)
	}
	return b.Bytes()
}

// testDecodeGIFBudgetedAndCapped: DecodeGIF (the GIF picker's decode)
// keeps a GIF's first maxFrames frames, reading no further, each charged:
// under a budget too small for 120 of a GIF's 1024×1024 frames it's refused
// having allocated about the budget, and 30 of them decode. A screen past
// maxSide is refused by its header.
func testDecodeGIFBudgetedAndCapped(t *testing.T) {
	data := manyFrameGIF(1024, 1024, 400)
	p := budget.NewPool(64<<20, 0, 0)
	b := budget.New(p, 64<<20)
	var err error
	n := allocBytes(func() { _, err = DecodeGIF(data, 120, 1024, b) })
	b.Release()
	if !errors.Is(err, ErrTooBig) {
		t.Errorf("120 frames of 1 MB under a 64 MB budget: %v, want ErrTooBig", err)
	}
	if n > 80<<20 {
		t.Errorf("the refused GIF decode allocated %d bytes, want about its 64 MB budget", n)
	}
	b = budget.New(p, 64<<20)
	g, err := DecodeGIF(data, 30, 1024, b)
	b.Release()
	if err != nil {
		t.Fatalf("the first 30 frames: %v", err)
	}
	if len(g.Image) != 30 {
		t.Errorf("%d frames, want 30", len(g.Image))
	}
	if _, err := DecodeGIF(manyFrameGIF(2048, 16, 1), 1, 1024, budget.Unlimited()); !errors.Is(err, ErrTooBig) {
		t.Errorf("a 2048-wide GIF with a 1024 limit: %v, want ErrTooBig", err)
	}
}

// Test helpers for the budgeted index and decoder (decmem.go): tests that
// aren't about memory index and decode with no limit, and fail at once on
// an error that shouldn't happen.
func testIndexGIF(b []byte) (*gifIndex, error)  { return indexGIF(b, budget.Unlimited()) }
func testIndexWebP(b []byte) (*gifIndex, error) { return indexWebP(b, budget.Unlimited()) }
func testIndexAnim(b []byte) (*gifIndex, error) { return indexAnim(b, budget.Unlimited()) }

// testDecoder is a decoder of ix with no memory limit.
func testDecoder(t testing.TB, ix *gifIndex, data []byte) *testGIFDecoder {
	t.Helper()
	d, err := newGIFDecoder(ix, data, budget.Unlimited())
	if err != nil {
		t.Fatalf("newGIFDecoder: %v", err)
	}
	return &testGIFDecoder{gifDecoder: d, t: t}
}

// testGIFDecoder is a gifDecoder whose next1 composes the next frame,
// failing the test on an error (a budget's: there is none).
type testGIFDecoder struct {
	*gifDecoder
	t testing.TB
}

func (d *testGIFDecoder) next1() int {
	d.t.Helper()
	i, err := d.compose()
	if err != nil {
		d.t.Fatalf("compose frame %d: %v", i, err)
	}
	return i
}
