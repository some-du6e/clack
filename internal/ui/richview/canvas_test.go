package richview

import (
	"fmt"
	"image"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

// A canvas shared as a message's file (canvasfile.go), synthetic: the
// title line names its owner ("Owner | Canvas"), the card draws the
// lagoon tile, the title with its emoji and "Canvas", and the preview
// under a rule, cut at 240px, taking no clicks of its own (a click on it
// opens the canvas, as on the rest of the card).
func canvasFileDoc(n int) rt.Doc {
	pv := []rt.Block{{Kind: rt.Header, Spans: []rt.Span{txt("Getting started")}}}
	for i := 0; i < n; i++ {
		pv = append(pv, para(txt(fmt.Sprintf("Line %d of the preview.", i+1)), rt.Span{Kind: rt.Link, Text: "a link", URL: "https://example.test/x"}))
	}
	f := &rt.File{ID: "F0CANVFILE9", Name: "FAQ", Title: ":smile: FAQ", Type: "quip", Mode: "quip", PrettyType: "Canvas",
		TitleSpans:    []rt.Span{{Kind: rt.Emoji, ID: "smile", Text: "😄", URL: "https://e.test/smile.png"}, txt(" FAQ")},
		CanvasPreview: pv, Uploader: "Owner", UploaderID: "U0OWNER01"}
	return doc(rt.Block{Kind: rt.FileBlock, File: f})
}

func TestCanvasFileCard(t *testing.T) {
	h := &recHandler{}
	hs := newHarness(canvasFileDoc(30), h)
	hs.w = 700
	hs.frame()
	d := &hs.v.d
	for _, s := range []string{"Owner", "|", "Canvas", "FAQ", "Getting", "Line"} {
		findFrag(t, d, s)
	}
	// the tile: 36px, radius 8, lagoon-40 on light
	top := -1
	for _, b := range d.boxes {
		if b.kind == bFill && b.r.Dx() == 36 && b.r.Dy() == 36 && b.radius == 8 && b.fill == rgb(28, 182, 235) {
			top = b.r.Min.Y - 12 // the card's top: 12px padding
		}
	}
	if top < 26 {
		t.Fatalf("no lagoon canvas tile under the 26px title line (card top %d)", top)
	}
	// nothing under the cut: header 12+36+12, the rule, 12px, 240px
	cut := top + 60 + 1 + 12 + 240
	for _, f := range d.frags {
		if f.top >= cut {
			t.Fatalf("a frag at %d, under the preview's 240px cut (%d)", f.top, cut)
		}
	}
	if hs.v.d.size.Y > cut+40 {
		t.Errorf("the card is %dpx tall, want it to end at the cut (%d)", hs.v.d.size.Y, cut)
	}
	// the preview's link isn't clickable: the click opens the canvas
	ln := findFrag(t, d, "Getting")
	p := center(ln)
	hs.send(press(p, 0), release(p, 20*time.Millisecond))
	if len(h.urls) != 0 || len(h.files) != 1 || h.files[0].ID != "F0CANVFILE9" {
		t.Errorf("a click on the preview: urls %q files %d, want the canvas opened", h.urls, len(h.files))
	}
	// the owner's name opens their profile
	o := center(findFrag(t, d, "Owner"))
	hs.send(press(o, time.Second), release(o, time.Second+20*time.Millisecond))
	if len(h.users) != 1 || h.users[0] != "U0OWNER01" {
		t.Errorf("the owner's name opened %q", h.users)
	}

	// a short canvas: the card ends under its last block
	short := layoutAt(newTestStyle(), canvasFileDoc(1), Options{}, 700)
	if short.d.size.Y >= cut {
		t.Errorf("a two-block preview is %dpx tall", short.d.size.Y)
	}
}

// Canvas links (richtext canvasslug.go), synthetic: the slug and the
// canvas-section card each open the canvas at the section, by a link
// carrying focus_section_id.

const slugURL = "https://synthetic.enterprise.slack.com/docs/T1/F0CANV0001?focus_section_id=temp%3AC%3ASEC1"

func canvasSlug() rt.Span {
	return rt.Span{Kind: rt.Canvas, ID: "F0CANV0001", URL: slugURL, Icon: "canvas-content", Text: "Plans: Ship the beta",
		Parts: &rt.SpanParts{Spans: []rt.Span{{Kind: rt.Text, Text: "Plans"},
			{Kind: rt.Emoji, ID: "smile", Text: "😄", URL: "https://e.test/smile.png"}, {Kind: rt.Text, Text: ": Ship the beta"}}}}
}

func anchorDoc() rt.Doc {
	return doc(rt.Block{Kind: rt.AttachmentBlock, Att: &rt.Attachment{Legacy: true, FromURL: slugURL, OriginalURL: slugURL,
		Text:   []rt.Block{para(txt("Ship the beta"))},
		Anchor: &rt.CanvasAnchor{FileID: "F0CANV0001", SectionID: "temp:C:SEC1", Icon: "canvas-content", FooterTitle: []rt.Span{txt("Roadmap")}}}})
}

func sectionOf(t *testing.T, u string) string {
	t.Helper()
	p, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	return p.Query().Get("focus_section_id")
}

// A click on the slug opens its link (the canvas at the section); the
// slug is a pill with its icon and a 15px emoji, never underlined.
func TestCanvasSlugClick(t *testing.T) {
	h := &recHandler{}
	hs := newHarness(doc(para(txt("see "), canvasSlug())), h)
	f := findFrag(t, &hs.v.d, "Ship")
	if f.target < 0 || !hs.v.d.targets[f.target].slug || hs.v.d.targets[f.target].underline {
		t.Fatalf("the slug's target %+v: want a slug link, not underlined", hs.v.d.targets[f.target])
	}
	emoji := false
	for _, g := range hs.v.d.frags {
		if g.kind == fImage && g.target == f.target && g.size == 15 {
			emoji = true
		}
	}
	if !emoji {
		t.Error("no 15px emoji in the slug")
	}
	p := center(f)
	hs.send(press(p, 0), release(p, 20*time.Millisecond))
	if len(h.urls) != 1 || sectionOf(t, h.urls[0]) != "temp:C:SEC1" {
		t.Fatalf("OpenURL %q, want the canvas link with its section", h.urls)
	}
}

// The canvas-section card: the section's text, then the footer's title
// (a link to the section), "View section" and "Canvas"; no author row.
// "View section" is hidden when the team allows private message
// forwarding.
func TestCanvasAnchorCard(t *testing.T) {
	h := &recHandler{}
	hs := newHarness(anchorDoc(), h)
	findFrag(t, &hs.v.d, "Ship")
	findFrag(t, &hs.v.d, "Canvas")
	view := findFrag(t, &hs.v.d, "View")
	if view.target < 0 || hs.v.d.targets[view.target].url != slugURL {
		t.Errorf("View section links to %+v", hs.v.d.targets[view.target])
	}
	p := center(findFrag(t, &hs.v.d, "Roadmap"))
	hs.send(press(p, 0), release(p, 20*time.Millisecond))
	if len(h.urls) != 1 || sectionOf(t, h.urls[0]) != "temp:C:SEC1" {
		t.Fatalf("the footer's title opened %q, want the canvas link with its section", h.urls)
	}

	st := newTestStyle()
	st.PrivateForwarding = func() bool { return true }
	v := layoutAt(st, anchorDoc(), Options{}, 400)
	if hasFrag(&v.d, "View") {
		t.Error("View section shown with private_message_forwarding on")
	}
}

// custom_file_sections on a message's file cards (filesection.go): with
// a face, hovering a canvas pillow shows the 28px button in its
// FileActions (top 12px, right 12px, between Share canvas and View canvas
// details); a list entity has the 32px button alone at 8px. A click on
// it opens the section menu and not the file. Without one (the
// experiment off) the canvas has renderFavoriteCanvas' star there, and
// the list no button: the click opens the list.

type secHandler struct {
	recHandler
	secs []string
	btns []image.Rectangle
}

func (h *secHandler) OpenFileSection(f *rt.File, btn image.Rectangle) {
	h.secs = append(h.secs, f.ID)
	h.btns = append(h.btns, btn)
}

func TestFileCardSectionButton(t *testing.T) {
	defer func(f func(string) (SectionLook, string, bool)) { FileSectionFace = f }(FileSectionFace)
	on := true
	FileSectionFace = func(string) (SectionLook, string, bool) { return SectionLookStar, "", on }
	canvas := canvasFileDoc(2).Blocks[0]
	list := rt.Block{Kind: rt.FileBlock, File: &rt.File{ID: "F0LIST00001", Title: "Launch tracker", Type: "list", PrettyType: "List"}}

	// the canvas: one of its FileActions
	h := &secHandler{}
	hs := newHarness(doc(canvas), h)
	hs.w = 700
	hs.frame()
	if len(hs.v.d.bars) != 1 || len(hs.v.d.fileSecs) != 0 {
		t.Fatalf("canvas: %d bars, %d section cards", len(hs.v.d.bars), len(hs.v.d.fileSecs))
	}
	card := hs.v.d.bars[0].card
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(card.Min.X+60), float32(card.Min.Y+20))})
	var acts []FileAction
	var btn image.Rectangle
	for _, r := range hs.v.FileActionRects() {
		acts = append(acts, r.Action)
		if r.Action == FileSection {
			btn = r.R
		}
	}
	group, _ := hs.v.barRects(0)
	if len(acts) != 4 || acts[0] != FileShare || acts[1] != FileSection || acts[2] != FileDetails || acts[3] != FileMore {
		t.Fatalf("canvas buttons %v, want Share, the section button, View canvas details, More actions", acts)
	}
	if group.Max.X != card.Max.X-12 || group.Min.Y != card.Min.Y+12 || btn.Dx() != 28 || btn.Dy() != 32 {
		t.Errorf("canvas: group %v button %v in card %v", group, btn, card)
	}
	p := f32.Pt(float32(btn.Min.X+btn.Dx()/2), float32(btn.Min.Y+btn.Dy()/2))
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
	hs.send(press(p, time.Second), release(p, time.Second+20*time.Millisecond))
	if len(h.secs) != 1 || h.secs[0] != canvas.File.ID || len(h.files) != 0 {
		t.Errorf("canvas on: section menus %v, files opened %d", h.secs, len(h.files))
	}
	if len(h.btns) == 1 && h.btns[0] != btn {
		t.Errorf("canvas: menu anchor %v, want %v", h.btns[0], btn)
	}
	on = false
	hs.v.dirty = true
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
	if b := hs.v.d.bars[0].btns; len(b) != 4 || b[1].act != FileStar || b[1].icon != "star" {
		t.Errorf("canvas off: buttons %+v, want the star second", b)
	}

	// the list entity: its bar holds the button alone
	h = &secHandler{}
	on = true
	hs = newHarness(doc(list), h)
	hs.w = 700
	hs.frame()
	if len(hs.v.d.fileSecs) != 1 {
		t.Fatalf("list: %d section cards", len(hs.v.d.fileSecs))
	}
	s := &hs.v.d.fileSecs[0]
	bar, lb := hs.v.secBar(s)
	if bar.Max.X != s.card.Max.X-8 || bar.Min.Y != s.card.Min.Y+8 || lb.Dx() != 32 || bar.Dx() != 32+8 {
		t.Errorf("list: bar %v button %v in card %v", bar, lb, s.card)
	}
	p = f32.Pt(float32(lb.Min.X+lb.Dx()/2), float32(lb.Min.Y+lb.Dy()/2))
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
	if hs.v.fileSecAt(p) != 0 {
		t.Fatal("list: no button under the pointer")
	}
	hs.send(press(p, time.Second), release(p, time.Second+20*time.Millisecond))
	if len(h.secs) != 1 || h.secs[0] != list.File.ID || len(h.files) != 0 {
		t.Errorf("list on: section menus %v, files opened %d", h.secs, len(h.files))
	}
	on = false
	hs.send(press(p, 3*time.Second), release(p, 3*time.Second+20*time.Millisecond))
	if len(h.secs) != 1 || len(h.files) != 1 {
		t.Errorf("list off: section menus %v, files opened %d", h.secs, len(h.files))
	}
	// no bar in a canvas's own doc or a hover card
	FileSectionFace = func(string) (SectionLook, string, bool) { return SectionLookStar, "", true }
	v := layoutDoc(t, doc(list), 700, Options{NoHoverCards: true})
	if len(v.d.fileSecs) != 0 {
		t.Error("a hover card's list has a section button")
	}
	v = layoutDoc(t, doc(canvas), 700, Options{NoHoverCards: true})
	if len(v.d.bars) != 0 {
		t.Error("a hover card's canvas has FileActions")
	}
}

// TestFileCardSectionShots saves a hovered canvas pillow (the star face)
// and list entity (Starred's face), light and dark (the
// messages-audit-shots workflow sets MESSAGES_AUDIT_SHOTS_DIR):
// file-card-section-*.png.
func TestFileCardSectionShots(t *testing.T) {
	dir := os.Getenv("MESSAGES_AUDIT_SHOTS_DIR")
	if dir == "" {
		t.Skip("MESSAGES_AUDIT_SHOTS_DIR not set (the messages-audit-shots workflow)")
	}
	defer func(f func(string) (SectionLook, string, bool)) { FileSectionFace = f }(FileSectionFace)
	FileSectionFace = func(id string) (SectionLook, string, bool) {
		if id == "F0LIST00001" {
			return SectionLookStarred, "", true
		}
		return SectionLookStar, "", true
	}
	list := rt.Block{Kind: rt.FileBlock, File: &rt.File{ID: "F0LIST00001", Title: "Launch tracker", Type: "list", PrettyType: "List"}}
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		pal := LightPalette()
		if dark {
			pal = DarkPalette()
		}
		for _, c := range []struct {
			name string
			doc  rt.Doc
			btn  bool // hover the button (its tooltip)
		}{{"canvas", canvasFileDoc(3), true}, {"list", doc(list), false}} {
			st := NewStyle(themeShaper(), &gradImages{cache: map[string]paint.ImageOp{}}, pal)
			v := New(c.doc, Options{Channel: "C1", TS: "1762700000.000300"})
			var r input.Router
			var ops op.Ops
			const w, h, pad = 720, 420, 20
			frame := func() {
				ops.Reset()
				paint.FillShape(&ops, pal.Panel, clip.Rect{Max: image.Pt(w, h)}.Op())
				tr := op.Offset(image.Pt(pad, pad+40)).Push(&ops)
				gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
					Constraints: layout.Exact(image.Pt(w-2*pad, h-2*pad-40)), Now: time.Now()}
				v.Layout(gtx, st, &recHandler{})
				tr.Pop()
				r.Frame(&ops)
			}
			frame()
			var card, b image.Rectangle
			switch {
			case len(v.d.fileSecs) == 1:
				s := &v.d.fileSecs[0]
				card = s.card
				_, b = v.secBar(s)
			case len(v.d.bars) == 1: // the canvas's FileActions
				card = v.d.bars[0].card
				_, rs := v.barRects(0)
				for k, bt := range v.d.bars[0].btns {
					if bt.act == FileSection {
						b = rs[k]
					}
				}
			default:
				t.Fatalf("%s: no section button", c.name)
			}
			pt := card.Min.Add(image.Pt(60, 20))
			if c.btn {
				pt = b.Min.Add(b.Size().Div(2))
			}
			r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(pt.X+pad), float32(pt.Y+pad+40))})
			frame()
			time.Sleep(EmojiTipDelay + 50*time.Millisecond)
			frame()
			frame()
			img := pixeltest.Render(t, w, h, &ops)
			fh, err := os.Create(filepath.Join(dir, "file-card-section-"+c.name+"-"+mode+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(fh, img); err != nil {
				t.Fatal(err)
			}
			fh.Close()
		}
	}
}

// A message_mention pill ("karim in #clack", a link to another message)
// is never underlined, as Slack draws .p-rich_text_slug: its .c-link and
// :hover are text-decoration none, also with Accessibility > "Underline
// links to websites" on (which underlines the plain link beside it). On
// hover it is #0b4c8c on #1d9bd133. Karim (alpha.24): "why is it
// underlined". Synthetic text.
func TestSlugPillNotUnderlined(t *testing.T) {
	old := uipref.Get()
	uipref.Set(store.Prefs{UnderlineLinks: true})
	t.Cleanup(func() { uipref.Set(*old) })
	pal := LightPalette()
	st := NewStyle(themeShaper(), noImages{}, pal)
	doc := rt.Doc{Blocks: []rt.Block{{Kind: rt.Paragraph, Spans: []rt.Span{
		{Kind: rt.Link, Text: "a plain link", URL: "https://example.invalid/page"},
		{Kind: rt.Text, Text: " and "},
		{Kind: rt.MessageMention, Text: "alice in #general", ID: "1700000000.000100", URL: "https://synthetic.slack.com/archives/C1/p1700000000000100"},
	}}}}
	const w, h = 520, 40
	v := layoutAt(st, doc, Options{}, w)
	link, pill := findFrag(t, &v.d, "link"), findFrag(t, &v.d, "#general")
	if pill.target < 0 || !v.d.targets[pill.target].slug || v.d.targets[pill.target].underline {
		t.Fatalf("the pill's target %+v: want a slug, not underlined on hover", v.d.targets[pill.target])
	}
	band := func(f *frag) image.Rectangle { // where underline() draws under f
		y := f.y + max(1, f.size/8)
		return image.Rect(int(f.x), y, int(f.x+f.w+0.5), y+max(1, f.size/14))
	}
	draw := func(hover int16) *image.RGBA {
		var ops op.Ops
		paint.FillShape(&ops, pal.Panel, clip.Rect{Max: image.Pt(w, h)}.Op())
		v.hover = hover
		v.Layout(testGtx(&ops, w), st, &recHandler{})
		v.hover = hover // Layout's events may reset it: draw with it once more
		ops.Reset()
		paint.FillShape(&ops, pal.Panel, clip.Rect{Max: image.Pt(w, h)}.Op())
		v.draw(testGtx(&ops, w), st)
		return pixeltest.Render(t, w, h, &ops)
	}
	img := draw(-1)
	lb := band(link)
	if n := pixeltest.Count(img, lb, pal.Link, 60); n < lb.Dx()/2 {
		t.Fatalf("control: the plain link has %d of %d underline pixels with the preference on", n, lb.Dx())
	}
	pb := band(pill)
	if n := pixeltest.Count(img, pb, pal.MentionText, 60); n > pb.Dx()/4 {
		t.Errorf("the message_mention pill is underlined (%d of %d px in its underline band)", n, pb.Dx())
	}
	// hovered: Slack's hover text color, still no underline
	r := image.Rect(int(pill.x), pill.y-pill.size, int(pill.x+pill.w+0.5), pill.y+2)
	before := pixeltest.Count(img, r, pal.SlugHoverText, 10)
	img = draw(pill.target)
	if n := pixeltest.Count(img, r, pal.SlugHoverText, 10); n < 10 || n < 3*before {
		t.Errorf("hovered pill: %d px of #0b4c8c text (%d before hovering), want its label in Slack's hover color", n, before)
	}
	if n := pixeltest.Count(img, pb, pal.SlugHoverText, 40) + pixeltest.Count(img, pb, pal.MentionText, 40); n > pb.Dx()/4 {
		t.Errorf("the hovered pill is underlined (%d of %d px)", n, pb.Dx())
	}
}
