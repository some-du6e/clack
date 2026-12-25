package popups

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/acrank"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/emoji"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// The quick picker's Reactions tab (HuddleQuickEmojiPicker, boot-shared
// Vw0B) is the bare EmojiPicker with hideTabs: no Emoji | GIFs row (that's
// EmojiAndGIFPickerPopover's), no group tabs, the search box 7px from the
// top and the list under it, the footer at the bottom of the 200px
// (compact) panel. Down then Enter picks the first emoji and closes it,
// Escape closes it, and a still picker asks for no frames.
func TestEmbeddedEmojiPickerHideTabs(t *testing.T) {
	h, _ := pfEnv(t)
	var picked []string
	p := NewEmbeddedEmojiPicker(h, func(name string) { picked = append(picked, name) })
	var (
		r     input.Router
		ops   op.Ops
		mu    sync.Mutex
		drawn = map[string]bool{}
	)
	const W, H = 360, 200
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(W, H)), Source: r.Source(), Now: time.Now()}
		p.LayoutEmbedded(gtx)
		r.Frame(&ops)
	}
	theme.DrawHook = func(s string) { mu.Lock(); drawn[s] = true; mu.Unlock() }
	frame()
	frame()
	theme.DrawHook = nil
	for _, s := range []string{"Emoji", "GIFs"} {
		if drawn[s] {
			t.Errorf("the embedded picker drew the %q tab (hideTabs, no EmojiAndGIFPickerPopover)", s)
		}
	}
	if !drawn["Search all emoji"] {
		t.Errorf("no search placeholder; drew %v", drawn)
	}
	// the list: from 7 + 36 + 7 = 50 to the 60px footer
	if want := H - 50 - epFootH; p.viewH != want {
		t.Errorf("list %d px tall, want %d (top 50, footer %d)", p.viewH, want, epFootH)
	}
	// still: no immediate redraw (the tab row's catch-up invalidate is
	// off; the search box's caret blink is a later deadline)
	if at, ok := r.WakeupTime(); ok && at.Before(time.Now().Add(100*time.Millisecond)) {
		t.Error("a still embedded picker asked for the next frame at once")
	}
	press := func(n key.Name) {
		r.Queue(key.Event{Name: n, State: key.Press}, key.Event{Name: n, State: key.Release})
		frame()
		frame()
	}
	press(key.NameDownArrow)
	if p.sel.row < 0 {
		t.Fatalf("Down selected nothing: %+v", p.sel)
	}
	press(key.NameReturn)
	if len(picked) != 1 || picked[0] == "" || !p.Dismissed() {
		t.Fatalf("Enter: picked %q, dismissed %v", picked, p.Dismissed())
	}

	q := NewEmbeddedEmojiPicker(h, func(string) { t.Error("Escape picked an emoji") })
	p = q
	frame()
	frame()
	press(key.NameEscape)
	if !q.Dismissed() {
		t.Error("Escape didn't close the embedded picker")
	}
}

// epShotEnv is a picker host over a core booted on fakeslack. With
// CLACK_EMOJI_CDN set the image cache fetches the emoji from Slack's
// public static CDN (a.slack-edge.com, no cookie); otherwise no network.
func epShotEnv(t *testing.T, dark bool) *tzHost { return epShotEnvWith(t, dark, nil) }

// epShotEnvWith is epShotEnv with setup run on the fake before the boot.
func epShotEnvWith(t *testing.T, dark bool, setup func(*fakeslack.Server)) *tzHost {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	if setup != nil {
		setup(fs)
	}
	a := core.New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	fetch := func(context.Context, string) ([]byte, error) { return nil, errors.New("no network in tests") }
	if os.Getenv("CLACK_EMOJI_CDN") != "" {
		fetch = func(ctx context.Context, u string) ([]byte, error) {
			if !strings.HasPrefix(u, "https://a.slack-edge.com/production-standard-emoji-assets/") {
				return nil, errors.New("not a standard emoji image")
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			if err != nil {
				return nil, err
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				return nil, err
			}
			defer res.Body.Close()
			if res.StatusCode != 200 {
				return nil, fmt.Errorf("%s: %s", u, res.Status)
			}
			return io.ReadAll(res.Body)
		}
	}
	th := theme.New(dark)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	return &tzHost{a: a, th: th, im: imgcache.New(fetch, "", nil)}
}

func TestEmojiPicker(t *testing.T) {
	t.Run("emojiPickerFrequentlyUsed", testEmojiPickerFrequentlyUsed)
	t.Run("emojiPickerFrequentlyUsedGrid", testEmojiPickerFrequentlyUsedGrid)
	t.Run("emojiIndexGroups", testEmojiIndexGroups)
	t.Run("emojiIndexAliases", testEmojiIndexAliases)
	t.Run("emojiURLs", testEmojiURLs)
	t.Run("emojiRank", testEmojiRank)
	t.Run("emojiSearchRanking", testEmojiSearchRanking)
	t.Run("emojiSearchFrecencyBoost", testEmojiSearchFrecencyBoost)
	t.Run("emojiLayoutRows", testEmojiLayoutRows)
	t.Run("emojiParseTone", testEmojiParseTone)
	t.Run("emojiBigIndex", testEmojiBigIndex)
	t.Run("emojiToneChoices", testEmojiToneChoices)
	t.Run("emojiTonePopover", testEmojiTonePopover)
	t.Run("emojiV17PickerAndList", testEmojiV17PickerAndList)
	t.Run("emojiPickerFollowsEmojiSet", testEmojiPickerFollowsEmojiSet)
}

// The picker's Frequently Used is core's getFrequentlyUsedEmoji over
// fakeslack's frecency and emoji_use prefs, and a pick records the search
// text into the frecency pref.
func testEmojiPickerFrequentlyUsed(t *testing.T) {
	h := epShotEnv(t, false)
	p := NewEmojiPicker(h, nil)
	var got []string
	for _, id := range p.lists[epGroupFrequent] {
		got = append(got, p.idx.names[id])
	}
	if want := []string{"+1", "tada", "fire", "smile", "eyes"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Frequently Used = %v, want %v", got, want)
	}
	p.query = "roc"
	id, _ := p.idx.lookup("rocket")
	p.lists[epGroupSearch] = []int32{id}
	p.searching = true
	p.rows = []epRow{{list: epGroupSearch}, {list: epGroupSearch, n: 1}}
	p.pickCell(epCell{1, 0}, false)
	c := h.a.FrecencyCache()
	if r := c.Item("E1f680"); r == nil || r.Count != 1 {
		t.Fatalf("pick not recorded: %+v", r)
	}
	if hits := c.Hits("roc", time.Now()); hits["E1f680"] == nil || !hits["E1f680"].Exact {
		t.Errorf("search text not recorded: %+v", hits)
	}
}

// On Enterprise Grid the account's frecency is frecency_ent_jumper,
// served as "frecency" only to the named request (the full
// users.prefs.get has frecency ""). With the account's
// autocomplete_frequently_used_emojis_frecency on, the picker's Frequently
// Used row is that frecency's emoji records by count, padded with the
// defaults (α.48 showed only the defaults), and a pick shows in the next
// picker at once.
func testEmojiPickerFrequentlyUsedGrid(t *testing.T) {
	h := epShotEnvWith(t, false, func(fs *fakeslack.Server) { fs.UseGridFrecency() })
	h.a.SetExperimentGroup("autocomplete_frequently_used_emojis_frecency", "on")
	// the custom-inclusive index (thumbs-up is the grid's custom emoji)
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		drain()
		if _, full := epIndexFor(h); full {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the custom emoji index never landed")
		}
	}
	row := func() []string {
		p := NewEmojiPicker(h, nil)
		var got []string
		for _, id := range p.lists[epGroupFrequent] {
			got = append(got, p.idx.names[id])
		}
		return got
	}
	if got, want := row(), []string{"rocket", "+1", "wave", "thumbs-up", "slightly_smiling_face"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Frequently Used = %v, want %v", got, want)
	}
	p := NewEmojiPicker(h, nil)
	p.query = "tad"
	id, ok := p.idx.lookup("tada")
	if !ok {
		t.Fatal("no tada")
	}
	p.lists[epGroupSearch] = []int32{id}
	p.searching = true
	p.rows = []epRow{{list: epGroupSearch}, {list: epGroupSearch, n: 1}}
	p.pickCell(epCell{1, 0}, false)
	if got, want := row(), []string{"rocket", "+1", "wave", "tada", "thumbs-up"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Frequently Used after picking tada = %v, want %v", got, want)
	}
}

// TestEmojiPickerShots draws the whole picker, light and dark, idle and
// with the pointer on grinning (its tint and the footer preview), through
// the GPU renderer at 2x, into EMOJI_SHOTS_DIR. Needs a GPU (CI:
// CLACK_PIXEL_TESTS=1 under xvfb) and, for the emoji images,
// CLACK_EMOJI_CDN=1.
func TestEmojiPickerShots(t *testing.T) {
	dir := os.Getenv("EMOJI_SHOTS_DIR")
	for _, dark := range []bool{false, true} {
		for _, hover := range []bool{false, true} {
			name := fmt.Sprintf("emoji-picker-%s-%s", map[bool]string{false: "light", true: "dark"}[dark], map[bool]string{false: "idle", true: "hover"}[hover])
			t.Run(name, func(t *testing.T) {
				h := epShotEnv(t, dark)
				img := epPickerShot(t, h, hover)
				epSaveShot(t, dir, name, img)
			})
		}
	}
}

func epPickerShot(t *testing.T, h *tzHost, hover bool) *image.RGBA {
	t.Helper()
	const scale = 2
	win := image.Pt(420*scale, 560*scale)
	p := NewEmojiPicker(h, nil)
	p.SetAnchorRect(image.Rect(20*scale, 548*scale, 60*scale, 556*scale))
	var ops op.Ops
	frame := func() {
		ops.Reset()
		paint.FillShape(&ops, colorsOf(h.th).EmojiFoot, clip.Rect{Max: win}.Op())
		gtx := layout.Context{Ops: &ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale}, Constraints: layout.Exact(win)}
		p.Layout(gtx)
	}
	frame()
	if hover {
		// grinning: the first cell of Smileys & People
		for i, r := range p.rows {
			if r.list == epGroupSmileys && r.n > 0 {
				p.ptr = image.Pt((epCellX+epCellW/2)*scale, (int(r.y)+(epCellH/2)*scale)-p.scrollTop())
				p.ptrIn = true
				_ = i
				break
			}
		}
	}
	// let the images land (the cache loads off the UI goroutine)
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		frame()
		Pump()
		if os.Getenv("CLACK_EMOJI_CDN") == "" || epImagesReady(h, p, scale) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	frame()
	if hover {
		if id, ok := p.cellID(p.hover); !ok || p.idx.names[id] != "grinning" {
			t.Errorf("hover = %+v (%v), want grinning", p.hover, ok)
		}
	}
	img := pixeltest.Render(t, win.X, win.Y, &ops)
	r := p.rect.Inset(-12 * scale).Intersect(image.Rectangle{Max: win})
	out := image.NewRGBA(image.Rectangle{Max: r.Size()})
	draw.Draw(out, out.Bounds(), img, r.Min, draw.Src)
	return out
}

// epImagesReady reports whether the visible rows' images are decoded.
func epImagesReady(h *tzHost, p *EmojiPicker, scale int) bool {
	px := epImgSz * scale
	for _, r := range p.rows {
		if int(r.y) > 400*scale {
			break
		}
		if r.n == 0 {
			continue
		}
		for _, id := range p.rowIDs(r) {
			if _, ok := h.im.Get(p.idx.url(id, p.tone), px); !ok && !h.im.Failed(p.idx.url(id, p.tone), px) {
				return false
			}
		}
	}
	return true
}

// Slack's light emoji picker as a page for Chrome, next to Clack's (the
// emoji-picker workflow renders it and runs TestEmojiPickerVsSlack).
//
// The markup is rebuilt from the web client's source (build 2cd9270e786c,
// boot-shared Zu56 EmojiPicker, EmojiListRow, EmojiPickerFooter,
// EmojiPickerInput, the group tabs; the Emoji/GIFs container): the class
// names, nesting and the list's screen rows (getRowHeight: a 1px
// empty-header-row and a 27px heading per group, 33px emoji rows, 43px for
// the list's last; row 0 isn't rendered; data-color-index is
// (9 × row + column) mod 6). The styles are Slack's own: the rules of
// kit.css and client-boot-styles that can match it (testdata/slack-picker/
// slack.css.gz, every rule naming its classes plus the element, :root and
// theme rules, in file order with their @media/@layer wrappers). Lato is
// Clack's copy of the same font. The emoji are the same CDN images Clack
// draws, in the same order, at the CDN size Slack takes for a 22px emoji
// on a 2x screen (the @2x image: emoji.ForPixels, as emoji-sharp found). Slack's icon font (the Emoji and GIFs tab
// icons, the category icons, the search glyph) isn't included: those boxes
// are left empty and the comparison masks them.

// epSlackPage writes the page and Slack's CSS into dir.
func epSlackPage(t *testing.T, dir string, p *EmojiPicker, fonts string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gz, err := os.ReadFile(filepath.Join("testdata", "slack-picker", "slack.css.gz"))
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		t.Fatal(err)
	}
	css, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "slack.css"), css, 0o644); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f, a...) }
	w(`<!doctype html><html class="sk-client-theme--light"><head><meta charset="utf-8"><link rel="stylesheet" href="slack.css"><style>`)
	for _, f := range []struct {
		file   string
		weight int
	}{{"Lato-Regular.ttf", 400}, {"Lato-Bold.ttf", 700}, {"Lato-Black.ttf", 900}} {
		w(`@font-face{font-family:"Slack-Lato";font-weight:%d;src:url("%s/%s")}`, f.weight, fonts, f.file)
	}
	// the page around the picker: Clack's shot crops 12px around the card
	w(`html,body{margin:0;background:#fff}#wrap{position:absolute;left:12px;top:12px;width:361px}`)
	w(`</style></head><body class="sk-client-theme--light"><div id="wrap">`)
	w(`<div class="p-emoji_and_gif_pickers_container"><div class="c-tabs">`)
	w(`<div role="tablist" class="c-tabs__tab_menu c-tabs__tab_menu--full_width">`)
	w(`<button class="c-button-unstyled c-tabs__tab c-tabs__tab--active c-tabs__tab--full_width" role="tab"><span class="c-tabs__tab_content"><span class="c-tabs__tab_icon--left" style="width:20px;height:20px;display:inline-block"></span>Emoji</span></button>`)
	w(`<button class="c-button-unstyled c-tabs__tab c-tabs__tab--full_width" role="tab"><span class="c-tabs__tab_content"><span class="c-tabs__tab_icon--left" style="width:20px;height:20px;display:inline-block"></span>GIFs</span></button>`)
	w(`</div><div role="tabpanel" class="c-tabs__tab_panel c-tabs__tab_panel--active">`)
	w(`<div class="p-emoji_picker--with_gif_picker p-emoji_picker c-menu p-emoji_picker--style-v2" data-using-keyboard="false" data-qa="emoji-picker">`)
	w(`<div class="p-emoji_picker__content">`)
	// the category tabs: Search first, then the groups
	w(`<div role="presentation" class="p-emoji_picker__group_tabs p-emoji_picker__group_tabs--slack-kit-tabs"><div class="c-tabs"><div role="tablist" class="c-tabs__tab_menu p-emoji_picker__group_tabs-menu">`)
	for i := 0; i < 10; i++ {
		cls := "c-button-unstyled c-tabs__tab p-emoji_picker__group_tab"
		if i == 0 {
			cls += " p-emoji_picker__group_tab--active p-emoji_picker__group_tab--emoji-a11y c-tabs__tab--active"
		}
		w(`<button class="%s" role="tab"><span class="c-tabs__tab_content"><svg width="20" height="20"></svg></span></button>`, cls)
	}
	w(`</div></div></div>`)
	w(`<div class="p-emoji_picker__input_container"><input aria-label="Emoji name" class="c-input_text p-emoji_picker__input" type="text" placeholder="Search all emoji"></div>`)
	w(`<div class="p-emoji_picker__list_container" role="tabpanel">`)
	w(`<div class="p-emoji_picker__sticky_header"><div class="p-emoji_picker__heading p-emoji_picker__heading--emoji-14-a11y"><span aria-hidden="true">%s</span></div></div>`, html.EscapeString(epGroupNames[epGroupFrequent]))
	w(`<div class="p-emoji_picker__list"><div class="p-emoji_picker__list_scroller" style="position:relative;height:100%%;overflow:hidden;width:100%%">`)
	// screen rows of the first groups, as getAllRowsAndAriaAttributesForHeaders
	type srow struct {
		kind string
		name string
		ids  []int32
	}
	var rows []srow
	for g := 0; g < 3; g++ {
		ids := p.lists[g]
		rows = append(rows, srow{kind: "empty-header-row"}, srow{kind: "group", name: epGroupNames[g]})
		for i := 0; i < len(ids); i += 9 {
			rows = append(rows, srow{kind: "emoji", ids: ids[i:min(i+9, len(ids))]})
		}
	}
	y := 0
	for i, r := range rows {
		h := 33
		switch r.kind {
		case "empty-header-row":
			h = 1
		case "group":
			h = 27
		}
		if i == 0 { // renderRow returns null for index 0
			y += h
			continue
		}
		style := fmt.Sprintf("position:absolute;left:0;top:%dpx;height:%dpx;width:100%%", y, h)
		switch r.kind {
		case "empty-header-row":
			w(`<div class="p-emoji_picker__row" style="%s"><div></div></div>`, style)
		case "group":
			w(`<div class="p-emoji_picker__row" style="%s"><span role="columnheader" class="p-emoji_picker__heading p-emoji_picker__heading--emoji-14-no-bg">%s</span></div>`, style, html.EscapeString(r.name))
		default:
			w(`<div class="p-emoji_picker__row" style="%s">`, style)
			for c, id := range r.ids {
				w(`<button class="c-button-unstyled p-emoji_picker__list_item p-emoji_picker__list_item--a11y-not-selected" data-color-index="%d" role="gridcell"><span class="c-emoji c-emoji__medium"><img src="%s" alt="" width="22" height="22"></span></button>`,
					(9*i+c)%6, html.EscapeString(emoji.ForPixels(p.idx.url(id, p.tone), 44)))
			}
			w(`</div>`)
		}
		y += h
	}
	w(`</div></div></div></div>`) // scroller, list, list container, content
	hand := ""
	if id, ok := p.idx.lookup("hand"); ok {
		hand = emoji.ForPixels(p.idx.url(id, p.tone), 44)
	}
	w(`<div class="p-emoji_picker__footer" data-qa="emoji_picker__footer"><div class="p-emoji_picker__preview"></div>`)
	w(`<button class="c-button c-button--outline c-button--small p-emoji_picker__add_custom_emoji" type="button">Add Emoji</button>`)
	w(`<div class="p-emoji_picker_skintone"><button class="c-button-unstyled p-emoji_picker_skintone__toggle_btn"><span class="c-emoji c-emoji__medium"><img src="%s" alt="" width="22" height="22"></span><span class="p-emoji_picker_skintone__toggle_btn_label">Skin Tone</span></button></div>`, html.EscapeString(hand))
	w(`</div></div></div></div></div></div></body></html>`)
	page := filepath.Join(dir, "picker-light.html")
	if err := os.WriteFile(page, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return page
}

// TestEmojiPickerSlackPage writes Slack's light picker page (see above)
// into EMOJI_SHOTS_DIR/slack-ref for Chrome.
func TestEmojiPickerSlackPage(t *testing.T) {
	dir := os.Getenv("EMOJI_SHOTS_DIR")
	if dir == "" {
		t.Skip("EMOJI_SHOTS_DIR not set (the emoji-picker workflow)")
	}
	fonts, err := filepath.Abs(filepath.Join("..", "..", "..", "assets", "fonts"))
	if err != nil {
		t.Fatal(err)
	}
	h := epShotEnv(t, false)
	p := NewEmojiPicker(h, nil)
	page := epSlackPage(t, filepath.Join(dir, "slack-ref"), p, "file://"+filepath.ToSlash(fonts))
	t.Logf("wrote %s", page)
}

// TestEmojiPickerVsSlack compares Clack's light picker with Chrome's
// render of Slack's (SLACK_PICKER_PNG, 2x): a side-by-side image and a
// diff, and per band (the Emoji/GIFs tabs, the category tabs, the search
// field, the list, the footer) the share of pixels that differ and the
// mean difference, with the icon boxes masked. It reports; it doesn't fail
// on differences (the page is a rebuild of Slack's markup).
func TestEmojiPickerVsSlack(t *testing.T) {
	ref := os.Getenv("SLACK_PICKER_PNG")
	dir := os.Getenv("EMOJI_SHOTS_DIR")
	if ref == "" || dir == "" {
		t.Skip("SLACK_PICKER_PNG and EMOJI_SHOTS_DIR not set (the emoji-picker workflow)")
	}
	f, err := os.Open(ref)
	if err != nil {
		t.Fatal(err)
	}
	si, err := png.Decode(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	h := epShotEnv(t, false)
	ci := epPickerShot(t, h, false)
	const s = 2
	b := ci.Bounds().Intersect(si.Bounds())
	slack := image.NewRGBA(b)
	draw.Draw(slack, b, si, b.Min, draw.Src)
	diff := image.NewRGBA(b)
	side := image.NewRGBA(image.Rect(0, 0, b.Dx()*3, b.Dy()))
	draw.Draw(side, b, slack, b.Min, draw.Src)
	draw.Draw(side, b.Add(image.Pt(b.Dx(), 0)), ci, b.Min, draw.Src)
	// card-relative bands (CSS px from the card's top, +12px margin)
	bands := []struct {
		name   string
		y0, y1 int
	}{{"Emoji/GIFs tabs", 0, 50}, {"category tabs", 50, 92}, {"search field", 92, 150}, {"list", 150, 458}, {"footer", 458, 518}}
	masks := []image.Rectangle{ // icons from Slack's icon font, absent from the page
		image.Rect(12, 62, 373, 100), // category icons
		image.Rect(26, 108, 56, 140), // search glyph
	}
	masked := func(x, y int) bool {
		p := image.Pt(x/s, y/s)
		for _, m := range masks {
			if p.In(m) {
				return true
			}
		}
		return false
	}
	abs := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	var report strings.Builder
	for _, bd := range bands {
		n, nd, sum := 0, 0, 0
		for y := (12 + bd.y0) * s; y < (12+bd.y1)*s && y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				a, c := slack.RGBAAt(x, y), ci.RGBAAt(x, y)
				d := max(abs(a.R, c.R), abs(a.G, c.G), abs(a.B, c.B))
				if masked(x, y) {
					diff.SetRGBA(x, y, color.RGBA{R: 40, G: 40, B: 40, A: 255})
					continue
				}
				n++
				sum += d
				if d > 24 {
					nd++
					diff.SetRGBA(x, y, color.RGBA{R: 255, A: 255})
				} else {
					diff.SetRGBA(x, y, color.RGBA{R: c.R / 2, G: c.G / 2, B: c.B / 2, A: 255})
				}
			}
		}
		if n > 0 {
			fmt.Fprintf(&report, "%-16s %5.1f%% of pixels differ (>24), mean %4.1f\n", bd.name, 100*float64(nd)/float64(n), float64(sum)/float64(n))
		}
	}
	draw.Draw(side, b.Add(image.Pt(2*b.Dx(), 0)), diff, b.Min, draw.Src)
	epSaveShot(t, dir, "slack-vs-clack-light", side)
	epSaveShot(t, dir, "slack-vs-clack-light-diff", diff)
	_ = os.WriteFile(filepath.Join(dir, "slack-vs-clack-light.txt"), []byte(report.String()), 0o644)
	t.Logf("Slack (left) vs Clack (middle), light, 2x:\n%s", report.String())
}

// TestEmojiTabRow draws the picker's "Emoji | GIFs" row in light and dark,
// on either tab, at 1x and 2x. The active tab's icon is Slack's coloured
// one inked #1d1c1d in both modes: Karim's dark-mode picker showed a blank
// yellow disc because the face was drawn in the (light) label colour. The
// row is saved to ICON_SHOTS_DIR when set.
func TestEmojiTabRow(t *testing.T) {
	face := rgb(0x1d1c1d)
	for _, dark := range []bool{false, true} {
		for _, gif := range []bool{false, true} {
			for _, scale := range []int{1, 2} {
				mode, tab := "light", "emoji"
				if dark {
					mode = "dark"
				}
				if gif {
					tab = "gifs"
				}
				name := fmt.Sprintf("emoji-tabs-%s-%s-%dx", mode, tab, scale)
				t.Run(name, func(t *testing.T) {
					th := theme.Bare(dark)
					th.Shaper = theme.NewShaper()
					p := &EmojiPicker{}
					p.gifMode = gif
					img := epTabRowShot(t, th, p, scale)
					k := scale * scale
					// the tabs' halves; icons sit in each half's left part
					w := img.Bounds().Dx()
					emoji, gifs := image.Rect(0, 0, w/2, img.Bounds().Dy()), image.Rect(w/2, 0, w, img.Bounds().Dy())
					act, inact := emoji, gifs
					disc := rgb(0xf2c744)
					if gif {
						act, inact, disc = gifs, emoji, rgb(0x9ed6fa)
					}
					if n := pixeltest.Count(img, act, disc, 24); n < 60*k {
						t.Errorf("active tab: %d coloured icon pixels, want ≥ %d", n, 60*k)
					}
					if n := pixeltest.Count(img, act, face, 40); n < 20*k {
						t.Errorf("active tab: %d #1d1c1d face pixels, want ≥ %d (a blank disc)", n, 20*k)
					}
					if n := pixeltest.Count(img, inact, disc, 24); n > 2*k {
						t.Errorf("inactive tab: %d coloured icon pixels, want none", n)
					}
					if n := pixeltest.Count(img, act, colorsOf(th).Aubergine, 24); n < (w/2-4)*2*k/scale {
						t.Errorf("active tab: %d underline pixels", n)
					}
					epSaveShot(t, os.Getenv("ICON_SHOTS_DIR"), name, img)
				})
			}
		}
	}
}

// epTabRowShot renders the picker's tab row (layoutTop, epW×epTopH dp)
// over the card background through the GPU renderer.
func epTabRowShot(t *testing.T, th *theme.Theme, p *EmojiPicker, scale int) *image.RGBA {
	t.Helper()
	cl := colorsOf(th)
	w, h := epW*scale, epTopH*scale
	var ops op.Ops
	paint.FillShape(&ops, cl.Bg, clip.Rect{Max: image.Pt(w, h)}.Op())
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: float32(scale), PxPerSp: float32(scale)}, Constraints: layout.Exact(image.Pt(w, h))}
	p.layoutTop(gtx, th, cl, w)
	return pixeltest.Render(t, w, h, &ops)
}

func epSaveShot(t *testing.T, dir, name string, img image.Image) {
	t.Helper()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// Synthetic emoji data only.
const epTestStd = `{"emoji":[
 {"n":["grinning"],"i":"1f600","c":0},
 {"n":["+1","thumbsup"],"i":"1f44d","c":1,"s":{"1F3FB":"1f44d-1f3fb","1F3FC":"1f44d-1f3fc","1F3FD":"1f44d-1f3fd","1F3FE":"1f44d-1f3fe","1F3FF":"1f44d-1f3ff"}},
 {"n":["dog"],"i":"1f436","c":2},
 {"n":["tada"],"i":"1f389","c":5},
 {"n":["checkered_flag"],"i":"1f3c1","c":8}
]}`

func epTestCustom() map[string]string {
	return map[string]string{
		"party":          "https://e.test/party.png",
		"partybox":       "https://e.test/partybox.png",
		"partygfm":       "https://e.test/partygfm.png",
		"partying":       "https://e.test/partying.png",
		"partyowl":       "https://e.test/partyowl.png",
		"party-hen":      "https://e.test/party-hen.png",
		"birthday_party": "https://e.test/birthday_party.png",
		"thirdparty":     "https://e.test/thirdparty.png",
		"dog":            "https://e.test/dog.png", // can't shadow the standard dog
		"fiesta":         "alias:party",
		"party2":         "alias:fiesta",
		"thumbs":         "alias:+1",
		"broken":         "alias:nope",
		"selfloop":       "alias:selfloop",
	}
}

func epTestIndex(t testing.TB) *emojiIndex {
	t.Helper()
	std := epParseStd([]byte(epTestStd), emoji.CategoriesFor(false))
	if len(std.names) != 5 {
		t.Fatalf("parsed %d standard emoji, want 5", len(std.names))
	}
	return epBuild(std, "apple", epTestCustom())
}

func epNames(x *emojiIndex, ids []int32) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = x.names[id]
	}
	return out
}

func testEmojiIndexGroups(t *testing.T) {
	x := epTestIndex(t)
	want := map[int]string{
		epGroupSmileys:    "grinning,+1",
		epGroupAnimals:    "dog",
		epGroupActivities: "tada",
		epGroupFlags:      "checkered_flag",
		epGroupCustom:     "birthday_party,party,party-hen,partybox,partygfm,partying,partyowl,thirdparty",
	}
	for g := 1; g < epNumGroups; g++ {
		got := strings.Join(epNames(x, x.group[g]), ",")
		if got != want[g] {
			t.Errorf("group %s = %q, want %q", epGroupNames[g], got, want[g])
		}
	}
	if x.nStd != 5 || len(x.names) != 13 {
		t.Errorf("nStd %d, total %d", x.nStd, len(x.names))
	}
}

func testEmojiIndexAliases(t *testing.T) {
	x := epTestIndex(t)
	party, ok := x.lookup("party")
	if !ok || !x.custom(party) {
		t.Fatal("party missing")
	}
	for _, a := range []string{"fiesta", "party2", ":party:"} {
		if id, ok := x.lookup(a); !ok || id != party {
			t.Errorf("%s -> %d %v, want party", a, id, ok)
		}
	}
	plus, _ := x.lookup("+1")
	if id, ok := x.lookup("thumbs"); !ok || id != plus {
		t.Errorf("thumbs should alias the standard +1")
	}
	if id, ok := x.lookup("thumbsup::skin-tone-2"); !ok || id != plus {
		t.Errorf("skin tone suffix not stripped")
	}
	for _, n := range []string{"broken", "selfloop"} {
		if _, ok := x.lookup(n); ok {
			t.Errorf("%s should be dropped", n)
		}
	}
	if dog, _ := x.lookup("dog"); x.custom(dog) {
		t.Errorf("custom dog shadowed the standard one")
	}
	if got := strings.Join(x.allNames(party), " "); got != "party fiesta party2" {
		t.Errorf("party names = %q", got)
	}
	if got := strings.Join(x.allNames(plus), " "); got != "+1 thumbsup thumbs" {
		t.Errorf("+1 names = %q", got)
	}
}

func testEmojiURLs(t *testing.T) {
	x := epTestIndex(t)
	plus, _ := x.lookup("+1")
	if got, want := x.url(plus, 1), emoji.CDN+"apple-medium/1f44d.png"; got != want {
		t.Errorf("url = %q, want %q", got, want)
	}
	if got, want := x.url(plus, 3), emoji.CDN+"apple-medium/1f44d-1f3fc.png"; got != want {
		t.Errorf("tone 3 url = %q, want %q", got, want)
	}
	dog, _ := x.lookup("dog")
	if x.hasSkins(dog) || x.url(dog, 4) != x.url(dog, 1) {
		t.Errorf("dog has no skin tones")
	}
	party, _ := x.lookup("party")
	if x.url(party, 5) != "https://e.test/party.png" {
		t.Errorf("custom url = %q", x.url(party, 5))
	}
	g := epBuild(epParseStd([]byte(epTestStd), emoji.CategoriesFor(false)), "google", nil)
	if id, _ := g.lookup("tada"); g.url(id, 1) != emoji.CDN+"google-medium/1f389.png" {
		t.Errorf("google url = %q", g.url(id, 1))
	}
}

func testEmojiRank(t *testing.T) {
	cases := []struct {
		name string
		want int
	}{
		{"party", 0}, {"partyx", 1}, {"birthday_party", 2}, {"a-party", 2}, {"a+party", 2},
		{"bparty_party", 2}, {"thirdparty", 3}, {"part", -1}, {"x", -1},
	}
	for _, c := range cases {
		if got := epRank(c.name, "party"); got != c.want {
			t.Errorf("epRank(%q) = %d, want %d", c.name, got, c.want)
		}
	}
}

func testEmojiSearchRanking(t *testing.T) {
	x := epTestIndex(t)
	var s epSearcher
	s.setFrecency(nil) // no frecency: tier, then length, then name
	want := "party,partybox,partygfm,partying,partyowl,party-hen,birthday_party,thirdparty"
	for _, q := range []string{"party", "PARTY", ":party:", "  Party "} {
		ids, _ := s.search(x, q, 0)
		if got := strings.Join(epNames(x, ids), ","); got != want {
			t.Errorf("search %q = %s\nwant %s", q, got, want)
		}
	}
	ids, _ := s.search(x, "party", 3)
	if got := strings.Join(epNames(x, ids), ","); got != "party,partybox,partygfm" {
		t.Errorf("limit 3 = %s", got)
	}
	// an alias match returns the emoji once, reporting the matched name
	ids, rows := s.search(x, "thumbs", 0)
	if len(ids) != 1 || x.names[ids[0]] != "+1" || x.sName[rows[0]] != "thumbs" {
		t.Errorf("thumbs = %v %v", epNames(x, ids), rows)
	}
	ids, _ = s.search(x, "fiesta", 0)
	if got := strings.Join(epNames(x, ids), ","); got != "party" {
		t.Errorf("fiesta = %s", got)
	}
	if ids, _ := s.search(x, "", 0); len(ids) != 0 {
		t.Errorf("empty query matched %d", len(ids))
	}
	if ids, _ := s.search(x, "zzz", 0); len(ids) != 0 {
		t.Errorf("zzz matched %d", len(ids))
	}
}

func testEmojiSearchFrecencyBoost(t *testing.T) {
	x := epTestIndex(t)
	var s epSearcher
	s.setFrecency(map[string]float64{
		"partyowl":   100,
		"partying":   400,
		"thirdparty": 50,
		"party-hen":  10,
		"dog":        999, // doesn't match: no effect
	})
	// boosted first within each tier (by score), tiers stay ordered
	want := "party,partying,partyowl,party-hen,partybox,partygfm,birthday_party,thirdparty"
	ids, _ := s.search(x, "party", 0)
	if got := strings.Join(epNames(x, ids), ","); got != want {
		t.Errorf("boosted = %s\nwant %s", got, want)
	}
	ids, _ = s.search(x, "party", 2)
	if got := strings.Join(epNames(x, ids), ","); got != "party,partying" {
		t.Errorf("boosted limit 2 = %s", got)
	}
	// a use recorded under an alias boosts its emoji; scores add up
	s.setFrecency(map[string]float64{"thumbs": 40, "thumbsup": 40, "tada": 70})
	ids, rows := s.search(x, "t", 0)
	names := epNames(x, ids)
	if len(names) < 2 || names[0] != "+1" || names[1] != "tada" {
		t.Errorf("t = %v", names)
	}
	if len(rows) > 0 && x.sName[rows[0]] != "thumbs" {
		t.Errorf("+1 matched as %q, want the shorter alias thumbs", x.sName[rows[0]])
	}
	// no scores: back to length then name
	s.setFrecency(nil)
	ids, _ = s.search(x, "party", 3)
	if got := strings.Join(epNames(x, ids), ","); got != "party,partybox,partygfm" {
		t.Errorf("unboosted = %s", got)
	}
}

// Slack's EmojiList rows: per group a 1px empty-header-row and a 27px
// group row, 33px emoji rows, the last one 43 (getRowHeight); si is the
// screen row index the cells' data-color-index derives from.
func testEmojiLayoutRows(t *testing.T) {
	lists := make(epLists, epNumGroups+1)
	lists[epGroupFrequent] = []int32{1, 2, 3}
	lists[epGroupSmileys] = []int32{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	rows, at, total := epLayoutRows(nil, lists, false, 27, 1, 33, 10)
	type r struct {
		y, start, si int32
		list, n      uint8
	}
	want := []r{{0, 0, 1, 0, 0}, {28, 0, 2, 0, 3}, {61, 0, 4, 1, 0}, {89, 0, 5, 1, 9}, {122, 9, 6, 1, 1}}
	if len(rows) != len(want) {
		t.Fatalf("rows = %+v", rows)
	}
	for i, w := range want {
		g := rows[i]
		if (r{g.y, g.start, g.si, g.list, g.n}) != w {
			t.Errorf("row %d = %+v, want %+v", i, g, w)
		}
	}
	if total != 165 || at[epGroupFrequent] != 0 || at[epGroupSmileys] != 2 || at[epGroupCustom] != -1 {
		t.Errorf("total %d at %v", total, at)
	}
	// the live picker's tints: Frequently Used's first cell 0 (green),
	// Smileys' first (grinning) 3 (#eea6fc)
	if epCellTint(int(rows[1].si)*epCols) != epTints[0] || epCellTint(int(rows[3].si)*epCols) != epTints[3] {
		t.Error("data-color-index")
	}
	lists[epGroupSearch] = make([]int32, 20)
	rows, at, total = epLayoutRows(rows, lists, true, 27, 1, 33, 10)
	if len(rows) != 4 || rows[3].n != 2 || at[epGroupSearch] != 0 || at[epGroupFrequent] != -1 || total != 28+3*33+10 {
		t.Errorf("search rows = %+v total %d", rows, total)
	}
}

func testEmojiParseTone(t *testing.T) {
	for in, want := range map[string]int{"": 1, "1": 1, "3": 3, "skin-tone-4": 4, "9": 1} {
		if got := epParseTone(in); got != want {
			t.Errorf("epParseTone(%q) = %d, want %d", in, got, want)
		}
	}
}

var epBigWords = []string{"party", "blob", "cat", "parrot", "hackclub", "dino", "orpheus", "yay", "sad", "fast"}

// epBigName is synthetic custom emoji i (every 5th is an alias of i+1).
func epBigName(i int) string {
	w := epBigWords
	return w[i%len(w)] + "_" + w[(i/7)%len(w)] + strconv.Itoa(i)
}

func epBigCustom(n int) map[string]string {
	m := make(map[string]string, n)
	w := epBigWords
	for i := 0; i < n; i++ {
		name := epBigName(i)
		if i%5 == 0 {
			m[name] = "alias:" + w[i%len(w)] + "_" + w[(i/7)%len(w)] + strconv.Itoa(i+1)
			continue
		}
		m[name] = "https://e.test/" + name + ".png"
	}
	return m
}

func testEmojiBigIndex(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	x := epBuild(epParseStd([]byte(epTestStd), emoji.CategoriesFor(false)), "apple", epBigCustom(65000))
	var s epSearcher
	s.setFrecency(map[string]float64{epBigName(21): 80, epBigName(11): 40}) // blob_parrot21, blob_blob11
	ids, _ := s.search(x, "party", 0)
	if len(ids) == 0 {
		t.Fatal("no results")
	}
	seen := map[int32]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Fatalf("duplicate result %s", x.names[id])
		}
		seen[id] = true
	}
	// (search reuses its result slices: ids is stale from here on)
	blob, _ := s.search(x, "blob", 0)
	if len(blob) < 3 || x.names[blob[0]] != "blob_parrot21" || x.names[blob[1]] != "blob_blob11" {
		t.Errorf("boosted first = %v", epNames(x, blob[:minInt(3, len(blob))]))
	}
	lists := make(epLists, epNumGroups+1)
	lists[epGroupCustom] = x.group[epGroupCustom]
	rows, _, _ := epLayoutRows(nil, lists, false, 27, 1, 33, 10)
	if want := 1 + (len(x.group[epGroupCustom])+8)/9; len(rows) != want {
		t.Errorf("rows = %d, want %d", len(rows), want)
	}
}

func BenchmarkEmojiSearch(b *testing.B) {
	x := epBuild(epParseStd([]byte(epTestStd), emoji.CategoriesFor(false)), "apple", epBigCustom(70000))
	var s epSearcher
	scores := map[string]float64{}
	for i := 1; i < 4000; i += 10 {
		scores[epBigName(i)] = float64(i) // blob_* prefix hits
	}
	s.setFrecency(scores)
	qs := []string{"p", "pa", "par", "part", "party", "party_b"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.search(x, qs[i%len(qs)], 0)
	}
}

// getChoices: eG's order with no tone set, else the other five and the
// active one last.
func testEmojiToneChoices(t *testing.T) {
	if got := epToneChoices(0); got != [6]int{1, 2, 3, 4, 5, 6} {
		t.Errorf("unset: %v", got)
	}
	if got := epToneChoices(3); got != [6]int{1, 2, 4, 5, 6, 3} {
		t.Errorf("tone 3: %v", got)
	}
	if got := epToneChoices(1); got != [6]int{2, 3, 4, 5, 6, 1} {
		t.Errorf("tone 1: %v", got)
	}
}

// epToneFrames drives a picker through an input router.
type epToneFrames struct {
	p   *EmojiPicker
	r   input.Router
	ops op.Ops
}

func (f *epToneFrames) frame() {
	f.ops.Reset()
	gtx := layout.Context{Ops: &f.ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(1440, 900)), Source: f.r.Source(), Now: time.Now()}
	f.p.Layout(gtx)
	f.r.Frame(&f.ops)
}

func (f *epToneFrames) press(n key.Name) {
	f.r.Queue(key.Event{Name: n, State: key.Press}, key.Event{Name: n, State: key.Release})
	f.frame()
	f.frame()
}

// The skin tone popover in both groups of emoji_skin_tone_picker_improvement:
// it opens on the toggle with the active tone focused, the arrows wrap
// through getChoices, Enter picks (the focused tone without the
// experiment, the selected one with it), Escape closes only the popover.
func testEmojiTonePopover(t *testing.T) {
	h, _ := pfEnv(t)
	if err := h.a.SetPref(t.Context(), "preferred_skin_tone", "3"); err != nil {
		t.Fatal(err)
	}
	for _, group := range []string{"", "on"} {
		t.Run("group="+group, func(t *testing.T) {
			h.a.SetExperimentGroup("emoji_skin_tone_picker_improvement", group)
			p := NewEmojiPicker(h, func(string) {})
			if p.toneImproved() != (group == "on") {
				t.Fatalf("improved %v", p.toneImproved())
			}
			f := &epToneFrames{p: p}
			f.frame()
			f.frame()
			if epActiveTone(h) != 3 {
				t.Fatalf("active tone %d", epActiveTone(h))
			}
			p.toneBtn.Click()
			f.frame()
			f.frame()
			u := &p.toneUI
			if !u.open || u.focused != 3 || u.sel != 3 || u.hovered != 3 {
				t.Fatalf("opened: %+v", *u)
			}
			// Escape closes the popover, not the picker
			f.press(key.NameEscape)
			if u.open || p.Dismissed() {
				t.Fatalf("Escape: open %v picker dismissed %v", u.open, p.Dismissed())
			}
			p.toneBtn.Click()
			f.frame()
			f.frame()
			// choices [1 2 4 5 6 3]: Right from 3 wraps to 1, Left back to 3
			// and on to 6
			f.press(key.NameRightArrow)
			if u.focused != 1 || u.sel != 1 || !u.kbd {
				t.Fatalf("Right: %+v", *u)
			}
			f.press(key.NameLeftArrow)
			f.press(key.NameLeftArrow)
			if u.sel != 6 {
				t.Fatalf("Left twice: %+v", *u)
			}
			f.press(key.NameTab)
			if !u.open {
				t.Fatal("Tab left the popover")
			}
			f.press(key.NameReturn)
			if u.open || p.tone != 6 || epActiveTone(h) != 6 {
				t.Fatalf("Enter: open %v tone %d active %d", u.open, p.tone, epActiveTone(h))
			}
			pfUntil(t, "preferred_skin_tone 6", func() bool { return h.a.Prefs().SkinTone == "6" })
			pfUntil(t, "the write to land", func() bool {
				epToneMu.Lock()
				defer epToneMu.Unlock()
				return epToneSet == 0
			})
			if err := h.a.SetPref(t.Context(), "preferred_skin_tone", "3"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The composer's ":" autocomplete (SearchEmoji) inserts and shows the skin
// tone in use, like Slack's: toneable emoji come back as
// "name::skin-tone-N" with that tone's image, others unchanged.
func TestSearchEmojiSkinTone(t *testing.T) {
	epToneMu.Lock()
	was := epToneSet
	epToneSet = 3
	epToneMu.Unlock()
	defer func() {
		epToneMu.Lock()
		epToneSet = was
		epToneMu.Unlock()
	}()
	epSharedMu.Lock()
	epShared.setFrecency(nil)
	epSharedMu.Unlock()

	ms := SearchEmoji(nil, "wave", 5)
	if len(ms) == 0 || ms[0].Name != "wave" {
		t.Fatalf("wave: %+v", ms)
	}
	if ms[0].Toned != "wave::skin-tone-3" || !strings.HasSuffix(ms[0].URL, "/1f44b-1f3fc.png") {
		t.Errorf("wave at tone 3: %+v", ms[0])
	}
	ms = SearchEmoji(nil, "rocket", 1)
	if len(ms) != 1 || ms[0].Toned != "rocket" || !strings.HasSuffix(ms[0].URL, "/1f680.png") {
		t.Errorf("rocket has no tones: %+v", ms)
	}
}

// Slack's emoji_v17 experiment in the picker and the ":" list. Off (Karim's
// account, 2026-11-14) the eight Unicode 17 emoji are nowhere: not in the
// grid, the picker's search or the ":" list, and the picker's groups are
// Slack's 16.0 category table (7Kvt) as it lists them. Forced on through
// core, as the Experiments plugins do, they are back, the groups are the
// 17.0 table (6tVA) and the images come from the CDN's 17.0 set. The ":"
// rows are Slack's own, the emoji-rank harness (internal/acrank/testdata/
// parity/emoji-rank.json: "tu cold fallback model", "orc" and their
// emoji_v17 on twins).
func testEmojiV17PickerAndList(t *testing.T) {
	a := core.New(slack.New(slack.Creds{}), store.New(""))
	t.Cleanup(func() { emoji.SetV17(false) })
	h := &tzHost{a: a, th: theme.New(false)}
	o := acrank.Options{Source: acrank.SourceTexty, Limit: 25, Weights: acrank.FallbackWeights, Now: time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC),
		Passthrough: true, DemotePassthrough: true, EmojiExactBoost: true, ExactNameGroup: "treatment_5"}
	unicode17 := []string{"ballet_dancer", "distorted_face", "fight_cloud", "hairy_creature", "landslide", "orca", "treasure_chest", "trombone"}
	// the picker's group sizes: Slack's tables less "Skin Tones"
	sizes := map[bool][]int{false: {503, 159, 131, 218, 85, 264, 224, 270}, true: {507, 160, 131, 219, 85, 266, 224, 270}}
	run := func(on bool, tu25 string, orc []string, objects ...string) {
		t.Helper()
		x, full := epIndexFor(h)
		if !full || x.key.v17 != on || !x.current() {
			t.Fatalf("v17 %v: index of set v17=%v, complete %v", on, x.key.v17, full)
		}
		for g := epGroupSmileys; g <= epGroupFlags; g++ {
			if want := sizes[on][g-epGroupSmileys]; len(x.group[g]) != want {
				t.Errorf("v17 %v: %s has %d emoji, Slack's table %d", on, epGroupNames[g], len(x.group[g]), want)
			}
		}
		for _, n := range unicode17 {
			_, listed := x.lookup(n)
			found := slices.ContainsFunc(SearchEmoji(h, n, 0), func(m EmojiMatch) bool { return m.Name == n })
			if listed != on || found != on {
				t.Errorf("v17 %v: %s in the index %v, in the picker's search %v", on, n, listed, found)
			}
		}
		// shrug is in no category: searchable, never in the grid
		if id, ok := x.lookup("shrug"); !ok || slices.Contains(x.group[epGroupSmileys], id) {
			t.Errorf("v17 %v: shrug in the index %v, in the Smileys & People grid", on, ok)
		}
		names := func(ids []int32) string { return strings.Join(epNames(x, ids), " ") }
		for _, want := range objects {
			if !strings.Contains(names(x.group[epGroupObjects]), want) {
				t.Errorf("v17 %v: Objects lacks the run %q", on, want)
			}
		}
		dancers, _ := x.lookup("dancers")
		if x.hasSkins(dancers) != on {
			t.Errorf("v17 %v: dancers have tones: %v", on, x.hasSkins(dancers))
		}
		base := emoji.CDN
		if on {
			base = emoji.CDN17
		}
		if plus, _ := x.lookup("+1"); x.url(plus, 3) != base+"google-medium/1f44d-1f3fc.png" && x.url(plus, 3) != base+"apple-medium/1f44d-1f3fc.png" {
			t.Errorf("v17 %v: +1 at tone 3 is %s", on, x.url(plus, 3))
		}
		ms := epMatchNames(AutocompleteEmoji(h, "tu", o))
		if len(ms) != 25 || ms[24] != tu25 {
			t.Errorf("v17 %v: :tu row 25 = %v, Slack %s", on, ms[min(24, len(ms)-1):], tu25)
		}
		ro := o
		ro.Weights = epRemoteModel(t)
		if got := epMatchNames(AutocompleteEmoji(h, "orc", ro)); strings.Join(got, " ") != strings.Join(orc, " ") {
			t.Errorf("v17 %v: :orc\n got  %v\n want %v", on, got, orc)
		}
	}
	orcOff := []string{"racing_motorcycle", "flute", "harp", "auto_rickshaw"}
	run(false, "person_in_tuxedo", orcOff,
		"saxophone accordion guitar musical_keyboard trumpet violin", "label moneybag coin yen")
	a.SetExperimentGroup(core.ExpEmojiV17, "on")
	run(true, "hairy_creature", append([]string{"orca"}, orcOff...),
		"saxophone trumpet trombone accordion guitar musical_keyboard violin", "label coin moneybag treasure_chest yen")
	a.ClearExperimentGroup(core.ExpEmojiV17)
	run(false, "person_in_tuxedo", orcOff, "musical_keyboard trumpet violin")
}

// An open picker takes the other set's index when the set changes.
func testEmojiPickerFollowsEmojiSet(t *testing.T) {
	a := core.New(slack.New(slack.Creds{}), store.New(""))
	t.Cleanup(func() { emoji.SetV17(false) })
	p := NewEmojiPicker(&tzHost{a: a, th: theme.New(false)}, nil)
	p.refreshIndex()
	if p.idx == nil || p.idx.key.v17 {
		t.Fatal("the picker opened on the 17.0 set")
	}
	a.SetExperimentGroup(core.ExpEmojiV17, "on")
	p.refreshIndex()
	if !p.idx.key.v17 {
		t.Fatal("the open picker kept the 16.0 set")
	}
	orca, ok := p.idx.lookup("orca")
	if !ok || !slices.Contains(p.lists[epGroupAnimals], orca) {
		t.Error("the open picker's Animals & Nature lacks orca")
	}
}
