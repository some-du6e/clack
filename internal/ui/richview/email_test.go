package richview

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

func TestEmail(t *testing.T) {
	t.Run("EmailDetailsBodyBox", testEmailDetailsBodyBox)
	t.Run("EmailBodyHeightUTF16", testEmailBodyHeightUTF16)
	t.Run("EmailTitleDrawsEmoji", testEmailTitleDrawsEmoji)
}

// The email tests' reads of new_email_rendering (a red run replaces this
// file with stubs: no flag, V2 everywhere).

func setEmailRendering(st *Style, on bool) { st.SetNewEmailRendering(on) }

func emailActions(f *rt.File, v1 bool) []barBtn { return fileActionsFor(f, false, false, v1) }

func emailMeta(f *rt.File, v1 bool) string { return fileMetaTextFor([]*rt.File{f}, true, v1) }

// openRecipients opens (or closes) the card's recipient row label.
func openRecipients(f *rt.File, label string, open bool) {
	setKitExpanded(emailRcptKey(f, label), open)
}

// new_email_rendering off (review of karim-1118: Clack never read it):
// Slack draws FileEmail (boot-shared 2bi5 `ee`), not FileEmailV2's card.
// Collapsed it's the small density view: the subject in bold with the
// date on the right, " From Alex Rivera " and the start of the text, no
// email icon header, no Expand or Collapse button; a click expands it.
// Expanded it's the header table (From, To, Subject, Date) over the
// email. The meta text is "Email from {appName}", "Unknown email app" for
// an app with no name; with the flag on and no name it's "Email".
func TestEmailLegacyFileEmail(t *testing.T) {
	st := newTestStyle()
	setEmailRendering(st, false)
	ts := itoa(time.Now().Unix()) + ".000200"
	d := emailMessage(t, ts, nil)
	opts := Options{CompactFiles: true, Channel: "C0EMAIL0001", TS: ts}
	v := layoutAt(st, d, opts, 900)
	dd := &v.d
	if hasIcon(dd, "file-email") {
		t.Error("FileEmailV2's header (the email icon) is drawn with the flag off")
	}
	drawn := drawnText(dd)
	for _, s := range []string{"Lunch on Friday?", "From Alex Rivera", "Hi team, Anyone up for lunch"} {
		if !strings.Contains(drawn, s) {
			t.Errorf("collapsed FileEmail lacks %q; frags %q", s, drawn)
		}
	}
	expand := false
	for _, h := range dd.hits {
		if h.t >= 0 && int(h.t) < len(dd.targets) && dd.targets[h.t].kind == tSnippet && dd.targets[h.t].act == FileShowMore {
			expand = true
		}
	}
	if !expand {
		t.Error("a click on the collapsed FileEmail doesn't expand it (expandEmail)")
	}
	f := docFile(t, d)
	ext := false
	for _, b := range emailActions(f, true) {
		if b.act == FileShowMore || b.act == FileCollapse {
			t.Errorf("an email's %q button with the flag off (renderEmailExpand and renderCollapse draw nothing)", b.tip)
		}
		ext = ext || b.act == FileExternal
	}
	if !ext {
		t.Error("no Open in new window on an email with the flag off (renderExternal: isEmail)")
	}
	for _, b := range emailActions(f, false) {
		if b.act == FileExternal {
			t.Error("Open in new window on an email with the flag on (renderExternal returns null)")
		}
	}
	f.Expanded = true
	v = layoutAt(st, d, opts, 900)
	drawn = drawnText(&v.d)
	for _, s := range []string{"From", "Alex Rivera", "<alex@mail.example>", "To", "Subject", "Date", "Anyone up for lunch on Friday at noon?"} {
		if !strings.Contains(drawn, s) {
			t.Errorf("expanded FileEmail lacks %q; frags %q", s, drawn)
		}
	}
	for _, b := range emailActions(f, true) {
		if b.act == FileCollapse {
			t.Error("an expanded email's Collapse with the flag off")
		}
	}
	if got := emailMeta(f, true); got != "Email from Unknown email app" {
		t.Errorf("meta text, flag off, no app name: %q", got)
	}
	f.Email.AppName = "Mailer"
	if got := emailMeta(f, true); got != "Email from Mailer" {
		t.Errorf("meta text, flag off: %q", got)
	}
	f.Email.AppName = ""
	if got := emailMeta(f, false); got != "Email" {
		t.Errorf("meta text, flag on, no app name: %q", got)
	}
}

// FileEmailV2's recipient rows (SenderRecipientRow, boot-shared 2bi5):
// past three wrapped rows a row is cut at the third's bottom with "Show
// more" under it; open, every recipient shows and "Show less". Review of
// karim-1118: a long To list filled as many rows as it needed.
func TestEmailRecipientsShowMore(t *testing.T) {
	st := newTestStyle()
	var to []map[string]any
	for i := 0; i < 30; i++ {
		to = append(to, map[string]any{"address": fmt.Sprintf("person%02d@mail.example", i), "name": "", "original": ""})
	}
	ts := itoa(time.Now().Unix()) + ".000200"
	d := emailMessage(t, ts, map[string]any{"to": to})
	f := docFile(t, d)
	f.Expanded = true
	t.Cleanup(func() { openRecipients(f, "To", false) })
	opts := Options{CompactFiles: true, Channel: "C0EMAIL0001", TS: ts}
	v := layoutAt(st, d, opts, 900)
	drawn := drawnText(&v.d)
	if !strings.Contains(drawn, "Show more") {
		t.Fatalf("no Show more under 30 recipients; frags %q", drawn)
	}
	if strings.Contains(drawn, "person29@mail.example") {
		t.Error("the last recipient is drawn past the third row")
	}
	openRecipients(f, "To", true)
	v = layoutAt(st, d, opts, 900)
	drawn = drawnText(&v.d)
	if !strings.Contains(drawn, "Show less") || !strings.Contains(drawn, "person29@mail.example") {
		t.Errorf("open: frags %q, want every recipient and Show less", drawn)
	}
}

// The email pane's body is EmailIframe's box: the details view reserves
// it at the plain text's height class whatever the HTML holds, and the
// body view lays the email out whole, to scroll inside it.
func testEmailDetailsBodyBox(t *testing.T) {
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

// The email pane (EmailFileDetailsContent: richview's EmailDetails) draws
// its header's email svgicon on the blue square and the From pill's
// 16px email icon before the address, on Karim's path too: a Slick theme
// on and MessageFile, MessageFiles and Blocks patched, where the file is a
// MessageFile component whose box paints after the static pass. α.165
// painted the icons in the static pass, under it: a plain blue square and
// an empty gap in the pill (Karim, 2026-11-24, "i told u 3 ages ago").
func TestEmailPaneIconsInComponentMode(t *testing.T) {
	f := &rt.File{ID: "F0MAILPANE1", Name: "A synthetic newsletter", Title: "A synthetic newsletter", Type: "email", Mode: "email",
		Email: &rt.Email{Subject: "A synthetic newsletter", Timestamp: 1795302540,
			From: []rt.EmailAddress{{Name: "Synthetic Sender", Address: "sender@example.test"}},
			To:   []rt.EmailAddress{{Name: "Reader", Address: "reader@example.test"}}}}
	paths := []struct {
		name string
		on   func(t *testing.T)
	}{
		{"native", func(t *testing.T) {}},
		{"Slick theme, MessageFile MessageFiles Blocks patched", func(t *testing.T) {
			slackc.Styles.Set("test-email-pane", ".zz-test-email-pane{color:red}") // a theme sheet
			slackc.SetPatched([]string{"MessageFile", "MessageFiles", "Blocks"})
			t.Cleanup(func() {
				slackc.Styles.Remove("test-email-pane")
				slackc.SetPatched(nil)
			})
		}},
	}
	for _, p := range paths {
		t.Run(p.name, func(t *testing.T) {
			p.on(t)
			for _, dark := range []bool{false, true} {
				st := newTestStyle()
				bg := color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
				if dark {
					st.SetPalette(DarkPalette())
					bg = color.NRGBA{R: 0x1a, G: 0x1d, B: 0x21, A: 0xff}
				}
				const w, h = 520, 560
				ops := new(op.Ops)
				paint.FillShape(ops, bg, clip.Rect{Max: image.Pt(w, h)}.Op())
				v := New(doc(fileBlock(f)), Options{EmailDetails: true, CompactFiles: true, Channel: "C0MAILPANE", TS: "1795302540.000100"})
				gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1.1, PxPerSp: 1.1}, Constraints: layout.Exact(image.Pt(w, h))}
				v.Layout(gtx, st, nil)
				var tile, pill image.Rectangle
				for _, o := range v.d.overlayIcons {
					switch o.name {
					case "file-email":
						tile = o.r
					case "email":
						pill = o.r
					}
				}
				if tile.Empty() || pill.Empty() {
					t.Fatalf("dark %v: the header icon %v or the pill's %v wasn't laid out", dark, tile, pill)
				}
				img := pixeltest.Render(t, w, h, ops)
				// the header: white strokes on the blue square
				white := 0
				for y := tile.Min.Y; y < tile.Max.Y; y++ {
					for x := tile.Min.X; x < tile.Max.X; x++ {
						if c := img.RGBAAt(x, y); c.R > 200 && c.G > 200 && c.B > 200 {
							white++
						}
					}
				}
				if white < tile.Dx()*tile.Dy()/20 {
					t.Errorf("dark %v: the header's square has %d white pixels of %d: no email icon on it", dark, white, tile.Dx()*tile.Dy())
				}
				// the pill: the icon's ink against the pill's fill (read at
				// the pill's corner, inside its radius)
				fill := img.RGBAAt(pill.Min.X-2, pill.Min.Y-2+pill.Dy()/2)
				ink := 0
				for y := pill.Min.Y; y < pill.Max.Y; y++ {
					for x := pill.Min.X; x < pill.Max.X; x++ {
						if emailPaneDist(img.RGBAAt(x, y), fill) > 60 {
							ink++
						}
					}
				}
				if ink < pill.Dx()*pill.Dy()/20 {
					t.Errorf("dark %v: the From pill's icon has %d inked pixels of %d: an empty gap before the address", dark, ink, pill.Dx()*pill.Dy())
				}
			}
		})
	}
}

func emailPaneDist(a, b color.RGBA) int {
	d := func(x, y uint8) int {
		if x > y {
			return int(x - y)
		}
		return int(y - x)
	}
	return d(a.R, b.R) + d(a.G, b.G) + d(a.B, b.B)
}

// emailRes names the #email-inbox channel and one member, as the store
// would for an email's recipients.
type emailRes struct{ codeRes }

func (emailRes) ChannelName(id string) string {
	if id == "C0EMAIL0001" {
		return "#email-inbox"
	}
	return id
}

func (emailRes) UserName(id string) string { return "@" + id }

// emailMessage is an email file message in the shape Slack sends (read
// from Hack Club's on 2026-11-18: the Email app's upload, no text, a file
// of mode "email" with from, to, cc, subject, the HTML preview and its
// plain text, headers, email_security and attachments), posted ts.
func emailMessage(t *testing.T, ts string, file map[string]any) rt.Doc {
	t.Helper()
	f := map[string]any{"id": "F0EMAIL0001", "name": "Lunch on Friday?", "title": "Lunch on Friday?", "mimetype": "text/html",
		"filetype": "email", "pretty_type": "Email", "mode": "email", "user": "USLACKBOT", "size": 120, "display_as_bot": true,
		"url_private": "https://files.slack.test/files-pri/T0-F0EMAIL0001/email", "permalink": "https://x.slack.test/files/USLACKBOT/F0EMAIL0001/email",
		"to":      []map[string]any{{"address": "", "name": "C0EMAIL0001", "original": "email-inbox"}},
		"from":    []map[string]any{{"address": "alex@mail.example", "name": "Alex Rivera", "original": "Alex Rivera <alex@mail.example>"}},
		"cc":      []any{},
		"subject": "Lunch on Friday?", "plain_text": "Hi team,\nAnyone up for lunch on Friday at noon?\nAlex",
		"preview":            "<div>Hi team,</div><div>Anyone up for lunch on Friday at noon?</div><div>Alex</div>",
		"preview_plain_text": "Hi team,\nAnyone up for lunch on Friday at noon?\nAlex",
		"headers":            map[string]any{"date": "Tue, 11 Nov 2025 10:00:00 +0000", "in_reply_to": nil, "reply_to": nil, "message_id": "<x@mail.example>"},
		"email_security":     map[string]any{"has_valid_dmarc": true}, "attachments": []any{}, "original_attachment_count": 0,
		"inline_attachment_count": 0, "has_more": false, "sent_to_self": false, "bot_id": "B0FAKEMAIL", "app_id": "A0FAKEMAIL",
		"timestamp": 1762800000}
	for k, v := range file {
		f[k] = v
	}
	raw, err := json.Marshal(map[string]any{"type": "message", "ts": ts, "user": "USLACKBOT", "bot_id": "B0FAKEMAIL",
		"display_as_bot": true, "upload": true, "text": "", "files": []any{f}})
	if err != nil {
		t.Fatal(err)
	}
	var m slack.Message
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return rt.FromMessage(emailRes{}, &m)
}

func docFile(t *testing.T, d rt.Doc) *rt.File {
	t.Helper()
	for _, b := range d.Blocks {
		if b.Kind == rt.FileBlock && b.File != nil {
			return b.File
		}
	}
	t.Fatalf("no file block in %+v", d.Blocks)
	return nil
}

func hasIcon(d *display, name string) bool {
	for _, o := range d.overlayIcons {
		if o.name == name {
			return true
		}
	}
	return false
}

func plainHas(v *View, s string) bool { return strings.Contains(string(v.d.plain), s) }

// drawnText is the drawn words in order, a space between them (a word
// the flow broke after a hyphen joined again).
func drawnText(d *display) string {
	return strings.ReplaceAll(strings.Join(fragStrings(d), " "), "- ", "-")
}

// drawnHas reports whether s is drawn, word by word (plainHas reads the
// copy text, which keeps what the layout cut).
func drawnHas(v *View, s string) bool { return strings.Contains(drawnText(&v.d), s) }

// Karim (2026-11-17, #clack 1794883661.462709): an email the Email app
// posted drew as a plain file card whose type tile read "EMAI". Slack's
// (new_email_rendering, on for Hack Club): MessageFile's email header, at
// most 594 wide: the email file icon (a #1D9BD1 tile, a white envelope),
// the subject in bold and the message's time under it ("Today at …");
// no type tile, no pretty_type line.
func TestEmailFileCard(t *testing.T) {
	st := newTestStyle()
	ts := itoa(time.Now().Unix()) + ".000200" // today
	d := emailMessage(t, ts, nil)
	v := layoutAt(st, d, Options{CompactFiles: true, Channel: "C0EMAIL0001", TS: ts}, 900)
	cards := boxesOf(&v.d, bBorder)
	if len(cards) != 1 || cards[0].r.Dx() != 594 || cards[0].r.Dy() != 62 {
		t.Fatalf("email card %+v, want one 594x62 pillow (.p-message_file--email)", cards)
	}
	for _, f := range textFrags(&v.d) {
		if f.sh.str == "EMAI" || f.sh.str == "Email" {
			t.Errorf("the generic file card's %q is drawn", f.sh.str)
		}
	}
	if !hasIcon(&v.d, "file-email") {
		t.Errorf("no email file icon (c-icon--file-email-svgicon); icons %+v", v.d.overlayIcons)
	}
	if !drawnHas(v, "Lunch on Friday?") {
		t.Errorf("no subject drawn; words %q", drawnText(&v.d))
	}
	if !strings.Contains(strings.Join(fragStrings(&v.d), " "), "Today at ") {
		t.Errorf("no \"Today at …\" detail (toHumanReadableDateAndTimePure); frags %q", fragStrings(&v.d))
	}
	// collapsed, nothing of the email shows
	if plainHas(v, "Anyone up for lunch") || plainHas(v, "alex@mail.example") {
		t.Errorf("a collapsed email draws its unfurl: %q", string(v.d.plain))
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// Expanded (FileActions' Expand, fetchAndExpand), FileEmailV2 under the
// header: From (the name and the address chip with the email glyph), To
// (the channel the email went to, by name), the body (the email's HTML,
// laid out: a 150px box for a plain text of 150 characters and 3 lines),
// no attachments.
func TestEmailFileExpanded(t *testing.T) {
	st := newTestStyle()
	ts := itoa(time.Now().Add(-48*time.Hour).Unix()) + ".000200"
	d := emailMessage(t, ts, nil)
	docFile(t, d).Expanded = true
	v := layoutAt(st, d, Options{CompactFiles: true, Channel: "C0EMAIL0001", TS: ts}, 900)
	for _, s := range []string{"From", "To", "Alex Rivera", "alex@mail.example", "#email-inbox", "Anyone up for lunch on Friday at noon?"} {
		if !drawnHas(v, s) {
			t.Errorf("expanded email draws no %q; words %q", s, drawnText(&v.d))
		}
	}
	if !hasIcon(&v.d, "email") {
		t.Error("the address chip has no email glyph")
	}
	cards := boxesOf(&v.d, bBorder)
	if len(cards) != 1 {
		t.Fatalf("%d pillows", len(cards))
	}
	// header 62 + the recipient rows (1+8+22+8, a rule, 8+22+8, 1) + the 150px body
	if h := cards[0].r.Dy(); h < 62+70+150 || h > 62+90+150 {
		t.Errorf("expanded email %dpx tall, want the header, two rows and the 150px body", h)
	}
	if hasFrag(&v.d, "Heads up — we couldn’t verify this email’s sender. Make sure you know them before you open any links or attachments.") {
		t.Error("a verified sender gets the warning")
	}
}

// An HTML email whose sender failed DMARC: FileEmailV2's warning under
// From; the body's markup read (a heading, a link, a list, a table's
// cells), its style, title and hidden parts left out, cut at 400px (the
// plain text is past 400 characters).
func TestEmailFileHTML(t *testing.T) {
	st := newTestStyle()
	ts := itoa(time.Now().Add(-48*time.Hour).Unix()) + ".000200"
	html := "<html><head><style>p{color:red}</style><title>ignored title</title></head><body><h1>The Weekly Build</h1>" +
		"<p>Hello <b>makers</b>, read the <a href=\"https://example.com/notes\">full notes</a>.</p>" +
		"<ul><li>A faster sidebar</li><li>Email previews</li></ul><table><tr><td>Builds</td><td>42</td></tr></table>" +
		"<p style=\"display:none\">tracking pixel text</p>" + strings.Repeat("<p>More news.</p>", 40) + "<p>The very end</p></body></html>"
	d := emailMessage(t, ts, map[string]any{"preview": html, "plain_text": strings.Repeat("More news. ", 60),
		"email_security": map[string]any{"has_valid_dmarc": false},
		"cc":             []map[string]any{{"address": "team@build.example", "name": "", "original": "team@build.example"}}})
	docFile(t, d).Expanded = true
	v := layoutAt(st, d, Options{CompactFiles: true, Channel: "C0EMAIL0001", TS: ts}, 900)
	if !plainHas(v, "Heads up") {
		t.Error("no Heads up for a sender that failed DMARC")
	}
	for _, s := range []string{"Cc", "team@build.example", "The Weekly Build", "makers", "full notes", "A faster sidebar", "Builds"} {
		if !drawnHas(v, s) {
			t.Errorf("the expanded HTML email draws no %q; words %q", s, drawnText(&v.d))
		}
	}
	for _, s := range []string{"p{color:red}", "ignored title", "tracking pixel text", "The very end"} {
		if drawnHas(v, s) {
			t.Errorf("%q is drawn", s)
		}
	}
	link := false
	for _, tg := range v.d.targets {
		if tg.kind == tLink && tg.url == "https://example.com/notes" {
			link = true
		}
	}
	if !link {
		t.Error("the body's link isn't a link")
	}
}

// FileActions on an email (new_email_rendering): Expand (expand-diagonal)
// while collapsed, Collapse (reduce-diagonal) once expanded, then Share,
// View file details, More actions; no Download, and no Open in new window
// (renderExternal returns null for an email with the flag on).
func TestEmailFileActions(t *testing.T) {
	ts := itoa(time.Now().Unix()) + ".000200"
	f := docFile(t, emailMessage(t, ts, nil))
	var acts []FileAction
	var icons []string
	for _, b := range fileActions(f, false, false) {
		acts = append(acts, b.act)
		icons = append(icons, b.icon)
	}
	want := []FileAction{FileShowMore, FileShare, FileDetails, FileMore}
	if len(acts) != len(want) {
		t.Fatalf("collapsed email's FileActions %v (%v), want %v", acts, icons, want)
	}
	for i := range want {
		if acts[i] != want[i] {
			t.Fatalf("collapsed email's FileActions %v, want %v", acts, want)
		}
	}
	if icons[0] != "expand" {
		t.Errorf("Expand's icon %q, want expand-diagonal", icons[0])
	}
	f.Expanded = true
	bs := fileActions(f, false, false)
	if len(bs) == 0 || bs[0].act != FileCollapse || bs[0].icon != "collapse" {
		t.Errorf("expanded email's first action %+v, want Collapse with reduce-diagonal", bs)
	}
}

// getEmailContentHeight (boot-shared wwJm) measures the plain text's
// e.length, UTF-16 units: 80 emoji are 160 of them, so the body gets the
// medium 300px box, not the small 150px one (review of karim-1118).
func testEmailBodyHeightUTF16(t *testing.T) {
	if h := emailBodyH(strings.Repeat("\U0001F600", 80)); h != 300 {
		t.Errorf("80 emoji: %dpx, want 300 (160 UTF-16 units, past 150)", h)
	}
	if h := emailBodyH(strings.Repeat("a", 150)); h != 150 {
		t.Errorf("150 letters: %dpx, want 150", h)
	}
}

// An email title's emoji are images, in the message's header and the
// details pane's, not their :shortcode: text.
func testEmailTitleDrawsEmoji(t *testing.T) {
	st := newTestStyle()
	for name, opts := range map[string]Options{"card": {CompactFiles: true}, "details": {CompactFiles: true, EmailDetails: true}} {
		d := emailMessage(t, "1762800000.000200", nil)
		f := docFile(t, d)
		f.Email.Title = []rt.Span{{Kind: rt.Text, Text: "Acme News "}, {Kind: rt.Emoji, ID: "star", URL: "https://emoji.example/star.png"}}
		v := layoutAt(st, d, opts, 900)
		var got []string // inline emoji are image frags, not d.imgs
		for _, fr := range v.d.frags {
			if fr.kind == fImage {
				got = append(got, fr.url)
			}
		}
		if len(got) != 1 || got[0] != "https://emoji.example/star.png" {
			t.Errorf("%s: images %q, want the title's emoji", name, got)
		}
		if drawnHas(v, ":star:") {
			t.Errorf("%s: the shortcode is drawn: %q", name, drawnText(&v.d))
		}
	}
}

// TestEmailBodyLinksOpenNoURLCard (karim-1118's review): an email body's
// links are the email's (Slack draws the body in EmailIframe, where a link
// has no UrlHoverCard and an http(s) one asks first, "Open Link"), so with
// truncated_url_hover_card on they open no hover card, whose "Open in new
// tab" would skip that question. A message's own links still do.
func TestEmailBodyLinksOpenNoURLCard(t *testing.T) {
	prev := URLHoverCard
	URLHoverCard = func(string) bool { return true }
	t.Cleanup(func() { URLHoverCard = prev })
	st := newTestStyle()
	ts := itoa(time.Now().Add(-48*time.Hour).Unix()) + ".000300"
	html := `<p>Read the <a href="https://example.com/notes">full notes</a> today.</p>`
	d := emailMessage(t, ts, map[string]any{"preview": html, "plain_text": "Read the full notes today."})
	docFile(t, d).Expanded = true
	v := layoutAt(st, d, Options{CompactFiles: true, Channel: "C0EMAIL0001", TS: ts}, 900)
	found := false
	for i, tg := range v.d.targets {
		if tg.kind != tLink || tg.url != "https://example.com/notes" {
			continue
		}
		found = true
		if v.isURLCard(int16(i)) {
			t.Errorf("an email body's link (target %d) opens the URL hover card", i)
		}
	}
	if !found {
		t.Fatal("the email body's link isn't a link target")
	}
}
