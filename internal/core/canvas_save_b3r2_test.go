package core

// The B3 parts 2-3 review's findings (wf_63029827-35f): a new block in a
// layout, a new block's level or a second restyle before the first one
// saved, an Enter that moves commented text, and the queue's deletes,
// splits and creates around other edits.

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/canvas"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/quip"
	"github.com/some-du6e/clack/internal/richtext"
)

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

// Enter in a callout's or column's paragraph (a layout's child) isn't
// saved: Slack's new section there is the layout's child too, which Clack
// can't make yet, and outside the layout it would show elsewhere.
func TestCanvasSaveNewBlockInLayout(t *testing.T) {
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
}

// A new list item's level changed before its first save goes with its
// create (initSibling's indentation, then setSectionAttribute's).
func TestCanvasSaveNewItemLevelBeforeCreate(t *testing.T) {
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
}

// A block restyled again while its first restyle waits to be saved builds
// on it: the section's style as the pending edit leaves it, not a conflict.
func TestCanvasSaveRestyleTwice(t *testing.T) {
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
}

// An Enter carries what the section holds with its text: a comment anchor,
// a link the block doesn't show, subscript, superscript and font markup,
// and an empty anchor, each to the side of the split its place is on.
func TestCanvasSaveSplitCarries(t *testing.T) {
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
}
