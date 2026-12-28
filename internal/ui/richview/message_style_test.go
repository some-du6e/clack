package richview

import (
	"encoding/json"
	"image"
	"image/color"
	"testing"

	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

// code{border:1px solid otl-ter;background-color:base-sec;padding:2px 3px
// 1px}: in the dark theme the chip has the pane's colour inside a 1px grey
// line, in the light theme #f8f8f8, and the fill is opaque, so a tinted row
// doesn't show through it.
func TestInlineCodeChipColors(t *testing.T) {
	for _, c := range []struct {
		name         string
		p            Palette
		bg, border   color.NRGBA
		footer, text color.NRGBA
	}{
		{"light", LightPalette(), rgb(248, 248, 248), rgb(228, 228, 228), rgb(94, 93, 96), rgb(192, 19, 67)},
		{"dark", DarkPalette(), rgb(26, 29, 33), rgb(55, 58, 62), rgb(154, 155, 158), rgb(232, 145, 45)},
	} {
		if c.p.CodeBg != c.bg || c.p.CodeBorder != c.border || c.p.CodeText != c.text || c.p.raw.CodeBg != (color.NRGBA{}) {
			t.Errorf("%s: code %v border %v text %v see-through %v, want %v, %v, %v and an opaque fill",
				c.name, c.p.CodeBg, c.p.CodeBorder, c.p.CodeText, c.p.raw.CodeBg, c.bg, c.border, c.text)
		}
		if c.p.CardFooter != c.footer {
			t.Errorf("%s: footer %v, want content-ter %v", c.name, c.p.CardFooter, c.footer)
		}
	}
}

// The chip's padding and 1px border both take room: the box starts 4px
// before its text and ends 4px after it, and the words around it keep
// their spaces outside the box.
func TestInlineCodeChipBox(t *testing.T) {
	st := newTestStyle()
	v := layoutAt(st, doc(para(txt("run "), rt.Span{Kind: rt.Text, Text: "abc123", Style: rt.Code}, txt(" now"))), Options{}, 400)
	bs := boxesOf(&v.d, bBorder)
	if len(bs) != 1 {
		t.Fatalf("%d bordered boxes, want the code chip", len(bs))
	}
	r, f := bs[0].r, findFrag(t, &v.d, "abc123")
	if left, right := f.x-float32(r.Min.X), float32(r.Max.X)-(f.x+f.w); left < 3.4 || left > 4.6 || right < 3.4 || right > 4.6 {
		t.Errorf("chip %v around text at %.1f+%.1f: %.1fpx before and %.1fpx after, want 4", r, f.x, f.w, left, right)
	}
}

// A link inside inline code takes the code's colour (.c-mrkdwn__code a
// {color:inherit}) and, with "Underline links to websites", is underlined
// in it.
func TestLinkInInlineCodeUnderline(t *testing.T) {
	old := uipref.Get()
	t.Cleanup(func() { uipref.Set(*old) })
	p := *old
	p.UnderlineLinks = true
	uipref.Set(p)

	for _, pal := range []Palette{LightPalette(), DarkPalette()} {
		st := NewStyle(themeShaper(), noImages{}, pal)
		d := doc(para(txt("see "), rt.Span{Kind: rt.Link, Text: "abc123def", URL: "https://example.invalid/c", Style: rt.Code}))
		const w, h = 300, 30
		v := layoutAt(st, d, Options{}, w)
		f := findFrag(t, &v.d, "abc123def")
		if f.col != pal.CodeText {
			t.Errorf("dark=%v: the code link is %v, want the code colour %v", pal.Dark, f.col, pal.CodeText)
		}
		ops := new(op.Ops)
		paint.FillShape(ops, pal.Panel, clip.Rect{Max: image.Pt(w, h)}.Op())
		v.draw(testGtx(ops, w), st)
		img := pixeltest.Render(t, w, h, ops)
		y := f.y + max(1, f.size/8)
		line := image.Rect(int(f.x)+1, y, int(f.x+f.w)-1, y+max(1, f.size/14))
		if n := pixeltest.Count(img, line, pal.CodeText, 40); n < line.Dx()*line.Dy()*3/4 {
			t.Errorf("dark=%v: %d of %d pixels under the code link are its underline", pal.Dark, n, line.Dx()*line.Dy())
		}
	}
}

// .c-message_attachment__footer is content-ter, and its links
// color:inherit: a footer's link is the footer's muted grey, not the link
// blue, underlined with "Underline links to websites".
func TestAttachmentFooterLinkIsMuted(t *testing.T) {
	old := uipref.Get()
	t.Cleanup(func() { uipref.Set(*old) })
	p := *old
	p.UnderlineLinks = true
	uipref.Set(p)

	for _, pal := range []Palette{LightPalette(), DarkPalette()} {
		st := NewStyle(sharedShaper(), noImages{}, pal)
		st.Face, st.Mono = "Go", "Go Mono"
		m := slack.Message{Type: "message", TS: "1762700000.000200", User: "U0", Text: "hi",
			Attachments: []slack.Attachment{{ID: 1, Fallback: "a note", Text: "body",
				Footer: "<https://example.invalid/r|footerlink> footertext", TS: json.RawMessage(`1762700000`)}}}
		v := layoutAt(st, rt.FromMessage(codeRes{}, &m), Options{}, 500)
		link, text := findFrag(t, &v.d, "footerlink"), findFrag(t, &v.d, "footertext")
		if link.col != pal.CardFooter || text.col != pal.CardFooter {
			t.Errorf("dark=%v: footer link %v and text %v, want content-ter %v", pal.Dark, link.col, text.col, pal.CardFooter)
		}
		if link.target < 0 || !v.d.targets[link.target].website {
			t.Errorf("dark=%v: the footer link isn't a website link, so it can't be underlined", pal.Dark)
		}
	}
}
