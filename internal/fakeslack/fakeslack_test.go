package fakeslack

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/some-du6e/clack/internal/canvas"
	"github.com/some-du6e/clack/internal/permapguard"
	"github.com/some-du6e/clack/internal/quip"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
)

func TestFake(t *testing.T) {
	t.Run("FakeServesBootMethods", testFakeServesBootMethods)
	t.Run("CommandTextSpacesBeforeBreak", testCommandTextSpacesBeforeBreak)
	t.Run("QuipLoadData", testQuipLoadData)
	t.Run("QuipFetchFollowsOtherEdits", testQuipFetchFollowsOtherEdits)
	t.Run("QuipSaveShowsInTheExport", testQuipSaveShowsInTheExport)
	t.Run("QuipSaveRefusals", testQuipSaveRefusals)
	t.Run("Gallery", testGallery)
}

func testFakeServesBootMethods(t *testing.T) {
	s, err := Start(Small)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := slack.New(s.Creds())
	ctx := context.Background()
	convs, err := c.Conversations(ctx)
	if err != nil || len(convs) != Small.Channels+Small.DMs+1 { // + blockkit-gallery
		t.Fatalf("conversations: %d, %v", len(convs), err)
	}
	em, err := c.EmojiList(ctx)
	if err != nil || len(em) < Small.Emoji {
		t.Fatalf("emoji: %d, %v", len(em), err)
	}
	us, err := c.UsersInfo(ctx, []string{SelfID, "U0FAKE00003"})
	if err != nil || len(us) != 2 {
		t.Fatalf("edge users/info: %d, %v", len(us), err)
	}
	p1, err := c.History(ctx, convs[1].ID, slack.HistoryOpts{Limit: 50})
	if err != nil || len(p1.Messages) != 50 || !p1.HasMore {
		t.Fatalf("history page 1: %d more=%v %v", len(p1.Messages), p1.HasMore, err)
	}
	p2, err := c.History(ctx, convs[1].ID, slack.HistoryOpts{Limit: 100, Latest: p1.Messages[49].TS})
	if err != nil || len(p2.Messages) != 70 || p2.HasMore {
		t.Fatalf("history page 2: %d more=%v %v", len(p2.Messages), p2.HasMore, err)
	}
	if !slackTSLess(p2.Messages[0].TS, p1.Messages[49].TS) {
		t.Fatal("page 2 not older than page 1")
	}
	if b, err := s.Fetch(ctx, s.URL+"img/32x16/x.png"); err != nil || len(b) < 50 {
		t.Fatalf("image: %d bytes, %v", len(b), err)
	}
	if b, err := s.Fetch(ctx, "https://a.slack-edge.com/production-standard-emoji-assets/16.0/apple-medium/1f600.png"); err != nil || len(b) < 50 {
		t.Fatalf("external image stand-in: %d bytes, %v", len(b), err)
	}
}

func TestGallerySurfaces(t *testing.T) {
	s, err := Start(Gallery)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := slack.New(s.Creds())
	ctx := context.Background()
	convs, err := c.Conversations(ctx)
	if err != nil || len(convs) != Small.Channels+Small.DMs+2 {
		t.Fatalf("conversations: %d, %v", len(convs), err)
	}
	var evs []map[string]any
	s.Emit = func(ev map[string]any) { evs = append(evs, ev) }
	var res struct {
		OK     bool              `json:"ok"`
		Error  string            `json:"error"`
		Errors map[string]string `json:"errors"`
		Action string            `json:"response_action"`
	}
	call := func(m string, p url.Values) {
		res.OK, res.Error, res.Errors, res.Action = false, "", nil, ""
		raw, err := c.Raw(ctx, m, p)
		var se *slack.Error
		if errors.As(err, &se) && len(se.Body) > 0 {
			raw = se.Body
		}
		_ = json.Unmarshal(raw, &res)
	}
	call("apps.actions.v2.execute", url.Values{"app_id": {AppAppID}, "action_id": {"SURFA1"}, "client_token": {"web-1"}})
	if len(evs) != 1 || evs[0]["type"] != "view_opened" || evs[0]["client_token"] != "web-1" {
		t.Fatalf("execute: %v", evs)
	}
	for i, want := range []string{"errors", "push"} {
		call("views.submit", url.Values{"view_id": {SurfTicketView}, "client_token": {fmt.Sprint("web-s", i)}})
		if got := res.Action; i == 0 && (res.Error != "validation_failed" || res.Errors["title"] == "") || i == 1 && got != want {
			t.Errorf("submit %d: %+v", i, res)
		}
	}
	call("views.submit", url.Values{"view_id": {"VSURF00002"}, "client_token": {"web-u"}})
	if res.Action != "update" {
		t.Errorf("update: %+v", res)
	}
	call("views.submit", url.Values{"view_id": {"VSURF00002"}, "client_token": {"web-c"}})
	if res.Action != "clear" {
		t.Errorf("clear: %+v", res)
	}
}

// The strict chat.command check reads convertDeltaToBlocks' K with
// JavaScript's classes: a no-break or ideographic space before the spaces
// is white space, so "a<N\P> \nb" is what Slack's client sends; trailing
// spaces after a word or a line's start (a CR, U+2028) before a line
// break are refused.
func testCommandTextSpacesBeforeBreak(t *testing.T) {
	block := func(text string) url.Values {
		b, _ := json.Marshal([]any{map[string]any{"type": "rich_text", "elements": []any{map[string]any{
			"type": "rich_text_section", "elements": []any{map[string]any{"type": "text", "text": text}}}}}})
		return url.Values{"blocks": {string(b)}}
	}
	for _, c := range []struct {
		text string
		bad  bool
	}{
		{"a\u00a0 \nb", false},
		{"a\u3000 \nb", false},
		{"a\t \nb", false},
		{"a b\nc", false},
		{"a \nb", true},
		{"a  \nb", true},
		{"a\r \nb", true},
		{"a\u2028 \nb", true},
	} {
		_, err := commandText(block(c.text))
		if refused := err != nil && strings.Contains(err.Error(), "spaces before a line break"); refused != c.bad {
			t.Errorf("%q: %v, want refused %v", c.text, err, c.bad)
		}
	}
}

func quipFake(t *testing.T) (*Server, *slack.Client) {
	t.Helper()
	s, err := Start(Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, slack.New(s.Creds())
}

func quipLoad(t *testing.T, c *slack.Client, thread string) *quip.Doc {
	t.Helper()
	b, err := c.CanvasCall(context.Background(), "load-data", []slack.CanvasField{{Name: "request_binary", Value: quip.MarshalBase64(quip.NewLoadRequest(thread))}})
	if err != nil {
		t.Fatalf("load-data: %v", err)
	}
	var w quip.LoadWrapper
	if err := quip.Unmarshal(b, &w); err != nil {
		t.Fatal(err)
	}
	d, err := quip.ReadLoad(thread, &w)
	if err != nil {
		t.Fatalf("ReadLoad: %v", err)
	}
	return d
}

func quipFetch(t *testing.T, c *slack.Client, d *quip.Doc) (changed []string, reload bool) {
	t.Helper()
	b, err := c.CanvasCall(context.Background(), "fetch-latest", []slack.CanvasField{{Name: "request_binary", Value: quip.MarshalBase64(d.FetchRequest())}})
	if err != nil {
		t.Fatalf("fetch-latest: %v", err)
	}
	var r quip.FetchResponse
	if err := quip.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	return d.Apply(&r)
}

// findText is the live text section whose plain text starts with prefix.
func findText(t *testing.T, d *quip.Doc, prefix string) *quip.Section {
	t.Helper()
	for _, s := range d.Sections() {
		if s.Type != nil && *s.Type == quip.TypeText && strings.HasPrefix(plainOfRTML(quip.SectionRTML(s)), prefix) {
			return s
		}
	}
	t.Fatalf("no text section starting %q", prefix)
	return nil
}

func testQuipLoadData(t *testing.T) {
	s, c := quipFake(t)
	thread := s.QuipThreadID(CanvasShared)
	d := quipLoad(t, c, thread)
	if got := *d.Document.ID; got != quipDocID(&FakeCanvas{ID: CanvasShared}) || quip.ShardChars(&d.Document) != "FAK" {
		t.Errorf("document %q", got)
	}
	secs := d.Sections()
	if len(secs) == 0 || *secs[0].Type != quip.TypeTitle || plainOfRTML(quip.SectionRTML(secs[0])) != "Weekly sync notes" {
		t.Fatalf("first section %+v", secs[0])
	}
	if h := findText(t, d, "Weekly sync"); *h.Style != quip.StyleH1 {
		t.Errorf("heading style %d", *h.Style)
	}
	p := findText(t, d, "Agenda")
	if rt := quip.SectionRTML(p); !strings.Contains(rt, "<b>bold</b>") || !strings.Contains(rt, "<control id=") {
		t.Errorf("paragraph RTML %q", rt)
	}
	ctl := d.Controls(p)
	if len(ctl) != 1 {
		t.Fatalf("controls %v", ctl)
	}
	if k, id := quip.Control(ctl[0]); k != quip.ControlEmoji || id != "tada" || *ctl[0].AltRTML != ":tada:" {
		t.Errorf("control %v %q", k, id)
	}
	ship := findText(t, d, "Ship the beta")
	if ship.Parents == nil || len(ship.Parents.IDs) != 1 || *ship.Parents.ContainerStyle != quip.StyleChecklist || !*ship.Attributes.Checked {
		t.Errorf("checklist item %+v", ship)
	}
	if list := d.Section(ship.Parents.IDs[0]); list == nil || *list.Type != quip.TypeList || *list.Style != quip.StyleChecklist {
		t.Errorf("its list %+v", list)
	}
	if shots := findText(t, d, "Screenshots"); *shots.Attributes.Indentation != 1 {
		t.Errorf("nested item indentation %d", *shots.Attributes.Indentation)
	}
	if q := findText(t, d, "Keep it short"); *q.Style != quip.StyleBlockquote {
		t.Errorf("quote style %d", *q.Style)
	}
	// the export's section ids are the model's
	fc, _ := s.Canvas(CanvasShared)
	fc.Doc.Walk(func(b *canvas.Block) bool {
		if b.Kind.IsText() && d.Section(b.ID) == nil {
			t.Errorf("block %s (%q) has no section", b.ID, b.Text())
		}
		return true
	})
	if rs := s.QuipRequests(); len(rs) != 1 || rs[0].Path != "load-data" || rs[0].Status != 200 ||
		strings.Join(rs[0].Fields, ",") != "request_binary,token" || rs[0].Load == nil {
		t.Errorf("requests %+v", rs)
	}

	// preserialized: the same sections, as bytes
	s.PreserializeQuipSections(true)
	b, err := c.CanvasCall(context.Background(), "load-data", []slack.CanvasField{{Name: "request_binary", Value: quip.MarshalBase64(quip.NewLoadRequest(thread))}})
	if err != nil {
		t.Fatal(err)
	}
	var w quip.LoadWrapper
	if err := quip.Unmarshal(b, &w); err != nil || len(w.Response.Objects.Sections) != 0 || w.Preserialized == nil {
		t.Fatalf("preserialized answer: %v", err)
	}
	d2, err := quip.ReadLoad(thread, &w)
	if err != nil || len(d2.Sections()) != len(secs) {
		t.Errorf("preserialized: %d sections, %v (want %d)", len(d2.Sections()), err, len(secs))
	}

	// a thread nobody has: Quip's NOT_FOUND
	b, _ = c.CanvasCall(context.Background(), "load-data", []slack.CanvasField{{Name: "request_binary", Value: quip.MarshalBase64(quip.NewLoadRequest("NOSUCHTHRD"))}})
	_ = quip.Unmarshal(b, &w)
	var le *quip.LoadError
	if _, err := quip.ReadLoad("NOSUCHTHRD", &w); !errors.As(err, &le) || len(le.Reasons) != 1 || le.Reasons[0] != quip.FailNotFound {
		t.Errorf("unknown thread: %v", err)
	}
}

// rawCanvasCall posts body to /canvas/-/path as it is.
func rawCanvasCall(t *testing.T, s *Server, method, path, query, body string, h map[string]string) (int, string) {
	t.Helper()
	r, _ := http.NewRequest(method, s.URL+"canvas/-/"+path+"?"+query, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Cookie", "d=xoxd-fake")
	for k, v := range h {
		if v == "" {
			r.Header.Del(k)
		} else {
			r.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestQuipRefusesWhatSlackWouldNotSend(t *testing.T) {
	s, _ := quipFake(t)
	thread := s.QuipThreadID(CanvasShared)
	good := func(m any) string {
		return "request_binary=" + strings.NewReplacer("+", "%2B", "/", "%2F", "=", "%3D").Replace(quip.MarshalBase64(m)) + "&token=" + OrgToken
	}
	load := quip.NewLoadRequest(thread)
	if code, _ := rawCanvasCall(t, s, "POST", "load-data", "_x_version_ts=noversion", good(load), nil); code != 200 {
		t.Fatalf("Slack's own request: %d", code)
	}
	raw := quip.Marshal(load)
	unpacked := append(append([]byte{}, raw...), 0x22, 0x00) // an empty parcel (field 4): Slack's request has none
	b64 := func(b []byte) string {
		return strings.NewReplacer("+", "%2B", "/", "%2F", "=", "%3D").Replace(base64.StdEncoding.EncodeToString(b))
	}
	two := &quip.LoadRequest{ObjectIDs: []string{thread, thread}, BulkLoads: load.BulkLoads}
	action := quip.NewLoadRequest(thread)
	action.UserAction = quip.Ptr("open")
	for _, c := range []struct {
		name, method, path, query, body string
		h                               map[string]string
		code                            int
		json                            string
	}{
		{"GET", "GET", "load-data", "_x_version_ts=noversion", good(load), nil, 405, ""},
		{"no version", "POST", "load-data", "", good(load), nil, 400, ""},
		{"a page version", "POST", "load-data", "_x_version_ts=123", good(load), nil, 400, ""},
		{"another call", "POST", "run-document-fixers", "_x_version_ts=noversion", good(load), nil, 404, ""},
		{"an Origin", "POST", "load-data", "_x_version_ts=noversion", good(load), map[string]string{"Origin": "https://app.slack.com"}, 400, ""},
		{"JSON body", "POST", "load-data", "_x_version_ts=noversion", good(load), map[string]string{"Content-Type": "application/json"}, 400, ""},
		{"no cookie", "POST", "load-data", "_x_version_ts=noversion", good(load), map[string]string{"Cookie": ""}, 200, "invalid_auth"},
		{"a plus", "POST", "load-data", "_x_version_ts=noversion", good(load) + "&x=a+b", nil, 400, ""},
		{"token first", "POST", "load-data", "_x_version_ts=noversion", "token=" + OrgToken + "&request_binary=" + b64(raw), nil, 400, ""},
		{"no token", "POST", "load-data", "_x_version_ts=noversion", "request_binary=" + b64(raw), nil, 400, ""},
		{"the team token", "POST", "load-data", "_x_version_ts=noversion", "request_binary=" + b64(raw) + "&token=" + TeamToken, nil, 200, "invalid_auth"},
		{"an extra field", "POST", "load-data", "_x_version_ts=noversion", good(load) + "&x=1", nil, 400, ""},
		// 26 bytes: standard base64 ends in "=" (Go's decoder skips line breaks even when strict)
		{"base64 without its padding", "POST", "load-data", "_x_version_ts=noversion", "request_binary=" + base64.RawStdEncoding.EncodeToString(unpacked) + "&token=" + OrgToken, nil, 400, ""},
		{"bytes Slack doesn't write", "POST", "load-data", "_x_version_ts=noversion", "request_binary=" + b64(unpacked) + "&token=" + OrgToken, nil, 400, ""},
		{"two threads", "POST", "load-data", "_x_version_ts=noversion", good(two), nil, 400, ""},
		{"a user action", "POST", "load-data", "_x_version_ts=noversion", good(action), nil, 400, ""},
		{"a fetch for nothing", "POST", "fetch-latest", "_x_version_ts=noversion", good(&quip.FetchRequest{}), nil, 400, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, body := rawCanvasCall(t, s, c.method, c.path, c.query, c.body, c.h)
			if code != c.code {
				t.Errorf("status %d, want %d (%s)", code, c.code, body)
			}
			if c.json != "" && !strings.Contains(body, `"error":"`+c.json+`"`) {
				t.Errorf("answer %q, want the %s error", body, c.json)
			}
			if rs := s.QuipRequests(); rs[len(rs)-1].Why == "" {
				t.Errorf("logged without a reason: %+v", rs[len(rs)-1])
			}
		})
	}
}

func testQuipFetchFollowsOtherEdits(t *testing.T) {
	s, c := quipFake(t)
	d := quipLoad(t, c, s.QuipThreadID(CanvasShared))
	if changed, reload := quipFetch(t, c, d); len(changed) != 0 || reload {
		t.Errorf("nothing changed, yet %v %v", changed, reload)
	}
	max0 := *d.Document.MaxSectionSequence
	s.EditCanvasAsOther(CanvasShared, "Added by someone else")
	changed, _ := quipFetch(t, c, d)
	added := findText(t, d, "Added by someone else")
	if len(changed) != 1 || changed[0] != *added.ID || *added.Sequence <= max0 || *d.Document.MaxSectionSequence != *added.Sequence {
		t.Errorf("changed %v, section %+v, max %d -> %d", changed, added, max0, *d.Document.MaxSectionSequence)
	}
	if secs := d.Sections(); secs[len(secs)-1] != added {
		t.Errorf("the appended paragraph isn't last")
	}
	s.InsertCanvasAsOther(CanvasShared, 0, "First now")
	quipFetch(t, c, d)
	if secs := d.Sections(); plainOfRTML(quip.SectionRTML(secs[1])) != "First now" {
		t.Errorf("the inserted paragraph isn't right after the title: %q", plainOfRTML(quip.SectionRTML(secs[1])))
	}
	// another client removes a block: a deleted section, out of the index
	cs := s.canvasStore()
	cs.mu.Lock()
	fc := cs.byID[CanvasShared]
	gone := fc.Doc.Blocks[len(fc.Doc.Blocks)-1].ID
	fc.Doc.Blocks = fc.Doc.Blocks[:len(fc.Doc.Blocks)-1]
	cs.mu.Unlock()
	quipFetch(t, c, d)
	if sec := d.Section(gone); sec == nil || sec.Deleted == nil || !*sec.Deleted {
		t.Errorf("removed block's section %+v", sec)
	}
	for _, sec := range d.Sections() {
		if *sec.ID == gone {
			t.Error("a deleted section is still listed")
		}
	}
}

// save posts edit-document as Slack's client does. title "auto" sends the
// title metadata of d's title section (as every save of a canvas does),
// "" no title at all, anything else that title with the right rich text.
func save(t *testing.T, c *slack.Client, d *quip.Doc, seq int, title string, data *quip.DocumentData) (*quip.EditAnswer, error) {
	t.Helper()
	rtml := ""
	for _, sec := range d.Sections() {
		if sec.Type != nil && *sec.Type == quip.TypeTitle {
			rtml = quip.SectionRTML(sec)
		}
	}
	for _, sec := range data.Sections {
		if sec.Content != nil && sec.Content.Title != nil {
			rtml = quip.SectionRTML(&sec)
		}
	}
	meta, err := quip.TitleMetadata(rtml, d.TitleControls())
	if err != nil {
		t.Fatalf("the title's metadata: %v", err)
	}
	if data.TitleRichText == nil {
		data.TitleRichText = meta.RichText
	}
	if title == "auto" {
		title = meta.Title
	}
	form := []slack.CanvasField{{Name: "thread", Value: *d.Thread.ID}, {Name: "document", Value: *d.Document.ID}, {Name: "retry_count", Value: "0"},
		{Name: "session", Value: "0123456789ab"}, {Name: "sequence", Value: strconv.Itoa(seq)}, {Name: "data_binary", Value: quip.MarshalBase64(data)}}
	if title != "" {
		form = append(form, slack.CanvasField{Name: "title", Value: title})
	}
	b, err := c.CanvasCall(context.Background(), "edit-document", form)
	if err != nil {
		return nil, err
	}
	var a quip.EditAnswer
	if err := quip.Unmarshal(b, &a); err != nil {
		t.Fatal(err)
	}
	return &a, nil
}

func testQuipSaveShowsInTheExport(t *testing.T) {
	s, c := quipFake(t)
	d := quipLoad(t, c, s.QuipThreadID(CanvasShared))
	p := findText(t, d, "Agenda")
	edit := quip.Section{ID: p.ID, Sequence: p.Sequence, Content: &quip.Content{Text: &quip.ContentText{Text: quip.Ptr("Agenda <i>changed</i> &amp; kept")}},
		Modified: quip.Ptr(true), LocalSequence: quip.Ptr(int64(1)), TraceID: quip.Ptr("0123456789ab-0")}
	a, err := save(t, c, d, 1, "auto", &quip.DocumentData{Sections: []quip.Section{edit}})
	if err != nil {
		t.Fatal(err)
	}
	if a.Changed == nil || !*a.Changed || a.FinalData == nil || len(a.FinalData.Sections) != 1 || !*a.IsNewEditSession {
		t.Fatalf("answer %+v", a)
	}
	got := a.FinalData.Sections[0]
	if *got.Sequence <= *p.Sequence || *got.ThreadID != *d.Thread.ID || *got.DocumentID != *d.Document.ID || quip.SectionRTML(&got) != "Agenda <i>changed</i> &amp; kept" {
		t.Errorf("saved section %+v", got)
	}
	fc, _ := s.Canvas(CanvasShared)
	b := fc.Doc.Find(*p.ID)
	if b == nil || b.Text() != "Agenda changed & kept" || len(b.Spans) != 3 || b.Spans[1].Style != richtext.Italic {
		t.Errorf("the export's block %+v", b)
	}
	// load again: the section is exactly as saved, once
	d2 := quipLoad(t, c, *d.Thread.ID)
	again := d2.Section(*p.ID)
	if quip.SectionRTML(again) != "Agenda <i>changed</i> &amp; kept" || *again.Sequence != *got.Sequence {
		t.Errorf("reloaded %q at %d, saved at %d", quip.SectionRTML(again), *again.Sequence, *got.Sequence)
	}
	// the client that saved sees it through fetch-latest too
	if changed, _ := quipFetch(t, c, d); len(changed) != 1 || changed[0] != *p.ID {
		t.Errorf("fetched %v", changed)
	}
	// a new paragraph after it, with a new mention
	ctl := quip.NewSectionID("FAK")
	np := quip.NewSectionID("FAK")
	next := ""
	secs := d2.Sections()
	for i, x := range secs {
		if *x.ID == *p.ID && i+1 < len(secs) {
			next = *secs[i+1].Position
		}
	}
	paraPos := quip.Between(*again.Position, next)
	// a control sits between its section's previous sibling and the
	// section (EKJU.positionPathForControl)
	ctrl := quip.Section{ID: quip.Ptr(ctl), Sequence: quip.Ptr(int64(0)), Type: quip.Ptr(quip.TypeSlackUser), SectionClass: quip.Ptr(quip.ClassControl),
		Content:  &quip.Content{SlackUser: &quip.SlackUser{SlackUserID: quip.Ptr(quip.UserID("U0FAKE00001"))}},
		Position: quip.Ptr(quip.Between(*again.Position, quip.StripTemp(paraPos)))}
	para := quip.Section{ID: quip.Ptr(np), Sequence: quip.Ptr(int64(0)), Type: quip.Ptr(quip.TypeText), Style: quip.Ptr(quip.StylePlain),
		SectionClass: quip.Ptr(quip.ClassSection), Position: quip.Ptr(paraPos),
		Content: &quip.Content{Text: &quip.ContentText{Text: quip.Ptr(`Ping <control id="` + ctl + `"></control>`)}}, Parents: &quip.Parents{}}
	if _, err := save(t, c, d2, 2, "auto", &quip.DocumentData{Sections: []quip.Section{ctrl, para}}); err != nil {
		t.Fatal(err)
	}
	fc, _ = s.Canvas(CanvasShared)
	nb := fc.Doc.Find(np)
	if nb == nil || len(nb.Spans) != 2 || nb.Spans[1].Kind != richtext.User || nb.Spans[1].ID != "U0FAKE00001" {
		t.Fatalf("the new paragraph %+v", nb)
	}
	d3 := quipLoad(t, c, *d.Thread.ID)
	if x := d3.Section(ctl); x == nil || x.Deleted != nil && *x.Deleted || len(d3.Controls(d3.Section(np))) != 1 {
		t.Errorf("the new control after a reload: %+v", x)
	}
}

func testQuipSaveRefusals(t *testing.T) {
	s, c := quipFake(t)
	d := quipLoad(t, c, s.QuipThreadID(CanvasShared))
	p := findText(t, d, "Agenda")
	text := func(rt string) *quip.Content { return &quip.Content{Text: &quip.ContentText{Text: quip.Ptr(rt)}} }
	before, _ := json.Marshal(s.QuipSections(CanvasShared))
	newID := quip.NewSectionID("FAK")
	for _, k := range []struct {
		name  string
		sec   quip.Section
		title string
		seq   int
		code  int
	}{
		{"stale sequence", quip.Section{ID: p.ID, Sequence: quip.Ptr(*p.Sequence - 1), Content: text("x")}, "auto", 1, 409},
		{"sequence ahead", quip.Section{ID: p.ID, Sequence: quip.Ptr(*p.Sequence + 1), Content: text("x")}, "auto", 2, 400},
		{"no sequence", quip.Section{ID: p.ID, Content: text("x")}, "auto", 3, 400},
		{"unknown id", quip.Section{ID: quip.Ptr("temp:C:XYZ0123"), Sequence: quip.Ptr(int64(0)), Content: text("x")}, "auto", 4, 400},
		{"new id, sequence", quip.Section{ID: quip.Ptr(newID), Sequence: quip.Ptr(int64(5)), Position: quip.Ptr("zz:temp"), Content: text("x")}, "auto", 5, 400},
		{"new id, no temp position", quip.Section{ID: quip.Ptr(newID), Sequence: quip.Ptr(int64(0)), Position: quip.Ptr("zz"), Content: text("x")}, "auto", 6, 400},
		{"thread id", quip.Section{ID: p.ID, Sequence: p.Sequence, ThreadID: d.Thread.ID, Content: text("x")}, "auto", 7, 400},
		{"merged state", quip.Section{ID: p.ID, Sequence: p.Sequence, MergedState: quip.Ptr(quip.MergedFromLocal)}, "auto", 8, 400},
		{"type and style", quip.Section{ID: p.ID, Sequence: p.Sequence, Type: quip.Ptr(quip.TypeList), Style: quip.Ptr(quip.StyleH1)}, "auto", 9, 400},
		{"missing control", quip.Section{ID: p.ID, Sequence: p.Sequence, Content: text(`<control id="temp:C:FAKnone"></control>`)}, "auto", 10, 400},
		{"RTML Slack gives up on", quip.Section{ID: p.ID, Sequence: p.Sequence, Content: text("<b>a<b>b</b></b>")}, "auto", 11, 400},
		{"invalid UTF-8", quip.Section{ID: p.ID, Sequence: p.Sequence, Content: text("a\xffb")}, "auto", 12, 400},
		{"no title", quip.Section{ID: p.ID, Sequence: p.Sequence, Content: text("x")}, "", 13, 400},
		{"a title the title section doesn't give", quip.Section{ID: p.ID, Sequence: p.Sequence, Content: text("x")}, "Another title", 14, 400},
	} {
		t.Run(k.name, func(t *testing.T) {
			_, err := save(t, c, d, k.seq, k.title, &quip.DocumentData{Sections: []quip.Section{k.sec}})
			var he *slack.HTTPError
			if !errors.As(err, &he) || he.Status != k.code {
				t.Errorf("save = %v, want HTTP %d", err, k.code)
			}
		})
	}
	// the session's sequence has to go up
	ok := quip.Section{ID: p.ID, Sequence: p.Sequence, Content: text("fine")}
	if _, err := save(t, c, d, 50, "auto", &quip.DocumentData{Sections: []quip.Section{ok}}); err != nil {
		t.Fatalf("a good save: %v", err)
	}
	after, _ := json.Marshal(s.QuipSections(CanvasShared))
	if string(before) == string(after) {
		t.Error("the good save changed nothing")
	}
	var he *slack.HTTPError
	if _, err := save(t, c, d, 50, "auto", &quip.DocumentData{Sections: []quip.Section{ok}}); !errors.As(err, &he) || he.Status != 409 {
		t.Errorf("the same session sequence again: %v", err)
	}
	// a canvas the viewer can only read
	cs := s.canvasStore()
	cs.mu.Lock()
	cs.byID[CanvasShared].ViewerAccess = "read"
	cs.mu.Unlock()
	if _, err := save(t, c, d, 60, "auto", &quip.DocumentData{Sections: []quip.Section{ok}}); !errors.As(err, &he) || he.Status != 403 {
		t.Errorf("a read-only canvas: %v", err)
	}
}

// Every process-wide map that holds a *Server is one forget empties (Close
// ends with it): an entry keeps a closed Server, histories and all, to the
// end of the test binary (ci-speed-3's newPerServer maps). It found
// manageStates, a bare sync.Map.
func TestForgetCoversServerMaps(t *testing.T) {
	rep, err := permapguard.Check(permapguard.Config{Dir: ".", Owner: "Server", Release: "forget", Maker: "newPerServer"})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range rep.Missing {
		t.Error(m)
	}
	t.Logf("%d newPerServer maps; other maps holding a *Server, forgotten: %v", rep.Registered, rep.Checked)
	if rep.Registered < 20 {
		t.Errorf("found %d newPerServer maps: the guard no longer reads how they're made", rep.Registered)
	}
}

type galleryRes struct{}

func (galleryRes) UserName(string) string              { return "someone" }
func (galleryRes) ChannelName(string) string           { return "general" }
func (galleryRes) UsergroupName(string) string         { return "team" }
func (galleryRes) SelfID() string                      { return SelfID }
func (galleryRes) Emoji(string) (string, string, bool) { return "", "", false }

// testGallery: the blockkit-gallery channel serves every registered part,
// oldest first, each message's blocks valid; only the invalid-block
// fixture renders Slack's error fallback; the Show more thread replies.
func testGallery(t *testing.T) {
	s, err := Start(Small)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, ok := s.conv(GalleryChannelID); !ok {
		t.Fatal("no gallery channel")
	}
	hist := s.galleryHistory()
	gs := s.Gallery()
	if len(hist) != len(gs) || len(gs) < 15 {
		t.Fatalf("history %d, gallery %d", len(hist), len(gs))
	}
	for i, g := range gs {
		m := hist[len(hist)-1-i]
		if m.Text == "" && len(m.Attachments) == 0 { // attachment-only bot messages may have none
			t.Errorf("%s: no fallback text", g.Name)
		}
		if len(m.Blocks) > 0 && !json.Valid(m.Blocks) { // one bad fixture empties the whole history response
			t.Errorf("%s: blocks aren't valid JSON", g.Name)
		}
		d := richtext.FromMessage(galleryRes{}, &m)
		bad := 0
		for _, b := range d.Blocks {
			if b.Kind == richtext.Unsupported {
				bad++
			}
		}
		if want := map[bool]int{true: 2}[g.Name == "layout/invalid and unknown"]; strings.HasPrefix(g.Name, "layout/") && bad != want {
			t.Errorf("%s: %d unsupported blocks, want %d", g.Name, bad, want)
		}
	}
	ts := s.GalleryTS("layout/show more")
	out := s.historyPage(url.Values{"channel": {GalleryChannelID}, "limit": {"200"}})
	var page struct{ Messages []slack.Message }
	_ = json.Unmarshal(out.([]byte), &page)
	if len(page.Messages) != len(gs) {
		t.Errorf("conversations.history: %d messages", len(page.Messages))
	}
	reps, ok := s.galleryReplies(ts)
	if !ok || len(reps) != 2 || reps[1].ThreadTS != ts || len(reps[1].Blocks) == 0 {
		t.Errorf("replies %+v", reps)
	}
}
