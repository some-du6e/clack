package richtext

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/some-du6e/clack/internal/slack"
)

// A canvas preview's mentions are the thumbnail's Block Kit mentions,
// ids only: a message names them through its resolver on each
// conversion, as Slack's FileQuip renders the thumbnail's Block Kit with
// the message renderer (BaseMrkdwnChannel, MemberSlug, UserGroup).
func TestCanvasPreviewMentions(t *testing.T) {
	sec := func(els string) string {
		return `{"type":"rich_text_section","elements":[` + els + `]}`
	}
	thumb := `{"blocks":[{"type":"header","text":{"type":"plain_text","text":"Title"}},` +
		`{"type":"rich_text","elements":[` + sec(`{"type":"channel","channel_id":"C1"},{"type":"text","text":" Guidelines"}`) + `]},` +
		`{"type":"rich_text","elements":[{"type":"rich_text_list","style":"bullet","elements":[` +
		sec(`{"type":"text","text":"first"}`) + `,` +
		sec(`{"type":"user","user_id":"U1","style":{"bold":true}},{"type":"text","text":" and "},{"type":"usergroup","usergroup_id":"S1"}`) +
		`]}]}]}`
	r := &thumbRes{fakeRes: R, thumbs: map[string]string{"F1": thumb}}
	f := canvasFileOf(t, r, "F1")
	var spans []Span
	for _, b := range f.CanvasPreview {
		spans = append(spans, b.Spans...)
		for _, it := range b.Items {
			spans = append(spans, it...)
		}
	}
	find := func(k SpanKind, id string) *Span {
		for i := range spans {
			if spans[i].Kind == k && spans[i].ID == id {
				return &spans[i]
			}
		}
		t.Fatalf("no %v %s in the preview %+v", k, id, spans)
		return nil
	}
	if s := find(Channel, "C1"); !strings.Contains(s.Text, "general") {
		t.Errorf("channel: %+v", s)
	}
	if s := find(User, "U1"); !strings.Contains(s.Text, "alice") || s.Style&Bold == 0 {
		t.Errorf("user in a list item: %+v", s)
	}
	if s := find(Usergroup, "S1"); !strings.Contains(s.Text, "design") {
		t.Errorf("group: %+v", s)
	}
}

// Synthetic fixtures only.

// thumbRes holds canvas thumbnails by file id (what store.Store's
// CanvasPreview answers).
type thumbRes struct {
	fakeRes
	thumbs map[string]string
	asked  []int64
}

func (r *thumbRes) CanvasPreview(fileID string, updated int64) (json.RawMessage, bool) {
	r.asked = append(r.asked, updated)
	t, ok := r.thumbs[fileID]
	if !ok {
		return nil, false
	}
	if t == "" {
		return nil, true
	}
	return json.RawMessage(t), true
}

func canvasFileOf(t *testing.T, r Resolver, id string) *File {
	t.Helper()
	m := slack.Message{Files: []slack.File{{ID: id, Mode: "quip", Filetype: "quip", Title: "Plan", Updated: 1795492383}}}
	for _, b := range FromMessage(r, &m).Blocks {
		if b.File != nil {
			return b.File
		}
	}
	t.Fatal("no file block")
	return nil
}

// useQuipBlocks for a message card (FileQuip with hideTitle; boot-shared
// 6WLC, build d4845cd3e2ea): the thumbnail's first 11 blocks without the
// first header, drawn as Block Kit; nothing for an errored thumbnail or
// one without blocks; a card with no thumbnail held asks for one.
func TestCanvasCardQuipBlocks(t *testing.T) {
	hdr := func(s string) string { return `{"type":"header","text":{"type":"plain_text","text":"` + s + `"}}` }
	para := func(s string) string {
		return `{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"` + s + `"}]}]}`
	}
	// a paragraph before the title's header: Slack drops the first header,
	// wherever it is, not the first block
	var bs []string
	bs = append(bs, para("lead"), hdr("Title"), para("one"), hdr("Second header"))
	for i := 2; i <= 12; i++ {
		bs = append(bs, para("p"+string(rune('a'+i))))
	}
	r := &thumbRes{thumbs: map[string]string{
		"F1": `{"blocks":[` + strings.Join(bs, ",") + `]}`,
		"F2": `{"blocks":[],"error":true}`,
		"F3": `{"blocks":[]}`,
		"F4": `{"error":false}`,
		"F5": "",
	}}
	f := canvasFileOf(t, r, "F1")
	if f.CanvasPreviewWanted {
		t.Error("a held thumbnail's card asks for one")
	}
	var texts []string
	for _, b := range f.CanvasPreview {
		texts = append(texts, PlainText(Doc{Blocks: []Block{b}}))
	}
	// 11 blocks: lead, Title (dropped), one, Second header, pc … pi
	want := []string{"lead", "one", "Second header", "pc", "pd", "pe", "pf", "pg", "ph", "pi"}
	if strings.Join(texts, "|") != strings.Join(want, "|") {
		t.Errorf("preview blocks %q, want %q (11 blocks, the first header dropped)", texts, want)
	}
	for _, id := range []string{"F2", "F3", "F4", "F5"} {
		if f := canvasFileOf(t, r, id); len(f.CanvasPreview) != 0 || f.CanvasPreviewWanted {
			t.Errorf("%s: preview %v (wanted %v), want none", id, f.CanvasPreview, f.CanvasPreviewWanted)
		}
	}
	f = canvasFileOf(t, r, "F9")
	if !f.CanvasPreviewWanted || f.CanvasUpdated != 1795492383 || r.asked[len(r.asked)-1] != 1795492383 {
		t.Errorf("a card with no thumbnail: wanted %v at %d (asked with %v)", f.CanvasPreviewWanted, f.CanvasUpdated, r.asked)
	}
}

// Synthetic fixtures only. The shapes are a live canvas-section link's
// (2026-11-12, keys and types only): a rich_text "canvas" element and a
// document_section unfurl.

type canvasRes struct {
	fakeRes
	refs   map[string]CanvasRef
	secs   map[string]json.RawMessage
	missed []string
}

func (r *canvasRes) CanvasRef(id string) (CanvasRef, bool) {
	c, ok := r.refs[id]
	if !ok {
		r.missed = append(r.missed, "f"+id)
	}
	return c, ok
}

func (r *canvasRes) CanvasSection(f, s string) (json.RawMessage, bool) {
	raw, ok := r.secs[f+"_"+s]
	if !ok {
		r.missed = append(r.missed, "s"+f+"_"+s)
	}
	return raw, ok
}

const csLink = "https://synthetic.enterprise.slack.com/docs/T1/F0CANV0001?focus_section_id=temp%3AC%3ASEC1"

func csMessage(withAttachment bool) *slack.Message {
	m := &slack.Message{Text: "<" + csLink + ">", Blocks: json.RawMessage(`[{"type":"rich_text","block_id":"b1","elements":[{"type":"rich_text_section","elements":[
		{"type":"canvas","file_id":"F0CANV0001","section_id":"temp:C:SEC1","text":"` + csLink + `","url":"` + csLink + `"}]}]}]`)}
	if withAttachment {
		_ = json.Unmarshal([]byte(`[{"from_url":"`+csLink+`","original_url":"`+csLink+`","text":"Ship the beta","fallback":"Ship the beta",
			"file_id":"F0CANV0001","document_section":{"section_id":"temp:C:SEC1","snippet":{"authors":[{"user_id":"U1","is_author":true,
			"is_recent_editor":false,"is_most_recent_editor":true}],"section_edited_ts":1762515690123456,"file_ids":[]}},
			"ts":1762515690,"footer":"Plans :smile:","author_name":"​","author_id":"U1",
			"blocks":[{"type":"rich_text","block_id":"temp:C:SEC1","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"Ship the beta"}]}]}],"id":1}]`),
			&m.Attachments)
	}
	return m
}

func slugOf(t *testing.T, d Doc) Span {
	t.Helper()
	for _, b := range d.Blocks {
		for _, s := range b.Spans {
			if s.Kind == Canvas {
				return s
			}
		}
	}
	t.Fatalf("no canvas slug in %+v", d.Blocks)
	return Span{}
}

// The slug names the canvas and the section ("{canvasName}: {sectionText}"),
// links to the canvas with the section, and draws the title's emoji.
func TestCanvasSlugSection(t *testing.T) {
	r := &canvasRes{refs: map[string]CanvasRef{"F0CANV0001": {Title: "Plans :smile:", Status: "normal"}},
		secs: map[string]json.RawMessage{"F0CANV0001_temp:C:SEC1": json.RawMessage(`{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"A section whose text runs past the cut"}]}]}`)}}
	sp := slugOf(t, FromMessage(r, csMessage(false)))
	if sp.Text != "Plans :smile:: A section whose text runs…" {
		t.Errorf("label %q", sp.Text)
	}
	if sp.Icon != "canvas-content" || sp.Off || sp.ID != "F0CANV0001" {
		t.Errorf("slug %+v", sp)
	}
	if p := sp.PartSpans(); len(p) < 2 || p[1].Kind != Emoji || p[1].ID != "smile" {
		t.Errorf("the title's emoji isn't an emoji: %+v", p)
	}
	u, err := url.Parse(sp.URL)
	if err != nil || u.Query().Get("focus_section_id") != "temp:C:SEC1" || !strings.Contains(u.Path, "/docs/T1/F0CANV0001") {
		t.Errorf("url %q", sp.URL)
	}
}

// Without the canvas fetched yet, the message's own unfurl names it (its
// footer and blocks); without either it reads "Private canvas" with the
// lock (Slack's file stub) and asks for it.
func TestCanvasSlugHints(t *testing.T) {
	r := &canvasRes{}
	d := FromMessage(r, csMessage(true))
	if sp := slugOf(t, d); sp.Text != "Plans :smile:: Ship the beta" {
		t.Errorf("label from the unfurl %q", sp.Text)
	}
	var an *CanvasAnchor
	var att *Attachment
	for _, b := range d.Blocks {
		if b.Kind == AttachmentBlock && b.Att != nil && b.Att.Anchor != nil {
			att, an = b.Att, b.Att.Anchor
		}
	}
	if an == nil {
		t.Fatal("no canvas-section card")
	}
	if an.FileID != "F0CANV0001" || an.SectionID != "temp:C:SEC1" || an.Icon != "canvas-content" || att.FromURL != csLink {
		t.Errorf("card %+v from %q", an, att.FromURL)
	}
	if PlainSpans(an.FooterTitle) != "Plans :smile:" || len(att.Text) != 1 || SpansText(att.Text[0].Spans) != "Ship the beta" {
		t.Errorf("footer %q, text %+v", PlainSpans(an.FooterTitle), att.Text)
	}
	if att.AuthorName != "" {
		t.Errorf("the card has an author row (%q); Slack's QuipAnchorLink draws none", att.AuthorName)
	}

	r2 := &canvasRes{}
	sp := slugOf(t, FromMessage(r2, csMessage(false)))
	if sp.Text != "Private canvas" || sp.Icon != "lock" || sp.Off {
		t.Errorf("unknown canvas %+v", sp)
	}
	if len(r2.missed) == 0 || r2.missed[0] != "fF0CANV0001" {
		t.Errorf("not asked for: %v", r2.missed)
	}
}

// A deleted canvas is the disabled "Deleted canvas" slug with the trash
// icon; a missing section reads "{canvasName}: …"; hide_title drops the
// name; a bare element is the canvas's name alone.
func TestCanvasSlugVariants(t *testing.T) {
	r := &canvasRes{refs: map[string]CanvasRef{"F0CANV0001": {Status: "deleted"}, "F0CANV0002": {Title: "Notes", Status: "normal"}},
		secs: map[string]json.RawMessage{"F0CANV0002_temp:C:GONE": nil, "F0CANV0002_temp:C:S2": json.RawMessage(`{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"Two"}]}]}`)}}
	doc := func(el string) Span {
		return slugOf(t, FromMessage(r, &slack.Message{Blocks: json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[` + el + `]}]}]`)}))
	}
	if sp := doc(`{"type":"canvas","file_id":"F0CANV0001"}`); sp.Text != "Deleted canvas" || sp.Icon != "trash" || !sp.Off {
		t.Errorf("deleted %+v", sp)
	}
	if sp := doc(`{"type":"canvas","file_id":"F0CANV0002","section_id":"temp:C:GONE"}`); sp.Text != "Notes: …" {
		t.Errorf("missing section %q", sp.Text)
	}
	if sp := doc(`{"type":"canvas","file_id":"F0CANV0002","section_id":"temp:C:S2","hide_title":true}`); sp.Text != "Two" {
		t.Errorf("hide_title %q", sp.Text)
	}
	if sp := doc(`{"type":"canvas","file_id":"F0CANV0002"}`); sp.Text != "Notes" || !strings.HasPrefix(sp.URL, "https://app.slack.com/docs/-/F0CANV0002") {
		t.Errorf("bare %+v", sp)
	}
}

// fileRefRes is the fake resolver with files.info answers.
type fileRefRes struct {
	fakeRes
	refs map[string]CanvasRef
}

func (r fileRefRes) CanvasRef(id string) (CanvasRef, bool) {
	ref, ok := r.refs[id]
	return ref, ok
}

func (fileRefRes) CanvasSection(string, string) (json.RawMessage, bool) { return nil, false }

// An inline rich_text file element is Slack's File slug (boot-shared
// v1Jk via c2gp's rich_text_file remap): getFileSlugAttributes' label and
// icon for the file (the message's own, else files.info), the slug
// disabled unless the file is there to see; the element's text unused.
// The label is getFileDisplayName: the title, the name, the status's
// string ("Deleted file", "Hidden file", "Deleted canvas"…), "Untitled";
// a file not fetched yet is the store's unknown object, a normal
// "Untitled" file slug. A normal file's label is its Name (emoji drawn),
// in the element's style.
func TestRichTextFileSlug(t *testing.T) {
	r := fileRefRes{refs: map[string]CanvasRef{
		"F3":  {Title: "Spec", Status: "normal"},
		"F4":  {Status: "hidden"},
		"F6":  {Status: "deleted"},
		"F10": {Status: "deleted", Kind: "canvas", Filetype: "quip"},
	}}
	for id, ref := range skillRefs() { // F11 a skill canvas, F12 a skill set folder
		r.refs[id] = ref
	}
	el := func(id string) string {
		return `{"type":"file","file_id":"` + id + `","url":"https://x.slack.com/files/U1/` + id + `/f","text":"ignored"}`
	}
	m := msg(t, `{"ts":"1.0","text":"x","files":[
		{"id":"F1","name":"q3.pdf","title":"Q3 report.pdf","filetype":"pdf","mimetype":"application/pdf"},
		{"id":"F2","name":"clip.m4a","title":"","filetype":"m4a","subtype":"slack_audio"},
		{"id":"F7","mode":"tombstone"},
		{"id":"F8","name":"big.mov","title":"","filetype":"mov","mode":"hidden_by_limit"},
		{"id":"F9","name":"launch.png","title":":smile: Launch","filetype":"png","mode":"hosted"}],
		"blocks":[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[
		`+el("F1")+`,{"type":"text","text":" "},`+el("F2")+`,{"type":"text","text":" "},`+el("F3")+`,{"type":"text","text":" "},
		`+el("F4")+`,{"type":"text","text":" "},`+el("F5")+`,{"type":"text","text":" "},`+el("F6")+`,
		{"type":"rich_text_file","file_id":"F3","url":"https://x.slack.com/files/U1/F3/f"},{"type":"file","url":"https://x.test/no-id"},
		`+el("F7")+`,`+el("F8")+`,{"type":"file","file_id":"F9","url":"https://x.slack.com/files/U1/F9/f","style":{"bold":true}},
		`+el("F10")+`,`+el("F11")+`,`+el("F12")+`]}]}]}`)
	d := FromMessage(r, m)
	slug := func(id, icon, text string, off bool) Span {
		s := Span{Kind: Canvas, ID: id, URL: "https://x.slack.com/files/U1/" + id + "/f", Icon: icon, Text: text, Off: off}
		if text != "" {
			s.Parts = &SpanParts{Spans: []Span{tx(text)}}
		}
		return s
	}
	var spans []Span
	for _, b := range d.Blocks {
		if b.Kind == Paragraph {
			spans = b.Spans
		}
	}
	f9 := slug("F9", "image", ":smile: Launch", false)
	f9.Style = Bold
	smile := em("smile")
	smile.Style = Bold
	f9.Parts = &SpanParts{Spans: []Span{smile, {Kind: Text, Text: " Launch", Style: Bold}}}
	eq(t, "file slugs", spans, []Span{
		slug("F1", "pdf-file", "Q3 report.pdf", false), tx(" "),
		slug("F2", "music", "Audio clip", false), tx(" "),
		slug("F3", "file", "Spec", false), tx(" "),
		slug("F4", "eye-closed", "Hidden file", true), tx(" "),
		slug("F5", "file", "Untitled", false), tx(" "), // not fetched yet: the store's unknown object, normal
		slug("F6", "trash", "Deleted file", true),
		slug("F3", "file", "Spec", false),
		slug("F7", "trash", "Deleted file", true), // a tombstone in the message's own files
		slug("F8", "eye-closed", "big.mov", true), // hidden by the storage limit: its name still labels it
		f9,
		slug("F10", "trash", "Deleted canvas", true),
		// F11, a skill canvas, draws nothing
		slug("F12", "book", "skills", false), // a skill set folder
	})
	for _, c := range []struct{ ft, mode, sub, want string }{
		{"mp4", "", "", "video"}, {"go", "", "", "code"}, {"xlsx", "", "", "spreadsheet"}, {"png", "", "", "image"},
		{"zip", "", "", "zip"}, {"quip", "", "", "canvas-content"}, {"", "", "", "file"}, {"mp3", "", "", "music"},
		{"weird", "huddle_transcript", "", "transcript"}, {"folder_skill_set", "", "", "book"}, {"key", "", "", "presentation"},
	} {
		if got := fileTypeIconOf(c.ft, c.mode, c.sub); got != c.want {
			t.Errorf("FileTypeIcon(%q, %q, %q) = %q, want %q", c.ft, c.mode, c.sub, got, c.want)
		}
	}
}

// fileTypeIconOf is FileTypeIcon (fileslug.go). Tests reach it only
// through this file, so the red-evidence commit can stub it.
func fileTypeIconOf(ft, mode, subtype string) string { return FileTypeIcon(ft, mode, subtype) }

// skillRefs are files.info answers for a skill canvas (F11) and a skill
// set folder (F12).
func skillRefs() map[string]CanvasRef {
	return map[string]CanvasRef{
		"F11": {Title: "Plan", Status: "normal", Kind: "canvas", Filetype: "quip", IsSkill: true},
		"F12": {Name: "skills", Status: "normal", Filetype: "folder", FolderType: "skill_set"},
	}
}

// List slugs (0MEu ListRecord with QFv5 getListSlugAttributes) and file
// channels (lH2I renderFileChannelSlug). Synthetic fixtures only, in the
// shape of a rich_text list_record element (keys only).

type listRes struct {
	canvasRes
	recs  map[string]lrName
	files map[string]FileChannel
}

type lrName struct {
	raw   json.RawMessage
	state string
}

func (r *listRes) ListRecordName(f, rec string) (json.RawMessage, string, bool) {
	n, ok := r.recs[f+"_"+rec]
	return n.raw, n.state, ok
}

func (r *listRes) FileChannel(id string) (FileChannel, bool) {
	fc, ok := r.files[id]
	return fc, ok
}

func lrMessage(el string) *slack.Message {
	return &slack.Message{Text: "x", Blocks: json.RawMessage(`[{"type":"rich_text","block_id":"b1","elements":[{"type":"rich_text_section","elements":[` + el + `]}]}]`)}
}

func TestListSlugVariants(t *testing.T) {
	name := json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"Write the launch announcement for Tuesday"}]}]}]`)
	r := &listRes{canvasRes: canvasRes{refs: map[string]CanvasRef{
		"F0LIST01": {Title: "Launch tracker :rocket:", Status: "normal", Kind: "list", Views: map[string]string{"View1": "Board"}},
		"F0GONE01": {Status: "deleted"},
		"F0PRIV01": {Status: "hidden"},
	}}, recs: map[string]lrName{
		"F0LIST01_Rec1":  {raw: name, state: "base"},
		"F0LIST01_Rec0":  {state: "base"},
		"F0LIST01_RecX":  {state: "deleted"},
		"F0LIST01_RecNE": {state: "missing"},
	}}
	cases := []struct {
		el, text, icon string
		off            bool
	}{
		{`{"type":"list_record","file_id":"F0LIST01"}`, "Launch tracker :rocket:", "lists", false},
		{`{"type":"list_record","file_id":"F0LIST01","record_id":"Rec1"}`, "Write the launch announce…", "list-item", false},
		{`{"type":"list_record","file_id":"F0LIST01","record_id":"Rec0"}`, "Untitled item", "list-item", false},
		{`{"type":"list_record","file_id":"F0LIST01","record_id":"RecX"}`, "Deleted item", "trash", true},
		{`{"type":"list_record","file_id":"F0LIST01","record_id":"RecNE"}`, "Item not found", "list-item", false},
		{`{"type":"list_record","file_id":"F0LIST01","view_id":"View1"}`, "Launch tracker :rocket:: Board", "lists", false},
		{`{"type":"list_record","file_id":"F0LIST01","view_id":"ViewGone"}`, "Deleted list view", "trash", true},
		{`{"type":"list_record","file_id":"F0GONE01","record_id":"Rec1"}`, "Deleted list", "trash", true},
		{`{"type":"list_record","file_id":"F0PRIV01"}`, "Private list", "lock", false},
	}
	for _, c := range cases {
		sp := slugOf(t, FromMessage(r, lrMessage(c.el)))
		if sp.Text != c.text || sp.Icon != c.icon || sp.Off != c.off {
			t.Errorf("%s: %q %q off %v, want %q %q %v", c.el, sp.Text, sp.Icon, sp.Off, c.text, c.icon, c.off)
		}
	}
	sp := slugOf(t, FromMessage(r, lrMessage(`{"type":"list_record","file_id":"F0LIST01","record_id":"Rec1"}`)))
	if sp.URL != "https://app.slack.com/lists/-/F0LIST01?record_id=Rec1" || sp.ID != "F0LIST01" {
		t.Errorf("link %q id %q", sp.URL, sp.ID)
	}
	// a list the resolver doesn't know yet (`if (!p) return null`) or a
	// record it doesn't (not_loaded: the shimmer): nothing drawn
	for _, el := range []string{`{"type":"list_record","file_id":"F0LIST01","record_id":"RecUnknown"}`, `{"type":"list_record","file_id":"F0NEW001"}`} {
		for _, b := range FromMessage(r, lrMessage(el)).Blocks {
			for _, s := range b.Spans {
				if s.Kind == Canvas {
					t.Errorf("%s drew %+v", el, s)
				}
			}
		}
	}
	if len(r.missed) == 0 || r.missed[len(r.missed)-1] != "fF0NEW001" {
		t.Errorf("unknown list not asked for: %v", r.missed)
	}
}

// renderFileChannelSlug: a file channel's <#C…> and its rich_text channel
// element draw as the canvas or list slug; other channels stay mentions.
func TestFileChannelSlugs(t *testing.T) {
	r := &listRes{canvasRes: canvasRes{refs: map[string]CanvasRef{
		"F0CANV01": {Title: "Plans", Status: "normal", Kind: "canvas"},
		"F0LIST01": {Title: "Launch tracker", Status: "normal", Kind: "list"},
	}}, files: map[string]FileChannel{"C0CANV01": {Kind: "canvas", FileID: "F0CANV01"}, "C0LIST01": {Kind: "list", FileID: "F0LIST01"}}}
	m := &slack.Message{Text: "see <#C0CANV01> and <#C0LIST01|tracker> and <#C1>"}
	var got []string
	for _, b := range FromMessage(r, m).Blocks {
		for _, s := range b.Spans {
			switch s.Kind {
			case Canvas:
				got = append(got, s.Icon+":"+s.Text)
			case Channel:
				got = append(got, "#:"+s.Text)
			}
		}
	}
	if want := []string{"canvas-content:Plans", "lists:Launch tracker", "#:#general"}; len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("mrkdwn: %q", got)
	}
	rt := lrMessage(`{"type":"channel","channel_id":"C0LIST01"}`)
	if sp := slugOf(t, FromMessage(r, rt)); sp.Icon != "lists" || sp.Text != "Launch tracker" {
		t.Errorf("rich_text channel element: %+v", sp)
	}
}

// SimpleMessagePreview's text per message shape (cjey, QnfD truncateBlocks
// with fEfI isContentBlock, zqto, c7LH, l8BP; build fa938a086569). The
// agent footer is Karim's report (2026-11-12): Activity showed "done in
// under a" (the context line, cut) where Slack shows the message's text.
func TestPreviewFromMessage(t *testing.T) {
	ctx := `{"type":"context","elements":[{"type":"mrkdwn","text":"_done in under a second_"}]}`
	fb := `{"type":"context_actions","elements":[{"type":"feedback_buttons","action_id":"f",` +
		`"positive_button":{"text":{"type":"plain_text","text":"Good response"},"value":"up"},` +
		`"negative_button":{"text":{"type":"plain_text","text":"Bad response"},"value":"down"}}]}`
	rich := func(s string) string {
		b, _ := json.Marshal(s)
		return `{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":` + string(b) + `}]}]}`
	}
	unfurl := []slack.Attachment{{IsMsgUnfurl: true, FromURL: "https://x.slack.com/archives/C1/p1", Text: "the shared message"}}
	for _, tc := range []struct {
		name, text, blocks string
		atts               []slack.Attachment
		subtype            string
		want               string
		ok                 bool
	}{
		{name: "agent footer: context and feedback buttons", text: "done in under a second", blocks: "[" + ctx + "," + fb + "]",
			want: "done in under a second", ok: true},
		{name: "rich text before a context line", text: "fallback", blocks: "[" + rich("pong") + "," + ctx + "," + fb + "]",
			want: "pong", ok: true},
		{name: "context line first", text: "fallback", blocks: "[" + ctx + "," + rich("the answer") + "]", want: "the answer", ok: true},
		{name: "markdown block (chat.update markdown_text)", text: "pong",
			blocks: `[{"type":"markdown","text":"pong"}]`, want: "pong", ok: true},
		{name: "section text only, no fields or accessory", text: "x",
			blocks: `[{"type":"section","text":{"type":"mrkdwn","text":"*deploy* done"},"fields":[{"type":"mrkdwn","text":"env: prod"}],` +
				`"accessory":{"type":"button","text":{"type":"plain_text","text":"Open"},"action_id":"o"}}]`,
			want: "deploy done", ok: true},
		{name: "header and section, one per line", text: "x",
			blocks: `[{"type":"header","text":{"type":"plain_text","text":"Weekly report"}},{"type":"divider"},` +
				`{"type":"section","text":{"type":"plain_text","text":"All green"}}]`,
			want: "Weekly report\nAll green", ok: true},
		{name: "section without a text is not previewable", text: "the text",
			blocks: `[{"type":"section","fields":[{"type":"mrkdwn","text":"a"}]}]`, want: "the text", ok: true},
		{name: "empty rich_text is not previewable", text: "the text", blocks: `[{"type":"rich_text","elements":[]}]`,
			want: "the text", ok: true},
		{name: "plan only: its title", text: "agent reply",
			blocks: `[{"type":"plan","title":"Thinking completed","tasks":[{"task_id":"1","title":"Read","status":"complete"}]}]`,
			want:   "Thinking completed", ok: true},
		{name: "untitled plan: the task in progress", text: "agent reply",
			blocks: `[{"type":"plan","tasks":[{"task_id":"1","title":"Read","status":"complete"},{"task_id":"2","title":"Write","status":"in_progress"}]}]`,
			want:   "Write", ok: true},
		{name: "plan and a context line: the text", text: "agent reply",
			blocks: `[{"type":"plan","title":"T","tasks":[]},` + ctx + `]`, want: "agent reply", ok: true},
		{name: "a simple message unfurl: the shared message's text", text: "<https://x.slack.com/archives/C1/p1>",
			blocks: `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"link","url":"https://x.slack.com/archives/C1/p1"}]}]}]`,
			atts:   unfurl, want: "the shared message", ok: true},
		{name: "attachment fallback without text", blocks: "[" + ctx + "]",
			atts: []slack.Attachment{{Fallback: "Build #12 passed", Text: "details"}}, want: "Build #12 passed", ok: true},
		{name: "no blocks keeps the document", text: "plain", ok: false},
		{name: "nothing to preview keeps the document", blocks: "[" + ctx + "]", ok: false},
		{name: "tombstone", text: "x", blocks: "[" + rich("x") + "]", subtype: "tombstone", ok: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &slack.Message{Type: "message", TS: "1.000100", User: "U1", Text: tc.text, Subtype: tc.subtype, Attachments: tc.atts}
			if tc.blocks != "" {
				m.Blocks = json.RawMessage(tc.blocks)
			}
			d, ok := PreviewFromMessage(R, m)
			if ok != tc.ok {
				t.Fatalf("ok %v, want %v (%q)", ok, tc.ok, PlainText(d))
			}
			if got := PlainText(d); ok && got != tc.want {
				t.Errorf("preview %q, want %q", got, tc.want)
			}
			for _, b := range d.Blocks {
				if b.Kind == Context || b.Kind == Agent || b.Kind == Actions || b.Kind == AttachmentBlock || b.Kind == FileBlock {
					t.Errorf("a %v block in the preview", b.Kind)
				}
			}
		})
	}
}

// A message without blocks but with attachments (a bot's unfurl or
// legacy attachment): SimpleMessagePreview draws getMessageRootText as
// mrkdwn, never the attachment card (cjey's last return; the 2026-11-22
// relatives of the search card's flattened unfurl).
func TestPreviewNoBlocksAttachmentText(t *testing.T) {
	x := slack.Attachment{ID: 1, FromURL: "https://x.com/pontusab/status/1", ServiceName: "X (formerly Twitter)",
		AuthorName: "Pontus Abrahamsson (@pontusab) on X", Text: "Updated: prompt", Fallback: "X (formerly Twitter): Pontus"}
	for _, tc := range []struct {
		name, text, subtype, want string
	}{
		{"a bot's attachment only: its fallback", "", "bot_message", "X (formerly Twitter): Pontus"},
		{"text and an unfurl: the text", "look at <https://x.com/pontusab/status/1>", "", "look at https://x.com/pontusab/status/1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &slack.Message{Type: "message", TS: "1.000100", User: "U1", Text: tc.text, Subtype: tc.subtype, Attachments: []slack.Attachment{x}}
			d, ok := PreviewFromMessage(R, m)
			if !ok {
				t.Fatal("no preview: the caller would draw the attachment card")
			}
			if got := PlainText(d); got != tc.want {
				t.Errorf("preview %q, want %q", got, tc.want)
			}
			for _, b := range d.Blocks {
				if b.Kind == AttachmentBlock {
					t.Error("an attachment in the preview")
				}
			}
		})
	}
}

// PreviewLinks: SimpleRichTextPreview's links are plain hyperlinks, a
// truncated one's text (or its URL) as written, in a paragraph, a list
// item and a nested block; the document given is not changed.
func TestPreviewLinksPlain(t *testing.T) {
	link := func(text string) Span {
		return Span{Kind: Link, URL: "https://example.com/doc", Text: text, Truncated: true}
	}
	d := Doc{Blocks: []Block{
		{Kind: Paragraph, Spans: []Span{{Kind: Text, Text: "see "}, link("example.com/doc")}},
		{Kind: List, Items: [][]Span{{{Kind: Text, Text: "one"}}, {link("")}}},
		{Kind: Paragraph, Children: []Block{{Kind: Paragraph, Spans: []Span{link("example.com/x")}}}},
	}}
	got := PreviewLinks(d)
	for _, sp := range [...]Span{got.Blocks[0].Spans[1], got.Blocks[1].Items[1][0], got.Blocks[2].Children[0].Spans[0]} {
		if sp.Truncated {
			t.Errorf("%+v still truncated", sp)
		}
	}
	if s := got.Blocks[1].Items[1][0].Text; s != "https://example.com/doc" {
		t.Errorf("a link without text reads %q, want its URL", s)
	}
	if !d.Blocks[0].Spans[1].Truncated || !d.Blocks[1].Items[1][0].Truncated || !d.Blocks[2].Children[0].Spans[0].Truncated {
		t.Error("PreviewLinks changed the document it was given")
	}
	plain := Doc{Blocks: []Block{{Kind: Paragraph, Spans: []Span{{Kind: Text, Text: "x"}}}}}
	if p := PreviewLinks(plain); &p.Blocks[0] != &plain.Blocks[0] {
		t.Error("a document without truncated links was copied")
	}
}
