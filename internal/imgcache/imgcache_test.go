package imgcache

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/localimg"
	"github.com/some-du6e/clack/internal/slack"
)

func TestCache(t *testing.T) {
	t.Run("DiskOK", testDiskOK)
	t.Run("GetAsyncScalesAndCaches", testGetAsyncScalesAndCaches)
	t.Run("SweepDropsIdleEntries", testSweepDropsIdleEntries)
	t.Run("DeriveSmallerSizeAtOnce", testDeriveSmallerSizeAtOnce)
	t.Run("DiskTrimKeepsNewest", testDiskTrimKeepsNewest)
	t.Run("SetDirDropsMemory", testSetDirDropsMemory)
	t.Run("BlobURLImages", testBlobURLImages)
}

func testDiskOK(t *testing.T) {
	for u, want := range map[string]bool{
		"https://avatars.slack-edge.com/2024/x_72.jpg":                                         true,
		"https://ca.slack-edge.com/T0266FRGM-U1-abc-72":                                        true,
		"https://emoji.slack-edge.com/T0266FRGM/party/abc.gif":                                 true,
		"https://a.slack-edge.com/production-standard-emoji-assets/14.0/apple-large/1f600.png": true,
		"https://files.slack.com/files-pri/T-F/image.png":                                      false,
		"https://slack-files.com/T-F-x":                                                        false,
		"https://example.com/unfurl.png":                                                       false,
		"http://avatars.slack-edge.com/x.jpg":                                                  false,
		"https://slack-imgs.com/?c=1&url=https%3A%2F%2Fexample.com%2Fa.png":                    false,
		"https://avatars.slack-edge.com.evil.com/a.png":                                        false,
		"https://files-edge.slack.com/files-tmb/T-F/a_360.png":                                 false,
		"https://a.slack-edge.com/bv1-13/slack_logo.png":                                       false,
		"https://media.giphy.com/media/x/giphy.gif":                                            false,
	} {
		if got := DiskOK(u); got != want {
			t.Errorf("DiskOK(%q) = %v, want %v", u, got, want)
		}
	}
}

func pngBytes(w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 200
	}
	img.Set(0, 0, color.NRGBA{255, 0, 0, 255})
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

func testGetAsyncScalesAndCaches(t *testing.T) {
	var calls atomic.Int32
	done := make(chan struct{}, 4)
	dir := t.TempDir()
	c := New(func(ctx context.Context, url string) ([]byte, error) {
		calls.Add(1)
		return pngBytes(200, 100), nil
	}, dir, func() { done <- struct{}{} })
	avatar := "https://avatars.slack-edge.com/a.png"
	file := "https://files.slack.com/files-pri/x.png"
	if _, ok := c.Get(avatar, 50); ok {
		t.Fatal("ready before fetch")
	}
	c.Get(file, 0)
	for i := 0; i < 2; i++ {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("timeout")
		}
	}
	if sz, ok := c.Size(avatar, 50); !ok || sz != image.Pt(50, 25) {
		t.Fatalf("avatar size = %v %v", sz, ok)
	}
	if _, ok := c.Get(file, 0); !ok {
		t.Fatal("file not cached in memory")
	}
	if n := countFiles(dir); n != 1 {
		t.Fatalf("disk files = %d, want 1 (avatar only; message files stay in memory)", n)
	}
	if calls.Load() != 2 {
		t.Fatalf("fetch calls = %d", calls.Load())
	}
}

func countFiles(dir string) int {
	n := 0
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			n++
		}
		return nil
	})
	return n
}

func testSweepDropsIdleEntries(t *testing.T) {
	c := New(nil, "", nil)
	c.mu.Lock()
	for i, used := range []int64{100, 200} {
		e := &entry{k: key{url: string(rune('a' + i))}, n: 10, used: used}
		c.entries[e.k] = c.lru.PushFront(e)
		c.bytes += e.n
	}
	c.mu.Unlock()
	c.sweep(150)
	if len(c.entries) != 1 || c.bytes != 10 {
		t.Fatalf("after sweep: %d entries, %d bytes", len(c.entries), c.bytes)
	}
	if _, ok := c.entries[key{url: "b"}]; !ok {
		t.Fatal("the recently used entry was dropped")
	}
}

// A standard emoji drawn bigger than its URL's CDN size loads the size
// that covers it (Slack's @2x) and is scaled down to the pixels asked for;
// when that variant fails, the URL as given still loads.
func TestStandardEmojiLoadsCoveringSize(t *testing.T) {
	const b = "https://a.slack-edge.com/production-standard-emoji-assets/16.0/"
	var mu sync.Mutex
	var got []string
	done := make(chan struct{}, 8)
	c := New(func(ctx context.Context, u string) ([]byte, error) {
		mu.Lock()
		got = append(got, u)
		mu.Unlock()
		switch u {
		case b + "google-medium/1f601.png":
			return pngBytes(22, 22), nil
		case b + "google-medium/1f601@2x.png":
			return pngBytes(44, 44), nil
		case b + "google-small/1f44d.png":
			return pngBytes(16, 16), nil
		}
		return nil, errors.New("404")
	}, "", func() { done <- struct{}{} })
	wait := func() {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("timeout")
		}
	}
	med := b + "google-medium/1f601.png"
	c.Get(med, 28) // 22px at 125%
	wait()
	if sz, ok := c.Size(med, 28); !ok || sz != image.Pt(28, 28) {
		t.Fatalf("size = %v %v, want 28×28 (44px scaled down, not 22px stretched)", sz, ok)
	}
	c.Get(med, 22)
	wait()
	if sz, _ := c.Size(med, 22); sz != image.Pt(22, 22) {
		t.Fatalf("size at 100%% = %v", sz)
	}
	thumbs := b + "google-small/1f44d.png" // no @2x served: falls back
	c.Get(thumbs, 30)
	wait()
	mu.Lock()
	defer mu.Unlock()
	want := []string{b + "google-medium/1f601@2x.png", med, b + "google-small/1f44d@2x.png", thumbs}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("fetched %v, want %v", got, want)
	}
}

// testDeriveSmallerSizeAtOnce: a size of a URL another size of which is
// decoded is drawn by the first Get (scaled down from it, no fetch): a
// reaction pill showing the emoji the picker loaded. A larger size isn't
// made by upscaling; it loads.
func testDeriveSmallerSizeAtOnce(t *testing.T) {
	var mu sync.Mutex
	fetches := 0
	fetch := func(context.Context, string) ([]byte, error) {
		mu.Lock()
		fetches++
		mu.Unlock()
		img := image.NewRGBA(image.Rect(0, 0, 64, 64))
		var b bytes.Buffer
		_ = png.Encode(&b, img)
		return b.Bytes(), nil
	}
	c := New(fetch, "", nil)
	const u = "https://emoji.slack-edge.com/T0/verity/0a1b2c.png"
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := c.Get(u, 44); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the 44px decode never arrived")
		}
		time.Sleep(5 * time.Millisecond)
	}
	op, ok := c.Get(u, 16)
	if !ok || op.Size().X > 16 || op.Size().X == 0 {
		t.Fatalf("16px at once: ok %v, size %v", ok, op.Size())
	}
	if sz, ok := c.Size(u, 16); !ok || sz.X != 16 {
		t.Errorf("16px entry %v %v", sz, ok)
	}
	if _, ok := c.Get(u, 96); ok {
		t.Error("96px drawn from a 44px decode (upscaled)")
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if fetches != 2 { // 44px, then 96px; 16px fetched nothing
		t.Errorf("%d fetches, want 2", fetches)
	}
}

// The disk tier stays under its limit, oldest files out first.
func testDiskTrimKeepsNewest(t *testing.T) {
	dir := t.TempDir()
	c := New(nil, "", nil)
	c.SetDiskLimit(1000)
	now := time.Now()
	for i := 0; i < 10; i++ {
		p := filepath.Join(dir, "ab", "f"+string(rune('0'+i)))
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		_ = os.WriteFile(p, make([]byte, 200), 0o600)
		at := now.Add(time.Duration(i-10) * time.Hour)
		_ = os.Chtimes(p, at, at)
	}
	c.trim(dir)
	var left []string
	var total int64
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			left = append(left, filepath.Base(p))
			total += info.Size()
		}
		return nil
	})
	if total > 750 {
		t.Fatalf("%d bytes left, want at most 3/4 of the 1000 limit", total)
	}
	for _, n := range left {
		if n < "f6" {
			t.Errorf("kept the old %s over newer files (left %v)", n, left)
		}
	}
}

// SetDir drops what the previous account's session decoded.
func testSetDirDropsMemory(t *testing.T) {
	c := New(nil, "", nil)
	c.mu.Lock()
	c.entries[key{"https://ca.slack-edge.com/T-U-1-72", 24}] = c.lru.PushFront(&entry{n: 10})
	c.bytes = 10
	c.mu.Unlock()
	c.SetDir(t.TempDir())
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) != 0 || c.bytes != 0 {
		t.Fatalf("SetDir kept %d entries (%d bytes)", len(c.entries), c.bytes)
	}
}

func TestPublicFetchRefusesURLs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, u := range []string{
		"http://127.0.0.1/a.png",
		"http://localhost/a.png",
		"http://user:pass@example.com/a.png",
		"file:///etc/passwd",
		"data:image/png;base64,AAAA",
		"javascript:alert(1)",
		"ftp://example.com/a.png",
		"https://127.0.0.1/a.png",
		"https://[::1]/a.png",
		"https://169.254.169.254/latest/meta-data/",
		"https://10.0.0.1/x",
		"https://localhost/x",
		"https://foo.localhost./x",
		"https://user:pass@example.com/x",
		"https:///nohost",
	} {
		if _, err := PublicFetch(ctx, u); err == nil {
			t.Errorf("PublicFetch(%q) allowed", u)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// An image on a plain-http host (Karim's weather icon in an image block)
// loads as Slack's client loads it (getImgProxyUrl, client-boot d0up):
// never as it is, but over https through Slack's image proxy as
// ?c=1&o1=ro&url=<the URL>, with no credentials. An https one off Slack's
// hosts goes the same way; one on Slack's CDN loads directly.
func TestPublicFetchProxiesHTTP(t *testing.T) {
	var got []string
	old := slack.PublicHTTP.Transport
	t.Cleanup(func() { slack.PublicHTTP.Transport = old })
	slack.PublicHTTP.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Errorf("credentials sent to %s", r.URL)
		}
		got = append(got, r.URL.String())
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"image/png"}},
			Body: io.NopCloser(bytes.NewReader(pngBytes(4, 4))), Request: r}, nil
	})
	ctx := context.Background()
	const proxy = "https://slack-imgs.com/?c=1&o1=ro&url="
	for _, c := range []struct{ raw, want string }{
		{"http://cdn.weather.example/weather/64x64/day/113.png", proxy + url.QueryEscape("http://cdn.weather.example/weather/64x64/day/113.png")},
		{"http://a.slack-edge.com/x.png", proxy + url.QueryEscape("http://a.slack-edge.com/x.png")},
		{"https://cdn.weather.example/icon.png", proxy + url.QueryEscape("https://cdn.weather.example/icon.png")},
		{"https://a.slack-edge.com/x.png", "https://a.slack-edge.com/x.png"},
	} {
		got = nil
		if b, err := PublicFetch(ctx, c.raw); err != nil || len(b) == 0 {
			t.Errorf("PublicFetch(%q) = %d bytes, %v", c.raw, len(b), err)
		}
		if len(got) != 1 || got[0] != c.want {
			t.Errorf("PublicFetch(%q) requested %q, want %q", c.raw, got, c.want)
		}
	}
}

// SessionFetch: a URL the session's credentials go to loads through the
// authenticated fetcher, anything else through PublicFetch.
func TestSessionFetch(t *testing.T) {
	old := slack.PublicHTTP.Transport
	t.Cleanup(func() { slack.PublicHTTP.Transport = old })
	var public []string
	slack.PublicHTTP.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		public = append(public, r.URL.String())
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader([]byte("img"))), Request: r}, nil
	})
	var authed []string
	f := SessionFetch(func(raw string) bool { return raw == "https://files.slack.com/x.png" }, func(_ context.Context, raw string) ([]byte, error) {
		authed = append(authed, raw)
		return []byte("file"), nil
	})
	ctx := context.Background()
	if b, err := f(ctx, "https://files.slack.com/x.png"); err != nil || string(b) != "file" {
		t.Errorf("credentialed URL: %q, %v", b, err)
	}
	if b, err := f(ctx, "http://cdn.weather.example/a.png"); err != nil || string(b) != "img" {
		t.Errorf("public URL: %q, %v", b, err)
	}
	if len(authed) != 1 || len(public) != 1 || public[0] != "https://slack-imgs.com/?c=1&o1=ro&url="+url.QueryEscape("http://cdn.weather.example/a.png") {
		t.Errorf("authed %q, public %q", authed, public)
	}
}

// pngHeader is a valid PNG signature + IHDR claiming w×h (no image data).
func pngHeader(w, h uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 6 // 8-bit RGBA
	binary.Write(&b, binary.BigEndian, uint32(len(ihdr)))
	chunk := append([]byte("IHDR"), ihdr...)
	b.Write(chunk)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	return b.Bytes()
}

func TestDecodeRefusesBombs(t *testing.T) {
	for _, d := range [][2]uint32{{100000, 100000}, {20000, 10}, {9000, 9000}} {
		if _, err := Decode(pngHeader(d[0], d[1])); !errors.Is(err, ErrTooBig) {
			t.Errorf("Decode(%dx%d) = %v, want ErrTooBig", d[0], d[1], err)
		}
	}
	if _, err := Decode(pngBytes(20, 10)); err != nil {
		t.Errorf("small png: %v", err)
	}
}

func TestBombNotCached(t *testing.T) {
	dir := t.TempDir()
	done := make(chan struct{}, 1)
	c := New(func(ctx context.Context, url string) ([]byte, error) {
		return pngHeader(100000, 100000), nil
	}, dir, func() { done <- struct{}{} })
	u := "https://avatars.slack-edge.com/bomb.png"
	c.Get(u, 0)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timeout")
	}
	if !c.Failed(u, 0) {
		t.Error("bomb decoded")
	}
	if n := countFiles(dir); n != 0 {
		t.Errorf("undecodable bytes written to disk: %d files", n)
	}
}

// A data: URL's body, as the Fetch standard's data: URL processor reads
// it: after the first comma, the fragment dropped, percent-decoded, then
// forgiving-base64-decoded when the media type part ends in ";base64".
func TestDataBody(t *testing.T) {
	for _, c := range []struct {
		url, body string
		err       error
	}{
		{"data:image/gif;base64,R0lGODlh", "GIF89a", nil},
		{"DATA:image/gif;BASE64,R0lGODlh", "GIF89a", nil},      // the scheme and "base64" in any case
		{"  data:image/gif;base64,R0lGODlh \n", "GIF89a", nil}, // the spaces a URL parser strips
		{"data:image/gif;base64,R0lG\nOD\tlh", "GIF89a", nil},  // tabs and newlines: dropped by the URL parser
		{"data:image/gif;base64,R0lG ODlh", "GIF89a", nil},     // other whitespace: by forgiving base64
		{"data:image/gif; base64 ,R0lGODlh", "GIF89a", nil},    // spaces before "base64", whitespace after
		{"data:;base64,R0lGODlhAQ", "GIF89a\x01", nil},         // the padding optional
		{"data:;base64,R0lGODlhAQ==", "GIF89a\x01", nil},
		{"data:;base64,R0lGODlh%41Q%3D%3D", "GIF89a\x01", nil}, // percent-decoded before base64
		{"data:image/svg+xml,%3Csvg%3E", "<svg>", nil},         // not base64: percent-decoded only
		{"data:,a%zzb%4", "a%zzb%4", nil},                      // a "%" without two hex digits stays
		{"data:,abc#frag", "abc", nil},                         // the fragment isn't the body
		{"data:,", "", nil},
		{"data:image/gif;base64", "", errDataURL},     // no comma: no body
		{"data:;base64,R0lGO", "", errDataURL},        // a length of 4n+1 isn't base64
		{"data:;base64,R0lGODlh-_", "", errDataURL},   // the URL-safe alphabet isn't base64's
		{"data:;base64,R0lG=ODl", "", errDataURL},     // "=" only as padding
		{"https://example.com/a.png", "", errDataURL}, // not a data: URL
		{"data:," + strings.Repeat("a", maxDataURL), "", ErrTooBig},
	} {
		got, err := dataBody(c.url)
		name := c.url[:min(len(c.url), 48)]
		if c.err != nil {
			if !errors.Is(err, c.err) {
				t.Errorf("%q: err %v, want %v", name, err, c.err)
			}
			continue
		}
		if err != nil || string(got) != c.body {
			t.Errorf("%q: %q, %v; want %q", name, got, err, c.body)
		}
	}
}

// PageURL: a page's data: URL loads under a key no text has; any other
// URL is itself; one longer than maxDataURL fails without being decoded.
func TestPageURL(t *testing.T) {
	u := "data:image/gif;base64,R0lGODlh"
	if k := PageURL(u); k != pageData+u || PageURL(u) != k {
		t.Errorf("PageURL(%q) = %q", u, k)
	}
	if k := PageURL(" DATA:,x"); k != pageData+" DATA:,x" {
		t.Errorf("a data: URL with a space before it and its scheme upper case: %q", k)
	}
	for _, u := range []string{"https://a.slack-edge.com/x.png", "clack-pending:3", ""} {
		if k := PageURL(u); k != u {
			t.Errorf("PageURL(%q) = %q, want it as it is", u, k)
		}
	}
	long := "data:," + strings.Repeat("a", maxDataURL)
	if k := PageURL(long); k != pageData {
		t.Errorf("a data: URL over maxDataURL: key of %d bytes, want the one that fails", len(k))
	}
	if _, err := dataBody(PageURL(long)[len(pageData):]); !errors.Is(err, image.ErrFormat) {
		t.Errorf("its body: %v, want a malformed data: URL's", err)
	}
	// the memo holds at most pageKeysMax URLs and only short ones
	for i := 0; i < 3*pageKeysMax; i++ {
		PageURL("data:," + strings.Repeat("b", i))
	}
	PageURL("data:," + strings.Repeat("c", pageKeyMemoMax))
	pageKeys.Lock()
	n := len(pageKeys.m)
	pageKeys.Unlock()
	if n > pageKeysMax {
		t.Errorf("the key memo holds %d URLs, more than %d", n, pageKeysMax)
	}
}

// pngDataURL is img as a base64 PNG data: URL.
func pngDataURL(t *testing.T, img image.Image) string {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
}

// Both sides of a data: URL. Under PageURL's URL (a plugin page's <img
// src> or background-image) it's decoded from its own text, as Chromium
// decodes one: drawn at its size, nothing asked of the fetcher, nothing
// written to the disk tier. The same URL as it is (message content's) is
// refused as before, by the fetcher (Slack's image proxy refuses one too).
func TestPageDataImages(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			c := color.NRGBA{R: 255, A: 255}
			if x >= 2 {
				c = color.NRGBA{B: 255, A: 255}
			}
			src.SetNRGBA(x, y, c)
		}
	}
	u := pngDataURL(t, src)
	var mu sync.Mutex
	var asked []string
	fetch := func(ctx context.Context, raw string) ([]byte, error) {
		mu.Lock()
		asked = append(asked, raw)
		mu.Unlock()
		return PublicFetch(ctx, raw)
	}
	dir := t.TempDir()
	c := New(fetch, dir, nil)
	defer c.Close()

	page := PageURL(u)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, ok := c.Get(page, 0); ok {
			break
		}
		if c.Failed(page, 0) {
			t.Fatal("the page's data: URL failed to load")
		}
		if time.Now().After(deadline) {
			t.Fatal("the page's data: URL didn't load in 10s")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if sz, _ := c.Size(page, 0); sz != image.Pt(4, 2) {
		t.Errorf("drawn at %v, want its 4×2", sz)
	}
	c.mu.Lock()
	px := c.entries[key{page, 0}].Value.(*entry).px[0]
	c.mu.Unlock()
	if l, r := px.RGBAAt(0, 1), px.RGBAAt(3, 0); l != (color.RGBA{R: 255, A: 255}) || r != (color.RGBA{B: 255, A: 255}) {
		t.Errorf("its pixels: left %v, right %v; want red, blue", l, r)
	}

	// message content's: the URL as it is, refused by the fetcher
	for !c.Failed(u, 0) {
		if _, ok := c.Get(u, 0); ok {
			t.Fatal("message content's data: URL was drawn")
		}
		if time.Now().After(deadline) {
			t.Fatal("message content's data: URL neither drew nor failed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	got := append([]string(nil), asked...)
	mu.Unlock()
	if !reflect.DeepEqual(got, []string{u}) {
		t.Errorf("the fetcher was asked for %d URLs, want only message content's (the page's never)", len(got))
	}
	files := 0
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files++
		}
		return nil
	})
	if files != 0 {
		t.Errorf("%d files in the disk tier, want none", files)
	}
}

// A page's data: URL decodes within the same limits as a fetched image:
// one whose image is wider than MaxSide is refused by its header as
// ErrTooBig (decodeImage reads the dimensions first); one longer than
// maxDataURL is refused before anything decodes.
func TestPageDataLimits(t *testing.T) {
	c := New(func(context.Context, string) ([]byte, error) {
		t.Error("the fetcher was asked for a page's data: URL")
		return nil, errors.New("no network here")
	}, "", nil)
	defer c.Close()
	wide := pngDataURL(t, image.NewGray(image.Rect(0, 0, MaxSide+1, 1)))
	if _, _, _, _, _, err := c.loadImage(key{PageURL(wide), 0}); !errors.Is(err, ErrTooBig) {
		t.Errorf("an image %d px wide in a data: URL: %v, want ErrTooBig", MaxSide+1, err)
	}
	long := "data:image/png;base64," + strings.Repeat("A", maxDataURL)
	if _, _, _, _, _, err := c.loadImage(key{PageURL(long), 0}); !errors.Is(err, image.ErrFormat) {
		t.Errorf("a data: URL over maxDataURL: %v, want a malformed one's", err)
	}
	if _, _, err := c.raw(pageData + long); !errors.Is(err, ErrTooBig) {
		t.Errorf("its text, read as a body: %v, want ErrTooBig", err)
	}
}

// A plugin's object URL decodes from the bytes held for it: nothing is
// fetched, and a revoked one fails.
func testBlobURLImages(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	src.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	var b bytes.Buffer
	if err := png.Encode(&b, src); err != nil {
		t.Fatal(err)
	}
	u := localimg.BlobScheme + "00000000-0000-4000-8000-000000000001"
	localimg.PutBlob(u, b.Bytes())
	defer localimg.Drop(u)
	c := New(func(context.Context, string) ([]byte, error) {
		t.Error("a blob: URL reached the fetcher")
		return nil, errors.New("no network")
	}, t.TempDir(), nil)
	defer c.Close()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, ok := c.Get(PageURL(u), 0); ok {
			break
		}
		if c.Failed(u, 0) || time.Now().After(deadline) {
			t.Fatal("the blob: URL didn't load")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if sz, _ := c.Size(u, 0); sz != image.Pt(4, 2) {
		t.Errorf("size %v, want 4x2", sz)
	}
}
