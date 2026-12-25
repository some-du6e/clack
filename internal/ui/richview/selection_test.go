package richview

import (
	"encoding/json"
	"image"
	"runtime"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
)

func TestSelectionAndClicks(t *testing.T) {
	t.Run("HTMLRangeKeepsMentions", testHTMLRangeKeepsMentions)
	t.Run("ChartCursors", testChartCursors)
	t.Run("TimelineCursors", testTimelineCursors)
	t.Run("CarouselCursors", testCarouselCursors)
	t.Run("CardCursors", testCardCursors)
}

// checkListOpts are Options that allow check lists' checkboxes (red
// branches stub them: the zero Options).
func checkListOpts() Options { return Options{CheckLists: true} }

// TestCheckListLayout: in a message a check list draws Slack's
// checkboxes (RichTextList's p-rich_text_list__check_icon: the 16px
// checkbox-filled or square SvgIcon, 8px before the text, the item 4px in
// at indent 0, 28px per indent step deeper); the next lines wrap back
// under the icon. Where the rich_text renderable doesn't allow them it's a
// bullet list.
func TestCheckListLayout(t *testing.T) {
	st := newTestStyle()
	long := strings.Repeat("word ", 40)
	d := kitDoc(t, `[{"type":"rich_text","elements":[
		{"type":"rich_text_list","style":"check","elements":[
			{"type":"rich_text_section","checked":true,"elements":[{"type":"text","text":"Alpha"}]},
			{"type":"rich_text_section","elements":[{"type":"text","text":"Bravo `+long+`"}]}]},
		{"type":"rich_text_list","style":"check","indent":1,"elements":[
			{"type":"rich_text_section","elements":[{"type":"text","text":"Charlie"}]}]}]}]`)
	v := layoutAt(st, d, checkListOpts(), 400)
	filled, squares := imgsWithURL(&v.d, iconURL+"checkbox-filled"), imgsWithURL(&v.d, iconURL+"square")
	if len(filled) != 1 || len(squares) != 2 {
		t.Fatalf("%d filled and %d empty checkboxes, want 1 and 2", len(filled), len(squares))
	}
	a := findFrag(t, &v.d, "Alpha")
	if r := filled[0].r; r.Min.X != 4 || r.Dx() != 16 || r.Min.Y != a.top+(a.bot-a.top-16)/2 {
		t.Errorf("checked icon %v, want 16px at x 4 centred on Alpha's line %d-%d", r, a.top, a.bot)
	}
	if int(a.x) != 4+16+8 {
		t.Errorf("Alpha at x %.0f, want 28", a.x)
	}
	// Bravo's item wraps: its second line starts under the icon
	b := findFrag(t, &v.d, "Bravo")
	second := -1
	for _, f := range v.d.frags {
		if f.top >= b.bot && f.top < b.bot+1 && f.kind == fText && second < 0 {
			second = int(f.x)
		}
	}
	if second != 4 {
		t.Errorf("Bravo's second line starts at %d, want 4 (under the icon)", second)
	}
	if c := findFrag(t, &v.d, "Charlie"); int(c.x) != 56+16+8 || squares[1].r.Min.X != 56 {
		t.Errorf("indent 1: icon at %d, text at %.0f; want 56 and 80", squares[1].r.Min.X, c.x)
	}
	// elsewhere: bullets, no checkboxes
	v = layoutAt(st, d, Options{}, 400)
	if n := len(imgsWithURL(&v.d, iconURL+"square")) + len(imgsWithURL(&v.d, iconURL+"checkbox-filled")); n != 0 {
		t.Errorf("%d checkboxes outside a message, want bullets", n)
	}
	bullets := 0
	for _, bx := range v.d.boxes {
		if bx.kind == bCircle || bx.kind == bRing {
			bullets++
		}
	}
	if bullets != 3 {
		t.Errorf("%d bullets, want 3", bullets)
	}
}

// TestCheckListInAttachments: an attachment's rich text renders in the
// message_attachment context (AttachmentBlocks; a forwarded message's
// renderTruncatedAttachmentBlocks), where RichTextList draws a check
// list as bullets: s3Wf's sS allows checkboxes only in a message, a
// thread and a Slackbot message. The message's own list keeps them.
func TestCheckListInAttachments(t *testing.T) {
	st := newTestStyle()
	list := `{"type":"rich_text","elements":[{"type":"rich_text_list","style":"check","elements":[
		{"type":"rich_text_section","checked":true,"elements":[{"type":"text","text":"Alpha"}]},
		{"type":"rich_text_section","elements":[{"type":"text","text":"Bravo"}]}]}]}`
	count := func(v *View) (boxes, bullets int) {
		boxes = len(imgsWithURL(&v.d, iconURL+"square")) + len(imgsWithURL(&v.d, iconURL+"checkbox-filled"))
		for _, bx := range v.d.boxes {
			if bx.kind == bCircle || bx.kind == bRing {
				bullets++
			}
		}
		return
	}
	for _, c := range []struct{ name, msg string }{
		{"an attachment's blocks", `{"ts":"1.0","text":"x","attachments":[{"id":1,"color":"36a64f","blocks":[` + list + `]}]}`},
		{"a forwarded message", `{"ts":"1.0","text":"x","attachments":[{"id":1,"is_share":true,"author_name":"alice","channel_id":"C1",
			"ts":"1700000000.000100","message_blocks":[{"message":{"blocks":[` + list + `]}}]}]}`},
	} {
		var m slack.Message
		if err := json.Unmarshal([]byte(c.msg), &m); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		v := layoutAt(st, rt.FromMessage(codeRes{}, &m), checkListOpts(), 600)
		if !hasFrag(&v.d, "Alpha") {
			t.Fatalf("%s: the list isn't drawn: %q", c.name, fragStrings(&v.d))
		}
		if boxes, bullets := count(v); boxes != 0 || bullets != 2 {
			t.Errorf("%s: %d checkboxes and %d bullets, want 0 and 2", c.name, boxes, bullets)
		}
	}
	// the message's own list: its checkboxes
	v := layoutAt(st, kitDoc(t, `[`+list+`]`), checkListOpts(), 600)
	if boxes, _ := count(v); boxes != 2 {
		t.Errorf("the message's own check list: %d checkboxes, want 2", boxes)
	}
}

// A copied selection is Slack's three clipboard types: the text says
// "@alice", slack/html keeps MemberSlug's data-stringify marks (and a
// user group's, a channel's data-channel-id), text/html is cleaned: no
// classes or data- attributes, the mention a styled link (Djgz).
// Synthetic names.
func testHTMLRangeKeepsMentions(t *testing.T) {
	st := NewStyle(themeShaper(), noImages{}, LightPalette())
	doc := rt.Doc{Blocks: []rt.Block{{Kind: rt.Paragraph, Spans: []rt.Span{
		{Kind: rt.Text, Text: "ping "},
		{Kind: rt.User, Text: "@alice", ID: "UALICE0001"},
		{Kind: rt.Text, Text: " & "},
		{Kind: rt.Usergroup, Text: "@crew", ID: "S0CREW0001"},
		{Kind: rt.Text, Text: " in "},
		{Kind: rt.Channel, Text: "#general", ID: "C0GENERAL1"},
	}}}}
	v := layoutAt(st, doc, Options{}, 480)
	text := v.TextRange(0, v.PlainLen())
	if !strings.Contains(text, "ping @alice & @crew in #general") {
		t.Fatalf("text %q", text)
	}
	sh, ch := v.HTMLRange(0, v.PlainLen())
	for _, want := range []string{`<meta charset="utf-8">ping `, `data-stringify-type="mention" data-stringify-id="UALICE0001" data-stringify-label="@alice"`,
		`href="/team/UALICE0001">@alice</a>`, ` &amp; `, `data-stringify-id="S0CREW0001" data-stringify-label="@crew">@crew</span>`,
		`data-channel-id="C0GENERAL1" data-channel-name="general" data-stringify-type="channel"`} {
		if !strings.Contains(sh, want) {
			t.Errorf("slack/html lacks %q:\n%s", want, sh)
		}
	}
	if strings.Contains(ch, "data-") || strings.Contains(ch, "class=") || !strings.Contains(ch, `style="color: #1264a3; text-decoration: none; background-color: #e8f5fa`) ||
		!strings.Contains(ch, ">@alice</a>") {
		t.Errorf("text/html isn't Slack's cleaned copy:\n%s", ch)
	}
	// a part of the mention copies as that part, still marked
	i := strings.Index(text, "@alice")
	sh, _ = v.HTMLRange(int32(i+1), int32(i+6))
	if !strings.Contains(sh, `data-stringify-label="@alice" href="/team/UALICE0001">alice</a>`) {
		t.Errorf("partial mention: %s", sh)
	}
}

// Synthetic fixtures only.

// cursorAt moves the mouse to p and reads the cursor Gio shows there.
func (hs *harness) cursorAt(p image.Point) pointer.Cursor {
	hs.send(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(p.X), float32(p.Y))})
	return hs.r.Cursor()
}

// rectMid is r's middle.
func rectMid(r image.Rectangle) image.Point { return r.Min.Add(r.Max).Div(2) }

// fragMid is a frag's middle.
func fragMid(f *frag) image.Point {
	r := fragRect(f)
	return r.Min.Add(r.Max).Div(2)
}

func wantCursor(t *testing.T, hs *harness, what string, p image.Point, want pointer.Cursor) {
	t.Helper()
	if c := hs.cursorAt(p); c != want {
		t.Errorf("%s at %v: cursor %v, want %v", what, p, c, want)
	}
}

// Over a chart ECharts' cursors: the canvas' default arrow off its items,
// the hand on a bar (zrender's cursor 'pointer'); not the text cursor
// (Karim, α.160).
func testChartCursors(t *testing.T) {
	hs := newHarness(kitDoc(t, `[`+startupViz+`]`), &dtHandler{})
	hs.w = 700
	hs.frame()
	cs := hs.v.ChartRects()
	if len(cs) != 1 {
		t.Fatalf("%d charts", len(cs))
	}
	l := hs.v.ChartLayout(0)
	b := l.Bars[1]
	o := cs[0].R.Min
	wantCursor(t, hs, "a bar", o.Add(image.Pt(int(b.X+b.W/2), int(b.Y+b.H/2))), pointer.CursorPointer)
	wantCursor(t, hs, "the plot off the bars", o.Add(image.Pt(int(l.Grid.X)+2, int(l.Grid.Y)+2)), pointer.CursorDefault)
}

// A data_table: the text cursor on a cell's text, the default arrow off
// it (the header between its caption and its buttons), the hand on a
// button.
func TestDataTableCursors(t *testing.T) {
	hs := newHarness(kitDoc(t, `[`+boardTable(3, "")+`]`), &dtHandler{})
	hs.w = 700
	hs.frame()
	wantCursor(t, hs, "a cell's text", fragMid(findFrag(t, &hs.v.d, "member")), pointer.CursorText)
	cap := fragRect(findFrag(t, &hs.v.d, "leaderboard"))
	wantCursor(t, hs, "the header past the caption", image.Pt(cap.Max.X+40, (cap.Min.Y+cap.Max.Y)/2), pointer.CursorDefault)
	wantCursor(t, hs, "More actions", rectMid(oneTable(t, hs.v).Buttons["more"]), pointer.CursorPointer)
}

// A timeline: the hand on "(Sources)", the text cursor on a point's
// title, the default arrow beside it.
func testTimelineCursors(t *testing.T) {
	hs := newHarness(kitDoc(t, usedTools), &tlHandler{})
	hs.w = 600
	hs.frame()
	hs.clickRect(image.Rect(10, 4, 60, 14), 0) // open it
	wantCursor(t, hs, "(Sources)", fragMid(findFrag(t, &hs.v.d, "(Sources)")), pointer.CursorPointer)
	sum := fragRect(findFrag(t, &hs.v.d, "Checked"))
	wantCursor(t, hs, "a point's title", sum.Min.Add(sum.Max).Div(2), pointer.CursorText)
	wantCursor(t, hs, "beside it", image.Pt(sum.Max.X+120, (sum.Min.Y+sum.Max.Y)/2), pointer.CursorDefault)
}

// A contact card is the hand all over (.p-contact_card__container
// {cursor:pointer}), a stranger's card too, whose click does nothing.
func TestContactCardCursors(t *testing.T) {
	for _, c := range []struct {
		name     string
		interact bool
	}{{"a member's", true}, {"a stranger's", false}} {
		card := robinCard
		card.Member.CanInteract = c.interact
		hs := newHarness(contactDoc(card), &ccHandler{})
		hs.w = 600
		hs.frame()
		var frame image.Rectangle
		for _, b := range hs.v.d.boxes {
			if b.kind == bBorder && b.radius == 12 {
				frame = b.r
				break
			}
		}
		if frame.Empty() {
			t.Fatalf("%s: no card frame", c.name)
		}
		wantCursor(t, hs, c.name+" card's corner", frame.Max.Sub(image.Pt(6, 6)), pointer.CursorPointer)
	}
}

// A share_prompt: the hand on Send, the text cursor on the prompt, the
// default arrow on the header's tile.
func TestSharePromptCursors(t *testing.T) {
	hs := newHarness(promptDoc(pipelinePrompt), &spHandler{})
	hs.w = 600
	hs.frame()
	r := hs.v.SharePromptRects()
	if len(r) != 1 {
		t.Fatalf("%d share prompts", len(r))
	}
	wantCursor(t, hs, "Send", rectMid(r[0].Send), pointer.CursorPointer)
	wantCursor(t, hs, "the prompt", fragMid(findFrag(t, &hs.v.d, "Summarise")), pointer.CursorText)
	wantCursor(t, hs, "the tile", r[0].Card.Min.Add(image.Pt(12+20, 12+20)), pointer.CursorDefault)
}

// A carousel: the default arrow between its cards and on a card off its
// text (Slack's card isn't interactive: cursor auto), the text cursor on
// a card's title and on the visible label, the hand on an arrow.
func testCarouselCursors(t *testing.T) {
	hs := newHarness(kitDoc(t, carouselOf(4, `,"label":"Picks","is_label_visible":true`)), &recHandler{})
	hs.w = 600
	hs.frame()
	c := oneCarousel(t, hs.v)
	if len(c.Cards) != 4 || c.Right.Empty() {
		t.Fatalf("carousel %+v", c)
	}
	card := c.Cards[0]
	mid := card.Min.Y + card.Dy()/2
	wantCursor(t, hs, "between the cards", image.Pt(card.Max.X+8, mid), pointer.CursorDefault)
	cv := hs.v.CarouselCard(0, 0)
	frame := cardFrame(t, cv)
	wantCursor(t, hs, "a card's padding", card.Min.Add(frame.Min).Add(image.Pt(6, 6)), pointer.CursorDefault)
	wantCursor(t, hs, "a card's title", card.Min.Add(fragMid(findFrag(t, &cv.d, "Card"))), pointer.CursorText)
	wantCursor(t, hs, "the label", fragMid(findFrag(t, &hs.v.d, "Picks")), pointer.CursorText)
	wantCursor(t, hs, "the right arrow", rectMid(c.Right), pointer.CursorPointer)
}

// A card in a message: the text cursor on its title, the default arrow
// on its padding.
func testCardCursors(t *testing.T) {
	hs := newHarness(kitDoc(t, `[{"type":"card","block_id":"c","title":{"type":"plain_text","text":"Quarterly report"},`+
		`"body":{"type":"mrkdwn","text":"Numbers are up."}}]`), &recHandler{})
	hs.w = 600
	hs.frame()
	frame := cardFrame(t, hs.v)
	wantCursor(t, hs, "the title", fragMid(findFrag(t, &hs.v.d, "Quarterly")), pointer.CursorText)
	wantCursor(t, hs, "the padding", frame.Min.Add(image.Pt(6, 6)), pointer.CursorDefault)
	wantCursor(t, hs, "the card's bottom right", frame.Max.Sub(image.Pt(6, 6)), pointer.CursorDefault)
}

// setTrailingSpace turns Windows' trailing whitespace on a double click's
// word (SelectTrailingSpace) on or off for the test.
func setTrailingSpace(t *testing.T, on bool) {
	t.Helper()
	old := SelectTrailingSpace
	SelectTrailingSpace = on
	t.Cleanup(func() { SelectTrailingSpace = old })
}

// A View's own selection (one that isn't the message list's, External)
// takes clicks as Chromium's SelectionController does: the press's count
// is the platform's (Gio patch 48), 2 selects a word, 3 and more the
// paragraph with its break, a drag after a double or triple press extends
// by that granule keeping the first, a double click on whitespace selects
// it, taps take no multi-click selection (text that isn't editable), and on
// Windows a double click's word takes the whitespace after it. See
// messages/select_clicks_test.go for the same rules in the message list.

func selClicksHarness(t *testing.T) *harness {
	t.Helper()
	return newHarness(doc(para(txt("hello brave world")), para(txt("second line here"))), &recHandler{})
}

// vclicks is n clicks at p, gap apart, each held 30 ms, from at.
func vclicks(p f32.Point, n int, at, gap time.Duration) []event.Event {
	evs := []event.Event{pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: at}}
	for i := range n {
		t := at + 10*time.Millisecond + time.Duration(i)*gap
		evs = append(evs, press(p, t), release(p, t+30*time.Millisecond))
	}
	return evs
}

func vdrag(p f32.Point, at time.Duration) pointer.Event {
	return pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p, Time: at}
}

func TestViewDoubleClickByPlatformTime(t *testing.T) {
	setTrailingSpace(t, false) // Linux's and macOS's word
	hs := selClicksHarness(t)
	p := center(findFrag(t, &hs.v.d, "brave"))
	hs.send(vclicks(p, 2, time.Second, 450*time.Millisecond)...)
	if got := hs.v.SelectedText(); got != "brave" {
		t.Errorf("two clicks 450 ms apart selected %q, want \"brave\"", got)
	}
	hs.send(vclicks(p, 2, 3*time.Second, 600*time.Millisecond)...)
	if got := hs.v.SelectedText(); got != "" {
		t.Errorf("two clicks 600 ms apart selected %q, want a caret", got)
	}
}

func TestViewTripleClickTakesParagraphBreak(t *testing.T) {
	hs := selClicksHarness(t)
	pl := string(hs.v.d.plain)
	want := pl[:strings.Index(pl, "second")]
	if !strings.HasSuffix(want, "\n") {
		t.Fatalf("paragraphs not apart by a line break in %q", pl)
	}
	hs.send(vclicks(center(findFrag(t, &hs.v.d, "brave")), 3, time.Second, 100*time.Millisecond)...)
	if got := hs.v.SelectedText(); got != want {
		t.Errorf("triple click selected %q, want %q (the paragraph with its break)", got, want)
	}
}

func TestViewDoubleClickDragExtendsByWord(t *testing.T) {
	setTrailingSpace(t, false) // Linux's and macOS's word
	hs := selClicksHarness(t)
	p := center(findFrag(t, &hs.v.d, "brave"))
	w := findFrag(t, &hs.v.d, "world")
	in := f32.Pt(w.x+w.w*.3, float32(w.top+w.bot)/2)
	h := center(findFrag(t, &hs.v.d, "hello"))
	t0 := time.Second
	hs.send(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: t0},
		press(p, t0+10*time.Millisecond), release(p, t0+40*time.Millisecond),
		press(p, t0+120*time.Millisecond),
		vdrag(in.Sub(f32.Pt(4, 0)), t0+150*time.Millisecond), vdrag(in, t0+170*time.Millisecond))
	if got := hs.v.SelectedText(); got != "brave world" {
		t.Errorf("a double press dragged into \"world\" selected %q, want \"brave world\"", got)
	}
	hs.send(vdrag(h, t0+200*time.Millisecond), release(h, t0+220*time.Millisecond))
	if got := hs.v.SelectedText(); got != "hello brave" {
		t.Errorf("dragged back into \"hello\" selected %q, want \"hello brave\"", got)
	}
}

func TestViewDoubleClickOnSpaceSelectsIt(t *testing.T) {
	hs := selClicksHarness(t)
	h := findFrag(t, &hs.v.d, "hello")
	space := int32(strings.Index(string(hs.v.d.plain), " brave"))
	// the first point whose offset is the space's: the right of "hello"'s
	// "o", where the caret goes after it (the gap after the frag is
	// "brave"'s start)
	y := float32(h.top+h.bot) / 2
	var p f32.Point
	for x := h.x; x <= h.x+h.w; x += .25 {
		if hs.v.offsetAt(f32.Pt(x, y)) == space {
			p = f32.Pt(x+.25, y)
			break
		}
	}
	if p == (f32.Point{}) {
		t.Fatalf("no point in %q's frag at the space's offset %d", "hello", space)
	}
	hs.send(vclicks(p, 2, time.Second, 100*time.Millisecond)...)
	if got := hs.v.SelectedText(); got != " " {
		t.Errorf("a double click on the space selected %q, want \" \"", got)
	}
}

func TestViewTouchDoubleTapSelectsNoWord(t *testing.T) {
	hs := selClicksHarness(t)
	p := center(findFrag(t, &hs.v.d, "brave"))
	var evs []event.Event
	for i := range 2 {
		at := time.Second + time.Duration(i)*150*time.Millisecond
		evs = append(evs,
			pointer.Event{Kind: pointer.Press, Source: pointer.Touch, PointerID: 2, Buttons: pointer.ButtonPrimary, Position: p, Time: at},
			pointer.Event{Kind: pointer.Release, Source: pointer.Touch, PointerID: 2, Position: p, Time: at + 40*time.Millisecond})
	}
	hs.send(evs...)
	if got := hs.v.SelectedText(); got != "" {
		t.Errorf("a double tap selected %q, want nothing", got)
	}
}

func TestViewFourthClickIsSingleOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the fourth click is a single only by Linux's rule (ui::MouseEvent's cycle of 3)")
	}
	hs := selClicksHarness(t)
	hs.send(vclicks(center(findFrag(t, &hs.v.d, "brave")), 4, time.Second, 100*time.Millisecond)...)
	if got := hs.v.SelectedText(); got != "" {
		t.Errorf("four quick clicks selected %q, want a caret (the fourth is a single)", got)
	}
}

func TestViewTrailingSpaceOnWindows(t *testing.T) {
	setTrailingSpace(t, true)
	hs := selClicksHarness(t)
	hs.send(vclicks(center(findFrag(t, &hs.v.d, "brave")), 2, time.Second, 100*time.Millisecond)...)
	if got := hs.v.SelectedText(); got != "brave " {
		t.Errorf("a double click with Windows' trailing whitespace selected %q, want \"brave \"", got)
	}
}

// wordCases are what a double click selects, by Chromium's word breaks:
// Blink's word granularity is ICU's word break iterator
// (position_units_word.cc, text_break_iterator_icu.cc), and Chromium's
// ICU (third_party/icu, patches/wordbrk.patch) moves the full stops from
// MidNumLet to MidNum "so that FQDN labels can be split at '.'", while
// ICU's own rules take the colons out of MidLetter (Blink's
// WordBreakSwedish: "k:a" is two words in English). So a period joins
// only digits, a colon nothing; apostrophes, the middle dot and the other
// MidLetter and MidNumLet marks still join letters. at is the clicked
// character's index in s (a rune index; a byte index into s too, for
// ASCII before it).
var wordCases = []struct {
	s    string
	at   int
	want string
}{
	{"fmt.Println(x)", 6, "Println"},
	{"fmt.Println(x)", 1, "fmt"},
	{"fmt.Println(x)", 3, "."},
	{"TODO:fix it", 1, "TODO"},
	{"TODO:fix it", 6, "fix"},
	{"TODO:fix it", 4, ":"},
	{"work:yay: done", 6, "yay"},
	{"k:a", 0, "k"}, // Blink's WordBreakSwedish, in English
	{"www.google.com", 6, "google"},
	{"foo.bar@example.com", 1, "foo"},
	{"e.g. this", 0, "e"},
	{"U.S.A.", 2, "S"},
	{"a.1", 0, "a"},
	{"foo::bar", 3, ":"},
	{"pi is 3.14 ok", 7, "3.14"},
	{"1,000.50 USD", 2, "1,000.50"},
	{"v1.2.3 ships", 0, "v1.2.3"},
	{"can't stop", 1, "can't"},
	{"dogs' toys", 1, "dogs"},
	{"l’amour fou", 3, "l’amour"},
	{"col·legi nou", 1, "col·legi"},
	{"abc123 x", 1, "abc123"},
	{"snake_case_name", 3, "snake_case_name"},
	{"soft­hyphen", 1, "soft­hyphen"}, // a format character inside a word
	{"hello  world", 5, "  "},
	{"a\tb", 1, "\t"},
	{"x  y", 1, " "}, // no-break spaces aren't WSegSpace: each is its own
}

func TestWordRangeLikeChromium(t *testing.T) {
	setTrailingSpace(t, false) // Linux's and macOS's word
	for _, c := range wordCases {
		off := len(string([]rune(c.s)[:c.at]))
		a, b := wordRange([]byte(c.s), off)
		if got := c.s[a:b]; got != c.want {
			t.Errorf("a double click on %q at %d selected %q, want %q", c.s, c.at, got, c.want)
		}
	}
}

// Blink's click follows a link on every click, the second of a double
// click too (the window counts its press as 2): HTMLAnchorElement's
// default handler doesn't look at the click's detail. A View outside the
// message list (Block Kit surfaces, canvases, the topic, Activity) took
// only a single click's release.
func TestViewLinkOpensOnEveryClick(t *testing.T) {
	const url = "https://example.test/every"
	h := &recHandler{}
	hs := newHarness(doc(para(txt("go to "), rt.Span{Kind: rt.Link, Text: "here", URL: url})), h)
	p := center(findFrag(t, &hs.v.d, "here"))
	hs.send(vclicks(p, 2, time.Second, 150*time.Millisecond)...)
	if len(h.urls) != 2 {
		t.Errorf("a double click on the link opened %q, want it twice (each click)", h.urls)
	}
	// a press the window counts as 2: a click on the text just beside the
	// link, then one on the link
	h.urls = nil
	g := findFrag(t, &hs.v.d, "here")
	q := f32.Pt(g.x-1, float32(g.top+g.bot)/2)
	at := 3 * time.Second
	hs.send(press(q, at), release(q, at+30*time.Millisecond),
		press(f32.Pt(g.x+1, q.Y), at+120*time.Millisecond), release(f32.Pt(g.x+1, q.Y), at+150*time.Millisecond))
	if len(h.urls) != 1 {
		t.Errorf("a click beside the link, then on it: opened %q, want it once", h.urls)
	}
}

// A double click on an emoji selects the emoji, whichever half it lands
// on: Blink's word selection around an image takes the image. Its right
// half's caret offset is after it, which used to select the character
// there instead: at the end of a paragraph, the emoji's closing ':'.
func TestViewDoubleClickEmojiRightHalf(t *testing.T) {
	setTrailingSpace(t, false)
	em := rt.Span{Kind: rt.Emoji, ID: "wave", URL: "https://emoji.test/wave.png"}
	hs := newHarness(doc(para(txt("hi "), em), para(txt("next line"))), &recHandler{})
	var f *frag
	for i := range hs.v.d.frags {
		if hs.v.d.frags[i].kind == fImage {
			f = &hs.v.d.frags[i]
		}
	}
	if f == nil {
		t.Fatalf("no emoji image frag in %q", fragStrings(&hs.v.d))
	}
	want := string(hs.v.d.plain[f.p0:f.p1])
	if !strings.HasPrefix(want, ":") {
		t.Fatalf("the emoji's text is %q", want)
	}
	for _, x := range []float32{.25, .75} {
		p := f32.Pt(f.x+float32(f.size)*x, float32(f.y)+float32(f.size)/2)
		hs.send(vclicks(p, 2, time.Second+time.Duration(x*8)*time.Second, 100*time.Millisecond)...)
		if got := hs.v.SelectedText(); got != want {
			t.Errorf("a double click on the emoji's %v selected %q, want %q", x, got, want)
		}
	}
}

// A double click past the end of a line that wraps selects that line's
// last word, as Blink's ChooseWordSide does after the last word of a
// soft-wrapped line (kPreviousWordIfOnBoundary): not the space it wraps
// at, nor the next line's first word. A line its paragraph ends keeps
// selecting its last word too.
func TestViewDoubleClickWrappedLineEnd(t *testing.T) {
	for _, trailing := range []bool{false, true} {
		setTrailingSpace(t, trailing)
		hs := newHarness(doc(para(txt("short words here extraordinarilylongish next")), para(txt("second paragraph"))), &recHandler{})
		hs.w = 200
		hs.frame()
		if len(hs.v.d.lines) < 3 {
			t.Fatalf("the first paragraph doesn't wrap at 200 px: %d lines (%q)", len(hs.v.d.lines), fragStrings(&hs.v.d))
		}
		ln := hs.v.d.lines[0]
		last := &hs.v.d.frags[ln.f1-1]
		end := last.x + last.w
		if end+20 > float32(hs.w) {
			t.Fatalf("the first line ends at %.0f px of %d: no room past it", end, hs.w)
		}
		pl := string(hs.v.d.plain)
		fields := strings.Fields(pl[:last.p1])
		want := fields[len(fields)-1]
		if trailing {
			want += " "
		}
		y := float32(ln.top+ln.bot) / 2
		at := time.Second
		if trailing {
			at = 5 * time.Second
		}
		hs.send(vclicks(f32.Pt(end+15, y), 2, at, 100*time.Millisecond)...)
		if got := hs.v.SelectedText(); got != want {
			t.Errorf("trailing space %v: a double click past the end of the wrapped first line selected %q, want %q (its last word)", trailing, got, want)
		}
	}
}
