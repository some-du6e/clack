package core

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/some-du6e/clack/internal/canvas"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/quip"
	"github.com/some-du6e/clack/internal/richtext"
)

// Karim's report on α.165 (2026-11-24): a canvas whose title has an emoji,
// a mention, a link or a line break couldn't be edited at all, because
// every save sends the title's metadata and Clack refused to build it
// (CanvasTitleSaveable). Each canvas here has such a title; a body edit
// saves through edit-document with the title metadata Slack's
// extractTitleMetadata gives for it (its values from the quip-save-title
// snapshot, Slack's modules run in node), and the strict fake accepts it.

// slackTitleCase is a quip-save-title case's Slack side.
type slackTitleCase struct {
	Title     string   `json:"title"`
	RichText  string   `json:"richText"`
	EmojiInfo []string `json:"emojiInfo"`
}

func slackTitle(t *testing.T, name string) slackTitleCase {
	t.Helper()
	b, err := os.ReadFile("../quip/testdata/parity/quip-save-title.json")
	if err != nil {
		t.Fatal(err)
	}
	var snap struct {
		Cases []struct {
			Name  string         `json:"name"`
			Slack slackTitleCase `json:"slack"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(b, &snap); err != nil {
		t.Fatal(err)
	}
	for _, c := range snap.Cases {
		if c.Name == name {
			return c.Slack
		}
	}
	t.Fatalf("no quip-save-title case %q", name)
	return slackTitleCase{}
}

// richTitleSave gives the shared canvas the title, edits a body paragraph
// and returns the edit-document call.
func richTitleSave(t *testing.T, a *App, fs *fakeslack.Server, title string, spans []richtext.Span, info []quip.EmojiInfo) fakeslack.QuipRequest {
	t.Helper()
	fs.SetCanvasRichTitle(fakeslack.CanvasShared, title, spans, info)
	loadModel(t, a, fakeslack.CanvasShared)
	if ok, why := a.CanvasTitleSaveable(fakeslack.CanvasShared); !ok {
		t.Errorf("the canvas can't be edited: %s", why)
	}
	p := modelSection(t, a, fakeslack.CanvasShared, "Weekly sync")
	if err := a.SaveCanvas(context.Background(), fakeslack.CanvasShared, quip.Edit{Kind: quip.EditText, SectionID: *p.ID, RTML: "Weekly sync, edited"}); err != nil {
		t.Fatalf("the body edit: %v", err)
	}
	rs := saves(fs)
	if len(rs) != 1 || rs[0].Status != http.StatusOK {
		t.Fatalf("edit-document calls %+v", rs)
	}
	fc, _ := fs.Canvas(fakeslack.CanvasShared)
	if b := fc.Doc.Find(*p.ID); b == nil || b.Text() != "Weekly sync, edited" {
		t.Errorf("the export after the save %+v", b)
	}
	if fc.TitleSpans == nil {
		t.Error("the save changed the title section")
	}
	return rs[0]
}

// The B3a review's MINORs about the title: edited where it's drawn, and a
// title no save's metadata can carry yet.

func TestCanvasTitle(t *testing.T) {
	t.Run("CanvasRichTitleSaves", func(t *testing.T) {
		txt := func(s string) richtext.Span { return richtext.Span{Kind: richtext.Text, Text: s} }
		for _, c := range []struct {
			name, snapshot string
			spans          []richtext.Span
			info           []quip.EmojiInfo
		}{
			{"emoji", "emoji, loaded", []richtext.Span{txt("Launch "), {Kind: richtext.Emoji, ID: "tada", Text: ":tada:"}},
				[]quip.EmojiInfo{{TeamID: quip.Ptr("T0FAKE0001"), DisplayName: quip.Ptr("tada"), Unicode: quip.Ptr("1f389"),
					DisplayURL: quip.Ptr("https://example.com/tada.png")}}},
			{"mention", "user", []richtext.Span{txt("Notes for "), {Kind: richtext.User, ID: "U0FAKE00001", Text: "@pat"}}, nil},
			{"link", "link with a path", []richtext.Span{txt("Read "), {Kind: richtext.Link, Text: "the docs", URL: "https://example.com/a"}, txt(" first")}, nil},
			{"line break", "line break", []richtext.Span{txt("Line one"), {Kind: richtext.Break}, txt("Line two")}, nil},
		} {
			t.Run(c.name, func(t *testing.T) {
				want := slackTitle(t, c.snapshot)
				a, fs := canvasApp(t)
				r := richTitleSave(t, a, fs, want.Title, c.spans, c.info)
				if got := r.Form.Get("title"); got != want.Title {
					t.Errorf("title %q, Slack's %q", got, want.Title)
				}
				if got := hex.EncodeToString(quip.Marshal(r.Save.TitleRichText)); got != want.RichText {
					t.Errorf("title_rich_text_api\nclack: %s\nslack: %s", got, want.RichText)
				}
				var info []string
				for i := range r.Save.TitleSlackEmojiInfo {
					info = append(info, hex.EncodeToString(quip.Marshal(&r.Save.TitleSlackEmojiInfo[i])))
				}
				if strings.Join(info, ",") != strings.Join(want.EmojiInfo, ",") {
					t.Errorf("title emoji info %v, Slack's %v", info, want.EmojiInfo)
				}
			})
		}
	})

	// A channel mention's label is the channel's privacy as the client knows
	// it ("#channel", "#private channel").
	t.Run("CanvasRichTitleChannel", func(t *testing.T) {
		a, fs := canvasApp(t)
		ch, private := "", false
		for _, id := range fs.ChannelIDs() {
			if c, ok := a.S.Conv(id); ok && !c.IsIM && !c.IsMPIM {
				ch, private = id, c.IsPrivate
				break
			}
		}
		if ch == "" {
			t.Fatal("the client knows no channel")
		}
		label := "#channel"
		if private {
			label = "#private channel"
		}
		r := richTitleSave(t, a, fs, "Plans in "+label, []richtext.Span{{Kind: richtext.Text, Text: "Plans in "}, {Kind: richtext.Channel, ID: ch, Text: "#x"}}, nil)
		if got := r.Form.Get("title"); got != "Plans in "+label {
			t.Errorf("title %q", got)
		}
		rt := r.Save.TitleRichText
		if rt == nil || len(rt.Elements) != 1 || len(rt.Elements[0].Elements) != 2 {
			t.Fatalf("title_rich_text_api %+v", rt)
		}
		if e := rt.Elements[0].Elements[1]; e.Type == nil || *e.Type != "channel" || e.ChannelID == nil || *e.ChannelID != ch {
			t.Errorf("the channel's element %+v", e)
		}
	})

	// A body edit under a title Clack can't build (a date with no day, say)
	// sends the title the document holds, unchanged, when it has one.
	t.Run("CanvasRichTitleKeptFromDocument", func(t *testing.T) {
		a, fs := canvasApp(t)
		rich := &quip.RichTextAPI{Type: quip.Ptr("rich_text"), Elements: []quip.RichTextSection{{Type: quip.Ptr("rich_text_section"),
			Elements: []quip.RichTextBlock{{Type: quip.Ptr("text"), Text: quip.Ptr("Due Nov 7th")}}}}}
		fs.SetCanvasRichTitle(fakeslack.CanvasShared, "Due Nov 7th", []richtext.Span{
			{Kind: richtext.Text, Text: "Due "}, {Kind: richtext.Date, Text: "{date_short}"}}, nil)
		fs.SetCanvasTitleRich(fakeslack.CanvasShared, rich)
		loadModel(t, a, fakeslack.CanvasShared)
		if ok, why := a.CanvasTitleSaveable(fakeslack.CanvasShared); !ok {
			t.Fatalf("the canvas can't be edited: %s", why)
		}
		p := modelSection(t, a, fakeslack.CanvasShared, "Weekly sync")
		if err := a.SaveCanvas(context.Background(), fakeslack.CanvasShared, quip.Edit{Kind: quip.EditText, SectionID: *p.ID, RTML: "Weekly sync, edited"}); err != nil {
			t.Fatalf("the body edit: %v", err)
		}
		rs := saves(fs)
		if len(rs) != 1 || rs[0].Status != http.StatusOK {
			t.Fatalf("edit-document calls %+v", rs)
		}
		if got := rs[0].Form.Get("title"); got != "Due Nov 7th" {
			t.Errorf("title %q", got)
		}
		if got := quip.Marshal(rs[0].Save.TitleRichText); string(got) != string(quip.Marshal(rich)) {
			t.Errorf("title_rich_text_api %x", got)
		}
	})

	// Dates, broadcasts, usergroups, Slack page links and unloaded emoji in a
	// title: a body edit sends Slack's metadata for them (quip-save-title).
	t.Run("CanvasRichTitleMoreElements", func(t *testing.T) {
		txt := func(s string) richtext.Span { return richtext.Span{Kind: richtext.Text, Text: s} }
		link := func(t, u string) richtext.Span { return richtext.Span{Kind: richtext.Link, Text: t, URL: u} }
		for _, c := range []struct {
			name, snapshot string
			spans          []richtext.Span
		}{
			{"broadcast", "broadcast", []richtext.Span{txt("Ping "), {Kind: richtext.Broadcast, ID: "here", Text: "@here"}}},
			{"usergroup", "usergroup", []richtext.Span{txt("For "), {Kind: richtext.Usergroup, ID: "S0FAKE00001", Text: "@team"}}},
			{"person's page", "slack user page link", []richtext.Span{txt("see "), link("Pat", "https://example.slack.com/team/U0FAKE00001")}},
			{"message's page", "slack message page link", []richtext.Span{link("that message", "https://example.slack.com/archives/C0FAKE00000/p1700000000000100")}},
			{"unloaded emoji", "emoji, unloaded", []richtext.Span{txt("Launch "), {Kind: richtext.Emoji, ID: "tada", Text: ":tada:"}}},
		} {
			t.Run(c.name, func(t *testing.T) {
				want := slackTitle(t, c.snapshot)
				a, fs := canvasApp(t)
				r := richTitleSave(t, a, fs, want.Title, c.spans, nil)
				if got := r.Form.Get("title"); got != want.Title {
					t.Errorf("title %q, Slack's %q", got, want.Title)
				}
				if got := hex.EncodeToString(quip.Marshal(r.Save.TitleRichText)); got != want.RichText {
					t.Errorf("title_rich_text_api\nclack: %s\nslack: %s", got, want.RichText)
				}
			})
		}
	})

	// A date in a title: its element is the date, its text the day.
	t.Run("CanvasRichTitleDate", func(t *testing.T) {
		a, fs := canvasApp(t)
		r := richTitleSave(t, a, fs, "Due soon", []richtext.Span{{Kind: richtext.Text, Text: "Due "},
			{Kind: richtext.Date, ID: "2209075200", Text: "{date_short}"}}, nil)
		rt := r.Save.TitleRichText
		if rt == nil || len(rt.Elements) != 1 || len(rt.Elements[0].Elements) != 2 {
			t.Fatalf("title_rich_text_api %+v", rt)
		}
		if e := rt.Elements[0].Elements[1]; e.Type == nil || *e.Type != "date" || e.Timestamp == nil || e.Format == nil || *e.Format != "{date}" {
			t.Errorf("the date's element %+v", e)
		}
	})

	// The rich title block itself takes an edit: its bold, link and mention
	// stay, and the save carries the new metadata.
	t.Run("CanvasRichTitleBlockEdit", func(t *testing.T) {
		a, fs := canvasApp(t)
		spans := []richtext.Span{{Kind: richtext.Text, Text: "Notes", Style: richtext.Bold}, {Kind: richtext.Text, Text: " for "},
			{Kind: richtext.User, ID: "U0FAKE00001", Text: "@pat"}}
		fs.SetCanvasRichTitle(fakeslack.CanvasShared, "Notes for @user", spans, nil)
		loadModel(t, a, fakeslack.CanvasShared)
		id := a.canvasTitleID(fakeslack.CanvasShared)
		if ok, why := a.CanvasBlockEditable(fakeslack.CanvasShared, id, spans); !ok {
			t.Fatalf("the title block: %s", why)
		}
		edited := append([]richtext.Span(nil), spans...)
		edited[1].Text = " and plans for "
		if err := a.SaveCanvasBlock(context.Background(), fakeslack.CanvasShared, CanvasBlockEdit{SectionID: id,
			Orig: spans, Spans: edited, OrigKind: canvas.Heading1, Kind: canvas.Heading1}); err != nil {
			t.Fatalf("the title edit: %v", err)
		}
		rs := saves(fs)
		if len(rs) != 1 || rs[0].Status != http.StatusOK {
			t.Fatalf("edit-document calls %+v", rs)
		}
		if got := rs[0].Form.Get("title"); got != "Notes and plans for @user" {
			t.Errorf("title %q", got)
		}
		if got := quip.SectionRTML(&rs[0].Save.Sections[0]); !strings.HasPrefix(got, "<b>Notes</b> and plans for <control") {
			t.Errorf("the title's RTML %q", got)
		}
	})

	// The title edited where it's drawn (the document's opening heading,
	// which is its title section) saves its text as a rename does; formatting
	// in it isn't saved yet; emptied, its section stays with no text.
	t.Run("CanvasSaveTitleBlock", func(t *testing.T) {
		a, fs := canvasApp(t)
		ctx := context.Background()
		loadModel(t, a, fakeslack.CanvasShared)
		tid := a.canvasTitleID(fakeslack.CanvasShared)
		if tid == "" {
			t.Fatal("no title section")
		}
		fc, _ := fs.Canvas(fakeslack.CanvasShared)
		old := fc.Title
		txt := func(s string) []richtext.Span { return []richtext.Span{{Kind: richtext.Text, Text: s}} }
		edit := func(from, to []richtext.Span) CanvasBlockEdit {
			return CanvasBlockEdit{SectionID: tid, Orig: from, OrigKind: canvas.Heading1, Spans: to, Kind: canvas.Heading1}
		}
		if err := a.SaveCanvasBlock(ctx, fakeslack.CanvasShared, edit(txt(old), txt(old+", edited"))); err != nil {
			t.Fatalf("the title edited where it's drawn: %v", err)
		}
		if fc, _ := fs.Canvas(fakeslack.CanvasShared); fc.Title != old+", edited" {
			t.Errorf("the canvas's title %q", fc.Title)
		}
		lines := []richtext.Span{{Kind: richtext.Text, Text: "Two"}, {Kind: richtext.Break}, {Kind: richtext.Text, Text: "lines"}}
		if err := a.SaveCanvasBlock(ctx, fakeslack.CanvasShared, edit(txt(old+", edited"), lines)); !errors.Is(err, quip.ErrUnsupported) {
			t.Errorf("a title with a line break: %v", err)
		}
		n := len(saves(fs))
		if err := a.SaveCanvasDelete(ctx, fakeslack.CanvasShared, tid, txt(old+", edited")); err != nil {
			t.Fatalf("the title emptied: %v", err)
		}
		rs := saves(fs)
		if len(rs) != n+1 || len(rs[n].Save.Sections) != 1 || rs[n].Save.Sections[0].Deleted != nil {
			t.Fatalf("the emptied title's save: %+v", rs[n:])
		}
		if fc, _ := fs.Canvas(fakeslack.CanvasShared); fc.Title != "" {
			t.Errorf("the emptied title %q", fc.Title)
		}
	})

	// A title every save's metadata can't carry yet is told, so the view keeps
	// the canvas's blocks out of the editor instead of refusing what's typed
	// in them; a control the document doesn't hold isn't in the title Slack's
	// export makes, so it doesn't stop the saves.
	t.Run("CanvasSaveTitleSaveable", func(t *testing.T) {
		a, _ := canvasApp(t)
		loadModel(t, a, fakeslack.CanvasShared)
		if ok, why := a.CanvasTitleSaveable(fakeslack.CanvasShared); !ok {
			t.Fatalf("a plain title: %q", why)
		}
		a.CanvasModel(fakeslack.CanvasShared, func(d *quip.Doc) {
			for _, s := range d.Sections() {
				if s.Type != nil && *s.Type == quip.TypeTitle {
					s.Content = &quip.Content{Title: &quip.ContentTitle{Text: quip.Ptr(`Launch <control id="temp:C:TTL00001"></control>`)}}
				}
			}
		})
		if ok, why := a.CanvasTitleSaveable(fakeslack.CanvasShared); !ok {
			t.Errorf("a title with a control the document doesn't hold: %q", why)
		}
	})
}
