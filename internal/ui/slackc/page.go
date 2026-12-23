package slackc

import (
	"image/color"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"

	"gioui.org/layout"

	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
)

// A Page is an untrusted HTML document (an email) drawn by the layout
// engine in place of a browser's sandboxed iframe. It is cut off from the
// app: its sheets live in an engine of their own (they never reach Clack's
// widgets, and plugin CSS never reaches it), it inherits nothing from the
// element stack, plugins hear none of its events, its images load without
// the session's credentials, and position:fixed can't leave it.
type Page struct {
	v     *View
	nodes []*Node
	body  int64 // the <body> node's K
}

// pageEnv is what makes a View a Page's.
type pageEnv struct {
	styles *css.Engine
	open   func(url string)
	// stateful: its sheet has rules a hover or focus can change
	stateful bool
	width    int // the width the media queries were last answered for, px
}

// pageFg and pageLink are a light page's text and link colours.
var (
	pageFg   = color.NRGBA{R: 0x1d, G: 0x1c, B: 0x1d, A: 0xff}
	pageBg   = color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	pageRoot atomic.Uint64
)

// pageUA is the part of a browser's stylesheet that uaDefaults doesn't
// apply, or that would otherwise take the app theme's colours.
const pageUA = `
body { display: block; position: relative; margin: 8px; font-size: 16px; color: #1d1c1d; overflow-x: auto }
a { color: #1264a3; text-decoration: underline }
table { box-sizing: border-box }
th { text-align: center }
colgroup { display: none }
hr { border: 0; border-top: 1px solid #cccccc; margin: 8px 0 }
`

// NewPage parses src. open is a click on one of its http(s) or mailto
// links. nil when there is nothing to draw, or the document is past the
// caps (pageMaxNodes): the caller falls back to plainer rendering.
func NewPage(src string, open func(url string)) *Page {
	d, ok := parsePage(src)
	if !ok {
		return nil
	}
	p := &Page{nodes: d.nodes, body: d.body}
	// the root id only keys caches: far from any plugin root's
	p.v = NewView(1<<62 + pageRoot.Add(1))
	e := css.NewEngine()
	e.Set("page:ua", pageUA+d.ua)
	e.Set("page:doc", d.sheet)
	stateful := strings.Contains(d.sheet, ":hover") || strings.Contains(d.sheet, ":focus") || strings.Contains(d.sheet, ":active")
	p.v.page = &pageEnv{styles: e, open: open, stateful: stateful}
	return p
}

// Layout draws the page at the constraints' width and its own height.
func (p *Page) Layout(gtx layout.Context) layout.Dimensions {
	return p.v.Layout(gtx, p.nodes, "", nil, nil)
}

// Background is the canvas colour: the body's, over white.
func (p *Page) Background() color.NRGBA {
	if b := p.v.byK[p.body]; b != nil && b.st.Background.Color.A == 0xff {
		return b.st.Background.Color
	}
	return pageBg
}

// Links is the hrefs of the links the page draws, in document order.
func (p *Page) Links() []string {
	var out []string
	p.walk(func(b *box) {
		if b.n != nil && b.n.T == "a" {
			if u, ok := b.n.AttrString("href"); ok {
				out = append(out, u)
			}
		}
	})
	return out
}

// PlainLen is how much text the page draws, in bytes, spaces aside.
func (p *Page) PlainLen() int {
	n := 0
	p.walk(func(b *box) {
		if b.kind == kText {
			for _, f := range strings.Fields(b.text) {
				n += len(f)
			}
		}
	})
	return n
}

// walk visits the boxes that aren't display:none.
func (p *Page) walk(f func(*box)) {
	var walk func(bs []*box)
	walk = func(bs []*box) {
		for _, b := range bs {
			if b.kind != kText && b.st.Display == css.DisplayNone {
				continue
			}
			f(b)
			walk(b.kids)
		}
	}
	walk(p.v.top)
}

// Close releases the page's state.
func (p *Page) Close() { p.v.Close() }

func (v *View) engine() *css.Engine {
	if v.page != nil {
		return v.page.styles
	}
	return Styles
}

func (v *View) cssEnv() css.Env {
	if v.page == nil {
		return cssEnv()
	}
	dp := v.dp
	if dp == 0 {
		dp = 1
	}
	// a light document as wide as the box it is in, as an iframe is
	return css.Env{Width: float32(v.page.width) / dp, Height: v.vh / dp, RootFont: 16, Fg: pageFg}
}

// dispatching reports that the view's events go to JS.
func (v *View) dispatching() bool { return v.page == nil && dispatching() }

// imageURL is the URL an image of the view loads under, "" for none.
func (v *View) imageURL(src string) string {
	if v.page == nil {
		return imgcache.PageURL(src) // a plugin's: a data: URL decodes from itself, as in Chromium
	}
	return pageImageURL(src)
}

// pageImageURL keeps an untrusted page's images from spending the session:
// the image cache sends the cookie to slack.com hosts, so of those only
// the email's own files load directly. Everything else goes without
// credentials, third-party hosts through Slack's image proxy.
func pageImageURL(src string) string {
	src = strings.TrimSpace(src)
	lu := strings.ToLower(src)
	switch {
	case strings.HasPrefix(lu, "data:image/"):
		return imgcache.PageURL(src)
	case strings.HasPrefix(src, "//"):
		src = "https:" + src
	case !strings.HasPrefix(lu, "http://") && !strings.HasPrefix(lu, "https://"):
		return "" // cid:, relative, anything else
	}
	if imgcache.CheckPublicURL(src) != nil {
		return ""
	}
	if slack.CookieURL(src) {
		if u, err := url.Parse(src); err == nil && slack.FileURL(u) {
			return src
		}
		return ""
	}
	return slack.ProxyImage(src)
}

// pageStyle limits what a page's CSS can do.
func (v *View) pageStyle(st *css.Style) {
	if v.page == nil {
		return
	}
	switch st.Position {
	case css.PosFixed:
		st.Position = css.PosAbsolute // never over the app
	case css.PosSticky:
		st.Position = css.PosRelative
		st.Top, st.Right, st.Bottom, st.Left = css.Auto, css.Auto, css.Auto, css.Auto
	}
}

// pageAutoHeight reports a page image whose percentage height is auto, as
// in a browser: no ancestor gives it a height to be a percentage of. A
// table cell stretched to its row does not (it would blow the image up).
func (v *View) pageAutoHeight(b *box) bool {
	if v.page == nil || b.repl != rImg || b.st.Height.Kind != css.LenFixed || b.st.Height.Pct == 0 {
		return false
	}
	for p := b.parent; p != nil; p = p.parent {
		if p.st.Display == css.DisplayInline {
			continue // not a containing block
		}
		if p.st.Height.Kind != css.LenFixed {
			return true
		}
		if p.st.Height.Pct == 0 {
			return false
		}
	}
	return true
}

// withHints adds a node's presentational attributes (bgcolor, width, …)
// where no rule set the property.
func withHints(c *css.Cascaded, hints css.Decls) {
	if len(hints) == 0 {
		return
	}
	c.Decls = slices.Clip(c.Decls)
	for _, d := range hints {
		if !c.Has(d.Prop) {
			c.Decls = append(c.Decls, d)
		}
	}
}
