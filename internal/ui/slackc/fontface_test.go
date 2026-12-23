package slackc

import (
	"context"
	"encoding/base64"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/font/gofont/goregular"

	"github.com/some-du6e/clack/internal/ui/slackc/css"
	"github.com/some-du6e/clack/internal/ui/theme"
)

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

func TestWebFontFromDataURI(t *testing.T) {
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

func TestWebFontFetchAndImport(t *testing.T) {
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

func TestWebFontRefusals(t *testing.T) {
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
