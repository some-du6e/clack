package slackc

import (
	"math"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
)

func TestPageRendering(t *testing.T) {
	t.Run("PageEmailSizing", testPageEmailSizing)
	t.Run("PageLinkWhitespace", testPageLinkWhitespace)
	t.Run("PageImagePercentHeight", testPageImagePercentHeight)
	t.Run("PageStyles", testPageStyles)
	t.Run("PageStrips", testPageStrips)
	t.Run("PageTable", testPageTable)
	t.Run("PageTableAuto", testPageTableAuto)
	t.Run("PageNestedTables", testPageNestedTables)
	t.Run("PageImages", testPageImages)
	t.Run("PageLinkClick", testPageLinkClick)
	t.Run("PageNothingToDraw", testPageNothingToDraw)
	t.Run("PageDisplayTableText", testPageDisplayTableText)
	t.Run("PageCenterTable", testPageCenterTable)
	t.Run("PageLinkClickInTable", testPageLinkClickInTable)
}

// Slack's email page: its own sheet sizes the text (15px), not a browser's
// 16px, and links aren't underlined.
func testPageEmailSizing(t *testing.T) {
	p := drawPage(t, `<html><head><style>body{font-size:15px;line-height:1.46668} a{text-decoration:none}</style></head>
<body style="margin: 0; padding: 12px;"><p id="t">Acme News <a id="a" href="https://example.com">read</a></p></body></html>`, 600, nil)
	if got := find(p, "t").st.FontSize; got != 15 {
		t.Errorf("text %vpx, want 15", got)
	}
	if find(p, "a").st.TextDecoration.Lines() != 0 {
		t.Error("the page's text-decoration:none lost to the UA underline")
	}
	if x, _ := absPos(find(p, "t")); x != 12 {
		t.Errorf("text at x=%v, want the page's 12px padding", x)
	}
}

// Spaces between links and the text around them stay; none are invented.
func testPageLinkWhitespace(t *testing.T) {
	p := drawPage(t, `<body style="margin:0"><table><tr><td id="spaced"><a href="https://example.com/1">One</a> | <a href="https://example.com/2">Two</a></td></tr>
<tr><td id="tight"><a href="https://example.com/1">One</a>|<a href="https://example.com/2">Two</a></td></tr></table></body>`, 600, nil)
	width := func(id string) float32 {
		f := find(p, id).runs[0].f
		return f.w
	}
	if s, n := width("spaced"), width("tight"); s <= n+4 {
		t.Errorf("spaced row %v wide, tight row %v: the spaces around | were dropped", s, n)
	}
}

// An image's percentage height in a cell of auto height is auto: the row
// doesn't stretch it past its own shape.
func testPageImagePercentHeight(t *testing.T) {
	p := drawPage(t, `<body style="margin:0"><table><tr><td style="line-height:80px">Acme
<a href="https://example.com"><img id="i" width="200" height="40" style="height:100%;vertical-align:middle" alt=""></a></td></tr></table></body>`, 600, nil)
	i := find(p, "i")
	if math.Abs(float64(i.w-200)) > 0.5 || math.Abs(float64(i.h-40)) > 0.5 {
		t.Errorf("image %vx%v, want its 200x40", i.w, i.h)
	}
}

// drawPage lays src out w px wide, a few frames so images and styles settle.
func drawPage(t *testing.T, src string, w int, open func(string)) *Page {
	t.Helper()
	p := NewPage(src, open)
	if p == nil {
		t.Fatal("no page")
	}
	t.Cleanup(p.Close)
	p.Layout(testGtx(w, 600))
	return p
}

// find is the first box whose element has id.
func find(p *Page, id string) *box {
	var walk func(bs []*box) *box
	walk = func(bs []*box) *box {
		for _, b := range bs {
			if b.n != nil && b.n.ID == id {
				return b
			}
			if r := walk(b.kids); r != nil {
				return r
			}
		}
		return nil
	}
	return walk(p.v.top)
}

// absPos is b's border box from the page's corner.
func absPos(b *box) (x, y float32) {
	for ; b != nil; b = b.lp {
		x, y = x+b.x, y+b.y
	}
	return x, y
}

func pageText(p *Page) string {
	var s strings.Builder
	var walk func(ns []*Node)
	walk = func(ns []*Node) {
		for _, n := range ns {
			s.WriteString(n.V)
			walk(n.C)
		}
	}
	walk(p.nodes)
	return s.String()
}

func testPageStyles(t *testing.T) {
	app := Styles.Version()
	p := drawPage(t, `<html><head><style>.lead{color:#ff0000} @media (max-width:500px){.lead{color:#00ff00}}</style></head>
<body bgcolor="#eeeeee"><p class="lead" id="a">styled</p><p class="lead" id="b" style="color:#0000ff;font-size:20px">inline</p>
<div id="f" style="position:fixed;top:0">fixed</div><p id="plain">plain</p></body></html>`, 600, nil)
	a, b := find(p, "a"), find(p, "b")
	if c := a.st.Color; c.R != 0xff || c.G != 0 {
		t.Errorf("the <style> rule: colour %v", c)
	}
	if c := b.st.Color; c.B != 0xff || b.st.FontSize != 20 {
		t.Errorf("the inline style: colour %v, size %v", c, b.st.FontSize)
	}
	if c := find(p, "plain").st.Color; c != pageFg {
		t.Errorf("unstyled text is %v, want the light page's", c)
	}
	if bg := p.Background(); bg.R != 0xee {
		t.Errorf("background %v, want body's bgcolor", bg)
	}
	if st := find(p, "f").st; st.Position == css.PosFixed {
		t.Error("position:fixed survived: it would draw over the app")
	}
	// the media query follows the box's width
	p.Layout(testGtx(400, 600))
	if c := find(p, "a").st.Color; c.G != 0xff {
		t.Errorf("at 400px: colour %v, want the @media rule's", c)
	}
	// the email's rules stay out of the app's engine
	if Styles.Version() != app {
		t.Error("a page's sheet reached the app's styles")
	}
}

func testPageStrips(t *testing.T) {
	p := drawPage(t, `<html><head><title>T</title><script>var bad=1</script></head><body>
<script>alert(1)</script><iframe src="https://example.com">framed</iframe><object>obj</object><embed src="x">
<form action="https://example.com"><input value="typed"><button onclick="x()">press</button></form>
<a id="js" href="javascript:alert(1)">js</a><p onclick="alert(1)">kept</p></body></html>`, 600, nil)
	got := pageText(p)
	for _, bad := range []string{"alert", "bad=1", "framed", "obj"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q survived: %q", bad, got)
		}
	}
	if !strings.Contains(got, "press") || !strings.Contains(got, "kept") {
		t.Errorf("text lost: %q", got)
	}
	if a := find(p, "js"); a.n.T != "span" || a.n.P["href"] != nil {
		t.Errorf("a javascript: link stayed a link: %v", a.n.T)
	}
}

func testPageTable(t *testing.T) {
	p := drawPage(t, `<body style="margin:0"><table id="t" width="600" align="center" cellpadding="10" cellspacing="0">
<tr><td id="logo" width="100" valign="top">a</td><td id="rest" bgcolor="ff0000">b<br>b<br>b</td></tr>
<tr><td id="wide" colspan="2" align="center">footer</td></tr></table></body>`, 800, nil)
	tb, logo, rest, wide := find(p, "t"), find(p, "logo"), find(p, "rest"), find(p, "wide")
	if x, _ := absPos(tb); tb.w != 600 || x != 100 {
		t.Errorf("table at x=%v, %v wide; want 600 centred in 800", x, tb.w)
	}
	lx, ly := absPos(logo)
	rx, ry := absPos(rest)
	if ly != ry || rx != lx+logo.w {
		t.Errorf("cells not side by side: (%v,%v) %v wide, then (%v,%v)", lx, ly, logo.w, rx, ry)
	}
	if logo.w < 99 || logo.w > 121 || math.Abs(float64(logo.w+rest.w-600)) > 0.5 {
		t.Errorf("widths %v + %v, want about 100 of 600", logo.w, rest.w)
	}
	if logo.h != rest.h {
		t.Errorf("a row's cells differ in height: %v, %v", logo.h, rest.h)
	}
	if _, wy := absPos(wide); math.Abs(float64(wide.w-600)) > 0.5 || wy < ry+rest.h {
		t.Errorf("colspan cell %v wide at y=%v, want 600 under the first row", wide.w, wy)
	}
	if rest.st.Background.Color.R != 0xff {
		t.Error("bgcolor ignored")
	}
}

// A data table takes its content's width, and a narrow box squeezes a
// layout table rather than overflowing it.
func testPageTableAuto(t *testing.T) {
	src := `<body style="margin:0"><table id="t"><tr><td id="a">Builds</td><td id="b">42</td></tr></table>
<table id="n" width="100%"><tr><td>` + strings.Repeat("several words of text ", 20) + `</td></tr></table></body>`
	p := drawPage(t, src, 300, nil)
	if tb := find(p, "t"); tb.w >= 200 || tb.w <= 20 {
		t.Errorf("auto table %v wide, want its content's", tb.w)
	}
	if n := find(p, "n"); n.w != 300 || n.h < 40 {
		t.Errorf("full-width table %vx%v, want 300 wide and wrapped", n.w, n.h)
	}
}

func testPageNestedTables(t *testing.T) {
	const depth = 24
	src := strings.Repeat(`<table width="100%"><tr><td>x</td><td>`, depth) + "deep" + strings.Repeat(`</td></tr></table>`, depth)
	t0 := time.Now()
	drawPage(t, src, 600, nil)
	d := time.Since(t0)
	t.Logf("%d nested tables laid out in %v", depth, d)
	if d > 3*time.Second {
		t.Errorf("%d nested tables took %v: layout grows exponentially", depth, d)
	}
}

func testPageImages(t *testing.T) {
	for src, want := range map[string]string{
		"cid:logo":                             "",
		"/relative.png":                        "",
		"file:///etc/passwd":                   "",
		"http://127.0.0.1/x.png":               "",
		"https://slack.com/api/auth.signout":   "",
		"https://files.slack.com/ssb/redirect": "",
	} {
		if got := pageImageURL(src); got != want {
			t.Errorf("pageImageURL(%q) = %q, want %q", src, got, want)
		}
	}
	if got := pageImageURL("https://tracker.example/p.gif"); !strings.HasPrefix(got, "https://slack-imgs.com/") {
		t.Errorf("a third-party image loads from %q, want Slack's proxy", got)
	}
	p := drawPage(t, `<body><img id="i" src="cid:x" width="40" height="30" alt="logo"></body>`, 600, nil)
	if i := find(p, "i"); i.w != 40 || i.h != 30 {
		t.Errorf("image box %vx%v, want its attributes'", i.w, i.h)
	}
}

func testPageLinkClick(t *testing.T) {
	var opened []string
	p := NewPage(`<body style="margin:0"><a id="l" href="https://example.com/n" style="display:block;height:40px">read</a></body>`,
		func(u string) { opened = append(opened, u) })
	if p == nil {
		t.Fatal("no page")
	}
	defer p.Close()
	var r input.Router
	frame := func() {
		gtx := testGtx(300, 200)
		gtx.Source = r.Source()
		p.Layout(gtx)
		r.Frame(gtx.Ops)
	}
	for range 3 {
		frame()
	}
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(10, 10)},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(10, 10)},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(10, 10)})
	for range 3 {
		frame()
	}
	if len(opened) != 1 || opened[0] != "https://example.com/n" {
		a := p.v.byK[p.v.pressK]
		t.Errorf("opened %q; hits %d, pressed %v, hover %d", opened, len(p.v.main.hits), a, len(p.v.hover))
	}
}

func testPageNothingToDraw(t *testing.T) {
	for _, src := range []string{"", "<frameset></frameset>", strings.Repeat("x", pageMaxHTML+1), strings.Repeat("<b></b>", pageMaxNodes+1)} {
		if p := NewPage(src, nil); p != nil {
			t.Errorf("a page for %d bytes of nothing drawable", len(src))
		}
	}
}

// display:table on a plain element (a button's wrapper) keeps its text.
func testPageDisplayTableText(t *testing.T) {
	p := drawPage(t, `<body><div id="d" style="display:table">Confirm your address</div></body>`, 400, nil)
	if d := find(p, "d"); d.h < 10 {
		t.Errorf("the text is gone: the box is %v tall", d.h)
	}
}

// <center> centres a table, not the text in it; CSS text-align inherits.
func testPageCenterTable(t *testing.T) {
	p := drawPage(t, `<body><center><table><tr><td id="a">x</td></tr></table></center>
<div style="text-align:center"><table><tr><td id="b">y</td></tr></table></div></body>`, 400, nil)
	if got := find(p, "a").st.TextAlign; got == css.TextCenter {
		t.Error("text in a <center>ed table is centred")
	}
	if got := find(p, "b").st.TextAlign; got != css.TextCenter {
		t.Errorf("CSS text-align didn't inherit into the table: %v", got)
	}
}

// A link clicks wherever it is drawn: inline in text, or a newsletter's
// inline-block button in a centred table's cell.
func testPageLinkClickInTable(t *testing.T) {
	var opened []string
	p := NewPage(`<html><head><style>body{margin:0}.btn{display:inline-block;padding:12px 24px;background:#1a73e8;color:#fff}</style></head><body>
<center><table width="100%"><tr><td><p><a id="in" href="https://example.com/in">inline link</a></p>
<p><a id="btn" class="btn" href="https://example.com/btn">Read the story</a></p></td></tr></table></center></body></html>`,
		func(u string) { opened = append(opened, u) })
	if p == nil {
		t.Fatal("no page")
	}
	defer p.Close()
	var r input.Router
	frame := func() {
		gtx := testGtx(400, 400)
		gtx.Source = r.Source()
		p.Layout(gtx)
		r.Frame(gtx.Ops)
	}
	for range 3 {
		frame()
	}
	at := time.Second
	for _, id := range []string{"in", "btn"} {
		b := find(p, id)
		var hit f32.Point
		for _, h := range p.v.main.hits {
			if h.b == b {
				hit = f32.Pt((h.r.x0+h.r.x1)/2, (h.r.y0+h.r.y1)/2)
			}
		}
		if hit == (f32.Point{}) {
			t.Errorf("%s: the link has no hit area", id)
			continue
		}
		at += time.Second
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: hit, Time: at},
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: hit, Time: at},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: hit, Time: at})
		for range 3 {
			frame()
		}
	}
	if len(opened) != 2 {
		t.Errorf("opened %q, want both links", opened)
	}
}
