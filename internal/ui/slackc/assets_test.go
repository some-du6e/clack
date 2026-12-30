package slackc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/op"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
	"golang.org/x/image/font/gofont/goregular"
)

func TestAssetsBackgroundsFonts(t *testing.T) {
	t.Run("BgPosition", testBgPosition)
	t.Run("WebFontFromDataURI", testWebFontFromDataURI)
	t.Run("WebFontFetchAndImport", testWebFontFetchAndImport)
	t.Run("WebFontRefusals", testWebFontRefusals)
}

// A plugin element whose background-image is a data: URL (Slick's oneko:
// its sprite, inlined by Slick's build, a frame picked by
// background-position, pixelated) is drawn, decoded from the URL's own
// text as Chromium decodes it: the box shows the frame background-position
// picks and nothing of the sprite around it, and the image cache's
// fetcher is never asked. An <img> whose src is a data: URL is drawn at
// the image's size.
func TestBackgroundDataImage(t *testing.T) {
	// a sprite of two 16×16 frames, red then blue
	sprite := image.NewNRGBA(image.Rect(0, 0, 32, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 32; x++ {
			c := color.NRGBA{R: 255, A: 255}
			if x >= 16 {
				c = color.NRGBA{B: 255, A: 255}
			}
			sprite.SetNRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, sprite); err != nil {
		t.Fatal(err)
	}
	u := "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
	src, _ := json.Marshal(u)
	var fetched atomic.Int32
	im := imgcache.New(func(context.Context, string) ([]byte, error) {
		fetched.Add(1)
		return nil, errors.New("no network in this test")
	}, "", nil)
	defer im.Close()
	prev := env()
	t.Cleanup(func() { Init(prev) })
	Init(Env{Theme: theme.New(false), Images: im})
	withStyles(t, func(n *Node, s *css.Style) {
		switch n.ID {
		case "cat":
			s.Position = css.PosFixed
			s.Left, s.Top = px(10), px(10)
			s.Width, s.Height = px(16), px(16)
			s.Background.Image = u
			s.Background.Position = "-16px 0px"
			s.Pixelated = true
			s.PointerEvents = false
		case "pic":
			s.Position = css.PosFixed
			s.Left, s.Top = px(40), px(10)
		}
	})
	const w, h = 80, 40
	windowSize = image.Pt(w, h)
	deliverOverlay(OverlayBody, mustTree(t, `[{"t":"div","k":1,"p":{"id":"cat"}},{"t":"img","k":2,"p":{"id":"pic","src":`+string(src)+`}}]`))
	defer deliverOverlay(OverlayBody, nil)
	frame := func() *op.Ops {
		gtx := testGtx(w, h)
		LayoutOverlays(gtx)
		return gtx.Ops
	}
	page := imgcache.PageURL(u)
	deadline := time.Now().Add(10 * time.Second)
	for {
		frame()
		if _, ok := im.Get(page, 0); ok {
			break
		}
		if im.Failed(page, 0) || time.Now().After(deadline) {
			t.Fatalf("the sprite didn't load (failed %v)", im.Failed(page, 0))
		}
		time.Sleep(5 * time.Millisecond)
	}
	frame() // laid out with the image's size
	if n := fetched.Load(); n != 0 {
		t.Errorf("the fetcher was asked %d times, want never", n)
	}
	overlays.Lock()
	v := overlays.views[OverlayBody]
	overlays.Unlock()
	if v == nil {
		t.Fatal("no body overlay view")
	}
	if p := byID(v, "pic"); p == nil {
		t.Error("no <img> box")
	} else if p.w != 32 || p.h != 16 {
		t.Errorf("the <img>'s box is %vx%v, want the image's 32x16", p.w, p.h)
	}

	img := pixeltest.Render(t, w, h, frame())
	blue, red := color.RGBA{B: 255, A: 255}, color.RGBA{R: 255, A: 255}
	for _, c := range []struct {
		p    image.Point
		want color.RGBA
		what string
	}{
		{image.Pt(11, 11), blue, "the box's top left"},
		{image.Pt(24, 24), blue, "the box's bottom right"},
		{image.Pt(42, 12), red, "the <img>'s left half"},
		{image.Pt(70, 24), blue, "the <img>'s right half"},
	} {
		if got := img.RGBAAt(c.p.X, c.p.Y); got != c.want {
			t.Errorf("%s at %v: %v, want %v", c.what, c.p, got, c.want)
		}
	}
	for _, p := range []image.Point{{8, 8}, {28, 18}, {18, 28}, {36, 18}} {
		if got := img.RGBAAt(p.X, p.Y); got == blue || got == red {
			t.Errorf("at %v, outside both boxes: %v, the sprite drawn past them", p, got)
		}
	}
}

// background-position as Oneko sets it (a sprite frame's pixel offset) and
// the keyword and percentage forms.
func testBgPosition(t *testing.T) {
	for _, c := range []struct {
		pos              string
		w, h, iw, ih, dp float32
		x, y             float32
	}{
		{"-96px -32px", 32, 32, 256, 128, 1, -96, -32},
		{"-96px -32px", 64, 64, 512, 256, 2, -192, -64}, // CSS px at 2x
		{"0px 0px", 32, 32, 256, 128, 1, 0, 0},
		{"", 100, 50, 20, 10, 1, 0, 0},
		{"center", 100, 50, 20, 10, 1, 40, 20},
		{"center center", 100, 50, 20, 10, 1, 40, 20},
		{"right bottom", 100, 50, 20, 10, 1, 80, 40},
		{"top left", 100, 50, 20, 10, 1, 0, 0},
		{"top", 100, 50, 20, 10, 1, 40, 0},
		{"50% 25%", 100, 50, 20, 10, 1, 40, 10},
		{"10px center", 100, 50, 20, 10, 1, 10, 20},
	} {
		x, y := bgPosition(c.pos, c.w, c.h, c.iw, c.ih, c.dp)
		if x != c.x || y != c.y {
			t.Errorf("%q in %vx%v (image %vx%v, dp %v): %v,%v want %v,%v", c.pos, c.w, c.h, c.iw, c.ih, c.dp, x, y, c.x, c.y)
		}
	}
}

// Plugin component text (Slack's DOM in slackc) draws a 😱 as Slack's
// emoji image: no .notdef, no system-font glyph (theme.StartTofuScan).
func TestEmojiTofuScan(t *testing.T) {
	stop := theme.StartTofuScan()
	v, _ := layoutJS(t, `{"t":"div","k":1,"p":{"id":"p"},"c":[{"t":"#","v":"plugin label 😱 with 🦜 emoji, unique 7f3a"}]}`, 400, 400)
	st := stop()
	if st.Glyphs == 0 {
		t.Fatal("no glyphs shaped")
	}
	if st.Notdef > 0 || st.Fallback > 0 {
		t.Errorf("%d .notdef and %d system-font glyphs", st.Notdef, st.Fallback)
	}
	var urls []string
	var walk func(list []*box)
	walk = func(list []*box) {
		for _, b := range list {
			if b.tc != nil {
				for _, tk := range b.tc.toks {
					if tk.kind == iEmoji {
						urls = append(urls, tk.url)
					}
				}
			}
			walk(b.kids)
		}
	}
	walk(v.top)
	joined := strings.Join(urls, " ")
	if !strings.Contains(joined, "1f631") || !strings.Contains(joined, "1f99c") {
		t.Errorf("emoji images %q, want 1f631 and 1f99c", urls)
	}
}

func waitWebFonts(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		webFontsFrame()
		if !web.building && ok() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("web fonts never settled")
		}
		time.Sleep(time.Millisecond)
	}
}

func testWebFontFromDataURI(t *testing.T) {
	old := env()
	th := theme.New(false)
	Init(Env{Theme: th})
	defer Init(old)
	defer RemoveStyle("font-test")

	uri := "data:font/ttf;base64," + base64.StdEncoding.EncodeToString(goregular.TTF)
	face := `@font-face{font-family:'Synthetic';src:url(` + uri + `) format('truetype')}`
	const list = "Synthetic, sans-serif"

	SetStyle("font-test", face)
	waitWebFonts(t, func() bool { return web.sh != nil })
	if th.Shaper != web.sh {
		t.Fatal("the theme doesn't draw with the web font shaper")
	}
	if tf := webTypeface(list, theme.Typeface); !strings.HasPrefix(string(tf), "Clack Web ") {
		t.Fatalf("typeface = %q", tf)
	}
	if tf := webTypeface("Lato, Synthetic", theme.Typeface); tf != theme.Typeface {
		t.Errorf("Lato first: typeface = %q", tf)
	}
	// the web face measures differently from Lato
	width := func(family string) float32 {
		st := css.Style{FontSize: 20, FontWeight: 400, FontFamily: family}
		return word(faceKey{sh: shaper(), f: fontFor(&st), size: 20 << 6}, "Waffle illumination").adv
	}
	if w, l := width(list), width("Lato"); w == l {
		t.Errorf("web font width %v equals Lato's", w)
	}

	// a body rule makes it the UI font too
	was := web.sh
	SetStyle("font-test", face+` body{font-family:`+list+`}`)
	waitWebFonts(t, func() bool { return web.sh != was && web.plan.root == "synthetic" })

	// without the sheet the plain shaper comes back
	RemoveStyle("font-test")
	waitWebFonts(t, func() bool { return web.sh == nil && web.applied == "" })
	if tf := webTypeface(list, theme.Typeface); tf != theme.Typeface {
		t.Errorf("after removal: typeface = %q", tf)
	}
}

func testWebFontFetchAndImport(t *testing.T) {
	oldFetch, oldDir := webFetch, webCacheDir
	dir := t.TempDir()
	calls := 0
	webCacheDir = func() string { return dir }
	webFetch = func(_ context.Context, u string, _ int) ([]byte, error) {
		calls++
		if u == "https://fonts.example/css/a.css" {
			return []byte(`@font-face{font-family:A;src:url(a.ttf)}`), nil
		}
		return goregular.TTF, nil
	}
	defer func() { webFetch, webCacheDir = oldFetch, oldDir }()

	_, faces, err := readWeb("https://fonts.example/css/a.css", true)
	if err != nil || len(faces) != 1 || faces[0].Sources[0].URL != "https://fonts.example/css/a.ttf" {
		t.Fatalf("faces = %+v, %v", faces, err)
	}
	for range 2 {
		if data, _, err := readWeb(faces[0].Sources[0].URL, false); err != nil || len(data) != len(goregular.TTF) {
			t.Fatalf("font: %d bytes, %v", len(data), err)
		}
	}
	if calls != 2 {
		t.Errorf("fetches = %d, want the second read from disk", calls)
	}
	pruneWebCache(dir, 0)
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("%d files left after pruning", len(left))
	}
}

func testWebFontRefusals(t *testing.T) {
	for _, u := range []string{"http://example.com/f.ttf", "https://127.0.0.1:1/f.ttf", "https://[::1]:1/f.ttf", "https://169.254.169.254/f.ttf"} {
		if _, err := webFetch(context.Background(), u, 100); err == nil {
			t.Errorf("%s: fetched", u)
		}
	}
	for _, u := range []string{"file:///etc/passwd", "f.ttf", "http://example.com/f"} {
		if fontURL(u) {
			t.Errorf("fontURL(%q)", u)
		}
	}
	if _, _, err := readWeb("data:font/ttf;base64,bm90IGEgZm9udA==", false); err == nil {
		t.Error("junk parsed as a font")
	}
	if _, err := dataURL(";base64,AAAAAAAA", 2); err == nil {
		t.Error("oversized data: URL accepted")
	}
}
