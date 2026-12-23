package slackc

import (
	"math"
	"testing"
)

// Slack's email page: its own sheet sizes the text (15px), not a browser's
// 16px, and links aren't underlined.
func TestPageEmailSizing(t *testing.T) {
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
func TestPageLinkWhitespace(t *testing.T) {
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
func TestPageImagePercentHeight(t *testing.T) {
	p := drawPage(t, `<body style="margin:0"><table><tr><td style="line-height:80px">Acme
<a href="https://example.com"><img id="i" width="200" height="40" style="height:100%;vertical-align:middle" alt=""></a></td></tr></table></body>`, 600, nil)
	i := find(p, "i")
	if math.Abs(float64(i.w-200)) > 0.5 || math.Abs(float64(i.h-40)) > 0.5 {
		t.Errorf("image %vx%v, want its 200x40", i.w, i.h)
	}
}
