package core

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/canvas"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/quip"
	"github.com/some-du6e/clack/internal/richtext"
)

// The B3a review's blockers (wf_da55700d-6e0) at the save: what the block
// didn't show of its section was written away.

// a canvas of one paragraph, spans sp, with its model loaded; its section
func oneParagraph(t *testing.T, id, sec string, sp []richtext.Span) (*App, *fakeslack.Server) {
	t.Helper()
	a, fs := canvasApp(t)
	fs.AddCanvas(fakeslack.FakeCanvas{ID: id, Title: "Review", Doc: canvas.Doc{Blocks: []canvas.Block{
		{ID: sec, Kind: canvas.Paragraph, Spans: sp},
		{ID: sec + "x", Kind: canvas.Paragraph, Spans: []richtext.Span{{Kind: richtext.Text, Text: "after"}}},
	}}})
	loadModel(t, a, id)
	return a, fs
}

func modelRTML(t *testing.T, a *App, id, sec string) string {
	t.Helper()
	out := ""
	a.CanvasModel(id, func(d *quip.Doc) {
		if d != nil {
			out = quip.SectionRTML(d.Section(sec))
		}
	})
	return out
}

// The B3 parts 2-3 review's findings (wf_63029827-35f): a new block in a
// layout, a new block's level or a second restyle before the first one
// saved, an Enter that moves commented text, and the queue's deletes,
// splits and creates around other edits.

func r2txt(s string) []richtext.Span { return []richtext.Span{{Kind: richtext.Text, Text: s}} }

// r2canvas is a canvas of blocks bs with its model loaded.
func r2canvas(t *testing.T, id string, bs []canvas.Block) (*App, *fakeslack.Server) {
	t.Helper()
	a, fs := canvasApp(t)
	fs.AddCanvas(fakeslack.FakeCanvas{ID: id, Title: "Review 2", Doc: canvas.Doc{Blocks: bs}})
	loadModel(t, a, id)
	return a, fs
}

// fakeBlock is the fake's block whose text is text, or nil.
func fakeBlock(fs *fakeslack.Server, id, text string) *canvas.Block {
	fc, _ := fs.Canvas(id)
	for i := range fc.Doc.Blocks {
		if fc.Doc.Blocks[i].Text() == text {
			return &fc.Doc.Blocks[i]
		}
	}
	return nil
}

// The B3 parts 2-3 review's MAJORs (wf_63029827-35f): the queue's deletes,
// splits and creates around other edits.

// The B2 review's blockers (wf_da55700d-6e0): saves that dropped an edit
// without a word, a tick and typing that replaced each other, a panic, a
// save on stale state and a lock that never lifted.

func TestCanvasSave(t *testing.T) {
	// Someone else's formatting, saved while the block was open, isn't
	// written away: the block began from the section's older sequence, so
	// the edit is a conflict, and nothing is sent.
	t.Run("SpansOthersFormatting", func(t *testing.T) {
		const id, sec = "F0QUIPREV01", "temp:C:REV00001"
		plain := []richtext.Span{{Kind: richtext.Text, Text: "Ship the release notes"}}
		a, fs := oneParagraph(t, id, sec, plain)
		ctx := context.Background()
		seq0 := a.CanvasSectionSeq(id, sec) // the block opens
		if !fs.ReplaceCanvasBlockAsOther(id, sec, "Ship the **release** notes") {
			t.Fatal("no paragraph to replace")
		}
		if err := a.fetchCanvasModel(ctx, id, a.quipCanvas(id)); err != nil {
			t.Fatal(err)
		}
		err := a.SaveCanvasBlock(ctx, id, CanvasBlockEdit{SectionID: sec, Orig: plain, OrigKind: canvas.Paragraph, OrigSeq: seq0,
			Spans: []richtext.Span{{Kind: richtext.Text, Text: "Ship the release notes today"}}, Kind: canvas.Paragraph})
		if !errors.Is(err, ErrCanvasConflict) {
			t.Errorf("an edit over someone else's bold: %v", err)
		}
		if n := len(saves(fs)); n != 0 {
			t.Errorf("%d edit-document calls", n)
		}
		if got := modelRTML(t, a, id, sec); got != "Ship the <b>release</b> notes" {
			t.Errorf("the section %q", got)
		}
	})

	// A link Clack's export doesn't show (tel:) stays through an edit of the
	// text around it, and text typed inside it joins it.
	t.Run("SpansHiddenLink", func(t *testing.T) {
		const id, sec = "F0QUIPREV02", "temp:C:REV00002"
		a, fs := oneParagraph(t, id, sec, []richtext.Span{
			{Kind: richtext.Text, Text: "Call "},
			{Kind: richtext.Link, Text: "the on-call line", URL: "tel:+15550100"},
			{Kind: richtext.Text, Text: " now"},
		})
		ctx := context.Background()
		shown := []richtext.Span{{Kind: richtext.Text, Text: "Call the on-call line now"}} // canvas.Parse drops tel:
		if ok, why := a.CanvasBlockEditable(id, sec, shown); !ok {
			t.Fatalf("the block doesn't open: %q", why)
		}
		if err := a.SaveCanvasSpans(ctx, id, sec, shown, []richtext.Span{{Kind: richtext.Text, Text: "Call the on-call desk line today"}}); err != nil {
			t.Fatalf("an edit over a hidden link: %v", err)
		}
		rs := saves(fs)
		if len(rs) != 1 {
			t.Fatalf("%d saves", len(rs))
		}
		if got, want := quip.SectionRTML(&rs[0].Save.Sections[0]), `Call <a href="tel:+15550100">the on-call desk line</a> today`; got != want {
			t.Errorf("wrote %q, want %q", got, want)
		}
	})

	// Formatting around a mention stays: the editor holds the mention as an
	// atom it doesn't format, so a kept mention keeps the base's.
	t.Run("SpansMentionFormatting", func(t *testing.T) {
		const id, sec = "F0QUIPREV03", "temp:C:REV00003"
		orig := []richtext.Span{
			{Kind: richtext.Text, Text: "Owner: ", Style: richtext.Bold},
			{Kind: richtext.User, ID: "U0FAKE00001", Style: richtext.Bold},
		}
		a, fs := oneParagraph(t, id, sec, orig)
		ctx := context.Background()
		edited := []richtext.Span{
			{Kind: richtext.Text, Text: "Owners: ", Style: richtext.Bold},
			{Kind: richtext.User, ID: "U0FAKE00001"}, // the editor's atom: no style
		}
		if err := a.SaveCanvasSpans(ctx, id, sec, orig, edited); err != nil {
			t.Fatalf("an edit beside a bold mention: %v", err)
		}
		rs := saves(fs)
		if len(rs) != 1 {
			t.Fatalf("%d saves", len(rs))
		}
		got := quip.SectionRTML(&rs[0].Save.Sections[0])
		text, marks, _ := quip.ParseRTML(got)
		at := strings.Index(text, "<control")
		bold := false
		for _, m := range marks {
			if m.Name == "b" && m.Start <= at && at < m.End {
				bold = true
			}
		}
		if !bold {
			t.Errorf("the mention lost its bold: %q", got)
		}
	})

	// A line break at a section's end (a blank last line in Slack, which
	// Clack's export drops) stays through an edit.
	t.Run("SpansTrailingBreak", func(t *testing.T) {
		const id, sec = "F0QUIPREV04", "temp:C:REV00004"
		a, fs := oneParagraph(t, id, sec, []richtext.Span{{Kind: richtext.Text, Text: "Notes"}, {Kind: richtext.Break}})
		ctx := context.Background()
		if base := modelRTML(t, a, id, sec); base != "Notes<br>" {
			t.Fatalf("the section %q", base)
		}
		shown := []richtext.Span{{Kind: richtext.Text, Text: "Notes"}} // trimBreaks
		if err := a.SaveCanvasSpans(ctx, id, sec, shown, []richtext.Span{{Kind: richtext.Text, Text: "Notes:"}}); err != nil {
			t.Fatalf("an edit of a section ending with a line break: %v", err)
		}
		rs := saves(fs)
		if len(rs) != 1 {
			t.Fatalf("%d saves", len(rs))
		}
		if got := quip.SectionRTML(&rs[0].Save.Sections[0]); got != "Notes:<br>" {
			t.Errorf("saved %q, want the line break kept", got)
		}
	})

	// A new block whose save the server took, its answer lost, is there under
	// its temp id once the canvas catches up: the retry doesn't make it again,
	// and it isn't someone else's.
	t.Run("LostAnswerNewBlock", func(t *testing.T) {
		fastSaves(t)
		saveBackoffBase = time.Hour // the retry goes when the test runs it (retryNow)
		a, fs := canvasApp(t)
		ctx := context.Background()
		loadModel(t, a, fakeslack.CanvasShared)
		head := modelSection(t, a, fakeslack.CanvasShared, "Weekly sync")
		nid := a.NewCanvasSectionID(fakeslack.CanvasShared)
		fs.SetFault("canvas/edit-document", fakeslack.Fault{Status: http.StatusServiceUnavailable, AfterHandle: true, Times: 1})
		if err := a.SaveCanvasNewBlocks(ctx, fakeslack.CanvasShared, *head.ID, []CanvasNewBlock{
			{ID: nid, Kind: canvas.Paragraph, Spans: []richtext.Span{{Kind: richtext.Text, Text: "A paragraph saved once"}}},
		}); err == nil {
			t.Fatal("the lost answer came")
		}
		retryNow(t, a, fakeslack.CanvasShared)
		if st := a.CanvasSaveState(fakeslack.CanvasShared); st.Pending {
			t.Errorf("still pending after the retry: %+v", st)
		}
		if ns := a.TakeCanvasSaveNotices(fakeslack.CanvasShared); len(ns) != 0 {
			t.Errorf("notices %+v for this client's own save", ns)
		}
		if n := len(saves(fs)); n != 1 {
			t.Errorf("%d edit-document calls, want the one the server took", n)
		}
		fc, _ := fs.Canvas(fakeslack.CanvasShared)
		n := 0
		for _, b := range fc.Doc.Blocks {
			if b.Text() == "A paragraph saved once" {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%d blocks with the new paragraph's text, want 1", n)
		}
	})

	// Enter in a callout's or column's paragraph (a layout's child) isn't
	// saved: Slack's new section there is the layout's child too, which Clack
	// can't make yet, and outside the layout it would show elsewhere.
	t.Run("NewBlockInLayout", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		loadModel(t, a, fakeslack.CanvasShared)
		p := modelSection(t, a, fakeslack.CanvasShared, "Weekly sync")
		a.CanvasModel(fakeslack.CanvasShared, func(d *quip.Doc) { d.Section(*p.ID).HasLayoutParent = quip.Ptr(true) })
		if !a.CanvasSectionInLayout(fakeslack.CanvasShared, *p.ID) {
			t.Error("a layout's child isn't told")
		}
		err := a.SaveCanvasSplit(ctx, fakeslack.CanvasShared, *p.ID, r2txt("Weekly sync"), r2txt("Weekly sync"),
			[]CanvasNewBlock{{ID: a.NewCanvasSectionID(fakeslack.CanvasShared), Kind: canvas.Paragraph, Spans: r2txt("in the callout")}}, 0)
		if !errors.Is(err, quip.ErrUnsupported) {
			t.Errorf("Enter in a layout's child: %v", err)
		}
		err = a.SaveCanvasNewBlocks(ctx, fakeslack.CanvasShared, *p.ID,
			[]CanvasNewBlock{{ID: a.NewCanvasSectionID(fakeslack.CanvasShared), Kind: canvas.Paragraph, Spans: r2txt("after it")}})
		if !errors.Is(err, quip.ErrUnsupported) {
			t.Errorf("a new block after a layout's child: %v", err)
		}
		if n := len(saves(fs)); n != 0 {
			t.Errorf("%d edit-document calls", n)
		}
	})

	// A new list item's level changed before its first save goes with its
	// create (initSibling's indentation, then setSectionAttribute's).
	t.Run("NewItemLevelBeforeCreate", func(t *testing.T) {
		fastSaves(t)
		saveBackoffBase = time.Hour // the retry goes when the test runs it (retryNow)
		const id, one = "F0QUIPR2A01", "temp:C:RTA00001"
		a, fs := r2canvas(t, id, []canvas.Block{
			{ID: "temp:C:RTA00002", Kind: canvas.Paragraph, Spans: r2txt("before")},
			{ID: one, Kind: canvas.Bullet, Spans: r2txt("one")},
		})
		ctx := context.Background()
		nid := a.NewCanvasSectionID(id)
		fs.SetFault("canvas/edit-document", fakeslack.Fault{Status: http.StatusServiceUnavailable, Times: 1})
		if err := a.SaveCanvasSplit(ctx, id, one, r2txt("one"), r2txt("one"), []CanvasNewBlock{{ID: nid, Kind: canvas.Bullet, Spans: r2txt("two")}}, 0); err == nil {
			t.Fatal("the first attempt went through")
		}
		be := CanvasBlockEdit{SectionID: nid, Orig: r2txt("two"), OrigKind: canvas.Bullet, Spans: r2txt("two"), Kind: canvas.Bullet, Level: 1}
		if err := a.SaveCanvasBlock(ctx, id, be); err != nil {
			t.Fatalf("the new item's level before its first save: %v", err)
		}
		if st := a.CanvasSaveState(id); st.Pending {
			retryNow(t, a, id)
		}
		if b := fakeBlock(fs, id, "two"); b == nil || b.Kind != canvas.Bullet || b.Level != 1 {
			t.Errorf("the new item: %+v", b)
		}
	})

	// A block restyled again while its first restyle waits to be saved builds
	// on it: the section's style as the pending edit leaves it, not a conflict.
	t.Run("RestyleTwice", func(t *testing.T) {
		fastSaves(t)
		saveBackoffBase = time.Hour
		const id, p = "F0QUIPR2B01", "temp:C:RTB00002"
		a, fs := r2canvas(t, id, []canvas.Block{
			{ID: "temp:C:RTB00001", Kind: canvas.Paragraph, Spans: r2txt("First")},
			{ID: p, Kind: canvas.Paragraph, Spans: r2txt("Second")},
		})
		ctx := context.Background()
		fs.SetFault("canvas/edit-document", fakeslack.Fault{Status: http.StatusServiceUnavailable, Times: 1})
		be := CanvasBlockEdit{SectionID: p, Orig: r2txt("Second"), OrigKind: canvas.Paragraph, Spans: r2txt("Second"), Kind: canvas.Heading2}
		if err := a.SaveCanvasBlock(ctx, id, be); err == nil {
			t.Fatal("the first restyle's attempt went through")
		}
		be.OrigKind, be.Kind = canvas.Heading2, canvas.Heading3
		if err := a.SaveCanvasBlock(ctx, id, be); err != nil {
			t.Fatalf("a second restyle while the first waits: %v", err)
		}
		if st := a.CanvasSaveState(id); st.Pending {
			retryNow(t, a, id)
		}
		if b := fakeBlock(fs, id, "Second"); b == nil || b.Kind != canvas.Heading3 {
			t.Errorf("the block after both restyles: %+v", b)
		}
	})

	// An Enter carries what the section holds with its text: a comment anchor,
	// a link the block doesn't show, subscript, superscript and font markup,
	// and an empty anchor, each to the side of the split its place is on.
	t.Run("SplitCarries", func(t *testing.T) {
		const id, sec = "F0QUIPR2C01", "temp:C:RTC00001"
		const anchor, empty = `<annotation id="temp:C:RTCa0001">`, `<annotation id="temp:C:RTCa0002"></annotation>`
		for _, c := range []struct {
			name, rtml, first, rest, wantFirst, wantRest string
		}{
			{"moved comment", "Ship the " + anchor + "release notes</annotation>", "Ship the ", "release notes",
				"Ship the ", anchor + "release notes</annotation>"},
			{"split comment", "Ship " + anchor + "the release</annotation> notes", "Ship the ", "release notes",
				"Ship " + anchor + "the </annotation>", anchor + "release</annotation> notes"},
			{"hidden link", `Call <a href="tel:+15550100">the desk</a> now`, "Call the ", "desk now",
				`Call <a href="tel:+15550100">the </a>`, `<a href="tel:+15550100">desk</a> now`},
			{"sub, sup and font", `H<sub>2</sub>O and x<sup>2</sup> <f textcolor="#ff0000">red</f>`, "H2O and ", "x2 red",
				"H<sub>2</sub>O and ", `x<sup>2</sup> <f textcolor="#ff0000">red</f>`},
			{"empty anchor", "One" + empty + " two", "One", " two", "One" + empty, " two"},
		} {
			t.Run(c.name, func(t *testing.T) {
				orig := r2txt(c.first + c.rest)
				a, fs := oneParagraph(t, id, sec, orig)
				a.CanvasModel(id, func(d *quip.Doc) {
					d.Section(sec).Content = &quip.Content{Text: &quip.ContentText{Text: quip.Ptr(c.rtml)}}
				})
				rest := []CanvasNewBlock{{ID: a.NewCanvasSectionID(id), Kind: canvas.Paragraph, Spans: r2txt(c.rest)}}
				if err := a.SaveCanvasSplit(context.Background(), id, sec, orig, r2txt(c.first), rest, 0); err != nil {
					t.Fatalf("the Enter: %v", err)
				}
				rs := saves(fs)
				if len(rs) != 1 || rs[0].Status != http.StatusOK || len(rs[0].Save.Sections) != 2 {
					t.Fatalf("edit-document calls %+v", rs)
				}
				for i, want := range []string{c.wantFirst, c.wantRest} {
					if got := quip.SectionRTML(&rs[0].Save.Sections[i]); got != want {
						t.Errorf("block %d: %q, want %q", i, got, want)
					}
				}
			})
		}
	})

	// A delete built while a sibling's delete waits counts it: the list's last
	// item goes with its list, so the two deletes save together.
	t.Run("SiblingDeletes", func(t *testing.T) {
		fastSaves(t)
		saveBackoffBase = time.Hour
		const id, one, two = "F0QUIPR2D01", "temp:C:RTD00002", "temp:C:RTD00003"
		a, fs := r2canvas(t, id, []canvas.Block{
			{ID: "temp:C:RTD00001", Kind: canvas.Paragraph, Spans: r2txt("before")},
			{ID: one, Kind: canvas.Bullet, Spans: r2txt("one")},
			{ID: two, Kind: canvas.Bullet, Spans: r2txt("two")},
			{ID: "temp:C:RTD00004", Kind: canvas.Paragraph, Spans: r2txt("after")},
		})
		ctx := context.Background()
		fs.SetFault("canvas/edit-document", fakeslack.Fault{Status: http.StatusServiceUnavailable, Times: 1})
		if err := a.SaveCanvasDelete(ctx, id, one, r2txt("one")); err == nil {
			t.Fatal("the first delete's attempt went through")
		}
		if err := a.SaveCanvasDelete(ctx, id, two, r2txt("two")); err != nil {
			t.Fatalf("the list's other item emptied while the first delete waits: %v", err)
		}
		if b1, b2 := fakeBlock(fs, id, "one"), fakeBlock(fs, id, "two"); b1 != nil || b2 != nil {
			t.Errorf("after both deletes: %+v %+v", b1, b2)
		}
		if ns := a.TakeCanvasSaveNotices(id); len(ns) != 0 {
			t.Errorf("notices %+v", ns)
		}
	})

	// A new block deleted before its first save was never made: the new block
	// typed after it follows the one it followed, and saves.
	t.Run("DeletedNewBlockKeepsNext", func(t *testing.T) {
		fastSaves(t)
		saveBackoffBase = time.Hour
		const id, p = "F0QUIPR2E01", "temp:C:RTE00001"
		a, fs := r2canvas(t, id, []canvas.Block{
			{ID: p, Kind: canvas.Paragraph, Spans: r2txt("first")},
			{ID: "temp:C:RTE00002", Kind: canvas.Paragraph, Spans: r2txt("last")},
		})
		ctx := context.Background()
		x, n := a.NewCanvasSectionID(id), a.NewCanvasSectionID(id)
		fs.SetFault("canvas/edit-document", fakeslack.Fault{Status: http.StatusServiceUnavailable, Times: 1})
		err := a.SaveCanvasNewBlocks(ctx, id, p, []CanvasNewBlock{
			{ID: x, Kind: canvas.Paragraph, Spans: r2txt("deleted before its save")},
			{ID: n, Kind: canvas.Paragraph, Spans: r2txt("typed after it")},
		})
		if err == nil {
			t.Fatal("the first attempt went through")
		}
		if err := a.SaveCanvasDelete(ctx, id, x, r2txt("deleted before its save")); err != nil {
			t.Fatalf("the first new block emptied before its save: %v", err)
		}
		if st := a.CanvasSaveState(id); st.Pending {
			retryNow(t, a, id)
		}
		if b := fakeBlock(fs, id, "typed after it"); b == nil {
			t.Error("the new block after the deleted one was dropped")
		}
		if b := fakeBlock(fs, id, "deleted before its save"); b != nil {
			t.Errorf("the deleted new block was made: %+v", b)
		}
		if ns := a.TakeCanvasSaveNotices(id); len(ns) != 0 {
			t.Errorf("notices %+v", ns)
		}
	})

	// An Enter whose first part someone else saved over goes whole or not at
	// all: the new block isn't made without its section's own edit, so the
	// moved text isn't in both.
	t.Run("SplitConflictDropsNew", func(t *testing.T) {
		fastSaves(t)
		saveBackoffBase = time.Hour
		a, fs := canvasApp(t)
		ctx := context.Background()
		loadModel(t, a, fakeslack.CanvasShared)
		head := modelSection(t, a, fakeslack.CanvasShared, "Weekly sync")
		fs.SetFault("canvas/edit-document", fakeslack.Fault{Status: http.StatusServiceUnavailable, Times: 1})
		err := a.SaveCanvasSplit(ctx, fakeslack.CanvasShared, *head.ID, r2txt("Weekly sync"), r2txt("Weekly"),
			[]CanvasNewBlock{{ID: a.NewCanvasSectionID(fakeslack.CanvasShared), Kind: canvas.Paragraph, Spans: r2txt("sync, moved")}}, 0)
		if err == nil {
			t.Fatal("the first attempt went through")
		}
		if !fs.ReplaceCanvasBlockAsOther(fakeslack.CanvasShared, *head.ID, "# Weekly sync, theirs") {
			t.Fatal("no heading to replace")
		}
		retryNow(t, a, fakeslack.CanvasShared)
		if b := fakeBlock(fs, fakeslack.CanvasShared, "sync, moved"); b != nil {
			t.Errorf("half a split was saved: %+v", b)
		}
		if ns := a.TakeCanvasSaveNotices(fakeslack.CanvasShared); len(ns) != 1 || !ns[0].Conflict {
			t.Errorf("notices %+v, want the conflict", ns)
		}
	})

	// A new block whose create waited while another client added a block
	// after the same one saves with the key Slack's editor made at Enter, as
	// Slack sends it (the validator doesn't hold it to the model's neighbours).
	t.Run("NewBlockBesideTheirs", func(t *testing.T) {
		fastSaves(t)
		saveBackoffBase = time.Hour
		const id, last = "F0QUIPR2F01", "temp:C:RTF00002"
		a, fs := r2canvas(t, id, []canvas.Block{
			{ID: "temp:C:RTF00001", Kind: canvas.Paragraph, Spans: r2txt("first")},
			{ID: last, Kind: canvas.Paragraph, Spans: r2txt("last")},
		})
		ctx := context.Background()
		fs.SetFault("canvas/edit-document", fakeslack.Fault{Status: http.StatusServiceUnavailable, Times: 1})
		err := a.SaveCanvasNewBlocks(ctx, id, last, []CanvasNewBlock{{ID: a.NewCanvasSectionID(id), Kind: canvas.Paragraph, Spans: r2txt("ours")}})
		if err == nil {
			t.Fatal("the first attempt went through")
		}
		fs.EditCanvasAsOther(id, "theirs")
		retryNow(t, a, id)
		if b := fakeBlock(fs, id, "ours"); b == nil {
			t.Error("the new block wasn't saved beside the other client's")
		}
		if b := fakeBlock(fs, id, "theirs"); b == nil {
			t.Error("the other client's block went")
		}
		if ns := a.TakeCanvasSaveNotices(id); len(ns) != 0 {
			t.Errorf("notices %+v", ns)
		}
	})

	// An edit made while the canvas's model can't be loaded waits for it (the
	// load is part of the attempt, counted and retried like a failed save):
	// the caller hears it's pending, and it saves once a load succeeds.
	t.Run("LoadFailureWaits", func(t *testing.T) {
		fastSaves(t)
		saveBackoffBase = time.Hour // the retry goes when the test runs it (retryNow)
		a, fs := canvasApp(t)
		ctx := context.Background()
		loadModel(t, a, fakeslack.CanvasShared) // the fake gives its sections their ids
		head := modelSection(t, a, fakeslack.CanvasShared, "Weekly sync")
		a.dropCanvasModel(fakeslack.CanvasShared) // as when the canvas's last view closes: core holds no model
		fs.SetFault("canvas/load-data", fakeslack.Fault{Status: http.StatusServiceUnavailable, Times: 1})
		err := a.SaveCanvasText(ctx, fakeslack.CanvasShared, *head.ID, "Weekly sync", "Weekly sync, after a failed load")
		if !errors.Is(err, ErrCanvasSavePending) {
			t.Errorf("an edit whose model load failed: %v", err)
		}
		if st := a.CanvasSaveState(fakeslack.CanvasShared); !st.Pending {
			t.Errorf("the edit isn't pending: %+v", st)
		}
		retryNow(t, a, fakeslack.CanvasShared)
		if st := a.CanvasSaveState(fakeslack.CanvasShared); st.Pending {
			t.Errorf("still pending after the retry: %+v", st)
		}
		fc, _ := fs.Canvas(fakeslack.CanvasShared)
		if b := fc.Doc.Find(*head.ID); b == nil || b.Text() != "Weekly sync, after a failed load" {
			t.Errorf("after the retry: %+v", b)
		}
	})

	// A conflict found on a retry (someone else saved the section after the
	// first attempt failed) drops the edit with a notice for the view.
	t.Run("RetryConflictNotice", func(t *testing.T) {
		fastSaves(t)
		saveBackoffBase = time.Hour // the other save lands before the retry, which the test runs (retryNow)
		a, fs := canvasApp(t)
		ctx := context.Background()
		loadModel(t, a, fakeslack.CanvasShared)
		head := modelSection(t, a, fakeslack.CanvasShared, "Weekly sync")
		fs.SetFault("canvas/edit-document", fakeslack.Fault{Status: http.StatusServiceUnavailable, Times: 1})
		if err := a.SaveCanvasText(ctx, fakeslack.CanvasShared, *head.ID, "Weekly sync", "Weekly sync, A"); err == nil {
			t.Fatal("the first attempt went through")
		}
		if !fs.ReplaceCanvasBlockAsOther(fakeslack.CanvasShared, *head.ID, "# Weekly sync, B") {
			t.Fatal("no heading to replace")
		}
		retryNow(t, a, fakeslack.CanvasShared)
		if st := a.CanvasSaveState(fakeslack.CanvasShared); st.Pending {
			t.Errorf("the edit stayed after the conflict: %+v", st)
		}
		if ns := a.TakeCanvasSaveNotices(fakeslack.CanvasShared); len(ns) != 1 || !ns[0].Conflict {
			t.Errorf("notices %+v, want the conflict", ns)
		}
		fc, _ := fs.Canvas(fakeslack.CanvasShared)
		if b := fc.Doc.Find(*head.ID); b == nil || b.Text() != "Weekly sync, B" {
			t.Errorf("B's heading %+v", b)
		}
	})

	// A conflict found on an attempt that waited behind another save (its
	// caller heard nil) is a notice too.
	t.Run("DeferredConflictNotice", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		loadModel(t, a, fakeslack.CanvasShared)
		head := modelSection(t, a, fakeslack.CanvasShared, "Weekly sync")
		item := modelSection(t, a, fakeslack.CanvasShared, "Write the changelog")
		before := fs.CallCount("canvas/edit-document")
		// the first answer is held long enough for the edit and the other
		// client's save to come before the deferred attempt
		fs.SetFault("canvas/edit-document", fakeslack.Fault{ReplyDelay: 2 * time.Second, Times: 1})
		first := make(chan error, 1)
		go func() {
			first <- a.SaveCanvasText(ctx, fakeslack.CanvasShared, *head.ID, "Weekly sync", "Weekly sync, one")
		}()
		deadline := time.Now().Add(5 * time.Second)
		for fs.CallCount("canvas/edit-document") == before {
			if time.Now().After(deadline) {
				t.Fatal("the first save never went out")
			}
			time.Sleep(5 * time.Millisecond)
		}
		if err := a.SaveCanvasText(ctx, fakeslack.CanvasShared, *item.ID, "Write the changelog", "Write the changelog, A"); err != nil {
			t.Fatalf("an edit while a save is out: %v", err)
		}
		if !fs.ReplaceCanvasBlockAsOther(fakeslack.CanvasShared, *item.ID, "- [ ] Write the changelog, B") {
			t.Fatal("no item to replace")
		}
		if err := <-first; err != nil {
			t.Fatalf("the first save: %v", err)
		}
		waitSaveState(t, a, fakeslack.CanvasShared, 5*time.Second, func(s CanvasSaveState) bool { return !s.Pending && !s.Saving })
		if ns := a.TakeCanvasSaveNotices(fakeslack.CanvasShared); len(ns) != 1 || !ns[0].Conflict {
			t.Errorf("notices %+v, want the conflict", ns)
		}
	})

	// A tick and typing in the same item before a save are one edit, as
	// Slack's dirty fields hold them: one bundle section with the text and
	// the box, in either order.
	t.Run("TickAndText", func(t *testing.T) {
		fastSaves(t)
		saveBackoffBase = time.Hour // no retry: the second edit's attempt saves both
		a, fs := canvasApp(t)
		ctx := context.Background()
		loadModel(t, a, fakeslack.CanvasShared)
		item := modelSection(t, a, fakeslack.CanvasShared, "Write the changelog")
		block := func() *canvas.Block { fc, _ := fs.Canvas(fakeslack.CanvasShared); return fc.Doc.Find(*item.ID) }

		// typing whose save failed once, then a tick
		fs.SetFault("canvas/edit-document", fakeslack.Fault{Status: http.StatusServiceUnavailable, Times: 1})
		if err := a.SaveCanvasText(ctx, fakeslack.CanvasShared, *item.ID, "Write the changelog", "Write the changelog today"); err == nil {
			t.Fatal("the typing's first attempt went through")
		}
		if err := a.SaveCanvas(ctx, fakeslack.CanvasShared, quip.Edit{Kind: quip.EditCheck, SectionID: *item.ID, Checked: true}); err != nil {
			t.Fatalf("the tick: %v", err)
		}
		waitSaveState(t, a, fakeslack.CanvasShared, 5*time.Second, func(s CanvasSaveState) bool { return !s.Pending })
		if b := block(); b == nil || b.Text() != "Write the changelog today" || !b.Checked {
			t.Errorf("after typing and a tick: %+v", b)
		}
		rs := saves(fs)
		if r := rs[len(rs)-1]; len(r.Save.Sections) != 1 || !strings.HasPrefix(quip.FieldsString(&r.Save.Sections[0]), "1,2,9,12,13,16,19,20,33") {
			t.Errorf("the save's sections: %d, fields %s", len(r.Save.Sections), quip.FieldsString(&r.Save.Sections[0]))
		}

		// an untick whose save failed once, then typing
		fs.SetFault("canvas/edit-document", fakeslack.Fault{Status: http.StatusServiceUnavailable, Times: 1})
		if err := a.SaveCanvas(ctx, fakeslack.CanvasShared, quip.Edit{Kind: quip.EditCheck, SectionID: *item.ID, Checked: false}); err == nil {
			t.Fatal("the untick's first attempt went through")
		}
		if err := a.SaveCanvasText(ctx, fakeslack.CanvasShared, *item.ID, "Write the changelog today", "Write the changelog tomorrow"); err != nil {
			t.Fatalf("the typing: %v", err)
		}
		waitSaveState(t, a, fakeslack.CanvasShared, 5*time.Second, func(s CanvasSaveState) bool { return !s.Pending })
		if b := block(); b == nil || b.Text() != "Write the changelog tomorrow" || b.Checked {
			t.Errorf("after an untick and typing: %+v", b)
		}
	})

	// CanvasTitleSection doesn't panic when the canvas's model state goes
	// while it loads (the canvas's last view closed): it has no title section
	// to give.
	t.Run("TitleSectionModelGone", func(t *testing.T) {
		a, fs := canvasApp(t)
		before := fs.CallCount("canvas/load-data")
		fs.SetFault("canvas/load-data", fakeslack.Fault{ReplyDelay: 400 * time.Millisecond, Times: 1})
		go func() {
			deadline := time.Now().Add(5 * time.Second)
			for fs.CallCount("canvas/load-data") == before && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			a.dropCanvasModel(fakeslack.CanvasShared)
		}()
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("CanvasTitleSection panicked: %v", r)
			}
		}()
		if _, err := a.CanvasTitleSection(context.Background(), fakeslack.CanvasShared); err == nil {
			t.Error("a title section from a model that went")
		}
	})

	// A failed catch-up stops the save (never on stale state): the attempt
	// fails, and the save goes after the backoff, caught up.
	t.Run("CatchUpFailureStops", func(t *testing.T) {
		fastSaves(t)
		saveBackoffBase = time.Hour // the retry goes when the test runs it (retryNow)
		a, fs := canvasApp(t)
		ctx := context.Background()
		loadModel(t, a, fakeslack.CanvasShared)
		head := modelSection(t, a, fakeslack.CanvasShared, "Weekly sync")
		fs.SetFault("canvas/fetch-latest", fakeslack.Fault{Status: http.StatusServiceUnavailable, Times: 1})
		if err := a.SaveCanvasText(ctx, fakeslack.CanvasShared, *head.ID, "Weekly sync", "Weekly sync, caught up"); err == nil {
			t.Error("the save went out after a failed catch-up")
		}
		if n := len(saves(fs)); n != 0 {
			t.Errorf("%d edit-document calls after a failed catch-up", n)
		}
		retryNow(t, a, fakeslack.CanvasShared)
		if st := a.CanvasSaveState(fakeslack.CanvasShared); st.Pending {
			t.Errorf("still pending after the retry: %+v", st)
		}
		if n := len(saves(fs)); n != 1 {
			t.Errorf("%d edit-document calls, want the retry's", n)
		}
		if after := modelSection(t, a, fakeslack.CanvasShared, "Weekly sync"); quip.SectionRTML(&after) != "Weekly sync, caught up" {
			t.Errorf("saved %q", quip.SectionRTML(&after))
		}
	})

	// Slack's error state ends once nothing is left to save: two failures lock
	// the canvas, the retry finds the section saved by someone else and drops
	// the edit, and with the queue empty the lock lifts.
	t.Run("LockLiftsWhenEmpty", func(t *testing.T) {
		fastSaves(t)
		saveBackoffBase = time.Hour // the other save lands before the third attempt, which the test runs (retryNow)
		a, fs := canvasApp(t)
		ctx := context.Background()
		loadModel(t, a, fakeslack.CanvasShared)
		head := modelSection(t, a, fakeslack.CanvasShared, "Weekly sync")
		fs.SetFault("canvas/edit-document", fakeslack.Fault{Status: http.StatusServiceUnavailable, Times: 2})
		if err := a.SaveCanvasText(ctx, fakeslack.CanvasShared, *head.ID, "Weekly sync", "Weekly sync, A"); err == nil {
			t.Fatal("the first attempt went through")
		}
		retryNow(t, a, fakeslack.CanvasShared)
		if st := a.CanvasSaveState(fakeslack.CanvasShared); !st.ReadOnly {
			t.Fatalf("two failures, no lock: %+v", st)
		}
		if !fs.ReplaceCanvasBlockAsOther(fakeslack.CanvasShared, *head.ID, "# Weekly sync, B") {
			t.Fatal("no heading to replace")
		}
		retryNow(t, a, fakeslack.CanvasShared)
		if st := a.CanvasSaveState(fakeslack.CanvasShared); st.Pending || st.ReadOnly {
			t.Errorf("the lock stayed with nothing left to save: %+v", st)
		}
		if ns := a.TakeCanvasSaveNotices(fakeslack.CanvasShared); len(ns) != 1 || !ns[0].Conflict {
			t.Errorf("notices %+v, want the conflict", ns)
		}
		if n := len(saves(fs)); n != 2 {
			t.Errorf("%d edit-document calls, want the two failed ones", n)
		}
	})

	// A save the server took whose answer was lost (a cut connection) isn't
	// someone else's: the retry's catch-up finds the section holding the
	// edit, so it's saved, with no notice and no second save.
	t.Run("LostAnswer", func(t *testing.T) {
		fastSaves(t)
		a, fs := canvasApp(t)
		ctx := context.Background()
		loadModel(t, a, fakeslack.CanvasShared)
		head := modelSection(t, a, fakeslack.CanvasShared, "Weekly sync")
		fs.SetFault("canvas/edit-document", fakeslack.Fault{Status: http.StatusServiceUnavailable, AfterHandle: true, Times: 1})
		if err := a.SaveCanvasText(ctx, fakeslack.CanvasShared, *head.ID, "Weekly sync", "Weekly sync, once"); err == nil {
			t.Fatal("the lost answer came")
		}
		waitSaveState(t, a, fakeslack.CanvasShared, 5*time.Second, func(s CanvasSaveState) bool { return !s.Pending })
		if ns := a.TakeCanvasSaveNotices(fakeslack.CanvasShared); len(ns) != 0 {
			t.Errorf("notices %+v for this client's own save", ns)
		}
		if n := len(saves(fs)); n != 1 {
			t.Errorf("%d edit-document calls, want the one the server took", n)
		}
		if after := modelSection(t, a, fakeslack.CanvasShared, "Weekly sync"); quip.SectionRTML(&after) != "Weekly sync, once" {
			t.Errorf("saved %q", quip.SectionRTML(&after))
		}
	})

	// Edits still pending when Clack quits go once more, as Slack saves on
	// unload; a released App's savers keep no timer.
	t.Run("FlushOnQuit", func(t *testing.T) {
		fastSaves(t)
		saveBackoffBase = time.Hour // no retry before the quit
		a, fs := canvasApp(t)
		ctx := context.Background()
		loadModel(t, a, fakeslack.CanvasShared)
		head := modelSection(t, a, fakeslack.CanvasShared, "Weekly sync")
		fs.SetFault("canvas/edit-document", fakeslack.Fault{Status: http.StatusServiceUnavailable, Times: 1})
		if err := a.SaveCanvasText(ctx, fakeslack.CanvasShared, *head.ID, "Weekly sync", "Weekly sync, at quit"); err == nil {
			t.Fatal("the first attempt went through")
		}
		s := a.saver(fakeslack.CanvasShared)
		a.Shutdown()
		if n := len(saves(fs)); n != 2 {
			t.Errorf("%d edit-document calls, want the quit's too", n)
		}
		fc, _ := fs.Canvas(fakeslack.CanvasShared)
		if b := fc.Doc.Find(*head.ID); b == nil || b.Text() != "Weekly sync, at quit" {
			t.Errorf("after the quit: %+v", b)
		}
		a.Release()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.retry != nil || s.poll != nil {
			t.Errorf("a released App's saver keeps timers: retry %v, poll %v", s.retry != nil, s.poll != nil)
		}
	})

	// Renaming an untitled canvas: files.info calls it "Untitled" (or by its
	// first words), which its empty title section doesn't hold, so the rename
	// goes from whatever name it began with. Once named, a rename from a name
	// the canvas no longer has is a conflict again.
	t.Run("RenameUntitled", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		const id = "F0QUIPUNT01"
		fs.AddCanvas(fakeslack.FakeCanvas{ID: id, Doc: canvas.Doc{Blocks: []canvas.Block{{ID: "temp:C:UNT00001", Kind: canvas.Paragraph}}}})
		loadModel(t, a, id)
		if err := a.SaveCanvasTitle(ctx, id, "Untitled", "Launch plan"); err != nil {
			t.Fatalf("renaming an untitled canvas: %v", err)
		}
		if fc, _ := fs.Canvas(id); fc.Title != "Launch plan" {
			t.Errorf("the canvas's title %q", fc.Title)
		}
		if err := a.SaveCanvasTitle(ctx, id, "Untitled", "Launch plan, again"); !errors.Is(err, ErrCanvasConflict) {
			t.Errorf("a rename from a name the canvas no longer has: %v", err)
		}
	})
}
