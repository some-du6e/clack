package richview

import (
	"image"
	"strings"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	rt "github.com/some-du6e/clack/internal/richtext"
)

// The email pane's body is EmailIframe's box: the details view reserves
// it at the plain text's height class whatever the HTML holds, and the
// body view lays the email out whole, to scroll inside it.
func TestEmailDetailsBodyBox(t *testing.T) {
	html := strings.Repeat(`<p>A synthetic line with a <a href="https://example.test/x">link</a>.</p>`, 60)
	for _, c := range []struct {
		plain string
		h     int
	}{{"short", 150}, {strings.Repeat("x", 300), 300}, {strings.Repeat("x", 900), 400}} {
		f := &rt.File{ID: "F0MAILBOX01", Title: "A synthetic email", Type: "email", Mode: "email",
			Email: &rt.Email{PlainText: c.plain, HTML: html}}
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(500, 900))}
		v := New(doc(fileBlock(f)), Options{EmailDetails: true, CompactFiles: true})
		v.Layout(gtx, newTestStyle(), nil)
		r := v.EmailBodyRect()
		if r.Dy() != c.h || r.Min.X != 8 || r.Max.X != 500 {
			t.Errorf("plain text of %d: the body's box %v, want %d tall from x 8 to the edge", len(c.plain), r, c.h)
		}
		if plainHas(v, "A synthetic line") {
			t.Error("the details view draws the body itself")
		}
		body := New(rt.Doc{Blocks: rt.EmailBlocksOf(html)}, Options{EmailBody: true})
		d := body.Layout(gtx, newTestStyle(), nil)
		if d.Size.Y <= c.h || len(body.LinkRects()) != 60 {
			t.Errorf("the body view is %dpx with %d links, want the whole email", d.Size.Y, len(body.LinkRects()))
		}
	}
}
