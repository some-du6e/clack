package popups

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/chart"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Synthetic fixtures only.

// ccBooted is a booted host on a fake Slack whose calls rec records.
func ccBooted(t *testing.T) (*tzHost, *fakeslack.Server, *emCalls) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	rec := &emCalls{calls: map[string][]url.Values{}}
	fs.SetHook(emHook(t, rec))
	h := hcEnvOn(t, fs)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- h.a.Boot(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("boot: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("boot timed out")
	}
	return h, fs, rec
}

func (h *tzHost) navList() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.navs...)
}

// topModal is the last overlay shown, if it's a modal.
func (h *tzHost) topModal() *Modal {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.shown) == 0 {
		return nil
	}
	m, _ := h.shown[len(h.shown)-1].(*Modal)
	return m
}

func ccCard(interact bool, cardID string) *richtext.ContactCard {
	return &richtext.ContactCard{UserID: fakeslack.ProfileID, CardID: cardID, Member: richtext.ContactMember{Name: "robin", CanInteract: interact}}
}

func TestDataTableBlockSurfaces(t *testing.T) {
	t.Run("contactCardMessage", testContactCardMessage)
	t.Run("contactCardSave", testContactCardSave)
	t.Run("contactCardSaveInteractionsFail", testContactCardSaveInteractionsFail)
	t.Run("dataTableMenus", testDataTableMenus)
	t.Run("dataTableFullscreenElements", testDataTableFullscreenElements)
	t.Run("chartTableWhole", testChartTableWhole)
	t.Run("dataTableFullscreenFilter", testDataTableFullscreenFilter)
	t.Run("dataTableFullscreenClosesAfterAction", testDataTableFullscreenClosesAfterAction)
	t.Run("timelineSourcesDoc", testTimelineSourcesDoc)
}

// Message: the DM straight away when the viewer can interact with the
// member, else contacts.add accepts the card first; a refused card is
// ContactActionErrorModal with the member's sentence.
func testContactCardMessage(t *testing.T) {
	h, fs, rec := ccBooted(t)
	ContactCardAction(h, "message", ccCard(true, "CC0FAKEPROF"))
	maUntil(t, "the DM", func() bool { return len(h.navList()) == 1 })
	if n := h.navList()[0]; !strings.HasPrefix(n, "c/D") {
		t.Errorf("navigated to %q, want the DM", n)
	}
	rec.wait(t, "conversations.open", map[string]string{"users": fakeslack.ProfileID}, 10*time.Second)
	if adds := fs.ContactAdds(); len(adds) != 0 {
		t.Errorf("contacts.add for a member the viewer can talk to: %v", adds)
	}
	ContactCardAction(h, "message", ccCard(false, "CC0FAKEPROF"))
	rec.wait(t, "contacts.add", map[string]string{"contact_card_id": "CC0FAKEPROF", "reason": "contact_card_message"}, 10*time.Second)
	maUntil(t, "the DM after contacts.add", func() bool { return len(h.navList()) == 2 })
	ContactCardAction(h, "message", ccCard(false, fakeslack.ContactCardRefused))
	maUntil(t, "the error modal", func() bool { m := h.topModal(); return m != nil && m.o.Title == "Something’s gone wrong…" })
	if got := spansText(contactErrorText(ccCard(false, ""), "message", core.ContactCannotAddCard)); got != "You need to be in a channel with robin to message them." {
		t.Errorf("message refused: %q", got)
	}
	if got := spansText(contactErrorText(ccCard(false, ""), "save_info", core.ContactUserIsBlocked)); got != "So you can’t save robin’s contact info. But you can DM them if you are both in the same channel." {
		t.Errorf("save refused: %q", got)
	}
	if got := spansText(contactErrorText(ccCard(false, ""), "message", "fatal_error")); got != "If the problem persists, please drop us a line." {
		t.Errorf("other error: %q", got)
	}
}

func spansText(ss []richtext.Span) string {
	var b strings.Builder
	for _, s := range ss {
		b.WriteString(s.Text)
	}
	return b.String()
}

// Save contact: contacts.add, then "Saved contact" unless its dismissal
// is recorded; Got It with the box ticked records it.
func testContactCardSave(t *testing.T) {
	h, fs, rec := ccBooted(t)
	ContactCardAction(h, "save_info", ccCard(false, "CC0FAKEPROF"))
	rec.wait(t, "contacts.add", map[string]string{"contact_card_id": "CC0FAKEPROF", "reason": "contact_card_save_info"}, 10*time.Second)
	maUntil(t, "Saved contact", func() bool { m := h.topModal(); return m != nil && m.o.Title == "Saved contact" })
	m := h.topModal()
	if len(m.o.Buttons) != 2 || !m.o.Buttons[0].Left || m.o.Buttons[1].Label != "Got It" {
		t.Fatalf("buttons %+v", m.o.Buttons)
	}
	m.o.Buttons[0].Do() // tick "Don’t show me this again"
	m.o.Buttons[1].Do()
	rec.wait(t, "users.interactions.set", map[string]string{"component": core.SaveContactModalComp, "type": core.InteractionDismiss}, 10*time.Second)
	// dismissed: no modal the next time
	shown := h.shownCount()
	fs.SetInteraction(core.SaveContactModalComp, core.InteractionDismiss, 1)
	ContactCardAction(h, "save_info", ccCard(false, "CC0FAKEPROF"))
	maUntil(t, "the second contacts.add", func() bool { return len(fs.ContactAdds()) == 2 })
	// the decision follows the second interactions read: wait for it, then
	// give its answer a moment to come back
	maUntil(t, "the second users.interactions.list", func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return len(rec.calls["users.interactions.list"]) == 2
	})
	for range 10 {
		time.Sleep(50 * time.Millisecond)
		drain()
		if h.shownCount() != shown {
			t.Fatalf("Saved contact again after its dismissal")
		}
	}
}

// A users.interactions.list that fails still shows "Saved contact": no
// dismissal is on record (zb3H clears its loading flag in finally).
func testContactCardSaveInteractionsFail(t *testing.T) {
	h, fs, rec := ccBooted(t)
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		rec.mu.Lock()
		rec.calls[method] = append(rec.calls[method], form)
		rec.mu.Unlock()
		if method == "users.interactions.list" {
			return map[string]any{"ok": false, "error": "fatal_error"}, true
		}
		return nil, false
	})
	ContactCardAction(h, "save_info", ccCard(false, "CC0FAKEPROF"))
	rec.wait(t, "users.interactions.list", nil, 10*time.Second)
	maUntil(t, "Saved contact", func() bool { m := h.topModal(); return m != nil && m.o.Title == "Saved contact" })
}

// Share contact: "Share contact" with one destination; Share posts the
// card (an attachment with hide_color and one contact_card block) and the
// note, then opens the conversation.
func TestShareContact(t *testing.T) {
	h, _, rec := ccBooted(t)
	f := newShareContact(h, ccCard(true, "CC0FAKEPROF"))
	if got := f.title(); got != "Share contact" {
		t.Errorf("title %q", got)
	}
	if len(f.all) == 0 {
		t.Fatal("no destinations")
	}
	f.match = []int{0, 1}
	f.pick(0)
	f.match = []int{1}
	f.pick(0)
	if len(f.chips) != 1 {
		t.Fatalf("%d destinations, want one", len(f.chips))
	}
	ch := f.chips[0].t.id
	f.note.SetText("meet robin")
	f.shareContact()
	post := rec.wait(t, "chat.postMessage", map[string]string{"text": "meet robin"}, 10*time.Second)
	var att []struct {
		HideColor bool `json:"hide_color"`
		Blocks    []struct {
			Type          string `json:"type"`
			ContactUserID string `json:"contact_user_id"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(post.Get("attachments")), &att); err != nil || len(att) != 1 || !att[0].HideColor || len(att[0].Blocks) != 1 ||
		att[0].Blocks[0].Type != "contact_card" || att[0].Blocks[0].ContactUserID != fakeslack.ProfileID {
		t.Errorf("attachments %s (%v)", post.Get("attachments"), err)
	}
	want := "c/" + ch
	if strings.HasPrefix(ch, "U") || strings.HasPrefix(ch, "W") {
		want = "c/D" // a person: their DM
	}
	maUntil(t, "the conversation", func() bool { n := h.navList(); return len(n) == 1 && strings.HasPrefix(n[0], want) })
}

// Synthetic fixtures only.

func chartHost(t *testing.T, copyImage bool) *tzHost {
	t.Helper()
	a := core.New(slack.New(slack.Creds{}), store.New(""))
	// on by default (the account's group, defaultExperimentGroups)
	group := "off"
	if copyImage {
		group = "on"
	}
	a.SetExperimentGroup("data_visualization_copy_image", group)
	th := theme.New(false)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	return &tzHost{a: a, th: th}
}

func menuLabels(m *Menu) []string {
	var out []string
	for _, it := range m.items {
		switch {
		case it.Separator:
			out = append(out, "-")
		case it.Header != "":
			out = append(out, "#"+it.Header)
		default:
			s := it.Label
			if it.Disabled {
				s += " (disabled)"
			}
			if it.Checked {
				s += " (checked)"
			}
			out = append(out, s)
		}
	}
	return out
}

func startupDataViz(previews bool) *richtext.DataViz {
	dv := &richtext.DataViz{BlockID: "viz-bar-single", Title: "startup loading time",
		Chart: chart.ParseChart([]byte(`{"type":"bar","series":[{"name":"time to window (ms)","data":[{"label":"Slack","value":1059},{"label":"Slick","value":1816}]}],"axis_config":{"categories":["Slack","Slick"]}}`))}
	if previews {
		dv.PreviewLight, dv.PreviewDark = "https://files.slack.com/files-pri/T1-F1/light.png", "https://files.slack.com/files-pri/T1-F1/dark.png"
	}
	return dv
}

// The chart's More actions: View as table and Download chart data, then
// with data_visualization_copy_image a separator and Copy as image, off
// without a preview image.
func TestChartMenu(t *testing.T) {
	btn := image.Rect(600, 20, 632, 52)
	if got := strings.Join(menuLabels(NewChartMenu(chartHost(t, false), btn, startupDataViz(true))), "|"); got != "View as table|Download chart data" {
		t.Errorf("without the experiment: %q", got)
	}
	if got := strings.Join(menuLabels(NewChartMenu(chartHost(t, true), btn, startupDataViz(true))), "|"); got != "View as table|Download chart data|-|Copy as image" {
		t.Errorf("with previews: %q", got)
	}
	if got := strings.Join(menuLabels(NewChartMenu(chartHost(t, true), btn, startupDataViz(false))), "|"); got != "View as table|Download chart data|-|Copy as image (disabled)" {
		t.Errorf("without previews: %q", got)
	}
	dv := startupDataViz(true)
	if ChartPreview(dv, false) != dv.PreviewLight || ChartPreview(dv, true) != dv.PreviewDark {
		t.Errorf("the theme's preview")
	}
	dv.PreviewDark = ""
	if ChartPreview(dv, true) != dv.PreviewLight {
		t.Errorf("dark falls back to the light preview")
	}
}

// Copy as image: the preview under the title strip (64 + 72 + 48px, the
// theme's background), "Image copied to clipboard"; a failed fetch is
// "Failed to copy image".
func TestCopyChartImage(t *testing.T) {
	for _, dark := range []bool{false, true} {
		h := chartHost(t, true)
		dv := startupDataViz(true)
		var asked []string
		got := copyCatch(t, func(u string) ([]byte, error) {
			asked = append(asked, u)
			return pngOf(t, 300, 180), nil
		})
		CopyChartImage(h, dv, dark)
		deadline := time.Now().Add(10 * time.Second)
		for got() == nil && len(h.toastList()) == 0 && time.Now().Before(deadline) {
			Pump()
			time.Sleep(10 * time.Millisecond)
		}
		img := got()
		if img == nil {
			t.Fatalf("dark %v: nothing copied (toasts %q)", dark, h.toastList())
		}
		if want := ChartPreview(dv, dark); len(asked) != 1 || asked[0] != want {
			t.Errorf("dark %v: fetched %q, want %q", dark, asked, want)
		}
		if b := img.Bounds(); b.Dx() != 300 || b.Dy() != 180+64+72+48 {
			t.Errorf("dark %v: composite %v, want 300×%d", dark, b, 180+184)
		}
		bg := color.NRGBAModel.Convert(img.At(2, 2)).(color.NRGBA)
		want := color.NRGBA{0xff, 0xff, 0xff, 0xff}
		if dark {
			want = color.NRGBA{0x1a, 0x1d, 0x21, 0xff}
		}
		if bg != want {
			t.Errorf("dark %v: strip background %v, want %v", dark, bg, want)
		}
		// the title's ink in the strip
		ink := false
		for x := 48; x < 290 && !ink; x++ {
			for y := 64; y < 64+72; y++ {
				if c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA); c != want {
					ink = true
					break
				}
			}
		}
		if !ink {
			t.Errorf("dark %v: no title in the strip", dark)
		}
		// the toast is posted after the copy's work returns
		for len(h.toastList()) == 0 && time.Now().Before(deadline) {
			Pump()
			time.Sleep(10 * time.Millisecond)
		}
		if ts := h.toastList(); len(ts) != 1 || ts[0] != "Image copied to clipboard" {
			t.Errorf("dark %v: toasts %q", dark, ts)
		}
	}
	// a fetch that fails
	h := chartHost(t, true)
	copyCatch(t, func(string) ([]byte, error) { return nil, errors.New("offline") })
	CopyChartImage(h, startupDataViz(true), false)
	deadline := time.Now().Add(10 * time.Second)
	for len(h.toastList()) == 0 && time.Now().Before(deadline) {
		Pump()
		time.Sleep(10 * time.Millisecond)
	}
	if ts := h.toastList(); len(ts) != 1 || ts[0] != "Failed to copy image" {
		t.Errorf("failed fetch: toasts %q", ts)
	}
}

// The data_table's More actions and a column's Sort menu.
func testDataTableMenus(t *testing.T) {
	h := chartHost(t, true)
	d := richtext.FromMessage(h.a.S, &slack.Message{TS: "1.0", Text: "t", Blocks: []byte(`[{"type":"data_table","block_id":"b","caption":"Points","rows":[[{"type":"raw_text","text":"Name"},{"type":"raw_text","text":"Points"}],[{"type":"raw_text","text":"a"},{"type":"raw_number","value":3,"text":"3"}]]}]`)})
	dt := d.Blocks[0].DataTable
	c := richview.NewTableControl(dt, nil)
	btn := image.Rect(600, 10, 628, 38)
	if got := strings.Join(menuLabels(NewDataTableMenu(h, btn, c)), "|"); got != "Copy table|Download table" {
		t.Errorf("More actions: %q", got)
	}
	c.Column = 1
	if got := strings.Join(menuLabels(NewDataTableSortMenu(h, btn, c)), "|"); got != "#Sort|Ascending|Descending" {
		t.Errorf("unsorted column: %q", got)
	}
	c.Sort(1, true)
	if got := strings.Join(menuLabels(NewDataTableSortMenu(h, btn, c)), "|"); got != "#Sort|Ascending|Descending (checked)|-|Clear Sort" {
		t.Errorf("sorted column: %q", got)
	}
	m := NewDataTableSortMenu(h, btn, c)
	m.items[len(m.items)-1].Do() // Clear Sort
	if _, _, ok := c.SortState(); ok {
		t.Errorf("Clear Sort left the sort")
	}
	if got, want := dt.TSV(), "Name\tPoints\na\t3"; got != want {
		t.Errorf("Copy table's TSV %q, want %q", got, want)
	}
}

// stubElements is an element host the fullscreen view must draw with.
type stubElements struct{ n *int }

func (s stubElements) ElementsSize(bs []richtext.Button, maxW int, _ bool, _ unit.Metric) (image.Point, bool) {
	return image.Pt(min(80, maxW), 28), false
}
func (s stubElements) LayoutElements(gtx layout.Context, _ []richtext.Button, _ bool) layout.Dimensions {
	*s.n++
	return layout.Dimensions{Size: gtx.Constraints.Max}
}
func (stubElements) ElementsVersion() uint32 { return 0 }

// View {caption}'s table draws its action cells through the inline
// table's element host, so they send block_actions.
func testDataTableFullscreenElements(t *testing.T) {
	h := chartHost(t, true)
	d := richtext.FromMessage(h.a.S, &slack.Message{TS: "1.0", Text: "t", Blocks: []byte(`[{"type":"data_table","block_id":"dtact","caption":"Tasks","rows":[[{"type":"raw_text","text":"Task"},{"type":"raw_text","text":"Action"}],[{"type":"raw_text","text":"a"},{"type":"action_cell","element":{"type":"button","action_id":"done_a","text":{"type":"plain_text","text":"Mark done"},"value":"a"}}]]}]`)})
	if len(d.Blocks) != 1 || d.Blocks[0].DataTable == nil {
		t.Fatalf("not a data_table: %+v", d.Blocks)
	}
	var drawn int
	c := richview.NewTableControl(d.Blocks[0].DataTable, nil)
	c.Elements = stubElements{&drawn}
	m, v := newDataTableFull(h, c, false)
	if m == nil || v == nil {
		t.Fatal("no fullscreen view")
	}
	if _, ok := v.Options().Elements.(stubElements); !ok {
		t.Fatalf("the fullscreen table's element host is %T, want the inline table's", v.Options().Elements)
	}
}

// dtRichStyle gives the popups' richviews a style for the test.
func dtRichStyle(t *testing.T) {
	t.Helper()
	prev := RichStyle
	t.Cleanup(func() { RichStyle = prev })
	sh := theme.NewShaper()
	st := richview.NewStyle(sh, nil, richview.LightPalette())
	st.Face = theme.Typeface
	RichStyle = func(Host) *richview.Style { return st }
}

// View as table's table is drawn whole (TableFullscreenModal), not cut
// after 10 rows as a message's table is: twelve series, twelve rows.
func testChartTableWhole(t *testing.T) {
	h := chartHost(t, true)
	var series []string
	for i := 1; i <= 12; i++ {
		series = append(series, `{"name":"s`+strconv.Itoa(i)+`","data":[{"label":"x","value":`+strconv.Itoa(i)+`}]}`)
	}
	d := richtext.FromMessage(h.a.S, &slack.Message{TS: "1.0", Text: "t", Blocks: []byte(`[{"type":"data_visualization","title":"t","chart":{"type":"bar","series":[` + strings.Join(series, ",") + `],"axis_config":{"categories":["x"]}}}]`)})
	if len(d.Blocks) != 1 || d.Blocks[0].DataViz == nil {
		t.Fatalf("blocks %+v", d.Blocks)
	}
	doc := chartTableDoc(d.Blocks[0].DataViz)
	if len(doc.Blocks) != 1 || doc.Blocks[0].Kind != richtext.Table || !doc.Blocks[0].Whole || len(doc.Blocks[0].Rows) != 13 {
		t.Errorf("View as table: %d blocks, whole %v, %d rows; want one whole table of the header and 12 rows", len(doc.Blocks), len(doc.Blocks) > 0 && doc.Blocks[0].Whole, len(doc.Blocks[0].Rows))
	}
}

// A menu from a richview whose rect isn't in window coordinates (its
// window origin unknown) opens at the pointer, which is on the button;
// a rect in window coordinates is the menu's anchor as it is.
func TestActionAnchor(t *testing.T) {
	prev := theme.WindowPointer
	t.Cleanup(func() { theme.WindowPointer = prev })
	theme.WindowPointer = func() (image.Point, bool) { return image.Pt(640, 410), true }
	btn := image.Rect(10, 20, 38, 48)
	if got := ActionAnchor(btn, false); got != image.Rect(640, 410, 640, 410) {
		t.Errorf("view coordinates: anchor %v, want the pointer (640,410)", got)
	}
	if got := ActionAnchor(btn, true); got != btn {
		t.Errorf("window coordinates: anchor %v, want %v", got, btn)
	}
	theme.WindowPointer = func() (image.Point, bool) { return image.Point{}, false }
	if got := ActionAnchor(btn, false); got != btn {
		t.Errorf("no pointer: anchor %v, want %v", got, btn)
	}
}

// A search card's data blocks reach their menus: the card's handler takes
// a data_table's header buttons and a chart's More actions.
func TestSearchCardDataBlockHandlers(t *testing.T) {
	h := chartHost(t, true)
	var ch any = srCardHandler{srWOHandler: srWOHandler{v: &SearchView{h: h}}}
	btn := image.Rect(600, 10, 628, 38)
	if dh, ok := ch.(richview.DataTableHandler); !ok {
		t.Error("a search card's handler takes no data_table actions")
	} else {
		d := richtext.FromMessage(h.a.S, &slack.Message{TS: "1.0", Text: "t", Blocks: []byte(`[{"type":"data_table","block_id":"b","caption":"Points","rows":[[{"type":"raw_text","text":"Name"}],[{"type":"raw_text","text":"a"}]]}]`)})
		c := richview.NewTableControl(d.Blocks[0].DataTable, nil)
		c.Window = true
		dh.DataTableAction("more", c, btn)
		if n := h.shownCount(); n != 1 {
			t.Errorf("the table's More actions: %d overlays shown, want its menu", n)
		}
	}
	if cah, ok := ch.(richview.ChartActionHandler); !ok {
		t.Error("a search card's handler takes no chart actions")
	} else {
		n := h.shownCount()
		cah.ChartAction(startupDataViz(true), btn, true)
		if h.shownCount() != n+1 {
			t.Errorf("the chart's More actions: no menu shown")
		}
	}
}

// The fullscreen view's filter (DataTableBlockFilterInput): Search table
// gives the field the focus and the field is a Tab stop; with text its
// Clear button shows and is the next stop, and it clears the filter and
// gives the field the focus back; the empty state's Clear filter (the view
// cleared its state) clears the field and focuses it too.
func testDataTableFullscreenFilter(t *testing.T) {
	h := chartHost(t, true)
	dtRichStyle(t)
	e := newMdEnv(t, h)
	d := richtext.FromMessage(h.a.S, &slack.Message{TS: "1.0", Text: "t", Blocks: []byte(`[{"type":"data_table","block_id":"b","caption":"Points","rows":[[{"type":"raw_text","text":"Name"}],[{"type":"raw_text","text":"alpha"}],[{"type":"raw_text","text":"beta"}]]}]`)})
	c := richview.NewTableControl(d.Blocks[0].DataTable, nil)
	var f *dtFull
	m := e.open(func() { f = openDataTableFull(h, c, true) })
	focused := func(tag any) bool { return e.r.Source().Focused(tag) }
	if !focused(&f.ed) {
		t.Fatal("Search table: the filter field hasn't the focus")
	}
	if n := len(m.o.FocusStops()); n != 1 {
		t.Errorf("no text: %d focus stops, want the field", n)
	}
	e.r.Queue(key.EditEvent{Range: key.Range{Start: 0, End: 0}, Text: "zzz"}, key.SelectionEvent{Start: 3, End: 3})
	e.settle()
	if got := f.full.FilterText(); got != "zzz" {
		t.Fatalf("typed: filter %q", got)
	}
	if n := len(m.o.FocusStops()); n != 2 {
		t.Errorf("with text: %d focus stops, want the field and Clear", n)
	}
	// Tab: Clear, the close button, the field again
	e.press(key.NameTab, 0)
	if !focused(&f.clear) {
		t.Error("Tab from the field: Clear hasn't the focus")
	}
	e.press(key.NameTab, 0)
	e.focus("Close", true)
	e.press(key.NameTab, 0)
	if !focused(&f.ed) {
		t.Error("Tab from Close: the field hasn't the focus back")
	}
	// Clear
	e.press(key.NameTab, 0)
	e.press(key.NameSpace, 0)
	e.settle()
	if f.ed.Text() != "" || f.full.FilterText() != "" {
		t.Errorf("Clear: field %q, filter %q, want both empty", f.ed.Text(), f.full.FilterText())
	}
	if !focused(&f.ed) {
		t.Error("Clear: the field hasn't the focus")
	}
	// the empty state's Clear filter, with the focus on Close
	f.ed.SetText("zzz")
	e.settle()
	e.press(key.NameTab, 0)
	e.press(key.NameTab, 0)
	e.focus("Close", true)
	dtFullHandler{topicHandler{h}, f}.DataTableAction("clearfilter", c, image.Rectangle{})
	e.settle()
	if f.ed.Text() != "" || !focused(&f.ed) {
		t.Errorf("Clear filter: field %q, focused %v; want it empty and focused", f.ed.Text(), focused(&f.ed))
	}
}

// firingElements is stubElements whose message has sent n actions.
type firingElements struct {
	stubElements
	n *uint64
}

func (f firingElements) ActionsFired() uint64 { return *f.n }

// The fullscreen view closes once its element host sends an action (a
// row's action cell: DataTableFullscreenModal's onAction runs it and
// closes the modal), so a view of rows the message no longer has can't
// send a second one.
func testDataTableFullscreenClosesAfterAction(t *testing.T) {
	h := chartHost(t, true)
	d := richtext.FromMessage(h.a.S, &slack.Message{TS: "1.0", Text: "t", Blocks: []byte(`[{"type":"data_table","block_id":"dtact","rows":[[{"type":"raw_text","text":"Task"},{"type":"raw_text","text":"Action"}],[{"type":"raw_text","text":"a"},{"type":"action_cell","element":{"type":"button","action_id":"done","text":{"type":"plain_text","text":"Done"},"value":"a"}}]]}]`)})
	var drawn int
	var sent uint64 = 3 // actions before the view opened
	c := richview.NewTableControl(d.Blocks[0].DataTable, nil)
	c.Elements = firingElements{stubElements{&drawn}, &sent}
	f := newDTFull(h, c, false)
	if !f.m.o.FillBody {
		t.Errorf("the fullscreen view measures its rows (no FillBody)")
	}
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(960, 600))}
	f.layout(gtx)
	if f.m.Dismissed() {
		t.Fatal("closed before any action")
	}
	sent++
	ops.Reset()
	f.layout(gtx)
	if !f.m.Dismissed() {
		t.Error("an action from its rows left the view open")
	}
}

// Synthetic fixtures only.

// Yes, No and Maybe are calendar.event.rsvp with the event, the answer
// and the message; the answer the card last sent sends nothing again; a
// failed call is the toast; an auth_url the calendar connect modal.
func TestEventRSVP(t *testing.T) {
	eventAnswers.Range(func(k, _ any) bool { eventAnswers.Delete(k); return true }) // -count > 1
	h, _, rec := emBooted(t)
	ev := &richtext.Event{ID: "E1", AppType: "gcal"}
	key := richview.EventKey("C0EV", "1.0", "E1")
	EventAction(h, "rsvp:accepted", ev, "C0EV", "1.0", image.Rectangle{})
	rec.wait(t, "calendar.event.rsvp", map[string]string{"event_id": "E1", "rsvp": "accepted", "message_ts": "1.0", "channel": "C0EV"}, 10*time.Second)
	maUntil(t, "Yes settled", idleWrite(key))
	EventAction(h, "rsvp:accepted", ev, "C0EV", "1.0", image.Rectangle{}) // the answer it last sent: nothing
	EventAction(h, "rsvp:declined", ev, "C0EV", "1.0", image.Rectangle{})
	rec.wait(t, "calendar.event.rsvp", map[string]string{"event_id": "E1", "rsvp": "declined"}, 10*time.Second)
	maUntil(t, "No settled", idleWrite(key))
	if n := callCount(rec, "calendar.event.rsvp"); n != 2 {
		t.Errorf("%d calls, want 2 (the same answer twice sends it once)", n)
	}

	EventAction(h, "rsvp:tentative", &richtext.Event{ID: fakeslack.EventRSVPFails}, "C0EV", "2.0", image.Rectangle{})
	maUntil(t, "the toast", func() bool {
		for _, s := range h.toastList() {
			if s == "Something’s gone wrong. Mind trying again in a moment?" {
				return true
			}
		}
		return false
	})
	// a failed answer can be sent again
	maUntil(t, "the failed answer settled", idleWrite(richview.EventKey("C0EV", "2.0", fakeslack.EventRSVPFails)))
	EventAction(h, "rsvp:tentative", &richtext.Event{ID: fakeslack.EventRSVPFails}, "C0EV", "2.0", image.Rectangle{})
	maUntil(t, "the answer sent again", func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		n := 0
		for _, f := range rec.calls["calendar.event.rsvp"] {
			if f.Get("event_id") == fakeslack.EventRSVPFails {
				n++
			}
		}
		return n == 2
	})

	EventAction(h, "rsvp:accepted", &richtext.Event{ID: fakeslack.EventNeedsAuth, AppType: "ocal"}, "C0EV", "3.0", image.Rectangle{})
	maUntil(t, "Connect calendar", func() bool { m := h.topModal(); return m != nil && m.o.Title == "Connect calendar" })
	m := h.topModal()
	if len(m.o.Buttons) != 2 || m.o.Buttons[0].Label != "Close" || m.o.Buttons[1].Label != "Connect a Calendar" || m.o.Buttons[1].Kind != BtnPrimary {
		t.Errorf("buttons %+v", m.o.Buttons)
	}
	if got := calendarConnectText("ocal"); got != "Looks like Outlook Calendar is installed but you don’t have any connected calendars. Connect a calendar to start creating events!" {
		t.Errorf("sentence %q", got)
	}
	if got := calendarConnectText("ocal_gcc"); got != "Looks like Outlook Calendar GCC High is installed but you don’t have any connected calendars. Connect a calendar to start creating events!" {
		t.Errorf("GCC High sentence %q", got)
	}
}

// Copy to Your Calendar is calendar.event.copy; its auth_url opens the
// connect modal, a plain ok nothing.
func TestEventCopy(t *testing.T) {
	h, _, rec := emBooted(t)
	EventAction(h, "copy", &richtext.Event{ID: "E1", AppType: "gcal"}, "C0EV", "1.0", image.Rectangle{})
	rec.wait(t, "calendar.event.copy", map[string]string{"event_id": "E1", "message_ts": "1.0", "channel": "C0EV"}, 10*time.Second)
	EventAction(h, "copy", &richtext.Event{ID: fakeslack.EventNeedsAuth, AppType: "gcal"}, "C0EV", "2.0", image.Rectangle{})
	maUntil(t, "Connect calendar", func() bool { m := h.topModal(); return m != nil && m.o.Title == "Connect calendar" })
	h.mu.Lock()
	n := 0
	for _, o := range h.shown {
		if m, ok := o.(*Modal); ok && m.o.Title == "Connect calendar" {
			n++
		}
	}
	h.mu.Unlock()
	if n != 1 {
		t.Errorf("%d Connect calendar modals, want 1 (E1's plain ok opens none)", n)
	}
}

// More actions' menu: one item, View on {calApp} calendar.
func TestEventMenu(t *testing.T) {
	h, _, _ := emBooted(t)
	mn := NewEventMenu(h, &richtext.Event{ID: "E1", AppType: "gcal", WebLink: "https://cal.test/e"}, image.Rect(10, 10, 42, 42))
	if len(mn.items) != 1 || mn.items[0].Label != "View on Google calendar" {
		t.Errorf("items %+v", mn.items)
	}
}

// idleWrite reports, for maUntil, that key's write settled.
func idleWrite(key string) func() bool {
	return func() bool {
		_, busy := richview.Busy(key)
		return !busy
	}
}

func callCount(rec *emCalls, method string) int {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return len(rec.calls[method])
}

// evBooted is a booted host whose fake holds each calendar call until the
// channel hold names (when set) is closed. Every call is recorded.
func evBooted(t *testing.T, hold *atomic.Pointer[chan struct{}]) (*tzHost, *emCalls) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	rec := &emCalls{calls: map[string][]url.Values{}}
	fs.SetHook(func(method string, form url.Values) (any, bool) {
		rec.mu.Lock()
		rec.calls[method] = append(rec.calls[method], form)
		rec.mu.Unlock()
		if strings.HasPrefix(method, "calendar.event.") {
			if c := hold.Load(); c != nil {
				<-*c
			}
		}
		return nil, false
	})
	h := hcEnvOn(t, fs)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- h.a.Boot(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("boot: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("boot timed out")
	}
	return h, rec
}

// A card's write holds its buttons while its call is out, as Slack's do
// (BaseEventCopyToCalendar's loading Button, BaseEventRSVP's disabled
// options): a double click on Copy to Your Calendar sends one copy, and No
// clicked while Yes is out sends nothing until Yes settles.
func TestEventWriteGuard(t *testing.T) {
	eventAnswers.Range(func(k, _ any) bool { eventAnswers.Delete(k); return true })
	var hold atomic.Pointer[chan struct{}]
	c1 := make(chan struct{})
	hold.Store(&c1)
	h, rec := evBooted(t, &hold)
	ev := &richtext.Event{ID: "E9", AppType: "gcal"}
	key := richview.EventKey("C0EV", "9.0", "E9")
	EventAction(h, "copy", ev, "C0EV", "9.0", image.Rectangle{})
	maUntil(t, "the first copy", func() bool { return callCount(rec, "calendar.event.copy") == 1 })
	if act, busy := richview.Busy(key); !busy || act != "copy" {
		t.Errorf("busy %v act %q while the copy is out, want copy", busy, act)
	}
	EventAction(h, "copy", ev, "C0EV", "9.0", image.Rectangle{}) // the double click's second
	close(c1)
	maUntil(t, "the copy settled", idleWrite(key))
	if n := callCount(rec, "calendar.event.copy"); n != 1 {
		t.Fatalf("%d calendar.event.copy calls, want 1", n)
	}

	c2 := make(chan struct{})
	hold.Store(&c2)
	ev2 := &richtext.Event{ID: "E10", AppType: "gcal"}
	key2 := richview.EventKey("C0EV", "10.0", "E10")
	EventAction(h, "rsvp:accepted", ev2, "C0EV", "10.0", image.Rectangle{})
	maUntil(t, "Yes", func() bool { return callCount(rec, "calendar.event.rsvp") == 1 })
	EventAction(h, "rsvp:declined", ev2, "C0EV", "10.0", image.Rectangle{}) // while Yes is out
	close(c2)
	maUntil(t, "Yes settled", idleWrite(key2))
	if n := callCount(rec, "calendar.event.rsvp"); n != 1 {
		t.Fatalf("%d calendar.event.rsvp calls, want 1 (No while Yes was out sends nothing)", n)
	}
	hold.Store(nil)
	EventAction(h, "rsvp:declined", ev2, "C0EV", "10.0", image.Rectangle{})
	maUntil(t, "No, once Yes settled", func() bool { return callCount(rec, "calendar.event.rsvp") == 2 })
}

// A card drawn without its message (no channel or ts: a surface that
// didn't pass them) sends nothing: RSVP, Copy and Share event act on it,
// Share event reading the message (conversations.history) for its dialog.
func TestEventIdentity(t *testing.T) {
	h, _, rec := emBooted(t)
	ev := &richtext.Event{ID: "E11", AppType: "gcal"}
	shown := h.overlaysShown()
	for _, id := range [][2]string{{"", "11.0"}, {"C0EV", ""}} {
		for _, act := range []string{"rsvp:accepted", "copy", "share"} {
			EventAction(h, act, ev, id[0], id[1], image.Rectangle{})
		}
	}
	EventAction(h, "copy", ev, "C0EV", "11.0", image.Rectangle{}) // then a whole one
	rec.wait(t, "calendar.event.copy", map[string]string{"channel": "C0EV", "message_ts": "11.0"}, 10*time.Second)
	maUntil(t, "the copy settled", idleWrite(richview.EventKey("C0EV", "11.0", "E11")))
	settleAsync(5 * time.Second) // the shares' reads, had any gone out
	if n, m := callCount(rec, "calendar.event.rsvp"), callCount(rec, "calendar.event.copy"); n != 0 || m != 1 {
		t.Errorf("%d rsvp and %d copy calls, want 0 and 1 (none without the message)", n, m)
	}
	rec.mu.Lock()
	for _, f := range rec.calls["conversations.history"] {
		if f.Get("channel") == "C0EV" || f.Get("latest") == "11.0" {
			t.Errorf("Share event without the message read history (channel %q, latest %q)", f.Get("channel"), f.Get("latest"))
		}
	}
	rec.mu.Unlock()
	if h.overlaysShown() != shown {
		t.Errorf("Share event without the message opened something")
	}
}

// settleAsync drains popups' async work (run's) until none is in flight
// or queued, for at most d: work an earlier test left running (held up to
// asyncTimeout) doesn't fail this one.
func settleAsync(d time.Duration) {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		drain()
		asyncMu.Lock()
		idle := inflight == 0 && len(asyncQueue) == 0
		asyncMu.Unlock()
		if idle {
			return
		}
	}
}

// overlaysShown counts the overlays shown but run's async pump, which the
// first call in flight shows (invisible).
func (h *tzHost) overlaysShown() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, o := range h.shown {
		if _, ok := o.(*pump); !ok {
			n++
		}
	}
	return n
}

// Synthetic fixtures only.

// A section's "(Sources)" modal (TimelineSourcesBody): its title, then its
// sources de-duplicated by getSourceKey and grouped as Messages, Files,
// Web and Memories; a message the client doesn't hold is its time, a link
// to it; a file its name (from its URL without one), a web page its title
// (else its host) and snippet, a memory a topic's rich_text_title; a
// message's and a file's links close the modal, a web page's doesn't.
func testTimelineSourcesDoc(t *testing.T) {
	h := chartHost(t, true)
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	rt := func(s string) string {
		return `{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"` + s + `"}]}]}`
	}
	sec := &richtext.TimelineSection{
		Title: []richtext.Span{{Kind: richtext.Text, Text: "Looked around"}},
		SourceList: []json.RawMessage{
			raw(`{"type":"web","url":"https://a.test/x","title":"Release notes","snippet":"What changed"}`),
			raw(`{"type":"web","url":"https://a.test/x","title":"Again"}`),
			raw(`{"type":"web","url":"https://b.test/y"}`),
			raw(`{"type":"file","url":"https://f.test/dir/plan.pdf"}`),
			raw(`{"type":"message","channel_id":"C1","timestamp":"1700000000.000100"}`),
			raw(`{"memory_id":"m1","memory_type":"topic","rich_text_title":` + rt("Offsite") + `,"rich_text_content":` + rt("We meet in May") + `}`),
			raw(`{"memory_id":"m2","memory_type":"fact","rich_text_title":` + rt("Ignored") + `,"rich_text_content":` + rt("Lunch is at noon") + `}`),
		},
	}
	doc, closes := timelineSourcesDoc(h, sec)
	var blocks []string
	var msgLink string
	for _, b := range doc.Blocks {
		var parts []string
		for _, sp := range b.Spans {
			switch {
			case sp.Kind == richtext.Link && strings.Contains(sp.URL, "/archives/C1/"):
				parts = append(parts, "[time]("+sp.URL+")")
				msgLink = sp.URL
			case sp.Kind == richtext.Link:
				parts = append(parts, "["+sp.Text+"]("+sp.URL+")")
			case sp.Kind == richtext.Break:
				parts = append(parts, "/")
			default:
				parts = append(parts, sp.Text)
			}
		}
		blocks = append(blocks, strings.Join(parts, ""))
	}
	want := []string{
		"Looked around",
		"Messages",
		"[time](https://hackclub.slack.com/archives/C1/p1700000000000100)",
		"Files",
		"[plan.pdf](https://f.test/dir/plan.pdf)",
		"Web",
		"[Release notes](https://a.test/x)/What changed",
		"[b.test](https://b.test/y)",
		"Memories",
		"Offsite",
		"Lunch is at noon",
	}
	if strings.Join(blocks, "\n") != strings.Join(want, "\n") {
		t.Errorf("the modal's blocks:\n%s\nwant:\n%s", strings.Join(blocks, "\n"), strings.Join(want, "\n"))
	}
	if !closes[msgLink] || !closes["https://f.test/dir/plan.pdf"] || closes["https://a.test/x"] {
		t.Errorf("links that close the modal: %v", closes)
	}
	if got := cutSourceText(strings.Repeat("a", 200)); len([]rune(got)) != 166 || !strings.HasSuffix(got, "…") {
		t.Errorf("a long message cut to %d runes", len([]rune(got)))
	}
	if got := cutSourceText("one\ntwo\nthree\nfour"); got != "one\ntwo\nthree…" {
		t.Errorf("four lines cut to %q", got)
	}
}
