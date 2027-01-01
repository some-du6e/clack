package kit

import (
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

func TestKitWidgets(t *testing.T) {
	t.Run("PickIcon", testPickIcon)
	t.Run("MessageOf", testMessageOf)
	t.Run("DecodeBlocks", testDecodeBlocks)
	t.Run("BtnMetrics", testBtnMetrics)
	t.Run("BtnColors", testBtnColors)
	t.Run("ToggleEvent", testToggleEvent)
	t.Run("ToggleChild", testToggleChild)
	t.Run("MatchOption", testMatchOption)
	t.Run("OptionLabel", testOptionLabel)
	t.Run("ParseTyped", testParseTyped)
	t.Run("HM", testHM)
	t.Run("Slots", testSlots)
	t.Run("DateFormat", testDateFormat)
	t.Run("MonthGrid", testMonthGrid)
	t.Run("Rules", testRules)
	t.Run("RangeStep", testRangeStep)
}

// What a rule adds to a plugin's Button that Slack's c-button look has
// none of, drawn as Chrome draws it on Slack's <button>: a box-shadow
// outside the border box, a background-image over the button's
// background, an inset shadow inside its padding box, a border of the
// rule's widths on a kind with none (primary). kit's Button draws its own
// box (HostElement.OwnBox), so the engine leaves these to it, and it drew
// none of them: a Slick theme's `.c-button{border:4px outset …;
// box-shadow:4px 4px 0 …}` or material's primary box-shadow left the
// button bare, and a 3px border neither showed nor widened the button.
// Synthetic rules and colours.
const buttonLayerCSS = `
.btntest-row { display: flex; flex-wrap: wrap; gap: 16px; padding: 12px; align-items: flex-start; }
.btntest-wide { border: 3px solid rgb(0, 160, 0); }
.btntest-shadow { box-shadow: 0 0 0 3px rgb(0, 0, 255); }
.btntest-image { background-image: linear-gradient(rgb(255, 0, 0), rgb(255, 0, 0)); }
.btntest-inset { box-shadow: inset 0 0 0 3px rgb(255, 0, 255); }
`

const buttonLayerJS = `{"t":"div","k":1,"p":{"class":"btntest-row"},"c":[` +
	`{"t":"@","n":"Button","k":2,"p":{"type":"primary","size":"small","className":"btntest-wide"},"c":[{"t":"#","v":"Wide"}]},` +
	`{"t":"@","n":"Button","k":3,"p":{"type":"primary","size":"small","className":"btntest-shadow"},"c":[{"t":"#","v":"Outer"}]},` +
	`{"t":"@","n":"Button","k":4,"p":{"type":"outline","size":"small","className":"btntest-image"},"c":[{"t":"#","v":"Image"}]},` +
	`{"t":"@","n":"Button","k":5,"p":{"type":"outline","size":"small","className":"btntest-inset"},"c":[{"t":"#","v":"Inset"}]}]}`

func TestButtonCSSBoxLayers(t *testing.T) {
	slackc.SetStyle("plugin:btntest", buttonLayerCSS)
	t.Cleanup(func() { slackc.RemoveStyle("plugin:btntest") })
	e := newOwlEnvTree(t, false, buttonLayerJS)
	// the border box: Slack's 28px, the rule's 3px border on each side of
	// the primary button's 12px padding; the others keep Slack's widths
	for _, c := range []struct {
		k      int64
		label  string
		border float32
	}{{2, "Wide", 3}, {3, "Outer", 0}, {4, "Image", 1}, {5, "Inset", 1}} {
		r := e.rect(c.k)
		want := 2*c.border + 12 + e.labelW(c.label) + 12
		if math.Abs(float64(r[2]-want)) > 1.5 || !owlNear(r[3], 28) {
			t.Errorf("%s: %vx%v, want %.1fx28 (%vpx borders, 12px sides)", c.label, r[2], r[3], want, c.border)
		}
	}

	img := pixeltest.Render(t, owlW, owlH, &e.ops)
	cl := colorsOf(e.th)
	at := func(k int64, dx, dy int) (image.Point, image.Rectangle) {
		r := e.rect(k)
		b := image.Rect(int(r[0]+.5), int(r[1]+.5), int(r[0]+r[2]+.5), int(r[1]+r[3]+.5))
		return image.Pt(b.Min.X+dx, b.Min.Y+dy), b
	}
	check := func(what string, p image.Point, want color.NRGBA) {
		t.Helper()
		if c := img.RGBAAt(p.X, p.Y); !rgbNear(c, want, 8) {
			t.Errorf("%s at %v: %v, want %v", what, p, c, want)
		}
	}
	green, blue, red, magenta := color.NRGBA{0, 160, 0, 255}, color.NRGBA{0, 0, 255, 255}, color.NRGBA{255, 0, 0, 255}, color.NRGBA{255, 0, 255, 255}
	// the wide border, its edges' middles, and the green fill inside it
	p, b := at(2, 1, 14)
	check("wide border, left", p, green)
	check("wide border, right", image.Pt(b.Max.X-2, p.Y), green)
	check("wide border, top", image.Pt(b.Min.X+b.Dx()/2, b.Min.Y+1), green)
	check("inside the wide border", image.Pt(b.Min.X+5, p.Y), cl.Primary)
	// the outer shadow: a 3px ring round the button, the button over it
	p, b = at(3, -2, 14)
	check("outer shadow, left", p, blue)
	check("outer shadow, right", image.Pt(b.Max.X+1, p.Y), blue)
	check("outer shadow, below", image.Pt(b.Min.X+b.Dx()/2, b.Max.Y+1), blue)
	check("over the outer shadow", image.Pt(b.Min.X+3, p.Y), cl.Primary)
	// the image over the outline button's background, inside its border
	p, b = at(4, 4, 4)
	check("background image", p, red)
	check("background image, right", image.Pt(b.Max.X-4, b.Max.Y-4), red)
	if c := img.RGBAAt(b.Min.X, b.Min.Y+14); rgbNear(c, red, 40) {
		t.Errorf("outline border at %v is the image's red %v: the image is the padding box's (background-clip)", image.Pt(b.Min.X, b.Min.Y+14), c)
	}
	// the inset shadow: 3px inside the 1px border, the background inside it
	p, b = at(5, 2, 14)
	check("inset shadow, left", p, magenta)
	check("inset shadow, top", image.Pt(b.Min.X+b.Dx()/2, b.Min.Y+2), magenta)
	check("inside the inset shadow", image.Pt(b.Min.X+6, p.Y), cl.BtnBg)
	if n := pixeltest.Count(img, image.Rect(b.Max.X+2, b.Min.Y, b.Max.X+12, b.Max.Y), magenta, 8); n > 0 {
		t.Errorf("%d inset-shadow px outside the button", n)
	}
}

// A plugin's own <button class="c-button c-button--…"> (an element it
// renders, not kit's Button): SlickMCP's toolbar buttons (c-button
// c-button--primary|outline c-button--small) and SelfCare's submit
// (c-button--primary c-button--medium) look like Slack's buttons, from
// Slack's c-button rules: 28 (36) px tall with 12 px sides and 56 (80) px
// at least, a 1px outline border, the primary green with white bold text,
// 4 (8) px corners. They had only the inline-flex row of the reduced
// .c-button rule and drew as bare text. kit's Button beside them is
// unchanged: it draws that look itself and takes none of those rules.
const pluginCButtonJS = `{"t":"div","k":1,"p":{"class":"btntest-row"},"c":[` +
	`{"t":"button","k":2,"p":{"class":"c-button c-button--outline c-button--small"},"c":[{"t":"#","v":"Connect"}]},` +
	`{"t":"button","k":3,"p":{"class":"c-button c-button--primary c-button--small"},"c":[{"t":"#","v":"Run"}]},` +
	`{"t":"button","k":4,"p":{"class":"c-button c-button--primary c-button--medium"},"c":[{"t":"#","v":"Submit"}]},` +
	`{"t":"@","n":"Button","k":5,"p":{"type":"outline","size":"small"},"c":[{"t":"#","v":"Connect"}]}]}`

func TestPluginCButtonElements(t *testing.T) {
	slackc.SetStyle("plugin:btntest", buttonLayerCSS)
	t.Cleanup(func() { slackc.RemoveStyle("plugin:btntest") })
	e := newOwlEnvTree(t, false, pluginCButtonJS)
	outline, primary, medium, kit := e.rect(2), e.rect(3), e.rect(4), e.rect(5)
	if w := 1 + 12 + e.labelW("Connect") + 12 + 1; math.Abs(float64(outline[2]-w)) > 1.5 || !owlNear(outline[3], 28) {
		t.Errorf("outline small: %vx%v, want %.1fx28", outline[2], outline[3], w)
	}
	// "Run" is narrower than min-width less the sides
	if !owlNear(primary[2], 56) || !owlNear(primary[3], 28) {
		t.Errorf("primary small: %vx%v, want 56x28 (min-width)", primary[2], primary[3])
	}
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(owlW, owlH)}}
	if w := float32(max(80, 12+e.th.Measure(gtx, unit.Sp(15), theme.Bold, "Submit")+12)); math.Abs(float64(medium[2]-w)) > 1.5 || !owlNear(medium[3], 36) {
		t.Errorf("primary medium: %vx%v, want %.1fx36", medium[2], medium[3], w)
	}
	// kit's Button is the same button as the element
	if !owlNear(kit[2], outline[2]) || !owlNear(kit[3], outline[3]) {
		t.Errorf("kit's outline Button %vx%v, the element %vx%v: want the same box", kit[2], kit[3], outline[2], outline[3])
	}

	img := pixeltest.Render(t, owlW, owlH, &e.ops)
	px := func(r [4]float32, dx, dy int) (image.Point, color.RGBA) {
		p := image.Pt(int(r[0]+.5)+dx, int(r[1]+.5)+dy)
		return p, img.RGBAAt(p.X, p.Y)
	}
	green := color.NRGBA{0x00, 0x7a, 0x5a, 0xff} // --dt_color-base-inv-hgl-2
	for _, c := range []struct {
		what string
		r    [4]float32
	}{{"primary small", primary}, {"primary medium", medium}} {
		if p, got := px(c.r, 4, int(c.r[3])/2); !rgbNear(got, green, 6) {
			t.Errorf("%s's fill at %v: %v, want Slack's green %v", c.what, p, got, green)
		}
		if p, got := px(c.r, 0, 0); rgbNear(got, green, 6) {
			t.Errorf("%s's corner %v is filled %v: want its radius", c.what, p, got)
		}
		if n := pixeltest.Ink(img, image.Rect(int(c.r[0]+10), int(c.r[1]+4), int(c.r[0]+c.r[2]-10), int(c.r[1]+c.r[3]-4)), color.NRGBA{255, 255, 255, 255}, green); n < 20 {
			t.Errorf("%s: %d px of white label ink", c.what, n)
		}
	}
	// the outline's border: darker than the page along its left edge, the
	// same as kit's Button's
	bg := e.th.C.Bg
	_, el := px(outline, 0, 14)
	_, kb := px(kit, 0, 14)
	if rgbNear(el, bg, 10) || !rgbNear(el, color.NRGBA{kb.R, kb.G, kb.B, 255}, 12) {
		t.Errorf("outline element's left border %v, kit's %v, page %v: want a border like kit's", el, kb, bg)
	}
}

func testPickIcon(t *testing.T) {
	icons := slackc.Props{"image_24": "a24", "image_48": "a48", "image_72": "a72", "image_192": "a192"}
	for _, c := range []struct {
		px   int
		want string
	}{{16, "a24"}, {24, "a24"}, {36, "a48"}, {72, "a72"}, {100, "a192"}, {600, "a192"}} {
		if got := pickIcon(icons, c.px); got != c.want {
			t.Errorf("pickIcon(%d) = %q, want %q", c.px, got, c.want)
		}
	}
	if got := pickIcon(nil, 36); got != "" {
		t.Errorf("nil icons: %q", got)
	}
	if got := pickIcon(slackc.Props{"image_original": "o"}, 36); got != "o" {
		t.Errorf("original fallback: %q", got)
	}
}

func TestAvatarRadius(t *testing.T) {
	for px, want := range map[int]int{8: 4, 20: 4, 36: 8, 72: 12, 200: 12} {
		if got := avatarRadius(px); got != want {
			t.Errorf("avatarRadius(%d) = %d, want %d", px, got, want)
		}
	}
}

func testMessageOf(t *testing.T) {
	msg := slackc.Props{
		"text":    "hi",
		"ts":      "1.2",
		"onClick": slackc.JSFunc{ID: 3},
		"blocks": []any{slackc.Props{"type": "section", "label": slackc.Element{},
			"text": slackc.Props{"type": "mrkdwn", "text": "*b*"}}},
	}
	m, key := messageOf(msg)
	if m.Text != "hi" || m.TS != "1.2" {
		t.Fatalf("message = %+v", m)
	}
	if key == "" || len(m.Blocks) == 0 {
		t.Fatalf("blocks not kept: %q", key)
	}
	if want := `"label"`; ctContains(string(m.Blocks), want) {
		t.Errorf("element prop leaked into blocks: %s", m.Blocks)
	}
	if ctContains(key, "onClick") {
		t.Errorf("function leaked: %s", key)
	}
	if _, k := messageOf(nil); k != "" {
		t.Errorf("nil msg key %q", k)
	}
}

func testDecodeBlocks(t *testing.T) {
	if got := decodeBlocks(nil); got == nil || len(got) != 0 {
		t.Errorf("empty: %#v", got)
	}
	got := decodeBlocks([]byte(`[{"type":"rich_text","elements":[]}]`))
	if len(got) != 1 {
		t.Fatalf("got %#v", got)
	}
	if m, ok := got[0].(map[string]any); !ok || m["type"] != "rich_text" {
		t.Errorf("block %#v", got[0])
	}
	if raw := blocksJSON([]any{slackc.Props{"type": "rich_text"}}); string(raw) != `[{"type":"rich_text"}]` {
		t.Errorf("blocksJSON = %s", raw)
	}
}

func ctContains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func testBtnMetrics(t *testing.T) {
	if h, fs, rad, _, _ := btnMetrics(0); h != 28 || fs != 13 || rad != 4 {
		t.Errorf("small: %v %v %v", h, fs, rad)
	}
	if h, _, _, _, _ := btnMetrics(1); h != 36 {
		t.Errorf("medium: %v", h)
	}
	if h, _, _, _, _ := btnMetrics(2); h != 44 {
		t.Errorf("large: %v", h)
	}
}

func testBtnColors(t *testing.T) {
	cl := &lightColors
	if bg, fg, b := btnColors(cl, "primary", false, false); bg != cl.Primary || fg != cl.PrimaryText || b.A != 0 {
		t.Error("primary")
	}
	if _, _, b := btnColors(cl, "outline", false, false); b != cl.BtnBorder {
		t.Error("outline border")
	}
	if bg, _, _ := btnColors(cl, "ghost", false, false); bg.A != 0 {
		t.Error("ghost is transparent")
	}
	if bg, _, _ := btnColors(cl, "ghost", false, true); bg != cl.GhostHover {
		t.Error("ghost hover")
	}
	if bg, fg, _ := btnColors(cl, "danger", true, true); bg != cl.Disabled || fg != cl.DisText {
		t.Error("disabled wins")
	}
}

func testToggleEvent(t *testing.T) {
	e := toggleEvent(slackc.Props{"checked": true, "id": "x"})
	tg := e["target"].(slackc.Props)
	if e["type"] != "change" || tg["checked"] != false || tg["value"] != "on" || tg["id"] != "x" {
		t.Fatalf("toggleEvent = %v", e)
	}
}

func testToggleChild(t *testing.T) {
	var got any
	cb := &slackc.Node{T: "@", N: "Checkbox", P: slackc.Props{"checked": false, "onChange": func(e any) { got = e }}}
	lbl := &slackc.Node{T: "@", N: "Label", C: []*slackc.Node{{T: "div", C: []*slackc.Node{cb}}}}
	if !toggleChild(lbl) {
		t.Fatal("checkbox not found")
	}
	e, _ := got.(slackc.Props)
	if e == nil || e["target"].(slackc.Props)["checked"] != true {
		t.Fatalf("onChange got %v", got)
	}
	got = nil
	cb.P["disabled"] = true
	if !toggleChild(lbl) || got != nil {
		t.Fatal("disabled checkbox must not change")
	}
	if toggleChild(&slackc.Node{T: "@", N: "Label"}) || toggleChild(nil) {
		t.Fatal("no checkbox")
	}
}

// A plugin's Block Kit-style button row, laid out and drawn as Slack does.
// OwlMode (Taut plugins/OwlMode.tsx, SaveButton) renders, under Owl's
// confirmation in its DM or modal:
//
//	div.p-actions_block[data-stringify-ignore] > div.p-actions_block_elements
//	  > div.p-actions_block__action > Button(type outline, size small,
//	    className "p-block_kit_button_element <its class> <its theme class>")
//	      > [SvgIcon(glasses, 16), "Save in Taut"]
//
// and styles the button as a flex row (align-items center, gap 6px) with
// an owl-coloured border and label, fainter once saved (disabled, with a
// Forget button after it). The tests use their own stylesheet with those
// declarations (Taut is GPLv3; its source isn't copied here).
//
// In Slack (client-boot-styles cf726c4f) .p-actions_block and
// .p-actions_block_elements are flex rows and .p-actions_block__action has
// margin 8px 8px 0 0, so each button is as wide as its content. Slack's
// Button (client-boot Clgr) is <button class="c-button c-button--outline
// c-button--small …">: .c-button{display:inline-flex;align-items:center},
// .c-button--small{height:28px;padding:0 12px 1px},
// .c-button--outline{border:1px solid}, then
// .p-block_kit_button_element{padding:0 8px 1px;display:block}. The
// button is 28 px tall and 1 + 8 + 16 + 6 + label + 8 + 1 px wide; the
// icon sits 9 px in, centred in the 25 px content box (28 less the
// borders and the 1 px bottom padding), and the label 6 px after it.
// α.113 stretched the button across the message and put the icon on a
// line of its own above the label: the row had no rules, the button's
// box ignored its CSS, and the children of a flex button were laid out
// as blocks.

// owlTestCSS is a plugin stylesheet with the declarations OwlMode gives
// its Save in Taut button.
const owlTestCSS = `
.owl-test--demo { --owl-test-rgb: 214, 48, 49; }
body.sk-client-theme--dark .owl-test--demo { --owl-test-rgb: 255, 107, 107; }
.owl-test__save { display: flex; align-items: center; gap: 6px; }
.owl-test__save.c-button--outline { border-color: rgba(var(--owl-test-rgb), 1); color: rgba(var(--owl-test-rgb), 1); }
.owl-test__save.c-button--disabled { border-color: rgba(var(--owl-test-rgb), 0.4); color: rgba(var(--owl-test-rgb), 0.7); }
`

// owl colours: the demo Owl's red in light and dark mode
var (
	owlLight = color.NRGBA{R: 214, G: 48, B: 49, A: 0xff}
	owlDark  = color.NRGBA{R: 255, G: 107, B: 107, A: 0xff}
)

// owlRowJS is the actions row as Clack's renderer delivers it: the save
// button (k 4, its icon k 5), and once saved a Forget button (k 7).
func owlRowJS(saved bool) string {
	label, forget := "Save in Taut", ""
	if saved {
		label = "Saved in Taut"
		forget = `,{"t":"div","k":6,"p":{"class":"p-actions_block__action"},"c":[` +
			`{"t":"@","n":"Button","k":7,"p":{"type":"outline","size":"small","className":"p-block_kit_button_element","onClick":{"$fn":42}},"c":[{"t":"#","v":"Forget"}]}]}`
	}
	return `{"t":"div","k":1,"p":{"class":"p-actions_block","data-stringify-ignore":"true"},"c":[` +
		`{"t":"div","k":2,"p":{"class":"p-actions_block_elements"},"c":[` +
		`{"t":"div","k":3,"p":{"class":"p-actions_block__action"},"c":[` +
		`{"t":"@","n":"Button","k":4,"p":{"type":"outline","size":"small","className":"p-block_kit_button_element owl-test__save owl-test--demo",` +
		`"disabled":` + strconv.FormatBool(saved) + `,"onClick":{"$fn":41}},"c":[` +
		`{"t":"@","n":"SvgIcon","k":5,"p":{"name":"glasses","size":16}},{"t":"#","v":"` + label + `"}]}]}` + forget + `]}]}`
}

// rectLog is a bridge that keeps the last rect JS was told for each node.
type rectLog struct {
	mu    sync.Mutex
	rects map[int64][4]float32
}

func (b *rectLog) Render(uint64, string, []byte)            {}
func (b *rectLog) RenderFn(uint64, int64, []byte)           {}
func (b *rectLog) Unmount(uint64)                           {}
func (b *rectLog) Dispatch(int64, []byte)                   {}
func (b *rectLog) SetViewport(w, h, dpr float32, dark bool) {}
func (b *rectLog) Call(int64, []byte, func([]byte, error))  {}
func (b *rectLog) SetRects(m map[int64][4]float32) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.rects == nil {
		b.rects = map[int64][4]float32{}
	}
	for k, r := range m {
		b.rects[k] = r
	}
}

func (b *rectLog) rect(k int64) ([4]float32, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r, ok := b.rects[k]
	return r, ok
}

// owlEnv lays the row out in a 480×120 window, as a window frame does,
// in light or dark mode with the test stylesheet installed.
type owlEnv struct {
	t     *testing.T
	th    *theme.Theme
	log   *rectLog
	v     *slackc.View
	r     input.Router
	ops   op.Ops
	now   time.Time
	nodes []*slackc.Node
}

const owlW, owlH = 480, 120

func newOwlEnv(t *testing.T, dark, saved bool) *owlEnv {
	t.Helper()
	return newOwlEnvTree(t, dark, owlRowJS(saved))
}

// newOwlEnvTree is newOwlEnv with any tree.
func newOwlEnvTree(t *testing.T, dark bool, js string) *owlEnv {
	t.Helper()
	return newOwlEnvFrames(t, dark, js, 4)
}

// newOwlEnvFrames is newOwlEnvTree after frames frames.
func newOwlEnvFrames(t *testing.T, dark bool, js string, frames int) *owlEnv {
	t.Helper()
	Register()
	e := &owlEnv{t: t, th: theme.New(dark), log: &rectLog{}, v: slackc.NewView(905), now: time.Unix(3000, 0)}
	prev := slackc.CurrentEnv()
	slackc.Init(slackc.Env{Theme: e.th})
	slackc.SetBridge(e.log)
	mode := "sk-client-theme--light"
	if dark {
		mode = "sk-client-theme--dark"
	}
	if err := slackc.SetDocumentProps([]byte(`{}`), []byte(`{"className":"`+mode+`"}`)); err != nil {
		t.Fatal(err)
	}
	slackc.SetStyle("plugin:owl-test", owlTestCSS)
	t.Cleanup(func() {
		e.v.Close()
		slackc.RemoveStyle("plugin:owl-test")
		_ = slackc.SetDocumentProps([]byte(`{}`), []byte(`{}`))
		slackc.SetBridge(nil)
		slackc.Init(prev)
	})
	nodes, err := slackc.ParseTree([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	e.nodes = nodes
	for i := 0; i < frames; i++ {
		e.frame()
	}
	return e
}

// frame paints the message background and lays the row out over it.
func (e *owlEnv) frame() {
	slackc.LockFrame()
	defer slackc.UnlockFrame()
	e.ops.Reset()
	e.now = e.now.Add(20 * time.Millisecond)
	gtx := layout.Context{Ops: &e.ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(owlW, owlH)),
		Now: e.now, Source: e.r.Source()}
	slackc.Frame(gtx)
	area := clip.Rect{Max: image.Pt(owlW, owlH)}.Push(gtx.Ops)
	paint.ColorOp{Color: e.th.C.Bg}.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
	area.Pop()
	gtx.Constraints.Min = image.Point{}
	e.v.Layout(gtx, e.nodes, "MessageBlocks", nil, nil)
	e.r.Frame(&e.ops)
}

// rect is node k's window rect (x, y, w, h) as JS reads it.
func (e *owlEnv) rect(k int64) [4]float32 {
	e.t.Helper()
	r, ok := e.log.rect(k)
	if !ok {
		e.t.Fatalf("node %d was never laid out", k)
	}
	return r
}

func owlNear(a, b float32) bool { return math.Abs(float64(a-b)) < 0.6 }

// labelW is the label's width in Lato Bold 13px, as the button draws it.
func (e *owlEnv) labelW(s string) float32 {
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(owlW, owlH)}}
	return float32(e.th.Measure(gtx, unit.Sp(13), theme.Bold, s))
}

func TestOwlSaveButtonLayout(t *testing.T) {
	for _, dark := range []bool{false, true} {
		t.Run(map[bool]string{false: "light", true: "dark"}[dark], func(t *testing.T) {
			e := newOwlEnv(t, dark, false)
			row, elems, action, btn, icon := e.rect(1), e.rect(2), e.rect(3), e.rect(4), e.rect(5)
			want := 1 + 8 + 16 + 6 + e.labelW("Save in Taut") + 8 + 1
			// the button hugs its content: border, 8px sides, icon, 6px gap, label
			if !owlNear(btn[3], 28) {
				t.Errorf("button %vpx tall, want Slack's c-button--small 28", btn[3])
			}
			if math.Abs(float64(btn[2]-want)) > 1.5 {
				t.Errorf("button %vpx wide, want 1+8+16+6+label+8+1 = %.1f (it stretched across the row: %v)", btn[2], want, btn[2] > owlW/2)
			}
			// the action wrapper is the button, 8px below the row's top
			if !owlNear(action[0], btn[0]) || !owlNear(action[2], btn[2]) || !owlNear(btn[1], row[1]+8) || !owlNear(btn[0], row[0]) {
				t.Errorf("action %v, button %v in row %v: want the button at the row's left, 8px down, as wide as its action", action, btn, row)
			}
			// the elements row ends at the action's 8px right margin
			if !owlNear(elems[2], btn[2]+8) {
				t.Errorf("elements row %vpx wide, want the button's %v and its action's 8px margin", elems[2], btn[2])
			}
			// the icon: 9px in (border, padding), centred in the 25px content box
			ix, iy := icon[0]-btn[0], icon[1]-btn[1]
			if !owlNear(ix, 9) || !owlNear(iy, 1+(25-16)/2.0) || !owlNear(icon[2], 16) || !owlNear(icon[3], 16) {
				t.Errorf("icon at %+.1f,%+.1f (%vx%v) in the button, want +9,+5.5 16x16: left of the label, centred", ix, iy, icon[2], icon[3])
			}
		})
	}
}

// The rects JS reads for a Button's children are where the frame that laid
// them out drew them: the icon 9px in from the first frame on, and again
// in the first frame after a new tree (setTree drops the sub scopes, so
// their placement starts over). The children's scope flushes its rects
// while the button lays them out, before it knows where it centres them
// (Host.PlaceChildren), and they stayed at the content box's corner, 9px
// left, until some later frame flushed them again: nothing asks for one,
// so a quiet DM kept them there. JS gets a frame's rects as the next
// frame starts (slackc.Frame), so each check reads them after one more
// frame, before that frame's own rects are sent.
func TestOwlSaveButtonChildRectsSameFrame(t *testing.T) {
	e := newOwlEnvFrames(t, false, owlRowJS(false), 2)
	check := func(when string) {
		t.Helper()
		btn, icon := e.rect(4), e.rect(5)
		if ix, iy := icon[0]-btn[0], icon[1]-btn[1]; !owlNear(ix, 9) || !owlNear(iy, 5.5) {
			t.Errorf("%s: icon at %+.1f,%+.1f in the button, want +9,+5.5", when, ix, iy)
		}
	}
	check("first frame")
	nodes, err := slackc.ParseTree([]byte(owlRowJS(true)))
	if err != nil {
		t.Fatal(err)
	}
	e.nodes = nodes
	e.frame()
	e.frame()
	check("first frame of a new tree")
}

// Once saved, the disabled Saved in Taut button and Forget sit side by
// side, each as wide as its label, 8px apart (the first action's margin).
func TestOwlSaveButtonSavedRow(t *testing.T) {
	e := newOwlEnv(t, false, true)
	save, forget := e.rect(4), e.rect(7)
	if w := 1 + 8 + 16 + 6 + e.labelW("Saved in Taut") + 8 + 1; math.Abs(float64(save[2]-w)) > 1.5 {
		t.Errorf("Saved in Taut %vpx wide, want %.1f", save[2], w)
	}
	if w := 1 + 8 + e.labelW("Forget") + 8 + 1; math.Abs(float64(forget[2]-w)) > 1.5 {
		t.Errorf("Forget %vpx wide, want 1+8+label+8+1 = %.1f", forget[2], w)
	}
	if !owlNear(forget[0], save[0]+save[2]+8) || !owlNear(forget[1], save[1]) || !owlNear(forget[3], 28) {
		t.Errorf("Forget at %v after Saved in Taut at %v: want it 8px to the right on the same line, 28px tall", forget, save)
	}
}

// What the frame draws: the button's border in the owl colour, 28 rows
// tall and as wide as its rect; the icon's ink in its 16px box 9px in; no
// ink in the 6px gap; the label's ink after it; icon and label centred
// on the same line (their ink centres within 2px of the content box's).
func TestOwlSaveButtonPixels(t *testing.T) {
	for _, dark := range []bool{false, true} {
		t.Run(map[bool]string{false: "light", true: "dark"}[dark], func(t *testing.T) {
			e := newOwlEnv(t, dark, false)
			e.frame()
			img := pixeltest.Render(t, owlW, owlH, &e.ops)
			owl, bg := owlLight, e.th.C.Bg
			btnBg := colorsOf(e.th).BtnBg
			if dark {
				owl = owlDark
			}
			r := e.rect(4)
			b := image.Rect(int(r[0]+.5), int(r[1]+.5), int(r[0]+r[2]+.5), int(r[1]+r[3]+.5))
			// the border: owl ink along each edge of the button's rect
			for _, edge := range []image.Rectangle{
				image.Rect(b.Min.X+6, b.Min.Y, b.Max.X-6, b.Min.Y+1), image.Rect(b.Min.X+6, b.Max.Y-1, b.Max.X-6, b.Max.Y),
				image.Rect(b.Min.X, b.Min.Y+6, b.Min.X+1, b.Max.Y-6), image.Rect(b.Max.X-1, b.Min.Y+6, b.Max.X, b.Max.Y-6),
			} {
				if n, all := pixeltest.Ink(img, edge, owl, bg), edge.Dx()*edge.Dy(); n < all*9/10 {
					t.Errorf("border edge %v: %d of %d pixels in the owl colour %v", edge, n, all, owl)
				}
			}
			// nothing in the owl colour outside it
			if n := pixeltest.Ink(img, image.Rect(b.Max.X+2, 0, owlW, owlH), owl, bg); n > 0 {
				t.Errorf("%d owl pixels right of the button: it is wider than its rect", n)
			}
			in := b.Inset(2)
			colInk := func(x int) int { return pixeltest.Ink(img, image.Rect(x, in.Min.Y, x+1, in.Max.Y), owl, btnBg) }
			// icon box: columns 9..25 from the button's left
			icon, gap, text := 0, 0, 0
			for x := b.Min.X + 9; x < b.Min.X+25; x++ {
				icon += colInk(x)
			}
			for x := b.Min.X + 26; x < b.Min.X+30; x++ {
				gap += colInk(x)
			}
			for x := b.Min.X + 31; x < b.Max.X-9; x++ {
				text += colInk(x)
			}
			if icon < 20 || text < 60 || gap > 0 {
				t.Errorf("owl ink: %d in the icon's columns, %d in the 6px gap, %d in the label's: want the icon, a clear gap, then the label", icon, gap, text)
			}
			// vertical: both centred on the content box's middle (1 + 25/2):
			// the middle of each one's ink (the label's caps to its
			// baseline: it has no descenders)
			mid := float64(b.Min.Y) + 1 + 12.5
			ic := inkMidY(img, image.Rect(b.Min.X+9, in.Min.Y, b.Min.X+25, in.Max.Y), owl, btnBg)
			tc := inkMidY(img, image.Rect(b.Min.X+31, in.Min.Y, b.Max.X-9, in.Max.Y), owl, btnBg)
			if math.Abs(ic-mid) > 1.5 || math.Abs(tc-mid) > 1.5 {
				t.Errorf("ink middles: icon %.1f, label %.1f; want both within 1.5px of the content box's middle %.1f", ic, tc, mid)
			}
		})
	}
}

// inkMidY is the middle of the rows of r inked with fg over bg, from the
// top of the first to the bottom of the last (-1 for none).
func inkMidY(img *image.RGBA, r image.Rectangle, fg, bg color.NRGBA) float64 {
	top, bottom := -1, -1
	for y := r.Min.Y; y < r.Max.Y; y++ {
		if pixeltest.Ink(img, image.Rect(r.Min.X, y, r.Max.X, y+1), fg, bg) > 0 {
			if top < 0 {
				top = y
			}
			bottom = y + 1
		}
	}
	if top < 0 {
		return -1
	}
	return float64(top+bottom) / 2
}

// A composer.addButton entry in a pressed state (OwlMode's glasses button
// once a thread replies through Owl: icon glasses-filled, pressed true).
// Taut draws it in Slack's composer as IconButtonBase
// (c-wysiwyg_container__button) in a Tooltip (top, offsetY -7, 500 ms).
// Slack's composer rule makes it 28px with a 4px radius
// (.c-wysiwyg_container .c-wysiwyg_container__button), and no rule styles
// [aria-pressed=true] on it (those are the formatting bar's
// .p-composer__button--sticky and --floating): pressed shows no tile, only
// its icon. Hovered, it takes the composer's own buttons' tile (base-ter,
// #eaeaea in light mode) and, after 500 ms, its label as a tooltip above.
// α.113 drew a pressed tile, a 6px radius and no tooltip.
const owlComposerJS = `{"t":"div","k":20,"p":{"style":{"paddingTop":"80px","paddingLeft":"40px"}},"c":[` +
	`{"t":"@","n":"ComposerButton","k":21,"p":{"id":"owl-test","icon":"glasses-filled","label":"Reply as yourself","pressed":true,` +
	`"tooltip":"Reply as yourself","onClick":{"$fn":44}}}]}`

func TestOwlComposerButtonPixels(t *testing.T) {
	e := newOwlEnvTree(t, false, owlComposerJS)
	r := e.rect(21)
	if !owlNear(r[2], 28) || !owlNear(r[3], 28) {
		t.Errorf("composer button %vx%v, want 28x28 (Slack's composer buttons)", r[2], r[3])
	}
	o := image.Pt(int(r[0]+.5), int(r[1]+.5))
	at := func(x, y int) image.Point { return o.Add(image.Pt(x, y)) }
	bg := e.th.C.Bg
	tile := color.NRGBA{R: 0xea, G: 0xea, B: 0xea, A: 0xff}
	// pressed, not hovered: no tile (its corners and left of its icon)
	img := pixeltest.Render(t, owlW, owlH, &e.ops)
	for _, p := range []image.Point{at(2, 2), at(1, 14), at(26, 25)} {
		if c := img.RGBAAt(p.X, p.Y); !rgbNear(c, bg, 3) {
			t.Errorf("pressed button at %v is %v, want the background %v (Slack has no pressed tile for it)", p, c, bg)
		}
	}
	// hovered: the composer's tile with Slack's 4px radius, then the tip
	ctr := at(14, 14)
	e.r.Queue(pointer.Event{Kind: pointer.Move, Position: f32.Pt(float32(ctr.X), float32(ctr.Y)), Source: pointer.Mouse, Time: time.Second})
	for i := 0; i < 5; i++ {
		e.frame()
	}
	img = pixeltest.Render(t, owlW, owlH, &e.ops)
	for _, p := range []image.Point{at(1, 1), at(1, 14), at(26, 26)} {
		if c := img.RGBAAt(p.X, p.Y); !rgbNear(c, tile, 3) {
			t.Errorf("hovered button at %v is %v, want the composer's hover tile %v (radius 4)", p, c, tile)
		}
	}
	tip := colorsOf(e.th).Tooltip
	above := image.Rect(0, 0, owlW, o.Y)
	if n := pixeltest.Count(img, above, tip, 4); n > 0 {
		t.Errorf("%d tooltip px within 100 ms of hovering: Taut's delay is 500", n)
	}
	for i := 0; i < 30; i++ { // 600 ms
		e.frame()
	}
	img = pixeltest.Render(t, owlW, owlH, &e.ops)
	if n := pixeltest.Count(img, above, tip, 4); n < 300 {
		t.Errorf("%d tooltip px above the button after 600 ms of hovering: want the label's tooltip", n)
	}
	if n := pixeltest.Count(img, image.Rect(0, o.Y+28, owlW, owlH), tip, 4); n > 0 {
		t.Errorf("%d tooltip px below the button: want it above (position top)", n)
	}
}

// rgbNear reports c within tol of want on every channel.
func rgbNear(c color.RGBA, want color.NRGBA, tol int) bool {
	d := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	return d(c.R, want.R) <= tol && d(c.G, want.G) <= tol && d(c.B, want.B) <= tol
}

func testMatchOption(t *testing.T) {
	opts := []any{
		slackc.Props{"label": "One", "value": "1"},
		map[string]any{"label": "Two", "value": 2.0},
		slackc.Props{"label": "Three", "value": "three"},
	}
	cases := []struct {
		sel  any
		want int
	}{
		{slackc.Props{"label": "One", "value": "1"}, 0},
		{slackc.Props{"value": 1.0}, 0},    // number matches its string
		{slackc.Props{"value": "2"}, 1},    // string matches a number
		{map[string]any{"value": 2}, 1},    // Go int
		{"three", 2},                       // bare value
		{slackc.Props{"value": "x"}, -1},   // missing
		{slackc.Props{"label": "One"}, -1}, // no value
		{nil, -1},
	}
	for i, c := range cases {
		if got := pkMatchOption(opts, c.sel); got != c.want {
			t.Errorf("case %d: got %d, want %d", i, got, c.want)
		}
	}
	if pkMatchOption(nil, slackc.Props{"value": "1"}) != -1 {
		t.Error("no options should not match")
	}
}

func testOptionLabel(t *testing.T) {
	el := slackc.Element{Nodes: []*slackc.Node{{T: "#", V: ":tada: "}, {T: "b", C: []*slackc.Node{{T: "#", V: "Party"}}}}}
	if got := pkOptionLabel(slackc.Props{"label": el, "value": "p"}); got != ":tada: Party" {
		t.Errorf("element label: %q", got)
	}
	if got := pkOptionLabel(slackc.Props{"value": "v"}); got != "v" {
		t.Errorf("value fallback: %q", got)
	}
}

func testParseTyped(t *testing.T) {
	ok := map[string]int{
		"930":     9*60 + 30,
		"9:30pm":  21*60 + 30,
		"9:30 PM": 21*60 + 30,
		"21:30":   21*60 + 30,
		"9 am":    9 * 60,
		"9":       9 * 60,
		"12am":    0,
		"12 pm":   12 * 60,
		"12:15a":  15,
		"0930":    9*60 + 30,
		"1230":    12*60 + 30,
		"7p.m.":   19 * 60,
		"0:00":    0,
		"23:59":   23*60 + 59,
	}
	for in, want := range ok {
		got, k := pkParseTyped(in)
		if !k || got != want {
			t.Errorf("%q: got %d,%v want %d", in, got, k, want)
		}
	}
	for _, in := range []string{"", "pm", "25:00", "13pm", "0am", "9:7", "9:60", "12345", "abc", "9:3o"} {
		if _, k := pkParseTyped(in); k {
			t.Errorf("%q should not parse", in)
		}
	}
}

func testHM(t *testing.T) {
	if m, ok := pkParseHM("09:30"); !ok || m != 570 {
		t.Errorf("09:30: %d %v", m, ok)
	}
	if m, ok := pkParseHM("9:05"); !ok || m != 545 {
		t.Errorf("9:05: %d %v", m, ok)
	}
	for _, s := range []string{"", "24:00", "9", "9:", ":30", "x:yy"} {
		if _, ok := pkParseHM(s); ok {
			t.Errorf("%q should not parse", s)
		}
	}
	if s := pkFormatHM(570); s != "09:30" {
		t.Errorf("format: %q", s)
	}
	for m, want := range map[int]string{0: "12:00 AM", 570: "9:30 AM", 720: "12:00 PM", 1290: "9:30 PM", 1439: "11:59 PM"} {
		if got := pkTimeLabel(m); got != want {
			t.Errorf("label %d: %q want %q", m, got, want)
		}
	}
}

func testSlots(t *testing.T) {
	if n := len(pkSlots(pkIncrement(""), 0, 0)); n != 48 {
		t.Errorf("half-hour day: %d slots", n)
	}
	if n := len(pkSlots(pkIncrement("quarter"), 0, 1439)); n != 96 {
		t.Errorf("quarter day: %d", n)
	}
	s := pkSlots(pkIncrement("full"), 9*60+10, 12*60)
	if len(s) != 3 || s[0] != 600 || s[2] != 720 {
		t.Errorf("bounded hourly: %v", s)
	}
	if pkIncrement("five_minute") != 5 || pkIncrement("ten_minute") != 10 {
		t.Error("increments")
	}
}

func testDateFormat(t *testing.T) {
	d := time.Date(2026, time.November, 3, 0, 0, 0, 0, time.Local)
	cases := map[string]string{
		"":                  "2026-11-03",
		"YYYY-MM-DD":        "2026-11-03",
		"M/D/YY":            "11/3/26",
		"MMM D, YYYY":       "Nov 3, 2026",
		"dddd, MMMM Do":     "Tuesday, November 3rd",
		"ddd DD.MM.YYYY":    "Tue 03.11.2026",
		"[Day] D [of] MMMM": "Day 3 of November",
	}
	for f, want := range cases {
		got := pkFormatDate(d, f)
		if got != want {
			t.Errorf("format %q: %q want %q", f, got, want)
			continue
		}
		day := d
		if !strings.Contains(f, "YY") && f != "" { // no year in it: this year's
			day = time.Date(time.Now().Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.Local)
		}
		back, ok := pkParseDate(got, f)
		if !ok || !pkSameDay(back, day) {
			t.Errorf("parse %q with %q: %v %v", got, f, back, ok)
		}
	}
	if _, ok := pkParseDate("2026-02-30", ""); ok {
		t.Error("Feb 30 should not parse")
	}
	if _, ok := pkParseDate("2026-13-01", ""); ok {
		t.Error("month 13 should not parse")
	}
	if _, ok := pkParseDate("2026-11-03x", ""); ok {
		t.Error("trailing junk should not parse")
	}
	if got, ok := pkParseDate("november 21st", "MMMM Do"); !ok || got.Day() != 21 || got.Month() != time.November {
		t.Errorf("case-insensitive month: %v %v", got, ok)
	}
	for n, want := range map[int]string{1: "1st", 2: "2nd", 3: "3rd", 4: "4th", 11: "11th", 12: "12th", 13: "13th", 21: "21st", 22: "22nd", 23: "23rd", 31: "31st"} {
		if got := pkOrdinal(n); got != want {
			t.Errorf("ordinal %d: %q", n, got)
		}
	}
}

func testMonthGrid(t *testing.T) {
	g := pkMonthGrid(time.Date(2026, time.November, 15, 0, 0, 0, 0, time.UTC))
	// Nov 1 2026 is a Sunday
	if g[0] != 1 || g[29] != 30 || g[30] != 0 {
		t.Errorf("Nov 2026 grid: %v", g)
	}
	g = pkMonthGrid(time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC))
	// Feb 1 2026 is a Sunday, 28 days
	if g[0] != 1 || g[27] != 28 || g[28] != 0 {
		t.Errorf("Feb 2026 grid: %v", g)
	}
}

func testRules(t *testing.T) {
	r := pkMakeRules(slackc.Props{
		"disabledDates":      []any{"2026-11-10", "bad"},
		"disableDatesBefore": "2026-11-05",
		"disableDatesAfter":  "2026-11-20",
	}, "")
	day := func(d int) time.Time { return time.Date(2026, time.November, d, 0, 0, 0, 0, time.Local) }
	for d, want := range map[int]bool{4: true, 5: false, 10: true, 11: false, 20: false, 21: true} {
		if got := r.disabled(day(d)); got != want {
			t.Errorf("Nov %d disabled=%v want %v", d, got, want)
		}
	}
}

func testRangeStep(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, time.November, d, 0, 0, 0, 0, time.Local) }
	var zero time.Time
	s, e, f, done := pkRangeStep(zero, zero, day(5), 0)
	if !pkSameDay(s, day(5)) || !e.IsZero() || f != 1 || done {
		t.Fatalf("start pick: %v %v %d %v", s, e, f, done)
	}
	s, e, f, done = pkRangeStep(s, e, day(9), f)
	if !pkSameDay(s, day(5)) || !pkSameDay(e, day(9)) || f != 0 || !done {
		t.Fatalf("end pick: %v %v %d %v", s, e, f, done)
	}
	// picking the end before the start restarts the range
	s, e, f, done = pkRangeStep(day(5), zero, day(2), 1)
	if !pkSameDay(s, day(2)) || !e.IsZero() || f != 1 || done {
		t.Fatalf("restart: %v %v %d %v", s, e, f, done)
	}
	// a new start after the end clears the end
	s, e, _, _ = pkRangeStep(day(5), day(9), day(12), 0)
	if !pkSameDay(s, day(12)) || !e.IsZero() {
		t.Fatalf("start past end: %v %v", s, e)
	}
}
