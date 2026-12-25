package richview

import (
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/expandable"
	"github.com/some-du6e/clack/internal/richtext"
	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

func TestFileCards(t *testing.T) {
	t.Run("FileMetaCaretWithoutTS", testFileMetaCaretWithoutTS)
	t.Run("FileSlugLabel", testFileSlugLabel)
	t.Run("ListFileCard", testListFileCard)
}

// FileActions on message files (file_actions.go). Synthetic documents
// only: which buttons each kind of file gets, in Slack's order; their
// geometry; that a click on one reaches the handler and not the card.

type actHandler struct {
	recHandler
	acts  []FileAction
	files []*rt.File
	btns  []image.Rectangle
}

func (h *actHandler) FileAction(a FileAction, f *rt.File, btn image.Rectangle) {
	h.acts = append(h.acts, a)
	h.files = append(h.files, f)
	h.btns = append(h.btns, btn)
}

func actNames(bs []barBtn) string {
	names := map[FileAction]string{FileCollapse: "Collapse", FileDownload: "Download", FileExpand: "Expand", FileEdit: "Edit",
		FileEditWindow: "EditWindow", FileExternal: "External", FileShare: "Share", FileStar: "Star", FileSection: "Section",
		FileDetails: "Details", FileMore: "More"}
	var out []string
	for _, b := range bs {
		out = append(out, names[b.act])
	}
	return strings.Join(out, " ")
}

// TestFileActionsPerFile: renderX's rules for each kind of message file.
func TestFileActionsPerFile(t *testing.T) {
	defer func(f func() string) { SelfID = f }(SelfID)
	SelfID = func() string { return "U0SELF" }
	snippet := func(user string) *rt.File {
		return &rt.File{ID: "F1", Name: "fib.py", Type: "python", Mode: "snippet", User: user, IsSnippet: true, Preview: "x", Permalink: "https://x.test/F1"}
	}
	own := snippet("U0SELF")
	expanded := snippet("U0SELF")
	expanded.Expanded = true
	thumb := &rt.Image{URL: "https://img.test/a", W: 480, H: 270}
	for _, c := range []struct {
		name    string
		f       *rt.File
		gallery bool
		noAnim  bool
		want    string
	}{
		{"someone's snippet", snippet("U0OTHER"), false, false, "Download External Share Details More"},
		{"own snippet", own, false, false, "Download Edit Share Details More"},
		{"own snippet, expanded", expanded, false, false, "Collapse Download Edit Share Details More"},
		{"own post (space)", &rt.File{ID: "F2", Type: "space", Mode: "space", User: "U0SELF"}, false, false, "EditWindow Share Details More"},
		{"pdf", &rt.File{ID: "F3", Type: "pdf", Mode: "hosted"}, false, false, "Download Share Details More"},
		{"someone's CSV snippet", &rt.File{ID: "F4", Type: "csv", Mode: "snippet", IsSnippet: true, User: "U0OTHER"}, false, false, "Download Share Details More"},
		{"google drive doc", &rt.File{ID: "F5", Type: "gdoc", Mode: "external", IsExternal: true, ExternalType: "gdrive"}, false, false, "Share Details More"},
		{"dropbox file", &rt.File{ID: "F6", Type: "pdf", Mode: "external", IsExternal: true, ExternalType: "dropbox"}, false, false, "External Share Details More"},
		{"canvas", &rt.File{ID: "F7", Type: "quip", Mode: "quip"}, false, false, "Share Star Details More"},
		{"gallery image", &rt.File{ID: "F8", Type: "png", Mode: "hosted", IsImage: true, Thumb: thumb}, true, false, "Download More"},
		{"gallery gif, animations off", &rt.File{ID: "F9", Type: "gif", Mode: "hosted", IsImage: true, Thumb: thumb, Deanimate: true}, true, true, "Download Expand More"},
		{"gallery gif, animations on", &rt.File{ID: "F9", Type: "gif", Mode: "hosted", IsImage: true, Thumb: thumb, Deanimate: true}, true, false, "Download More"},
	} {
		if got := actNames(fileActions(c.f, c.gallery, c.noAnim)); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	// the labels
	tips := map[FileAction]string{}
	for _, b := range fileActions(snippet("U0OTHER"), false, false) {
		tips[b.act] = b.tip
	}
	if tips[FileDownload] != "Download" || tips[FileExternal] != "Open in new window" || tips[FileShare] != "Share file…" ||
		tips[FileDetails] != "View file details" || tips[FileMore] != "More actions" {
		t.Errorf("snippet tips %q", tips)
	}
	if bs := fileActions(&rt.File{ID: "F6", Mode: "external", IsExternal: true, ExternalType: "dropbox"}, false, false); bs[0].tip != "Open file on Dropbox" {
		t.Errorf("dropbox: %q", bs[0].tip)
	}
	cv := fileActions(&rt.File{ID: "F7", Type: "quip", Mode: "quip"}, false, false)
	if cv[0].tip != "Share canvas" || cv[1].tip != "Add to starred" || cv[2].tip != "View canvas details" {
		t.Errorf("canvas tips %q %q %q", cv[0].tip, cv[1].tip, cv[2].tip)
	}
	defer func(f func(string) bool) { FileStarred = f }(FileStarred)
	FileStarred = func(string) bool { return true }
	if cv = fileActions(&rt.File{ID: "F7", Type: "quip", Mode: "quip"}, false, false); cv[1].tip != "Unstar canvas" || cv[1].icon != "star-filled" || !cv[1].starred {
		t.Errorf("a starred canvas: %+v", cv[1])
	}
	// sizes: smedium 32px, the menu small (28 wide); in a gallery the
	// gallery_v3 buttons are 28px with 2px after Download
	pill := fileActions(&rt.File{ID: "F3", Mode: "hosted"}, false, false)
	if pill[0].w != 32 || pill[0].h != 32 || pill[len(pill)-1].w != 28 || pill[len(pill)-1].h != 32 || !pill[len(pill)-1].right {
		t.Errorf("pillow sizes %+v", pill)
	}
	gal := fileActions(&rt.File{ID: "F9", Type: "gif", Mode: "hosted", IsImage: true, Deanimate: true}, true, true)
	if !gal[0].gal || gal[0].w != 28 || gal[0].h != 28 || gal[0].mr != 2 || gal[1].gal || gal[1].w != 32 || !gal[2].gal || gal[2].h != 28 {
		t.Errorf("gallery sizes %+v", gal)
	}
}

// TestFileActionsBar: a PDF pillow's group at top 12, right 12 shows
// while the pillow is hovered; its buttons reach the handler, never the
// card (which opens the file); a voice clip, a video, an upload and a
// hover card's file have none.
func TestFileActionsBar(t *testing.T) {
	uipref.Reset()
	pdf := &rt.File{ID: "F3", Name: "q3.pdf", Type: "pdf", PrettyType: "PDF", Mode: "hosted", Permalink: "https://x.test/F3"}
	h := &actHandler{}
	hs := newHarness(doc(fileBlock(pdf)), h)
	hs.w = 600
	hs.v.Origin = image.Pt(100, 200)
	hs.frame()
	if len(hs.v.d.bars) != 1 {
		t.Fatalf("%d bars", len(hs.v.d.bars))
	}
	if len(hs.v.FileActionRects()) != 0 {
		t.Error("the group shows with the pointer away")
	}
	card := hs.v.d.bars[0].card
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(card.Min.X+40), float32(card.Min.Y+30))})
	rs := hs.v.FileActionRects()
	if len(rs) != 4 {
		t.Fatalf("%d buttons shown, want 4", len(rs))
	}
	group, _ := hs.v.barRects(0)
	if group.Max.X != card.Max.X-12 || group.Min.Y != card.Min.Y+12 || group.Dy() != 32+8 || group.Dx() != 3*32+28+8 {
		t.Errorf("group %v in card %v", group, card)
	}
	for k, r := range rs {
		if r.R.Min.Y != group.Min.Y+4 || k > 0 && r.R.Min.X != rs[k-1].R.Max.X {
			t.Errorf("button %d at %v", k, r.R)
		}
	}
	// Download, then More actions: the handler, with the button's window box
	for i, k := range []int{0, 3} {
		p := rectCenter(rs[k].R)
		hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
		at := time.Duration(i+1) * time.Second
		hs.send(press(p, at), release(p, at+20*time.Millisecond))
		if len(h.acts) != i+1 || h.acts[i] != rs[k].Action || h.files[i] != pdf || h.btns[i] != rs[k].R.Add(hs.v.Origin) {
			t.Fatalf("click %d: actions %v boxes %v, want %v at %v", i, h.acts, h.btns, rs[k].Action, rs[k].R.Add(hs.v.Origin))
		}
	}
	if len(h.recHandler.files) != 0 {
		t.Errorf("a button opened the file")
	}
	// between buttons in the group: nothing; on the card: the file
	gp := f32.Pt(float32(group.Min.X+2), float32(group.Min.Y+2))
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: gp})
	hs.send(press(gp, 5*time.Second), release(gp, 5*time.Second+20*time.Millisecond))
	cp := f32.Pt(float32(card.Min.X+40), float32(card.Min.Y+30))
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: cp})
	hs.send(press(cp, 6*time.Second), release(cp, 6*time.Second+20*time.Millisecond))
	if len(h.acts) != 2 || len(h.recHandler.files) != 1 {
		t.Errorf("after the group and the card: %v actions, %d files opened", h.acts, len(h.recHandler.files))
	}

	for _, c := range []struct {
		name string
		f    *rt.File
		o    Options
	}{
		{"voice clip", &rt.File{ID: "F4", Mode: "hosted", IsAudio: true, Subtype: "slack_audio"}, Options{}},
		{"video", &rt.File{ID: "F5", Mode: "hosted", IsVideo: true}, Options{}},
		{"upload", &rt.File{ID: "F6", Mode: "hosted", Type: "zip", Pending: true}, Options{}},
		{"hover card", pdf, Options{NoHoverCards: true}},
	} {
		if v := layoutDoc(t, doc(fileBlock(c.f)), 600, c.o); len(v.d.bars) != 0 {
			t.Errorf("%s: %d bars", c.name, len(v.d.bars))
		}
	}
	// an audio file has one
	if v := layoutDoc(t, doc(fileBlock(&rt.File{ID: "F7", Mode: "hosted", IsAudio: true, Name: "a.mp3"})), 600, Options{}); len(v.d.bars) != 1 {
		t.Errorf("audio: %d bars", len(v.d.bars))
	}
}

// TestGalleryExpandStillOpens: the GIF still's Expand (animations off) is
// in its gallery FileActions and still opens the viewer (Handler.OpenFile);
// Download and More actions go to the FileActionHandler.
func TestGalleryExpandStillOpens(t *testing.T) {
	uipref.Set(store.Prefs{NoAnimations: true})
	defer uipref.Reset()
	d, f := gifDoc()
	h := &actHandler{}
	hs := newHarness(d, h)
	hs.w = 700
	hs.st.Images = newGIFImages(gifThumb)
	hs.frame()
	tile := hs.v.d.bars[0].card
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: rectCenter(tile)})
	var exp, dl image.Rectangle
	for _, r := range hs.v.FileActionRects() {
		switch r.Action {
		case FileExpand:
			exp = r.R
		case FileDownload:
			dl = r.R
		}
	}
	if exp.Empty() || dl.Empty() {
		t.Fatalf("buttons %+v", hs.v.FileActionRects())
	}
	p := rectCenter(exp)
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
	hs.send(press(p, time.Second), release(p, time.Second+20*time.Millisecond))
	if len(h.recHandler.files) != 1 || h.recHandler.files[0] != f || len(h.acts) != 0 || hs.v.playing[gifThumb] {
		t.Fatalf("Expand: %d files opened, actions %v, playing %v", len(h.recHandler.files), h.acts, hs.v.playing[gifThumb])
	}
	p = rectCenter(dl)
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
	hs.send(press(p, 2*time.Second), release(p, 2*time.Second+20*time.Millisecond))
	if len(h.acts) != 1 || h.acts[0] != FileDownload || hs.v.playing[gifThumb] {
		t.Errorf("Download: actions %v, playing %v", h.acts, hs.v.playing[gifThumb])
	}
}

// A single file card in component mode (any plugin or theme stylesheet,
// or a patched MessageFile) draws its svgicon over the card, as without
// one: the icon is the card's (its comp), painted with the card after the
// card's own fill. It was the static pass's, under the opaque Panel fill
// MessageFile's box paints later, so a Slick theme left every PDF, ZIP or
// EXE pillow with an empty 36px square; an email's attachment pillows
// too.
func TestFileIconInComponentMode(t *testing.T) {
	exe := &rt.File{ID: "F0COMP0001", Name: "game_scarlett_master.exe", Type: "exe", PrettyType: "Windows Application", Mode: "hosted"}
	mail := &rt.File{ID: "F0COMP0002", Name: "Quarterly numbers", Title: "Quarterly numbers", Type: "email", Mode: "email", Expanded: true,
		Email: &rt.Email{Subject: "Quarterly numbers", Attachments: []rt.EmailAttachment{{Name: "assets.zip", FileID: "F0COMP0003", Size: 2048}}}}
	cases := []struct {
		name string
		f    *rt.File
		art  string // the icon checked (the email's attachment pillow's)
	}{
		{"exe", exe, "fileicon-generic"},
		{"email attachment", mail, "fileicon-archive"},
	}
	modes := []struct {
		name string
		on   func(t *testing.T)
	}{
		{"stylesheet", func(t *testing.T) {
			slackc.Styles.Set("test-file-icon-comp", ".zz-test-file-icon-comp{color:red}") // a theme sheet: a rule that matches nothing here
			t.Cleanup(func() { slackc.Styles.Remove("test-file-icon-comp") })
		}},
		{"MessageFile patched", func(t *testing.T) {
			slackc.SetPatched([]string{"MessageFile"})
			t.Cleanup(func() { slackc.SetPatched(nil) })
		}},
	}
	for _, c := range cases {
		st := newTestStyle()
		want, wr := renderFileIcon(t, st, c.f, c.art)
		ink := 0 // the icon as drawn without components: not the white page under it
		for y := wr.Min.Y; y < wr.Max.Y; y++ {
			for x := wr.Min.X; x < wr.Max.X; x++ {
				if colDist(want.RGBAAt(x, y), color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}) > 24 {
					ink++
				}
			}
		}
		if ink*4 < wr.Dx()*wr.Dy() {
			t.Fatalf("%s: the %s icon at %v has %d inked pixels without components: nothing to compare", c.name, c.art, wr, ink)
		}
		for _, m := range modes {
			t.Run(c.name+"/"+m.name, func(t *testing.T) {
				m.on(t)
				if compMode()&modeAtts == 0 {
					t.Fatal("not in component mode")
				}
				got, r := renderFileIcon(t, st, c.f, c.art)
				if r != wr {
					t.Fatalf("the icon moved: %v, without components %v", r, wr)
				}
				diff, n := 0, 0
				for y := r.Min.Y; y < r.Max.Y; y++ {
					for x := r.Min.X; x < r.Max.X; x++ {
						n++
						if colDist(got.RGBAAt(x, y), want.RGBAAt(x, y)) > 24 {
							diff++
						}
					}
				}
				if diff*10 > n {
					t.Errorf("%d of the icon's %d pixels differ from the card without components: its svgicon is covered", diff, n)
				}
			})
		}
	}
}

// renderFileIcon paints f's message on white and returns it with the
// rect of its art icon name.
func renderFileIcon(t *testing.T, st *Style, f *rt.File, name string) (*image.RGBA, image.Rectangle) {
	t.Helper()
	const w, h = 480, 900
	ops := new(op.Ops)
	paint.FillShape(ops, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}, clip.Rect{Max: image.Pt(w, h)}.Op())
	v := New(doc(fileBlock(f)), Options{TS: "1700000000.000100", Channel: "C0COMP"})
	gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, h))}
	v.Layout(gtx, st, nil)
	r, ok := artIcon(&v.d, name)
	if !ok {
		t.Fatalf("no %s icon laid out", name)
	}
	return pixeltest.Render(t, w, h, ops), r
}

// IconThumbnail's tiles (CDN build bv1-13, boot-shared PQXV), in Slack's
// kit colours: QuipIcon's canvas-content-filled lagoon-0 on lagoon-40
// (lagoon-100 on lagoon-60 dark), BaseListIcon's lists-filled
// honeycomb-0 on honeycomb-40 (honeycomb-100 on honeycomb-50 dark), a
// folder's white folder-filled on gray-50, a skill set's indigo-60 book
// on indigo-5; anything else the svgicon of its filetype.
func TestFileIconLook(t *testing.T) {
	rgb := func(c uint32) color.NRGBA {
		return color.NRGBA{R: uint8(c >> 16), G: uint8(c >> 8), B: uint8(c), A: 0xff}
	}
	white := rgb(0xffffff)
	for _, c := range []struct {
		name   string
		f      richtext.File
		dark   bool
		bg, fg color.NRGBA
		glyph  string
	}{
		{"canvas", richtext.File{Type: "quip", Mode: "quip"}, false, rgb(0x1cb6eb), rgb(0xe3f8ff), "canvas-content-filled"},
		{"canvas", richtext.File{Type: "quip", Mode: "quip"}, true, rgb(0x2ba5ce), rgb(0xd8eef6), "canvas-content-filled"},
		{"canvas by mode", richtext.File{Mode: "quip"}, false, rgb(0x1cb6eb), rgb(0xe3f8ff), "canvas-content-filled"},
		{"list", richtext.File{Type: "list", Mode: "list"}, false, rgb(0xe19b06), rgb(0xfcf2d9), "list-tab-filled"},
		{"list by mode", richtext.File{Mode: "list"}, true, rgb(0xc48305), rgb(0xf4e9ce), "list-tab-filled"},
		{"folder", richtext.File{Type: "folder"}, false, rgb(0x7c7a7f), white, "folder-filled"},
		{"folder", richtext.File{Type: "folder"}, true, rgb(0x797c81), white, "folder-filled"},
		{"skill set", richtext.File{Type: "folder_skill_set"}, false, rgb(0xdce3fa), rgb(0x3651c0), "book"},
		{"skill set", richtext.File{Type: "folder_skill_set"}, true, rgb(0x0a165a), rgb(0x657ace), "book"},
	} {
		lk := FileIconLook(&c.f, c.dark)
		if lk.Art != "" || lk.Bg != c.bg || lk.Fg != c.fg || lk.Glyph != c.glyph {
			t.Errorf("%s (dark %v): %+v, want %q in %v on %v", c.name, c.dark, lk, c.glyph, c.fg, c.bg)
		}
		if !icons.Has(lk.Glyph) && !icons.HasSlack(lk.Glyph) {
			t.Errorf("%s: glyph %q isn't in the set", c.name, lk.Glyph)
		}
	}
	for _, c := range []struct {
		f   richtext.File
		art string
	}{
		{richtext.File{Type: "docx"}, "fileicon-file-word"},
		{richtext.File{Type: "exe"}, "fileicon-generic"},
		{richtext.File{Type: "binary"}, "fileicon-binary"},
		{richtext.File{Type: "pdf"}, "fileicon-file-pdf"},
	} {
		for _, dark := range []bool{false, true} {
			if lk := FileIconLook(&c.f, dark); lk.Art != c.art || lk.Glyph != "" {
				t.Errorf("%s (dark %v): %+v, want the %q svgicon", c.f.Type, dark, lk, c.art)
			}
		}
	}
}

// FileIconArt follows Slack's getSVGIconType, Icon's alias table and
// client-boot-styles' svgicon files: an .exe (no icon of its own) is the
// generic page, a zip the archive, a csv the spreadsheet (Excel's file),
// a code snippet code, a markdown snippet the snippet; every name it
// gives is registered art.
func TestFileIconArt(t *testing.T) {
	for _, c := range []struct {
		f    rt.File
		want string
	}{
		{rt.File{Type: "exe", PrettyType: "Windows Application", Mode: "hosted"}, "fileicon-generic"},
		{rt.File{Type: "", Mode: "hosted"}, "fileicon-generic"},
		{rt.File{Type: "zip", Mode: "hosted"}, "fileicon-archive"},
		{rt.File{Type: "pdf", Mode: "hosted"}, "fileicon-file-pdf"},
		{rt.File{Type: "docx", Mode: "hosted"}, "fileicon-file-word"},
		{rt.File{Type: "xlsx", Mode: "hosted"}, "fileicon-file-excel"},
		{rt.File{Type: "csv", Mode: "hosted"}, "fileicon-file-excel"},
		{rt.File{Type: "pptx", Mode: "hosted"}, "fileicon-file-powerpoint"},
		{rt.File{Type: "binary", Mode: "hosted"}, "fileicon-binary"},
		{rt.File{Type: "text", Mode: "hosted"}, "fileicon-file-snippet"},
		{rt.File{Type: "python", Mode: "snippet", IsSnippet: true}, "fileicon-code"},
		{rt.File{Type: "markdown", Mode: "snippet", IsSnippet: true}, "fileicon-file-snippet"},
		{rt.File{Type: "html", Mode: "hosted"}, "fileicon-html"},
		{rt.File{Type: "php", Mode: "hosted"}, "fileicon-php"},
		{rt.File{Type: "png", Mode: "hosted"}, "fileicon-file-image"},
		{rt.File{Type: "mp3", Mode: "hosted"}, "fileicon-file-audio"},
		{rt.File{Type: "mov", Mode: "hosted"}, "fileicon-file-video"},
		{rt.File{Type: "gdoc", Mode: "external", IsExternal: true}, "fileicon-file-google-document"},
		{rt.File{Type: "gsheet", Mode: "external", IsExternal: true}, "fileicon-file-google-spreadsheet"},
		{rt.File{Type: "psd", Mode: "hosted"}, "fileicon-file-photoshop"},
		{rt.File{Type: "space", Mode: "space"}, "fileicon-file-text-post"},
		{rt.File{Type: "email", Mode: "email"}, "fileicon-email"},
		{rt.File{Type: "dmg", Mode: "hosted"}, "fileicon-generic"}, // file-disk-image has no file of its own
	} {
		f := c.f
		if got := FileIconArt(&f); got != c.want {
			t.Errorf("FileIconArt(%s, mode %s) = %s, want %s", f.Type, f.Mode, got, c.want)
		}
	}
	for class, file := range svgIconFiles {
		if !icons.HasArt("fileicon-" + file) {
			t.Errorf("%s's file %s isn't registered art", class, file)
		}
	}
	if !icons.HasArt("fileicon-generic") {
		t.Error("the generic svgicon isn't registered art")
	}
	// the pillow draws it as art, not the old label tile
	v := New(doc(fileBlock(&rt.File{ID: "F0ART0001", Name: "game.exe", Type: "exe", Mode: "hosted"})), Options{})
	v.Layout(testGtx(new(op.Ops), 600), newTestStyle(), nil)
	n := 0
	for _, o := range v.d.overlayIcons {
		if o.art && o.name == "fileicon-generic" && o.r.Dx() == 36 {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the .exe pillow drew %d generic svgicons (overlays %+v)", n, v.d.overlayIcons)
	}
}

type fileRemoveRec struct {
	recHandler
	removed []string
	deleted []string
}

func (r *fileRemoveRec) RemoveFile(f *rt.File, deletion bool) {
	if deletion {
		r.deleted = append(r.deleted, f.ID)
		return
	}
	r.removed = append(r.removed, f.ID)
}

// FileRemoveButton: on the viewer's own message a file card carries
// PreviewRemoveButton's x (20px at top -9 right -9) while hovered, its
// tooltip getRemoveLabel's; a click asks the handler to remove (or, for a
// file shared into the message, delete) the file. No x elsewhere.
func TestFileRemoveButton(t *testing.T) {
	f := &rt.File{ID: "F0RMV0001", Name: "game_scarlett_master.exe", Title: "game_scarlett_master.exe", Type: "exe", Mode: "hosted"}
	if v := layoutAt(newTestStyle(), doc(fileBlock(f)), Options{}, 600); len(v.d.removes) != 0 {
		t.Fatal("an x on a file nobody may remove")
	}
	for _, del := range []bool{false, true} {
		h := &fileRemoveRec{}
		hs := &harness{st: newTestStyle(), v: New(doc(fileBlock(f)), Options{Own: true, FileRemoves: FileRemovesOf(map[string]bool{f.ID: del})}), h: h, w: 600}
		hs.frame()
		if len(hs.v.d.removes) != 1 {
			t.Fatalf("deletion %v: %d remove buttons", del, len(hs.v.d.removes))
		}
		rm := hs.v.d.removes[0]
		want := "Remove game_scarlett_master.exe from message"
		if del {
			want = "Delete game_scarlett_master.exe"
		}
		if rm.tip != want {
			t.Errorf("deletion %v: tooltip %q, want %q", del, rm.tip, want)
		}
		if card := fileCardRect(hs.v); rm.r.Dx() != 20 || rm.r.Max.X != card.Max.X+9 || rm.r.Min.Y != card.Min.Y-9 {
			t.Errorf("deletion %v: the x is %v for the card %v, want 20px at top -9 right -9", del, rm.r, card)
		}
		c := f32.Pt(float32(rm.r.Min.X+rm.r.Max.X)/2, float32(rm.r.Min.Y+rm.r.Max.Y)/2)
		hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: c}, press(c, 0), release(c, 20))
		got := h.removed
		if del {
			got = h.deleted
		}
		if len(got) != 1 || got[0] != f.ID || len(h.removed)+len(h.deleted) != 1 {
			t.Errorf("deletion %v: removed %v deleted %v", del, h.removed, h.deleted)
		}
	}
	// a file still uploading has none
	p := *f
	p.Pending = true
	if v := layoutAt(newTestStyle(), doc(fileBlock(&p)), Options{Own: true, FileRemoves: FileRemovesOf(map[string]bool{f.ID: false})}, 600); len(v.d.removes) != 0 {
		t.Error("an x on a pending upload")
	}
}

// TestFileCardHoverShots saves the viewer's .exe card hovered (its x and
// FileActions) and still uploading (the corner spinner), light and dark,
// when EMBEDS_SHOTS_DIR is set (embeds-shots).
func TestFileCardHoverShots(t *testing.T) {
	dir := os.Getenv("EMBEDS_SHOTS_DIR")
	if dir == "" {
		t.Skip("EMBEDS_SHOTS_DIR not set (the embeds-shots workflow sets it)")
	}
	f := &rt.File{ID: "F0SHOT0001", Name: "game_scarlett_master.exe", Title: "game_scarlett_master.exe", Type: "exe", PrettyType: "Windows Application", Mode: "hosted",
		URL: "https://files.slack.com/files-pri/T1-F0SHOT0001/game_scarlett_master.exe", Download: "https://files.slack.com/files-pri/T1-F0SHOT0001/download/game_scarlett_master.exe"}
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		pal := LightPalette()
		if dark {
			pal = DarkPalette()
		}
		for _, kind := range []string{"hover", "uploading"} {
			st := NewStyle(themeShaper(), noImages{}, pal)
			ff := *f
			o := Options{Own: true, FileRemoves: FileRemovesOf(map[string]bool{f.ID: false})}
			if kind == "uploading" {
				ff.Pending, ff.Percent = true, 42
			}
			v := New(doc(fileBlock(&ff)), o)
			var r input.Router
			var ops op.Ops
			const w, h, pad = 520, 120, 24
			frame := func() {
				ops.Reset()
				paint.FillShape(&ops, pal.Panel, clip.Rect{Max: image.Pt(w, h)}.Op())
				tr := op.Offset(image.Pt(pad, pad)).Push(&ops)
				gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
					Constraints: layout.Exact(image.Pt(w-2*pad, h-2*pad))}
				v.Layout(gtx, st, &recHandler{})
				tr.Pop()
				r.Frame(&ops)
			}
			frame()
			pt := f32.Pt(pad+60, pad+30)
			if kind == "uploading" && len(v.d.pendSpins) > 0 {
				c := v.d.pendSpins[0].r.Min.Add(v.d.pendSpins[0].r.Max).Div(2)
				pt = f32.Pt(float32(pad+c.X), float32(pad+c.Y))
			}
			r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt})
			frame()
			frame()
			img := pixeltest.Render(t, w, h, &ops)
			fh, err := os.Create(filepath.Join(dir, "file-card-"+kind+"-"+mode+".png"))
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

// fileCardRect is the first file card's box (its click target's hit).
func fileCardRect(v *View) image.Rectangle {
	for _, h := range v.d.hits {
		if h.t >= 0 && int(h.t) < len(v.d.targets) && v.d.targets[h.t].kind == tFile {
			return h.r
		}
	}
	return image.Rectangle{}
}

// Karim's screenshot of Slack: a message with text and an image has
// "image.png ▾" between them (FilesMetaTextWrapper, which MessageFiles
// draws in channels and threads): 4px under the text a 22px line of 13px
// text in foreground_max .7 and a caret in the text color, then 4px, then
// the image. The caret hides the image (caret-right-filled) and shows it
// again; several files read "N files", one PDF its pretty_type.
func TestFileMetaLine(t *testing.T) {
	st := newTestStyle()
	img := func() *rt.File {
		return &rt.File{ID: "F1", Name: "image.png", IsImage: true, Thumb: &rt.Image{URL: "https://files.test/i.png", W: 800, H: 400}}
	}
	text := rt.Block{Kind: rt.Paragraph, Spans: []rt.Span{{Kind: rt.Text, Text: "3. im pretty sure the colors are off"}}}
	o := Options{Channel: "C1", TS: "1794262915.960579"}
	v := layoutAt(st, doc(text, fileBlock(img())), o, 600)
	title := findFrag(t, &v.d, "image.png")
	findFrag(t, &v.d, "3.")
	if title.size != 13<<6 && title.col != st.Palette.Text2 {
		t.Errorf("title frag %+v, want 13px Text2", title)
	}
	// text line 22, 4px gap, meta line 22 + 4px, then the image
	lineBottom := 22 // the one text line, from 0
	if len(v.d.imgs) != 1 {
		t.Fatalf("%d images", len(v.d.imgs))
	}
	if top := v.d.imgs[0].r.Min.Y; top != lineBottom+4+22+4 {
		t.Errorf("image top %d, want %d (text, 4, meta line 22, 4)", top, lineBottom+4+22+4)
	}
	carets := boxesOf(&v.d, bCaret)
	if len(carets) != 1 || carets[0].fill != st.Palette.Text || carets[0].r.Min.Y < lineBottom+4 || carets[0].r.Max.Y > lineBottom+4+22 {
		t.Fatalf("caret %+v", carets)
	}
	tg := v.targetAt(rectCenter(carets[0].r))
	if tg < 0 || v.d.targets[tg].kind != tExpandable || v.d.targets[tg].id != fileKeyFor(o, "F1") || v.d.targets[tg].on {
		t.Fatalf("the caret isn't the files' collapse (target %d: %+v)", tg, v.d.targets[max(tg, 0)])
	}
	// collapse: only the line is left, caret-right-filled
	v.activate(tg, image.Point{}, nil)
	v.relayout(st, 600, 1, 1)
	if len(v.d.imgs) != 0 || len(boxesOf(&v.d, bCaretRight)) != 1 {
		t.Errorf("collapsed: %d images, right carets %d", len(v.d.imgs), len(boxesOf(&v.d, bCaretRight)))
	}
	// the same message in a new View stays collapsed (the expandables
	// store), in another view context it doesn't
	if w := layoutAt(st, doc(text, fileBlock(img())), o, 600); len(w.d.imgs) != 0 {
		t.Error("the collapsed state didn't stick")
	}
	o2 := o
	o2.ViewContext = "Thread"
	if w := layoutAt(st, doc(text, fileBlock(img())), o2, 600); len(w.d.imgs) != 1 {
		t.Error("the thread's copy collapsed too")
	}
	forgetExpandable(fileKeyFor(o, "F1"))

	// image only: the line comes first
	v = layoutAt(st, doc(fileBlock(img())), Options{Channel: "C1", TS: "2.0"}, 600)
	if top := v.d.imgs[0].r.Min.Y; top != 22+4 {
		t.Errorf("image-only message: image at %d, want 26", top)
	}
	// several files, a PDF
	two := doc(fileBlock(img()), fileBlock(&rt.File{ID: "F2", Name: "b.png", IsImage: true, Thumb: &rt.Image{URL: "https://files.test/b.png", W: 400, H: 400}}))
	if pl := string(layoutAt(st, two, Options{TS: "3.0"}, 600).d.plain); pl[:7] != "2 files" {
		t.Errorf("two files: plain %q", pl)
	}
	pdf := doc(fileBlock(&rt.File{ID: "F3", Name: "report.pdf", PrettyType: "PDF"}))
	findFrag(t, &layoutAt(st, pdf, Options{TS: "4.0"}, 600).d, "PDF")

	// expand_internal_inline_imgs off: images start collapsed
	t.Cleanup(uipref.Reset)
	uipref.Set(store.Prefs{NoInternalImgs: true})
	if v := layoutAt(st, doc(fileBlock(img())), Options{TS: "5.0"}, 600); len(v.d.imgs) != 0 || len(boxesOf(&v.d, bCaretRight)) != 1 {
		t.Errorf("pref off: %d images", len(v.d.imgs))
	}
	uipref.Reset()

	// the placeholder's "Uploading…" takes the same 22px line: no jump
	// when the title replaces it
	pend := img()
	pend.Pending = true
	status := rt.Block{Kind: rt.FileStatus, Spans: []rt.Span{{Kind: rt.Text, Text: "Uploading…"}}}
	p := layoutAt(st, doc(status, fileBlock(pend)), Options{TS: "6.0"}, 600)
	f := layoutAt(st, doc(fileBlock(img())), Options{TS: "6.1"}, 600)
	if p.d.imgs[0].r != f.d.imgs[0].r || len(boxesOf(&p.d, bCaret)) != 0 {
		t.Errorf("placeholder image %v, final %v (want the same box); placeholder carets %d", p.d.imgs[0].r, f.d.imgs[0].r, len(boxesOf(&p.d, bCaret)))
	}
	if p.d.imgs[0].alpha != 0.5 || len(p.d.spinners) != 1 || p.d.spinners[0].r.Dx() != 52 {
		t.Errorf("pending tile alpha %v, spinners %+v (want .5 and a 52px spinner)", p.d.imgs[0].alpha, p.d.spinners)
	}
}

// testFileMetaCaretWithoutTS: a doc drawn without a message ts (a
// plugin's Blocks host, kit content) has no files key, so the caret flips
// the View's own state: it still collapses the files and opens them
// again.
func testFileMetaCaretWithoutTS(t *testing.T) {
	st := newTestStyle()
	f := &rt.File{ID: "F9", Name: "image.png", IsImage: true, Thumb: &rt.Image{URL: "https://files.test/n.png", W: 800, H: 400}}
	v := layoutAt(st, doc(fileBlock(f)), Options{}, 600)
	carets := boxesOf(&v.d, bCaret)
	if len(carets) != 1 || len(v.d.imgs) != 1 {
		t.Fatalf("%d carets, %d images", len(carets), len(v.d.imgs))
	}
	v.activate(v.targetAt(rectCenter(carets[0].r)), image.Point{}, nil)
	v.relayout(st, 600, 1, 1)
	right := boxesOf(&v.d, bCaretRight)
	if len(v.d.imgs) != 0 || len(right) != 1 {
		t.Fatalf("the caret didn't collapse the files: %d images, %d right carets", len(v.d.imgs), len(right))
	}
	v.activate(v.targetAt(rectCenter(right[0].r)), image.Point{}, nil)
	v.relayout(st, 600, 1, 1)
	if len(v.d.imgs) != 1 {
		t.Error("the caret didn't open them again")
	}
}

// fileKeyFor is the files' expandable in o's view: getExpandableKey("files", ts, {fileIds, viewContext}).
func fileKeyFor(o Options, ids ...string) string {
	return expandable.Key(expandable.Files, o.TS, expandable.Opts{FileIDs: ids, ViewContext: o.ViewContext})
}

// forgetExpandable drops key from the package's own store (no state).
func forgetExpandable(key string) {
	localExpander.mu.Lock()
	delete(localExpander.m, key)
	localExpander.mu.Unlock()
	localExpander.gen.Add(1)
}

// testFileSlugLabel: an inline rich_text file element draws Slack's File
// slug with its label (the file's title) beside the type icon, on the
// element's line; the element's own text isn't drawn.
func testFileSlugLabel(t *testing.T) {
	st := newTestStyle()
	m := slack.Message{TS: "1.0", Text: "x", Files: []slack.File{{ID: "F1", Name: "q3.pdf", Title: "Quarterly report", Filetype: "pdf"}},
		Blocks: json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"See "},` +
			`{"type":"file","file_id":"F1","url":"https://x.slack.com/files/U1/F1/q3.pdf","text":"ignored"}]}]}]`)}
	v := layoutAt(st, rt.FromMessage(codeRes{}, &m), Options{}, 600)
	see, label := findFrag(t, &v.d, "See"), findFrag(t, &v.d, "Quarterly")
	if label.top != see.top || label.x <= see.x {
		t.Errorf("label at (%.0f, %d), want after See on its line (%d)", label.x, label.top, see.top)
	}
	if hasFrag(&v.d, "ignored") {
		t.Error("the element's own text drew")
	}
}

// A list shared in a message is Slack's compact list entity (listcard.go):
// 62px, at most 328 wide alone, the honeycomb list thumbnail with the
// lists-filled glyph, and a click target that opens the file.
func testListFileCard(t *testing.T) {
	f := &rt.File{ID: "F0LIST00001", Title: "Launch tracker", Type: "list", PrettyType: "List"}
	v := layoutDoc(t, rt.Doc{Blocks: []rt.Block{{Kind: rt.FileBlock, File: f}}}, 900, Options{})
	r := cardBox(t, v)
	if r.Dx() != 328 || r.Dy() != 62 {
		t.Errorf("card %v, want 328x62", r)
	}
	thumb := false
	for _, b := range v.d.boxes {
		if b.kind == bFill && b.r == image.Rect(r.Min.X+13, r.Min.Y+13, r.Min.X+49, r.Min.Y+49) && b.fill == rgb(225, 155, 6) {
			thumb = true
		}
	}
	if !thumb {
		t.Error("no honeycomb-40 thumbnail at the card's padding")
	}
	glyph := false
	for _, im := range v.d.imgs {
		glyph = glyph || im.url == iconURL+"lists-filled"
	}
	if !glyph {
		t.Error("no lists-filled glyph")
	}
	opens := false
	for _, tg := range v.d.targets {
		opens = opens || (tg.kind == tFile && tg.file == f)
	}
	if !opens {
		t.Error("the card doesn't open the list")
	}
	// a narrower message keeps the card inside it
	v = layoutDoc(t, rt.Doc{Blocks: []rt.Block{{Kind: rt.FileBlock, File: f}}}, 240, Options{})
	if r := cardBox(t, v); r.Dx() > 240 || r.Dy() != 62 {
		t.Errorf("narrow card %v", r)
	}
}

// An audio card that Options.Media plays (videoplayer's audio player,
// Slack's FileAudio): the pillow is a media slot, the doc draws its frame
// and no static player under the live one; a press on the player is the
// player's and never opens the file, while the card's hover FileActions
// (Download, Share, More) draw over the player and stay the doc's.

// audioMedia plays every audio file, counting the presses its slots get.
type audioMedia struct {
	presses int
	slots   []MediaSlot
}

func (m *audioMedia) MediaTile(f *rt.File, files int, overflow bool) bool { return f.IsAudio }

func (m *audioMedia) LayoutMedia(gtx layout.Context, s MediaSlot) layout.Dimensions {
	m.slots = append(m.slots, s)
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: m, Kinds: pointer.Press})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok && e.Kind == pointer.Press {
			m.presses++
		}
	}
	defer clip.Rect(image.Rectangle{Max: gtx.Constraints.Max}).Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, m)
	return layout.Dimensions{Size: gtx.Constraints.Max}
}

func TestAudioCardSlot(t *testing.T) {
	uipref.Reset()
	f := &rt.File{ID: "F7", Mode: "hosted", IsAudio: true, Name: "a.mp3", Type: "mp3", DurationMS: 154000, Size: 900 << 10, Permalink: "https://x.test/F7"}
	h := &actHandler{}
	m := &audioMedia{}
	hs := &harness{st: newTestStyle(), v: New(doc(fileBlock(f)), Options{Media: m}), h: h, w: 600}
	hs.frame()
	if len(hs.v.d.media) != 1 || len(hs.v.d.bars) != 1 {
		t.Fatalf("%d media slots, %d bars; want the card as one of each", len(hs.v.d.media), len(hs.v.d.bars))
	}
	slot := hs.v.d.media[0].r
	if card := hs.v.d.bars[0].card; card != slot {
		t.Errorf("the FileActions' card %v, the slot %v", card, slot)
	}
	if slot.Dx() != 426 || slot.Dy() != 92 {
		t.Errorf("slot %v, want Slack's 426×92 card", slot)
	}
	for _, b := range hs.v.d.boxes {
		if b.kind == bCircle || b.kind == bPlay {
			t.Errorf("the doc drew a static play button %v under the player", b.r)
		}
	}
	if len(m.slots) == 0 || m.slots[len(m.slots)-1].File != f {
		t.Fatal("Media drew no slot for the card")
	}

	// a press on the player is the player's, not the file's
	pp := f32.Pt(float32(slot.Min.X+30), float32(slot.Min.Y+30))
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pp})
	hs.send(press(pp, time.Second), release(pp, time.Second+20*time.Millisecond))
	if m.presses != 1 {
		t.Errorf("the player got %d presses, want 1", m.presses)
	}
	if len(h.recHandler.files) != 0 {
		t.Error("a press on the player opened the file")
	}

	// hovered, the FileActions show and take their own clicks
	rs := hs.v.FileActionRects()
	if len(rs) == 0 {
		t.Fatal("no FileActions while the card is hovered")
	}
	last := rs[len(rs)-1]
	p := rectCenter(last.R)
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
	hs.send(press(p, 2*time.Second), release(p, 2*time.Second+20*time.Millisecond))
	if len(h.acts) != 1 || h.acts[0] != last.Action || h.files[0] != f {
		t.Errorf("actions %v, want %v on the card's file", h.acts, last.Action)
	}
	if len(h.recHandler.files) != 0 {
		t.Error("a FileActions button opened the file")
	}

	// without Media the same card is the static one, and opens the file
	h2 := &actHandler{}
	hs2 := newHarness(doc(fileBlock(f)), h2)
	hs2.w = 600
	hs2.frame()
	if len(hs2.v.d.media) != 0 {
		t.Errorf("%d media slots with no Media", len(hs2.v.d.media))
	}
	card := hs2.v.d.bars[0].card
	cp := f32.Pt(float32(card.Min.X+30), float32(card.Min.Y+30))
	hs2.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: cp})
	hs2.send(press(cp, time.Second), release(cp, time.Second+20*time.Millisecond))
	if len(h2.recHandler.files) != 1 {
		t.Errorf("the static card's click opened %d files, want 1", len(h2.recHandler.files))
	}
}

// A voice clip's flat row is a slot too, 426×60, with no FileActions
// (MessageFile shows none for an audio message).
func TestAudioClipSlot(t *testing.T) {
	uipref.Reset()
	f := &rt.File{ID: "F8", Mode: "hosted", IsAudio: true, Subtype: "slack_audio", Name: "audio_message.webm", DurationMS: 5000, Waveform: []int{10, 50, 90, 40}}
	m := &audioMedia{}
	hs := &harness{st: newTestStyle(), v: New(doc(fileBlock(f)), Options{Media: m, CompactFiles: true}), h: &actHandler{}, w: 600}
	hs.frame()
	if len(hs.v.d.media) != 1 {
		t.Fatalf("%d media slots", len(hs.v.d.media))
	}
	if r := hs.v.d.media[0].r; r != image.Rect(0, 0, 426, 60) {
		t.Errorf("the clip's slot %v, want (0,0)-(426,60)", r)
	}
	if len(hs.v.d.bars) != 0 {
		t.Errorf("%d FileActions on a voice clip", len(hs.v.d.bars))
	}
	for _, b := range hs.v.d.boxes {
		if b.kind == bCircle || b.kind == bPlay {
			t.Errorf("the doc drew a static play button %v under the player", b.r)
		}
	}
}

// A generic file still uploading (Karim's .exe, "no indicator?") draws
// Slack's PendingFilesSpinner: a 16px spinner on a round background at
// the pillow's top right, 8px out, not at the pillow's .5, with the
// tooltip that says how the upload goes; a gallery image keeps its own
// centred spinner and gets none.
func TestPendingGenericFileSpinner(t *testing.T) {
	st := newTestStyle()
	f := &rt.File{ID: "F0PEND0001", Name: "game_scarlett_master.exe", Type: "exe", PrettyType: "Windows Application", Mode: "hosted", Pending: true, Percent: 42}
	v := New(doc(fileBlock(f)), Options{})
	ops := new(op.Ops)
	v.Layout(testGtx(ops, 600), st, nil)
	if len(v.d.pendSpins) != 1 {
		t.Fatalf("%d pending spinners, want 1", len(v.d.pendSpins))
	}
	s := v.d.pendSpins[0]
	if s.r.Dx() != 16 || s.r.Dy() != 16 {
		t.Errorf("the spinner is %v, want InfiniteSpinner medium (16px)", s.r)
	}
	if s.tip != "Uploading… 42%" {
		t.Errorf("tooltip %q", s.tip)
	}
	if card := fileCardRect(v); s.r.Max.X != card.Max.X+8 || s.r.Min.Y != card.Min.Y-8 {
		t.Errorf("the spinner is %v for the card %v, want top -8px, right -8px", s.r, card)
	}
	found := false
	for _, sp := range v.d.spinners {
		found = found || sp.r == s.r
	}
	if !found {
		t.Error("no InfiniteSpinner drawn in the spinner's box")
	}
	for _, b := range v.d.boxes {
		if b.kind == bCircle && b.r == s.r && b.fill.A != 0xff {
			t.Errorf("the spinner's background is at alpha %d: faded with the pillow", b.fill.A)
		}
	}
	// the tooltip shows while the pointer is on it
	c := s.r.Min.Add(s.r.Max).Div(2)
	v.pointerAt(testGtx(ops, 600), st, f32.Pt(float32(c.X), float32(c.Y)))
	if v.spinHot != 1 {
		t.Errorf("hovering the spinner: spinHot %d", v.spinHot)
	}
	for p, want := range map[int]string{0: "Waiting to upload…", 98: "Uploading… 98%", 99: "Processing…"} {
		if got := pendingSpinnerTip(p); got != want {
			t.Errorf("pendingSpinnerTip(%d) = %q, want %q", p, got, want)
		}
	}

	// an image still uploading: the tile's own spinner, no corner one
	img := &rt.File{ID: "F0PEND0002", Name: "a.png", IsImage: true, Pending: true, Percent: 10, Thumb: &rt.Image{URL: "https://files.test/a.png", W: 100, H: 80}}
	v = New(doc(fileBlock(img)), Options{})
	ops.Reset()
	v.Layout(testGtx(ops, 600), st, nil)
	if len(v.d.pendSpins) != 0 {
		t.Errorf("a pending image has %d corner spinners", len(v.d.pendSpins))
	}
}

// Each pending generic pillow gets its PendingFilesSpinner wherever it is
// laid out: two or more in FileGallery's pillow grid (the grid skipped
// the pending drawing: no spinner, at full opacity) and a single one as
// a MessageFile component (a theme or plugin stylesheet, a patch).
func TestPendingSpinnerInGridAndComponent(t *testing.T) {
	st := newTestStyle()
	a := &rt.File{ID: "F0PEND0003", Name: "a.exe", Type: "exe", Mode: "hosted", Pending: true, Percent: 10}
	b := &rt.File{ID: "F0PEND0004", Name: "b.zip", Type: "zip", Mode: "hosted", Pending: true, Percent: 60}
	v := New(doc(fileBlock(a), fileBlock(b)), Options{})
	ops := new(op.Ops)
	v.Layout(testGtx(ops, 600), st, nil)
	if len(v.d.pendSpins) != 2 {
		t.Fatalf("two pending pillows in a grid: %d spinners, want 2", len(v.d.pendSpins))
	}
	if v.d.pendSpins[0].tip != "Uploading… 10%" || v.d.pendSpins[1].tip != "Uploading… 60%" {
		t.Errorf("tooltips %q, %q", v.d.pendSpins[0].tip, v.d.pendSpins[1].tip)
	}
	faded := 0
	for _, o := range v.d.overlayIcons {
		if o.art && o.alpha == 0.5 {
			faded++
		}
	}
	if faded != 2 {
		t.Errorf("%d of the grid's icons at .5, want both", faded)
	}

	slackc.SetPatched([]string{"MessageFile"})
	t.Cleanup(func() { slackc.SetPatched(nil) })
	v = New(doc(fileBlock(a)), Options{TS: "1.2", Channel: "C9"})
	ops.Reset()
	v.Layout(testGtx(ops, 600), st, nil)
	if len(v.d.pendSpins) != 1 {
		t.Fatalf("a pending pillow as a MessageFile component: %d spinners, want 1", len(v.d.pendSpins))
	}
}

// Snippets (snippet.go). Synthetic documents only: the server's
// CodeMirror highlight in the theme's colours, light and dark; collapsed,
// expanding and expanded; the pill, the truncation note; what a click on
// each does.

// cmHTML is Slack's server highlight around lines (each line's HTML).
func cmHTML(lines ...string) string {
	var b strings.Builder
	b.WriteString(`<div class="CodeMirror cm-s-default CodeMirrorServer"><div class="CodeMirror-code">`)
	for _, l := range lines {
		b.WriteString("\n<div><pre>" + l + "</pre></div>")
	}
	b.WriteString("\n</div></div>")
	return b.String()
}

func fibSnippet() *rt.File {
	return &rt.File{ID: "F0SNIP", Name: "fib.py", Type: "python", Mode: "snippet", IsSnippet: true, Lines: 3, Permalink: "https://x.test/F0SNIP",
		Highlight: rt.ParseCodeMirror(cmHTML(
			`<span class="cm-keyword">def</span> <span class="cm-def">fib</span>(<span class="cm-variable">n</span>): <span class="cm-comment">#doc</span>`,
			`    <span class="cm-keyword">return</span> <span class="cm-string">"str"</span> <span class="cm-number">42</span> <span class="cm-bracket">[]</span>`,
			`<span class="cm-variable cm-property">obj</span>`))}
}

func fragCol(t *testing.T, d *display, s string) (color.NRGBA, rt.Style) {
	t.Helper()
	f := findFrag(t, d, s)
	return f.col, f.style
}

// TestSnippetHighlight: the spans take cm-s-default's colours in light
// mode and cm-s-yonce's in dark, the server root's cm-s-default filling
// in what yonce leaves (a bracket); untokened text is the pane's text.
func TestSnippetHighlight(t *testing.T) {
	for _, c := range []struct {
		dark bool
		want map[string]color.NRGBA
		ital map[string]bool
	}{
		{false, map[string]color.NRGBA{"def": rgb(0x77, 0x00, 0x88), "fib": rgb(0, 0, 0xff), "#doc": rgb(0xaa, 0x55, 0),
			`"str"`: rgb(0xaa, 0x11, 0x11), "42": rgb(0x11, 0x66, 0x44), "[]": rgb(0x99, 0x99, 0x77)},
			map[string]bool{"#doc": false}},
		{true, map[string]color.NRGBA{"def": rgb(0, 0xa7, 0xaa), "fib": rgb(0x98, 0xe3, 0x42), "#doc": rgb(0x69, 0x6d, 0x70),
			`"str"`: rgb(0xe6, 0xdb, 0x74), "42": rgb(0xa0, 0x6f, 0xca), "[]": rgb(0x99, 0x99, 0x77), "obj": rgb(0xd1, 0xd2, 0xd3)},
			map[string]bool{"#doc": true, "obj": true}},
	} {
		st := newTestStyle()
		if c.dark {
			st.SetPalette(DarkPalette())
		}
		v := layoutAt(st, doc(fileBlock(fibSnippet())), Options{CompactFiles: true}, 600)
		for s, want := range c.want {
			if col, _ := fragCol(t, &v.d, s); col != want {
				t.Errorf("dark %v: %q is %v, want %v", c.dark, s, col, want)
			}
		}
		for s, it := range c.ital {
			if _, sty := fragCol(t, &v.d, s); (sty&rt.Italic != 0) != it {
				t.Errorf("dark %v: %q italic %v, want %v", c.dark, s, sty&rt.Italic != 0, it)
			}
		}
		if col, _ := fragCol(t, &v.d, "("); col != st.Palette.Text {
			t.Errorf("dark %v: plain text %v, want the pane's %v", c.dark, col, st.Palette.Text)
		}
		if got := string(v.d.plain); !strings.Contains(got, `def fib(n): #doc`+"\n"+`    return "str" 42 []`+"\n"+`obj`) {
			t.Errorf("dark %v: plain %q", c.dark, got)
		}
	}
	// the cascade: yonce's two-class rules beat its one-class ones
	th := map[string]bool{"cm-s-yonce": true, "cm-s-default": true}
	if lk := cmLookOf([]string{"cm-type cm-def"}, th); lk.col != rgb(0xfc, 0x43, 0x84) || lk.italic || !lk.underline {
		t.Errorf("yonce .cm-type.cm-def %+v", lk)
	}
	if lk := cmLookOf([]string{"cm-tag cm-bracket"}, th); lk.col != rgb(0xd1, 0xd2, 0xd3) {
		t.Errorf("yonce .cm-tag.cm-bracket %+v", lk)
	}
	if lk := cmLookOf([]string{"cm-header"}, map[string]bool{"cm-s-default": true}); lk.col != rgb(0, 0, 0xff) || !lk.bold {
		t.Errorf("default .cm-header %+v", lk)
	}
	if lk := cmLookOf([]string{"cm-string", "cm-link"}, map[string]bool{"cm-s-default": true}); lk.col != rgb(0, 0, 0xcc) || !lk.underline {
		t.Errorf("a link in a string %+v", lk)
	}
}

// TestSnippetCollapsed: an expandable snippet (lines_more) is cut at
// 200px under the fade; hovering shows "Show more (N lines)" centred on
// it; a click anywhere on it asks to expand (fetchAndExpand); a short
// snippet has no pill and a click on it does nothing.
func TestSnippetCollapsed(t *testing.T) {
	var lines []string
	for i := 0; i < 30; i++ {
		lines = append(lines, `<span class="cm-keyword">let</span> v`+strconv.Itoa(i)+` = 1;`)
	}
	f := &rt.File{ID: "F0LONG", Name: "long.js", Mode: "snippet", IsSnippet: true, Lines: 42, LinesMore: 12, Highlight: rt.ParseCodeMirror(cmHTML(lines...))}
	h := &actHandler{}
	hs := newHarness(doc(fileBlock(f)), h)
	hs.w = 600
	hs.v.SetOptions(Options{CompactFiles: true}) // no meta line over it
	hs.frame()
	if hs.v.d.size.Y != 1+200+1 {
		t.Errorf("collapsed height %d", hs.v.d.size.Y)
	}
	if len(hs.v.d.pills) != 1 {
		t.Fatalf("%d pills", len(hs.v.d.pills))
	}
	pl := hs.v.d.pills[0]
	if !pl.more || pl.label != "Show more (42 lines)" || pl.btn.Dy() != 24 || pl.btn.Min.Y+12 != 1+100 {
		t.Errorf("pill %+v", pl)
	}
	if mid := (pl.btn.Min.X + pl.btn.Max.X) / 2; mid < 299 || mid > 301 {
		t.Errorf("the pill isn't centred: %v", pl.btn)
	}
	p := f32.Pt(80, 150) // on the code, under the fade
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
	if hit := hs.v.HitAt(p); hit.Kind != HitFile || hit.File != f {
		t.Errorf("right-click target %+v, want the file", hit)
	}
	hs.send(press(p, time.Second), release(p, time.Second+20*time.Millisecond))
	if len(h.acts) != 1 || h.acts[0] != FileShowMore || h.files[0] != f {
		t.Fatalf("a click on the collapsed snippet: %v", h.acts)
	}
	if len(h.recHandler.files) != 0 {
		t.Error("the click opened the file")
	}

	short := fibSnippet()
	h = &actHandler{}
	hs = newHarness(doc(fileBlock(short)), h)
	hs.w = 600
	hs.v.SetOptions(Options{CompactFiles: true})
	hs.frame()
	if len(hs.v.d.pills) != 0 || len(boxesOf(&hs.v.d, bFade)) != 0 {
		t.Errorf("a short snippet: %d pills", len(hs.v.d.pills))
	}
	p = center(findFrag(t, &hs.v.d, "fib"))
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
	hs.send(press(p, time.Second), release(p, time.Second+20*time.Millisecond))
	if len(h.acts) != 0 || len(h.recHandler.files) != 0 || len(h.recHandler.urls) != 0 {
		t.Errorf("a click on a short snippet: actions %v, files %d, urls %v", h.acts, len(h.recHandler.files), h.recHandler.urls)
	}
	if hit := hs.v.HitAt(p); hit.Kind != HitFile || hit.File != short {
		t.Errorf("the short snippet's right-click target %+v", hit)
	}
}

// TestSnippetExpanded: expanded, the snippet draws its fetched content in
// full with "Show less" 12px off its bottom and Collapse first in its
// FileActions; cut for display, the note under it links the file;
// expanding, the pill is the spinner.
func TestSnippetExpanded(t *testing.T) {
	var lines []string
	for i := 0; i < 30; i++ {
		lines = append(lines, `<span class="cm-keyword">let</span> v`+strconv.Itoa(i)+` = 1;`)
	}
	f := &rt.File{ID: "F0LONG", Name: "long.js", Mode: "snippet", IsSnippet: true, Lines: 30, LinesMore: 25, Permalink: "https://x.test/F0LONG",
		Highlight: rt.ParseCodeMirror(cmHTML(lines[:5]...)), Expanded: true, Content: rt.ParseCodeMirror(cmHTML(lines...)), ContentTruncated: true}
	h := &actHandler{}
	hs := newHarness(doc(fileBlock(f)), h)
	hs.w = 600
	hs.v.SetOptions(Options{CompactFiles: true})
	hs.frame()
	findFrag(t, &hs.v.d, "v29")
	note := findFrag(t, &hs.v.d, "truncated")
	code := 1 + 4 + 30*20 + 4
	if note.top < code {
		t.Errorf("the note at %d, the code ends at %d", note.top, code)
	}
	if h := hs.v.d.size.Y; h != code+1+4+19+4+1 {
		t.Errorf("height %d, want %d", h, code+1+4+19+4+1)
	}
	link := findFrag(t, &hs.v.d, "full")
	if tg := hs.v.d.targets[link.target]; tg.kind != tLink || tg.url != f.Permalink {
		t.Errorf("see it in full: %+v", tg)
	}
	pl := hs.v.d.pills[0]
	if pl.more || pl.label != "Show less" || pl.btn.Max.Y != code-12 {
		t.Errorf("pill %+v (code ends at %d)", pl, code)
	}
	if acts := actNames(hs.v.d.bars[0].btns); !strings.HasPrefix(acts, "Collapse Download") {
		t.Errorf("FileActions %s", acts)
	}
	p := rectCenter(pl.btn)
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
	hs.send(press(p, time.Second), release(p, time.Second+20*time.Millisecond))
	if len(h.acts) != 1 || h.acts[0] != FileShowLess {
		t.Errorf("Show less: %v", h.acts)
	}

	f.Expanded, f.Expanding, f.Content = false, true, nil
	hs.v.Set(doc(fileBlock(f)), Options{CompactFiles: true})
	hs.frame()
	if pl := hs.v.d.pills[0]; !pl.expanding || pl.btn.Dx() != 16 || pl.btn.Dy() != 16 {
		t.Errorf("expanding: %+v", pl)
	}
	if hs.v.d.size.Y != 1+4+5*20+4+1 {
		t.Errorf("expanding: height %d, want the preview's", hs.v.d.size.Y)
	}
}

// spinFills is spinPrim.noMargin (red branches stub it: false).
func spinFills(s spinPrim) bool { return s.noMargin }
