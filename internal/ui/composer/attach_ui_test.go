package composer

import (
	"image"
	"image/color"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	vclip "github.com/some-du6e/clack/internal/clip"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/localimg"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// The fallback file browser counts a double click only on one entry: a
// folder opens on its first click, so a double click's second click lands
// on whatever entry the folder's listing (or a list that scrolled) puts
// under the pointer, and the window counts that click as 2. It used to
// attach that file and close the dialog.
func TestAttBrowserDoubleClickNeedsOneEntry(t *testing.T) {
	b := &attBrowser{sel: map[string]bool{}}
	b.entries = []attEntry{{name: "sub", path: "/x/sub", dir: true}}
	if b.doubleClicked(0, 1) {
		t.Error("a first click counted as a double click")
	}
	b.entries = []attEntry{{name: "a.txt", path: "/x/sub/a.txt"}} // the folder's listing
	if b.doubleClicked(0, 2) {
		t.Error("the folder's second click, on the listing's file, double-clicked the file")
	}
	// a double click on the file itself
	if b.doubleClicked(0, 1) || !b.doubleClicked(0, 2) {
		t.Error("a double click on one file didn't count")
	}
}

// fileMeta is files.info's answer for a draft's file as loadMeta passes it
// on (its mimetype too).
func fileMeta(name, mime string) *attMeta { return &attMeta{name: name, mime: mime} }

// A pending file's type (its mimetype, and the File a plugin renaming it
// gets) is its File's as Slack's client holds it: a clip's the recorder's
// audio/mp4, any other the type Chromium gives its name, here on an OS that
// types .py and nothing else. Go's mime table, which it was, gave a .js
// "text/javascript; charset=utf-8".
func TestAttachmentFileTypes(t *testing.T) {
	defer slack.SetPlatformMimeTypes(func(ext string) (string, bool) { return "text/x-python-script", ext == "py" })()
	a := newAttachments(&attFakeHost{})
	want := map[string]string{
		"BlockKitSend (2).js": "text/javascript",
		"notes.txt":           "text/plain",
		"script.py":           "text/x-python-script",
		"main.go":             "",
		"audio_message.m4a":   "audio/mp4",
	}
	for _, n := range []string{"BlockKitSend (2).js", "notes.txt", "script.py", "main.go"} {
		if !a.add(n, []byte("x")) {
			t.Fatalf("%s: not attached", n)
		}
	}
	if !a.addClip(vclip.File{Name: "audio_message.m4a", Mime: "audio/mp4", Subtype: "slack_audio", Data: []byte("clip")}) {
		t.Fatal("the clip wasn't attached")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.chips) != len(want) {
		t.Fatalf("%d chips, want %d", len(a.chips), len(want))
	}
	for _, c := range a.chips {
		if got := c.pendingLocked().Mimetype; got != want[c.name] {
			t.Errorf("%s: pending file mimetype %q, want %q", c.name, got, want[c.name])
		}
		if got := attFileType(c.name, c.mime()); got != want[c.name] {
			t.Errorf("%s: attFileType %q, want %q", c.name, got, want[c.name])
		}
		// a plugin's rename (AnonymiseFileNames) leaves the File's type
		name := c.name
		c.name = "renamed.bin"
		if got := c.pendingLocked().Mimetype; got != want[name] {
			t.Errorf("%s renamed renamed.bin: pending file mimetype %q, want the File's %q", name, got, want[name])
		}
		c.name = name
	}
}

// The OS is asked once per file, as it's attached, never under
// attachments.mu (the registry, UTType or the XDG database can be slow,
// and the UI goroutine takes the lock every frame), and never again for
// what the frames read: the gallery's views and the plugins' pending files.
func TestAttachmentTypeLookedUpOnce(t *testing.T) {
	a := newAttachments(&attFakeHost{})
	var lookups, underLock atomic.Int32
	defer slack.SetPlatformMimeTypes(func(ext string) (string, bool) {
		lookups.Add(1)
		// held by whoever asked, the lock stays taken; another goroutine's
		// (a prepare ending) lets go at once
		for i := 0; ; i++ {
			if a.mu.TryLock() {
				a.mu.Unlock()
				break
			}
			if i == 100 {
				underLock.Add(1)
				break
			}
			time.Sleep(time.Millisecond)
		}
		return "text/x-" + ext, true
	})()
	names := []string{"a.py", "b.go", "c.rs", "d.kt"}
	for _, n := range names {
		if !a.add(n, []byte("x")) {
			t.Fatalf("%s: not attached", n)
		}
	}
	if got := lookups.Load(); got != int32(len(names)) {
		t.Errorf("%d OS lookups attaching %d files, want one each", got, len(names))
	}
	for f := 0; f < 120; f++ { // two seconds of frames
		a.mu.Lock()
		for _, c := range a.chips {
			_ = c.fileTypeLocked()
			_ = c.pendingLocked()
		}
		a.mu.Unlock()
	}
	if got := lookups.Load(); got != int32(len(names)) {
		t.Errorf("%d OS lookups after 120 frames, want the %d the files made", got, len(names))
	}
	if n := underLock.Load(); n != 0 {
		t.Errorf("%d OS lookups ran under attachments.mu", n)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, c := range a.chips {
		if want := "text/x-" + names[i][2:]; c.fileTypeLocked() != want {
			t.Errorf("%s: type %q, want the OS's %q", c.name, c.fileTypeLocked(), want)
		}
	}
}

// A draft's file restored from the server has the server's mimetype, as
// Slack's restored file does; one the draft named by id alone has it once
// files.info answers (it had the type of nothing while it loaded, and
// kept it), else the type its name gives.
func TestRestoredDraftFileTypes(t *testing.T) {
	defer slack.SetPlatformMimeTypes(nil)()
	a := newAttachments(&attFakeHost{})
	a.restoreFiles([]core.DraftFile{
		{ID: "F0FAKEDRAFT1", Name: "deck.key", Mimetype: "application/x-iwork-keynote-sffkey"},
		{ID: "F0FAKEDRAFT2", Name: "notes.txt"},
	})
	loading := &attChip{id: int(attNextID.Add(1)), name: "F0FAKEDRAFT3", loading: true, prepared: &core.PreparedUpload{ID: "F0FAKEDRAFT3"}}
	idOnly := &attChip{id: int(attNextID.Add(1)), name: "F0FAKEDRAFT4", loading: true, prepared: &core.PreparedUpload{ID: "F0FAKEDRAFT4"}}
	a.mu.Lock()
	a.chips = append(a.chips, loading, idOnly)
	if got := loading.pendingLocked().Mimetype; got != "" {
		t.Errorf("a file still loading: mimetype %q, want none yet", got)
	}
	a.mu.Unlock()
	a.metaDone(loading, fileMeta("report.pdf", "application/x-server-pdf"), true)
	a.metaDone(idOnly, fileMeta("table.csv", ""), true)
	want := map[string]string{
		"deck.key":   "application/x-iwork-keynote-sffkey", // the draft's own
		"notes.txt":  "text/plain",                         // none in the draft: its name's
		"report.pdf": "application/x-server-pdf",           // files.info's
		"table.csv":  "text/csv",                           // none in files.info: its name's
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.chips) != len(want) {
		t.Fatalf("%d chips, want %d", len(a.chips), len(want))
	}
	for _, c := range a.chips {
		if got := c.pendingLocked().Mimetype; got != want[c.name] {
			t.Errorf("%s: pending file mimetype %q, want %q", c.name, got, want[c.name])
		}
	}
}

// A chip's icon is the svgicon getSVGIconType picks for the File being
// uploaded, by its MIME type (getFileTypeFromMimeType) where Slack has an
// svgicon for that type, else generic: an .exe is Slack's generic blue
// page (Karim, 2026-11-23: "Slack's blue file icon vs our EXE tile"), as a
// .docx is before the server names its filetype; a recorded clip goes by
// its subtype. Every name is drawable art.
func TestAttIconArt(t *testing.T) {
	for _, c := range []struct {
		sub, mime, typ, art string
	}{
		{"", "application/x-msdownload", "generic", "fileicon-generic"},
		{"", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "generic", "fileicon-generic"},
		{"", "application/pdf", "pdf", "fileicon-file-pdf"},
		{"", "application/zip", "zip", "fileicon-archive"},
		{"", "application/vnd.ms-excel", "csv", "fileicon-file-excel"},
		{"", "text/plain", "text", "fileicon-file-snippet"},
		{"", "text/javascript", "generic", "fileicon-generic"}, // javascript is a known type, but G40A has no icon for it
		{"", "audio/mpeg", "audio", "fileicon-file-audio"},
		{"", "video/mp4", "mp4", "fileicon-file-video"},
		{"", "image/png", "png", "fileicon-file-image"},
		{"", "image/jpeg", "generic", "fileicon-generic"}, // "jpeg" isn't one of the known types; "image" has no icon
		{"slack_audio", "audio/webm", "audio", "fileicon-file-audio"},
		{"slack_video", "video/webm", "video", "fileicon-file-video"},
		{"", "", "generic", "fileicon-generic"},
	} {
		typ := attSVGType(c.sub, c.mime)
		art := richview.FileIconArt(&richtext.File{Type: typ})
		if typ != c.typ || art != c.art {
			t.Errorf("subtype %q, MIME %q: type %q art %q, want %q %q", c.sub, c.mime, typ, art, c.typ, c.art)
		}
		if !icons.HasArt(art) {
			t.Errorf("%q isn't registered art", art)
		}
	}
	// a file restored from a draft is Slack's file object (files.info): its
	// own filetype picks the icon, whatever its name's MIME type says
	for _, c := range []struct {
		f   richtext.File
		art string
	}{
		{richtext.File{Type: "docx"}, "fileicon-file-word"},
		{richtext.File{Type: "binary"}, "fileicon-binary"},
		{richtext.File{Type: "zip"}, "fileicon-archive"},
	} {
		f := c.f
		v := attView{c: &attChip{}, typ: "application/x-msdownload", server: &f}
		if got := attIconArt(v); got != c.art {
			t.Errorf("restored %q: art %q, want %q", c.f.Type, got, c.art)
		}
	}
}

// Synthetic fixtures only.

// galleryDrawn lays a's gallery out once (900px wide, 1px a dp) and
// returns what it drew.
func galleryDrawn(t *testing.T, a *attachments) cardDrawn {
	t.Helper()
	var d cardDrawn
	prev := theme.DrawHook
	theme.DrawHook = func(s string) { d.texts = append(d.texts, s) }
	stop := recordDraws(func(r image.Rectangle, col color.NRGBA) { d.boxes = append(d.boxes, drawnBox{r, col}) },
		func(n string) { d.icons = append(d.icons, n) })
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(900, 600)}, Now: time.Now()}
	a.Layout(gtx)
	stop()
	theme.DrawHook = prev
	return d
}

// A file restored with a draft (drafts.list's file objects, an edited
// message's files) is the store's file in Slack (draftComposerFiles), so
// maybeRenderImageFile draws it by the file object (CDN build bv1-13,
// boot-shared tTyz): a .docx's card has Word's svgicon, not the generic
// page its long MIME subtype gives; a canvas's card has QuipIcon's tile; a
// playable video is DraftVideoFile, a 62px tile under the 20% black
// overlay and play-filled; a playable audio file is PendingFile's
// FileAudio, the 184px mini player in its pillow, no card.
func TestRestoredChipsDrawTheirFile(t *testing.T) {
	defer slack.SetPlatformMimeTypes(nil)()
	docx := "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	a := newAttachments(&slickHost{th: theme.New(false)})
	a.restoreFiles([]core.DraftFile{{ID: "F0FAKEDOCX1", Name: "plan.docx", Mimetype: docx, PrettyType: "Word Document", Size: 1200,
		File: &richtext.File{ID: "F0FAKEDOCX1", Name: "plan.docx", Mime: docx, Type: "docx", Mode: "hosted", PrettyType: "Word Document"}}})
	if d := galleryDrawn(t, a); !d.drewIcon("fileicon-file-word") || d.drewIcon("fileicon-generic") || !d.drew("plan.docx") {
		t.Errorf("a restored .docx drew icons %q and %q, want its card with Word's svgicon", d.icons, d.texts)
	}

	a = newAttachments(&slickHost{th: theme.New(false)})
	a.restoreFiles([]core.DraftFile{{ID: "F0FAKECANV1", Name: "Roadmap", Title: "Roadmap", PrettyType: "Canvas",
		File: &richtext.File{ID: "F0FAKECANV1", Name: "Roadmap", Type: "quip", Mode: "quip", PrettyType: "Canvas"}}})
	d := galleryDrawn(t, a)
	if d.tiles(attIconPx, attIconPx, rgb(0x1cb6eb)) != 1 || !d.drewIcon("canvas-content-filled") || d.drewIcon("fileicon-file-text-quip") {
		t.Errorf("a restored canvas drew icons %q, boxes %v: want QuipIcon's lagoon-40 tile and canvas-content-filled", d.icons, d.boxes)
	}

	a = newAttachments(&slickHost{th: theme.New(false)})
	a.restoreFiles([]core.DraftFile{{ID: "F0FAKEVID01", Name: "demo.mp4", Mimetype: "video/mp4", PrettyType: "MPEG 4 Video",
		File: &richtext.File{ID: "F0FAKEVID01", Name: "demo.mp4", Mime: "video/mp4", Type: "mp4", Mode: "hosted", IsVideo: true,
			Thumb: &richtext.Image{URL: "https://files.example.test/demo_thumb_video.jpg", W: 1280, H: 720}}}})
	d = galleryDrawn(t, a)
	if d.tiles(attChipH, attChipH, color.NRGBA{A: 0x33}) != 1 || !d.drewIcon(icons.Slack("play-filled")) || d.drew("demo.mp4") || d.drewIcon("fileicon-file-video") {
		t.Errorf("a restored video drew icons %q, texts %q, boxes %v: want DraftVideoFile's 62px tile, its overlay and play-filled, no card", d.icons, d.texts, d.boxes)
	}
	a.mu.Lock()
	poster := a.chips[0].thumbURL
	a.mu.Unlock()
	if poster != "https://files.example.test/demo_thumb_video.jpg" {
		t.Errorf("the restored video's thumb is %q, want its poster (thumb_video)", poster)
	}

	a = newAttachments(&slickHost{th: theme.New(false)})
	a.restoreFiles([]core.DraftFile{{ID: "F0FAKEAUD01", Name: "memo.mp3", Mimetype: "audio/mpeg", PrettyType: "MP3",
		File: &richtext.File{ID: "F0FAKEAUD01", Name: "memo.mp3", Mime: "audio/mpeg", Type: "mp3", Mode: "hosted", IsAudio: true,
			DurationMS: 65_000, Waveform: []int{10, 40, 80, 40, 10}}}})
	d = galleryDrawn(t, a)
	if d.pills(attClipW, attChipH) != 1 || !d.drew("1:05") || d.drew("memo.mp3") || d.drewIcon("fileicon-file-audio") {
		t.Errorf("a restored mp3 drew icons %q, texts %q, boxes %v: want the mini player's %dpx pillow and its 1:05, no card", d.icons, d.texts, d.boxes, attClipW)
	}
}

// A video uploaded this session is PendingVideoFile (isPendingVideoFile:
// Chromium's File.type starts with video/), whatever its type's svgicon:
// a 62px tile, its frame or (before one) the placeholder's black, under
// play-filled; a webm is no longer a card with the generic page.
func TestPendingVideoChip(t *testing.T) {
	defer slack.SetPlatformMimeTypes(nil)()
	a := newAttachments(&slickHost{th: theme.New(false)})
	if !a.add("screen recording.webm", []byte("not really a webm")) {
		t.Fatal("not attached")
	}
	d := galleryDrawn(t, a)
	if d.tiles(attChipH, attChipH, color.NRGBA{A: 0xff}) != 1 || !d.drewIcon(icons.Slack("play-filled")) || d.drew("screen recording.webm") || d.drewIcon("fileicon-generic") {
		t.Errorf("a webm drew icons %q, texts %q, boxes %v: want PendingVideoFile's black 62px tile and play-filled, no card", d.icons, d.texts, d.boxes)
	}
	// an mp3 uploaded this session is the File, not a playable file
	// object: a card with its type's svgicon
	a = newAttachments(&slickHost{th: theme.New(false)})
	if !a.add("memo.mp3", []byte("not really an mp3")) {
		t.Fatal("not attached")
	}
	if d := galleryDrawn(t, a); !d.drewIcon("fileicon-file-audio") || !d.drew("memo.mp3") || d.pills(attCardW, attChipH) != 1 {
		t.Errorf("an mp3 drew icons %q, texts %q: want its card with file-audio", d.icons, d.texts)
	}
}

// A file card's icon sits 13px in (c-pillow_file's 1px border and 12px
// padding) and its text 12px after it: the tile a non-existent file's
// card draws is at x 13.
func TestFileCardInset(t *testing.T) {
	a := newAttachments(&slickHost{th: theme.New(false)})
	a.mu.Lock()
	a.chips = append(a.chips, &attChip{id: int(attNextID.Add(1)), name: "F0FAKEGONE1", gone: true, prepared: &core.PreparedUpload{ID: "F0FAKEGONE1"}})
	a.mu.Unlock()
	d := galleryDrawn(t, a)
	want := image.Rect(13, 13, 13+attIconPx, 13+attIconPx)
	found := false
	for _, b := range d.boxes {
		if b.r == want && b.col == rgb(0xdddddd) {
			found = true
		}
	}
	if !found {
		t.Errorf("the card's exception tile isn't at %v: boxes %v", want, d.boxes)
	}
}

// lightboxHost records the image viewer's openings.
type lightboxHost struct {
	slickHost
	opened   []richtext.Image
	overlays []popups.Overlay
}

func (h *lightboxHost) OpenLightbox(img richtext.Image, _ core.Message) {
	h.opened = append(h.opened, img)
}

// ShowOverlay records the pending file viewer (popups.NewPendingViewer)
// with the image it shows.
func (h *lightboxHost) ShowOverlay(o popups.Overlay) {
	h.overlays = append(h.overlays, o)
	if lb, ok := o.(*popups.Lightbox); ok {
		h.opened = append(h.opened, lb.Image())
	}
}

// Karim, 2026-11-10: "you can't click this little image in the composer".
// Slack's attached image is PendingImageFile (boot-shared SYnk): a click
// opens the pending file viewer on it (openPendingFileViewerDispatch with
// its size). Clack's tile opens the image viewer from the file's bytes
// (memory only), which go when the file leaves the composer; the remove
// button on the tile still only removes.
func TestAttachedImageOpensViewer(t *testing.T) {
	h := &lightboxHost{slickHost: slickHost{th: theme.New(false)}}
	a := newAttachments(h)
	a.Add("screenshot.png", imgSynthPNG(t, 480, 300))
	var r input.Router
	ops := new(op.Ops)
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(600, 300)}, Now: time.Now(), Source: r.Source()}
		a.Layout(gtx)
		r.Frame(ops)
	}
	click := func(p image.Point) {
		pt := f32.Pt(float32(p.X), float32(p.Y))
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pt},
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pt},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pt})
		frame()
		frame()
	}
	frame()
	frame()
	// the 62px tile sits 12px into the gallery
	click(image.Pt(12+attChipH/2, 12+attChipH/2))
	if len(h.opened) != 1 {
		t.Fatalf("a click on the image tile opened %d viewers, want 1", len(h.opened))
	}
	img := h.opened[0]
	if !localimg.Is(img.URL) || img.W != 480 || img.H != 300 || img.Title != "screenshot.png" {
		t.Errorf("viewer image %+v, want the file's own bytes (clack-pending:), 480×300, titled screenshot.png", img)
	}
	if _, ok := localimg.Get(img.URL); !ok {
		t.Errorf("the viewer's image isn't loadable")
	}
	a.mu.Lock()
	c := a.chips[0]
	a.mu.Unlock()
	a.remove(c)
	if _, ok := localimg.Get(img.URL); ok {
		t.Errorf("the file's bytes stayed after it was removed")
	}
}
