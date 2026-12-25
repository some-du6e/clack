package theme

import (
	"fmt"
	"image/color"
	"maps"
	"math"
	"math/rand"
	randv2 "math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestThemeColors(t *testing.T) {
	t.Run("HCTCustomRamp", testHCTCustomRamp)
	t.Run("HCTCustomKeyShade", testHCTCustomKeyShade)
	t.Run("HCTHexTone", testHCTHexTone)
	t.Run("HCTIgnoresAlpha", testHCTIgnoresAlpha)
	t.Run("ImportThemeString", testImportThemeString)
	t.Run("SurpriseTheme", testSurpriseTheme)
}

// The account theme (users.prefs ia_theme) is mapped to colours on the UI
// path at startup (from the cached prefs) and on every prefs event. A
// freeze at launch that survived deleting ui.json pointed at account state
// (2026-11-08), so these tests check that the mapping, HCT included, is
// quick and can't panic for anything Slack (or another client) could have
// stored: every preset, every palette, custom hexes across the whole sRGB
// cube and its extremes, brightness out of range, junk JSON.

// boundsBudget is the worst single theme computation allowed. A custom-hex
// theme takes about a millisecond (≈250 HCT solves at ~3 µs); this only
// catches something pathological (a loop, a runaway solve), not a busy
// CI runner.
const boundsBudget = 500 * time.Millisecond

func checkTheme(t *testing.T, what string, th IATheme) {
	t.Helper()
	for _, dark := range []bool{false, true} {
		for _, grad := range []bool{false, true} {
			t0 := time.Now()
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Fatalf("%s dark=%v gradients=%v: panic %v (theme %s)", what, dark, grad, r, th.JSON())
					}
				}()
				f := th.Fields(dark, grad)
				var p Palette
				ApplyIATheme(&p, th, dark, grad)
				if len(f) != len(accountFields) {
					t.Fatalf("%s: %d fields, want %d", what, len(f), len(accountFields))
				}
				_ = th.ForSave(dark).PresetID()
			}()
			if d := time.Since(t0); d > boundsBudget {
				t.Errorf("%s dark=%v gradients=%v took %v (theme %s)", what, dark, grad, d, th.JSON())
			}
		}
	}
}

func TestThemeMappingPresetsAndPalettes(t *testing.T) {
	for _, pr := range ThemePresets {
		checkTheme(t, "preset "+pr.ID, pr.Theme)
		for b := -3; b <= 9; b++ {
			th := pr.Theme
			th.Brightness = b
			for _, inv := range []bool{false, true} {
				th.SidebarInverted = inv
				checkTheme(t, fmt.Sprintf("preset %s brightness %d inverted %v", pr.ID, b, inv), th)
			}
		}
	}
	for _, name := range append(append([]string{}, PaletteNames...), "", "nope", "gray") {
		th := DefaultIATheme
		th.Primary.Palette, th.Highlight1.Palette, th.Highlight2.Palette, th.Important.Palette = name, name, name, name
		checkTheme(t, "palette "+name, th)
	}
}

// A 9-bit grid of the sRGB cube (8 levels per channel) in every role, plus
// the extremes, greys and near-greys where HCT's chroma is ~0.
func TestThemeMappingCustomHexCube(t *testing.T) {
	start := time.Now()
	var hexes []string
	for r := 0; r < 256; r += 36 {
		for g := 0; g < 256; g += 36 {
			for b := 0; b < 256; b += 36 {
				hexes = append(hexes, fmt.Sprintf("#%02x%02x%02x", r, g, b))
			}
		}
	}
	for v := 0; v < 256; v++ { // greys and off-by-one greys
		hexes = append(hexes, fmt.Sprintf("#%02x%02x%02x", v, v, v), fmt.Sprintf("#%02x%02x%02x", v, v, (v+1)&0xff))
	}
	hexes = append(hexes, "#000000", "#FFFFFF", "#000001", "#FEFFFF", "#FF0000", "#00FF00", "#0000FF", "#00FFFF", "#FF00FF", "#FFFF00")
	worst, worstHex := time.Duration(0), ""
	for i, h := range hexes {
		th := DefaultIATheme
		th.UseCustomHex = true
		th.Brightness = 1 + i%6
		th.SidebarInverted = i%2 == 0
		// rotate the hex through the roles so every role sees every colour
		roles := []*IARole{&th.Primary, &th.Highlight1, &th.Highlight2, &th.Important}
		for k, r := range roles {
			r.Custom = hexes[(i+k*977)%len(hexes)]
		}
		t0 := time.Now()
		checkTheme(t, "custom "+h, th)
		if d := time.Since(t0); d > worst {
			worst, worstHex = d, h
		}
	}
	el := time.Since(start)
	t.Logf("%d custom themes in %v (worst %v at %s)", len(hexes), el.Round(time.Millisecond), worst, worstHex)
	if avg := el / time.Duration(4*len(hexes)); avg > 20*time.Millisecond {
		t.Errorf("a custom theme takes %v on average", avg)
	}
}

// HCT itself: every tone of every hue at the chroma extremes.
func TestHCTSolveBounded(t *testing.T) {
	t0 := time.Now()
	for h := -720.0; h <= 720; h += 7.5 {
		for _, c := range []float64{0, 1e-5, 1e-4, 0.5, 1, 10, 48, 100, 150, 200, 1e3, 1e9} {
			for l := -10.0; l <= 110; l += 2.5 {
				_ = hctSolveToInt(h, c, l)
			}
		}
	}
	if d := time.Since(t0); d > 5*time.Second {
		t.Errorf("HCT sweep took %v", d)
	}
}

// Junk ia_theme values: ParseIATheme must answer (ok or not) and whatever
// it returns must map.
func TestParseIAThemeJunk(t *testing.T) {
	junk := []string{
		"", "null", "{}", "[]", "1", `"x"`, "{", `{"primary":null}`, `{"brightness":-99999999}`,
		`{"brightness":9223372036854775807}`, `{"brightness":"6"}`, `{"primary":{"palette":"ocean","custom":"#zzzzzz"},"useCustomHex":true}`,
		`{"primary":{"palette":"","custom":"#12"},"useCustomHex":true}`, `{"primary":{"custom":"   #abc   "},"useCustomHex":true}`,
		`{"primary":{"custom":"#1234567"},"useCustomHex":true}`, `{"important":{"palette":"\u0000"}}`,
		`{"sidebarInverted":"yes"}`, `{"useCustomHex":true}`, strings.Repeat(`{"a":`, 5000) + "1" + strings.Repeat("}", 5000),
	}
	for _, s := range junk {
		th, _ := ParseIATheme(s)
		checkTheme(t, fmt.Sprintf("ParseIATheme(%.40q)", s), th)
	}
}

func FuzzIATheme(f *testing.F) {
	for _, pr := range ThemePresets {
		f.Add(pr.Theme.JSON())
	}
	f.Add(`{"primary":{"palette":"aubergine","custom":"#000000"},"highlight1":{"palette":"grass","custom":"#FFFFFF"},"highlight2":{"palette":"grass","custom":"#808080"},"important":{"palette":"aubergine","custom":"#fff"},"brightness":0,"sidebarInverted":true,"useCustomHex":true}`)
	f.Fuzz(func(t *testing.T, s string) {
		th, _ := ParseIATheme(s)
		checkTheme(t, "fuzz", th)
	})
}

// Random themes (fixed seed): random hexes, brightness and flags.
func TestThemeMappingRandom(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 500; i++ {
		th := IATheme{Brightness: rng.Intn(12) - 3, SidebarInverted: rng.Intn(2) == 0, UseCustomHex: rng.Intn(4) != 0, HighContrast: rng.Intn(8) == 0}
		for _, r := range []*IARole{&th.Primary, &th.Highlight1, &th.Highlight2, &th.Important} {
			r.Palette = PaletteNames[rng.Intn(len(PaletteNames))]
			c := color.NRGBA{R: uint8(rng.Intn(256)), G: uint8(rng.Intn(256)), B: uint8(rng.Intn(256))}
			r.Custom = fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
		}
		checkTheme(t, "random", th)
	}
}

func hx(v uint32) color.NRGBA { return rgb(v) }

func hxa(v uint32, a uint8) color.NRGBA { c := rgb(v); c.A = a; return c }

// Slack's default theme computes to Clack's measured Aubergine chrome,
// and applying it changes nothing.
func TestIAThemeDefaultMatchesMeasured(t *testing.T) {
	l := DefaultIATheme.Fields(false, true)
	for k, want := range map[string]color.NRGBA{
		"ChromeA": LightPalette.ChromeA, "ChromeB": LightPalette.ChromeB, "SidebarActive": LightPalette.SidebarActive,
		"SidebarActiveText": LightPalette.SidebarActiveText, "Badge": LightPalette.Badge, "BadgeText": LightPalette.BadgeText,
		"SidebarText": LightPalette.SidebarText, "ChromeTextDim": LightPalette.ChromeTextDim, "ChromeActive": LightPalette.ChromeActive,
		"SidebarBg": LightPalette.SidebarBg, "SidebarTextUnread": LightPalette.SidebarTextUnread, "Accent": LightPalette.Accent,
		"Presence": LightPalette.Presence,
	} {
		if l[k] != want {
			t.Errorf("light %s = %v, measured %v", k, l[k], want)
		}
	}
	d := DefaultIATheme.Fields(true, true)
	for k, want := range map[string]color.NRGBA{
		"ChromeA": DarkPalette.ChromeA, "ChromeB": DarkPalette.ChromeB, "SidebarActive": DarkPalette.SidebarActive,
	} {
		if d[k] != want {
			t.Errorf("dark %s = %v, measured %v", k, d[k], want)
		}
	}
	for _, dark := range []bool{false, true} {
		p := LightPalette
		if dark {
			p = DarkPalette
		}
		q := p
		ApplyIATheme(&q, DefaultIATheme, dark, true)
		if q != p {
			t.Errorf("dark=%v: the default theme changed the palette", dark)
		}
	}
}

func mustTheme(t *testing.T, s string) IATheme {
	t.Helper()
	th, ok := ParseIATheme(s)
	if !ok {
		t.Fatalf("ParseIATheme(%s) failed", s)
	}
	return th
}

// Ochin (light sidebar, brightness 5) as Slack stores it in ia_theme.
func TestIAThemeNamedOchin(t *testing.T) {
	th := mustTheme(t, `{"primary":{"palette":"ocean"},"highlight1":{"palette":"ocean"},"highlight2":{"palette":"cilantro"},"important":{"palette":"mojito"},"brightness":5,"sidebarInverted":false,"useCustomHex":false}`)
	if id := th.PresetID(); id != "ochin" {
		t.Errorf("PresetID = %q", id)
	}
	p := LightPalette
	ApplyIATheme(&p, th, false, true)
	for k, want := range map[string]color.NRGBA{
		"ChromeA":           hx(0x1264a3), // ocean-70 (primary, brightness 5, light)
		"ChromeB":           hx(0x093a73), // ocean-90 (highlight1)
		"SidebarBg":         hxa(0xffffff, 0xe6),
		"SidebarText":       hxa(0x122a59, 0xcc), // content-inv-sec: ocean-100 at .8
		"SidebarTextUnread": hx(0x122a59),        // content-inv-pry light: plt-100
		"SidebarActive":     hx(0x0b4c8c),        // base-hgl-1 light: ocean-80
		"SidebarActiveText": hx(0xe6f5fe),        // content-hgl-1 light: ocean-0
		"Badge":             hx(0x1a8343),        // base-imp light: mojito-70
		"BadgeText":         hx(0xe9ffec),        // content-imp: mojito-0
		"Presence":          hx(0x379e15),        // base-inv-hgl-2 light: cilantro-50
		"Accent":            hx(0x1264a3),        // base-pry light: ocean-70
	} {
		if got := *accountFields[k](&p); got != want {
			t.Errorf("%s = %v, want %v", k, got, want)
		}
	}
	// fields the theme doesn't drive keep Clack's values
	if p.Bg != LightPalette.Bg || p.Link != LightPalette.Link {
		t.Error("main pane colours changed")
	}
}

// Slack's scopes (udDV isSidebarInverted / getBackgroundMode, y4F2
// useInvertedTheme): a light client at a dark brightness puts the top nav
// and rail in the inverted scope whether or not Darker sidebars is on;
// the sidebar and the window gradient follow sidebarInverted; at
// brightness 3 or less nothing inverts.
func TestIAThemeInvertedScopes(t *testing.T) {
	ochin := mustTheme(t, `{"primary":{"palette":"ocean"},"highlight1":{"palette":"ocean"},"highlight2":{"palette":"cilantro"},"important":{"palette":"mojito"},"brightness":5,"sidebarInverted":false,"useCustomHex":false}`)
	if !ochin.InvertedChrome(false) || ochin.InvertedSidebar(false) || ochin.InvertedChrome(true) {
		t.Fatalf("ochin scopes: chrome %v sidebar %v", ochin.InvertedChrome(false), ochin.InvertedSidebar(false))
	}
	f := ochin.Fields(false, true)
	inv := namedRamp("ocean", false)
	for k, want := range map[string]color.NRGBA{
		"ChromeText":    hx(0xffffff),                  // content-inv-pry, inverted
		"ChromeTextDim": withA(inv[1], 0xe6),           // content-inv-sec: ocean-5 at .9
		"ChromeActive":  withA(inv[0], 0x40),           // surf-inv-pry: ocean-0 at .25
		"RailBadge":     namedRamp("mojito", false)[3], // base-imp inverted: mojito-20
		"SidebarText":   hxa(0x122a59, 0xcc),           // the sidebar stays light
		"Badge":         hx(0x1a8343),                  // and its badge: mojito-70
		"ChromeA":       hx(0x1264a3),                  // the gradient in the light mode
	} {
		if f[k] != want {
			t.Errorf("ochin %s = %v, want %v", k, f[k], want)
		}
	}
	// Ochin with Darker sidebars: the sidebar and gradient invert too
	ochin.SidebarInverted = true
	f = ochin.Fields(false, true)
	if f["SidebarTextUnread"] != hx(0xffffff) || f["ChromeA"] != inv[shadeIndex("80")] {
		t.Errorf("ochin inverted: unread %v chrome %v", f["SidebarTextUnread"], f["ChromeA"])
	}
	// brightness 3 with Darker sidebars stored: Slack inverts nothing (the
	// pale shade-10 gradient keeps the light scope's dark text)
	low := DefaultIATheme
	low.Brightness = 3
	if low.InvertedChrome(false) || low.InvertedSidebar(false) {
		t.Fatal("brightness 3 inverts")
	}
	f = low.Fields(false, true)
	aub := namedRamp("aubergine", false)
	if f["ChromeA"] != aub[shadeIndex("10")] || f["ChromeText"] != aub[11] || f["SidebarTextUnread"] != aub[11] || f["SidebarBg"] != hxa(0xffffff, 0xe6) {
		t.Errorf("brightness 3: chrome %v text %v unread %v bg %v", f["ChromeA"], f["ChromeText"], f["SidebarTextUnread"], f["SidebarBg"])
	}
	// the default theme's fields are Clack's measured palette (unchanged)
	d := DefaultIATheme.Fields(false, true)
	if d["RailBadge"] != LightPalette.RailBadge || d["RailBadgeText"] != LightPalette.RailBadgeText {
		t.Errorf("default rail badge %v %v", d["RailBadge"], d["RailBadgeText"])
	}
}

func TestIAThemeDarkAndBrightness(t *testing.T) {
	th := mustTheme(t, `{"primary":{"palette":"ocean"},"highlight1":{"palette":"ocean"},"highlight2":{"palette":"cilantro"},"important":{"palette":"mojito"},"brightness":5}`)
	f := th.Fields(true, true)
	ocean := namedRamp("ocean", true)
	if f["ChromeA"] != ocean[2] || f["ChromeB"] != ocean[0] { // dark: primary 10, highlight1 0
		t.Errorf("dark chrome = %v %v", f["ChromeA"], f["ChromeB"])
	}
	// Hoth: brightness 1, gray / lagoon
	h := ThemePresets[presetIndex(t, "hoth")].Theme
	f = h.Fields(false, true)
	if f["ChromeA"] != hx(0xf8f8f8) || f["ChromeB"] != hx(0x9fe8fd) { // gray-0, lagoon-10
		t.Errorf("hoth chrome = %v %v", f["ChromeA"], f["ChromeB"])
	}
	// Lagoon, inverted, brightness 5: primary 80, highlight1 90
	lg := ThemePresets[presetIndex(t, "lagoon")].Theme
	f = lg.Fields(false, true)
	if f["ChromeA"] != hx(0x0b527b) || f["ChromeB"] != hx(0x1c405f) || f["SidebarTextUnread"] != hx(0xffffff) {
		t.Errorf("lagoon = %v %v %v", f["ChromeA"], f["ChromeB"], f["SidebarTextUnread"])
	}
}

func presetIndex(t *testing.T, id string) int {
	for i, p := range ThemePresets {
		if p.ID == id {
			return i
		}
	}
	t.Fatalf("no preset %s", id)
	return 0
}

// Window gradient off: Slack's flat getFlatBackground colour.
func TestIAThemeNoGradients(t *testing.T) {
	f := DefaultIATheme.Fields(false, false)
	// inverted sidebar: highlight1's brightness-6 shade (100) on the primary palette
	if f["ChromeA"] != hx(0x39063a) || f["ChromeB"] != hx(0x39063a) || f["ChromeC"] != hx(0x39063a) {
		t.Errorf("flat = %v %v %v", f["ChromeA"], f["ChromeB"], f["ChromeC"])
	}
	p := LightPalette
	ApplyIATheme(&p, DefaultIATheme, false, false)
	if p.ChromeA != p.ChromeB {
		t.Error("gradients off still draws a gradient")
	}
}

// Custom colours: base tokens use the hex as is; content picks the
// custom ramp's end by the hex's tone.
func TestIAThemeCustomHex(t *testing.T) {
	th := mustTheme(t, `{"primary":{"palette":"aubergine","custom":"#000000"},"highlight1":{"palette":"jade","custom":"#F8F8F8"},"highlight2":{"palette":"jade","custom":"#20A271"},"important":{"palette":"paprika","custom":"#EF3E75"},"brightness":6,"sidebarInverted":true,"useCustomHex":true}`)
	if id := th.PresetID(); id != "tritanopia" {
		t.Errorf("PresetID = %q", id)
	}
	f := th.Fields(false, true)
	if f["SidebarActive"] != hx(0xf8f8f8) || f["Badge"] != hx(0xef3e75) || f["Presence"] != hx(0x20a271) {
		t.Errorf("custom bases = %v %v %v", f["SidebarActive"], f["Badge"], f["Presence"])
	}
	// #F8F8F8 is light (tone ≥ 66): dark text, the ramp's 100
	if want := CustomRamp(hx(0xf8f8f8), false)[11]; f["SidebarActiveText"] != want {
		t.Errorf("content-hgl-1 = %v, want %v", f["SidebarActiveText"], want)
	}
	if want := CustomRamp(hx(0xef3e75), false)[0]; f["BadgeText"] != want {
		t.Errorf("content-imp = %v, want %v", f["BadgeText"], want)
	}
	// the same theme without useCustomHex uses the palettes
	th.UseCustomHex = false
	if f := th.Fields(false, true); f["Badge"] != hx(0xe8a991) { // paprika-20 (inverted base-imp)
		t.Errorf("palette badge = %v", f["Badge"])
	}
}

func TestParseIATheme(t *testing.T) {
	if _, ok := ParseIATheme(""); ok {
		t.Error("empty parsed")
	}
	if _, ok := ParseIATheme("{nope"); ok {
		t.Error("invalid parsed")
	}
	th := mustTheme(t, `{"primary":{"palette":"jade"}}`) // missing fields: Slack's defaults
	if th.Highlight2.Palette != "jade" || th.Brightness != 6 || !th.SidebarInverted || th.Important.Palette != "aubergine" {
		t.Errorf("defaults = %+v", th)
	}
	if th := mustTheme(t, `{"primary":{"palette":"nonsense"}}`); th.Primary.Palette != "aubergine" {
		t.Errorf("unknown palette kept: %+v", th.Primary)
	}
	back := mustTheme(t, ThemePresets[3].Theme.JSON())
	if back != ThemePresets[3].Theme {
		t.Errorf("JSON round trip: %+v", back)
	}
	// setIaThemePrefByApi's rule: no inverted sidebar in dark mode or at brightness 3 or less
	if ThemePresets[0].Theme.ForSave(true).SidebarInverted {
		t.Error("ForSave(dark) kept sidebarInverted")
	}
	low := ThemePresets[0].Theme
	low.Brightness = 3 // isSidebarInverted is brightness > 3
	if low.ForSave(false).SidebarInverted {
		t.Error("ForSave(brightness 3) kept sidebarInverted")
	}
}

// Every preset names Slack palettes the ramps know.
func TestThemePresetsPalettes(t *testing.T) {
	if len(ThemePresets) != 28 {
		t.Errorf("%d presets", len(ThemePresets))
	}
	for _, p := range ThemePresets {
		for _, r := range []IARole{p.Theme.Primary, p.Theme.Highlight1, p.Theme.Highlight2, p.Theme.Important} {
			if _, ok := pltRamps[r.Palette]; !ok {
				t.Errorf("%s: palette %q", p.ID, r.Palette)
			}
		}
		if got := p.Theme.PresetID(); got != p.ID && !dupColors(p) {
			t.Errorf("%s matches %s", p.ID, got)
		}
	}
}

func dupColors(p ThemePreset) bool {
	for _, q := range ThemePresets {
		if q.ID != p.ID && q.Theme.sameColors(p.Theme) {
			return true
		}
	}
	return false
}

// Golden vectors from Slack's own Material Color Utilities build (webpack
// module "t+RV", gantry-v2-vendors) run in node: generatePaletteFromHex for
// light and dark, getClosestCustomPaletteShadeFromCustomHex for each, and
// hexToHct(hex).tone. The first 18 are hand-picked (Slack preset custom hexes,
// greys, extremes, and #20C3F5, the sRGB value whose tone sits closest to a
// shade-choice boundary); the rest are pseudo-random.
var hctVectors = []struct {
	hex               string
	tone              float64
	keyLight, keyDark int
	light, dark       [12]string
}{
	{"4C64A6", 43.36579724536723, 6, 5,
		[12]string{"F6F6FF", "DEE4FF", "C7D3FF", "ABBFFF", "8FA6ED", "6F87CB", "5068AA", "3E5798", "253F7F", "0A2A6A", "001A4D", "000C2D"},
		[12]string{"000C2D", "001A4D", "0A2A6A", "253F7F", "3E5798", "5068AA", "6F87CB", "8FA6ED", "ABBFFF", "C7D3FF", "DEE4FF", "F6F6FF"}},
	{"9C0000", 31.961032508501233, 8, 3,
		[12]string{"FFF4F2", "FFDED9", "FFC7BE", "FFAC9F", "FF8573", "F64B38", "CB2C1E", "B2180D", "8B0000", "650000", "450000", "280000"},
		[12]string{"280000", "450000", "650000", "8B0000", "B2180D", "CB2C1E", "F64B38", "FF8573", "FFAC9F", "FFC7BE", "FFDED9", "FFF4F2"}},
	{"FAD961", 87.39396309828405, 2, 9,
		[12]string{"FFF6E2", "FFE488", "F3D25B", "DEBF4A", "C4A633", "A28710", "7F6900", "6B5800", "504100", "382D00", "251D00", "130E00"},
		[12]string{"130E00", "251D00", "382D00", "504100", "6B5800", "7F6900", "A28710", "C4A633", "DEBF4A", "F3D25B", "FFE488", "FFF6E2"}},
	{"543312", 24.627263764035824, 8, 3,
		[12]string{"FFF4EE", "FFE0C7", "FFCA9D", "EAB78B", "CF9F75", "AC8058", "8B623D", "78512E", "5D3A19", "462707", "301700", "1A0A00"},
		[12]string{"1A0A00", "301700", "462707", "5D3A19", "78512E", "8B623D", "AC8058", "CF9F75", "EAB78B", "FFCA9D", "FFE0C7", "FFF4EE"}},
	{"000000", 0, 11, 0,
		[12]string{"F6F6F6", "E5E5E5", "D4D4D4", "C1C1C1", "A8A8A8", "898989", "6A6A6A", "595959", "424242", "2E2E2E", "1D1D1D", "0E0E0E"},
		[12]string{"0E0E0E", "1D1D1D", "2E2E2E", "424242", "595959", "6A6A6A", "898989", "A8A8A8", "C1C1C1", "D4D4D4", "E5E5E5", "F6F6F6"}},
	{"F8F8F8", 97.57900529716919, 0, 11,
		[12]string{"F6F6F6", "E5E5E5", "D4D4D4", "C0C1C1", "A8A9A9", "888989", "696B6B", "585A5A", "414243", "2D2F2F", "1C1E1E", "0C0F0F"},
		[12]string{"0C0F0F", "1C1E1E", "2D2F2F", "414243", "585A5A", "696B6B", "888989", "A8A9A9", "C0C1C1", "D4D4D4", "E5E5E5", "F6F6F6"}},
	{"2D0033", 7.198411472284555, 11, 0,
		[12]string{"FFF3FA", "FFDAFB", "FFC0FD", "EAADE9", "D095CF", "AE76AE", "8D588E", "7A477C", "603063", "491B4D", "36073B", "200025"},
		[12]string{"200025", "36073B", "491B4D", "603063", "7A477C", "8D588E", "AE76AE", "D095CF", "EAADE9", "FFC0FD", "FFDAFB", "FFF3FA"}},
	{"EF3E75", 55.15497977988167, 5, 6,
		[12]string{"FFF4F4", "FFDDE2", "FFC6CF", "FFA9BA", "FF819E", "F5437A", "CC1F5C", "B3004C", "870038", "620026", "430018", "26000A"},
		[12]string{"26000A", "430018", "620026", "870038", "B3004C", "CC1F5C", "F5437A", "FF819E", "FFA9BA", "FFC6CF", "FFDDE2", "FFF4F4"}},
	{"FFFFFF", 100, 0, 11,
		[12]string{"F6F6F6", "E5E5E5", "D4D4D4", "C0C1C1", "A8A9A9", "888989", "696B6B", "585A5A", "414243", "2C2F2F", "1C1E1E", "0C0F0F"},
		[12]string{"0C0F0F", "1C1E1E", "2C2F2F", "414243", "585A5A", "696B6B", "888989", "A8A9A9", "C0C1C1", "D4D4D4", "E5E5E5", "F6F6F6"}},
	{"808080", 53.585013452169036, 5, 6,
		[12]string{"F8F6F6", "E6E5E5", "D5D4D4", "C1C1C1", "A9A8A8", "898989", "6A6A6B", "595A5A", "414242", "2D2E2E", "1D1E1E", "0D0E0F"},
		[12]string{"0D0E0F", "1D1E1E", "2D2E2E", "414242", "595A5A", "6A6A6B", "898989", "A9A8A8", "C1C1C1", "D5D4D4", "E6E5E5", "F8F6F6"}},
	{"3F0E40", 14.064766169745116, 10, 1,
		[12]string{"FFF3F9", "FFDBF8", "FFC1F7", "EEACE7", "D394CD", "B175AC", "8F578C", "7C467A", "622F61", "4B1A4B", "380639", "210023"},
		[12]string{"210023", "380639", "4B1A4B", "622F61", "7C467A", "8F578C", "B175AC", "D394CD", "EEACE7", "FFC1F7", "FFDBF8", "FFF3F9"}},
	{"0B0B0B", 3.0229133609532077, 11, 0,
		[12]string{"F9F6F5", "E8E5E4", "D7D4D3", "C3C0C0", "AAA8A7", "8A8888", "6C6A6A", "5A5959", "434242", "2F2E2E", "1E1D1D", "0E0E0E"},
		[12]string{"0E0E0E", "1E1D1D", "2F2E2E", "434242", "5A5959", "6C6A6A", "8A8888", "AAA8A7", "C3C0C0", "D7D4D3", "E8E5E4", "F9F6F5"}},
	{"00FF00", 87.73703347354422, 2, 9,
		[12]string{"E2FFD4", "8DFF76", "01F600", "02E000", "03C400", "039F00", "027C00", "026900", "014E00", "013700", "002400", "001200"},
		[12]string{"001200", "002400", "013700", "014E00", "026900", "027C00", "039F00", "03C400", "02E000", "01F600", "8DFF76", "E2FFD4"}},
	{"0000FF", 32.302586667249486, 8, 3,
		[12]string{"F8F5FF", "E4E3FF", "CFD1FF", "B8BCFF", "9AA0FF", "727BFF", "4752FF", "2A33FF", "0000E1", "0001A5", "000074", "000046"},
		[12]string{"000046", "000074", "0001A5", "0000E1", "2A33FF", "4752FF", "727BFF", "9AA0FF", "B8BCFF", "CFD1FF", "E4E3FF", "F8F5FF"}},
	{"FF0000", 53.23288178584245, 5, 6,
		[12]string{"FFF4F2", "FFDED9", "FFC7BE", "FFAC9F", "FF8573", "FF3E2C", "D80100", "B70100", "8A0100", "640000", "450000", "270000"},
		[12]string{"270000", "450000", "640000", "8A0100", "B70100", "D80100", "FF3E2C", "FF8573", "FFAC9F", "FFC7BE", "FFDED9", "FFF4F2"}},
	{"1264A3", 41.03641394365418, 7, 4,
		[12]string{"F3F6FF", "D6E7FF", "B8D7FF", "92C5FF", "6DADF0", "4B8DCE", "246EAD", "005C9A", "004474", "003054", "001F39", "000F20"},
		[12]string{"000F20", "001F39", "003054", "004474", "005C9A", "246EAD", "4B8DCE", "6DADF0", "92C5FF", "B8D7FF", "D6E7FF", "F3F6FF"}},
	{"ECB22E", 75.98995992451252, 3, 8,
		[12]string{"FFF5E9", "FFE2AE", "FFCD6A", "F2B734", "D79F18", "B08100", "8A6400", "755400", "573E00", "3E2B00", "291B00", "150D00"},
		[12]string{"150D00", "291B00", "3E2B00", "573E00", "755400", "8A6400", "B08100", "D79F18", "F2B734", "FFCD6A", "FFE2AE", "FFF5E9"}},
	{"7F7F80", 53.221246018209186, 5, 6,
		[12]string{"F7F6F7", "E6E5E6", "D5D4D5", "C1C1C2", "A9A8A9", "89898A", "6A6A6B", "59595A", "414243", "2D2E2F", "1D1E1F", "0D0E0F"},
		[12]string{"0D0E0F", "1D1E1F", "2D2E2F", "414243", "59595A", "6A6A6B", "89898A", "A9A8A9", "C1C1C2", "D5D4D5", "E6E5E6", "F7F6F7"}},
	{"20C3F5", 73.500000064376, 3, 8,
		[12]string{"EDF8FF", "C4EBFF", "95DEFF", "49CFFF", "00B6E7", "0094BC", "007494", "00617D", "00485D", "003343", "00212C", "001018"},
		[12]string{"001018", "00212C", "003343", "00485D", "00617D", "007494", "0094BC", "00B6E7", "49CFFF", "95DEFF", "C4EBFF", "EDF8FF"}},
	{"98D8AA", 81.12057498370818, 3, 8,
		[12]string{"DDFFE3", "B3F4C5", "A3E3B4", "90CFA2", "78B68B", "58966D", "3A7650", "276540", "084D2A", "00361B", "002310", "001206"},
		[12]string{"001206", "002310", "00361B", "084D2A", "276540", "3A7650", "58966D", "78B68B", "90CFA2", "A3E3B4", "B3F4C5", "DDFFE3"}},
	{"4C9C9E", 59.69132616749515, 5, 6,
		[12]string{"D4FEFF", "A4F3F5", "93E2E4", "7FCED0", "66B5B7", "449597", "1D7678", "006466", "004A4C", "003436", "002223", "001112"},
		[12]string{"001112", "002223", "003436", "004A4C", "006466", "1D7678", "449597", "66B5B7", "7FCED0", "93E2E4", "A4F3F5", "D4FEFF"}},
	{"8AD3A6", 78.89414543189636, 3, 8,
		[12]string{"DCFFE5", "ABF6C6", "9BE4B6", "88D0A4", "6FB78C", "50976E", "2F7852", "1A6642", "004D2D", "00361F", "002312", "001207"},
		[12]string{"001207", "002312", "00361F", "004D2D", "1A6642", "2F7852", "50976E", "6FB78C", "88D0A4", "9BE4B6", "ABF6C6", "DCFFE5"}},
	{"FCB20E", 77.6192122164696, 3, 8,
		[12]string{"FFF5EB", "FFE1B6", "FFCC7A", "FDB310", "DE9C00", "B57F00", "8E6200", "785200", "5A3D00", "402A00", "2A1B00", "160C00"},
		[12]string{"160C00", "2A1B00", "402A00", "5A3D00", "785200", "8E6200", "B57F00", "DE9C00", "FDB310", "FFCC7A", "FFE1B6", "FFF5EB"}},
	{"AC1458", 37.79851010289377, 7, 4,
		[12]string{"FFF4F5", "FFDDE4", "FFC5D3", "FFA8C0", "FF7FA8", "ED4C88", "C42B6A", "AD1558", "860041", "61002E", "42001D", "26000E"},
		[12]string{"26000E", "42001D", "61002E", "860041", "AD1558", "C42B6A", "ED4C88", "FF7FA8", "FFA8C0", "FFC5D3", "FFDDE4", "FFF4F5"}},
	{"8779D8", 55.870384096817205, 5, 6,
		[12]string{"FAF4FF", "E8E1FF", "D7CEFF", "C3B8FF", "AA9CFE", "8A7CDB", "6B5DBA", "5A4CA7", "42338E", "2E1B79", "1C0069", "0D003F"},
		[12]string{"0D003F", "1C0069", "2E1B79", "42338E", "5A4CA7", "6B5DBA", "8A7CDB", "AA9CFE", "C3B8FF", "D7CEFF", "E8E1FF", "FAF4FF"}},
	{"DEB158", 74.6216683717995, 3, 8,
		[12]string{"FFF5E9", "FFE2AF", "FDCD71", "E8BA60", "CDA24B", "AB832E", "89640F", "755400", "573E00", "3E2B00", "291B00", "160D00"},
		[12]string{"160D00", "291B00", "3E2B00", "573E00", "755400", "89640F", "AB832E", "CDA24B", "E8BA60", "FDCD71", "FFE2AF", "FFF5E9"}},
	{"EA52D8", 60.32429228370965, 5, 6,
		[12]string{"FFF3F8", "FFDBF3", "FFC2EF", "FFA2EC", "FF72EB", "DF48CE", "BA21AD", "A30099", "7B0073", "590053", "3C0038", "22001F"},
		[12]string{"22001F", "3C0038", "590053", "7B0073", "A30099", "BA21AD", "DF48CE", "FF72EB", "FFA2EC", "FFC2EF", "FFDBF3", "FFF3F8"}},
	{"131658", 12.069343306389506, 10, 1,
		[12]string{"F8F5FF", "E4E3FF", "D0D1FF", "B8BCFF", "9FA3EB", "7F83C9", "6064A8", "4F5395", "383B7C", "232667", "101356", "010046"},
		[12]string{"010046", "101356", "232667", "383B7C", "4F5395", "6064A8", "7F83C9", "9FA3EB", "B8BCFF", "D0D1FF", "E4E3FF", "F8F5FF"}},
	{"FF53D8", 63.67570210310447, 4, 7,
		[12]string{"FFF4F7", "FFDCEF", "FFC3E8", "FFA4E1", "FF76DA", "E93FC5", "C210A4", "A7008C", "7E0069", "5B004C", "3E0033", "23001C"},
		[12]string{"23001C", "3E0033", "5B004C", "7E0069", "A7008C", "C210A4", "E93FC5", "FF76DA", "FFA4E1", "FFC3E8", "FFDCEF", "FFF4F7"}},
	{"35AA90", 62.94412862142612, 5, 6,
		[12]string{"D8FFF1", "8BF9DC", "7AE8CB", "65D4B8", "49BBA0", "1C9A81", "007964", "006654", "004C3E", "00352B", "00231B", "00110D"},
		[12]string{"00110D", "00231B", "00352B", "004C3E", "006654", "007964", "1C9A81", "49BBA0", "65D4B8", "7AE8CB", "8BF9DC", "D8FFF1"}},
	{"317FB0", 50.64775641467183, 6, 5,
		[12]string{"F1F7FF", "D0E8FF", "ADDAFF", "82C8FD", "68AFE3", "458FC1", "1C71A1", "005F8C", "004669", "00314B", "002033", "00101C"},
		[12]string{"00101C", "002033", "00314B", "004669", "005F8C", "1C71A1", "458FC1", "68AFE3", "82C8FD", "ADDAFF", "D0E8FF", "F1F7FF"}},
}

func mustHex(t *testing.T, s string) color.NRGBA {
	t.Helper()
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil || len(s) != 6 {
		t.Fatalf("bad hex %q", s)
	}
	return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff}
}

func hexString(c color.NRGBA) string {
	if c.A != 0xff {
		return fmt.Sprintf("%02X%02X%02X/a%02X", c.R, c.G, c.B, c.A)
	}
	return fmt.Sprintf("%02X%02X%02X", c.R, c.G, c.B)
}

func testHCTCustomRamp(t *testing.T) {
	for _, v := range hctVectors {
		in := mustHex(t, v.hex)
		for _, mode := range []struct {
			dark bool
			want [12]string
		}{{false, v.light}, {true, v.dark}} {
			got := CustomRamp(in, mode.dark)
			for i := range got {
				if g := hexString(got[i]); g != mode.want[i] {
					t.Errorf("CustomRamp(#%s, dark=%v)[%d] = %s, want %s", v.hex, mode.dark, i, g, mode.want[i])
				}
			}
		}
	}
}

func testHCTCustomKeyShade(t *testing.T) {
	for _, v := range hctVectors {
		in := mustHex(t, v.hex)
		if g := CustomKeyShade(in, false); g != v.keyLight {
			t.Errorf("CustomKeyShade(#%s, light) = %d, want %d", v.hex, g, v.keyLight)
		}
		if g := CustomKeyShade(in, true); g != v.keyDark {
			t.Errorf("CustomKeyShade(#%s, dark) = %d, want %d", v.hex, g, v.keyDark)
		}
	}
}

func testHCTHexTone(t *testing.T) {
	for _, v := range hctVectors {
		// Go's math.Pow is not V8's fdlibm pow, so the tone can differ in the
		// last ulp. No sRGB value's tone lies within 6e-8 of 66 or of a midpoint
		// between ramp tones, so that never changes a decision.
		if g := HexTone(mustHex(t, v.hex)); math.Abs(g-v.tone) > 1e-12 {
			t.Errorf("HexTone(#%s) = %v, want %v", v.hex, g, v.tone)
		}
	}
}

func testHCTIgnoresAlpha(t *testing.T) {
	c := color.NRGBA{R: 0x4C, G: 0x64, B: 0xA6, A: 0x10}
	o := c
	o.A = 0xff
	if CustomRamp(c, false) != CustomRamp(o, false) || HexTone(c) != HexTone(o) {
		t.Error("alpha changed the ramp or tone")
	}
}

// createPayloadFromHexStrings: four hexes are custom roles with the
// primary's brightness; a legacy string maps column_bg / active_item /
// active_presence / badge, as palettes when they're palette shades; junk
// is refused.
func testImportThemeString(t *testing.T) {
	cur := ThemePresets[0].Theme
	got, ok := ImportThemeString(cur, "#124426, #350d36,#EEB317, #392104")
	if !ok || !got.UseCustomHex || got.Primary.Custom != "#124426" || got.Highlight1.Custom != "#350D36" || got.Important.Custom != "#392104" {
		t.Fatalf("4 hexes: %+v %v", got, ok)
	}
	if got.Brightness < 1 || got.Brightness > 6 || got.SidebarInverted != (got.Brightness > 3) {
		t.Fatalf("brightness %d inverted %v", got.Brightness, got.SidebarInverted)
	}
	legacy := "#3F0E40,#350D36,#1164A3,#FFFFFF,#350D36,#FFFFFF,#2BAC76,#CD2553"
	got, ok = ImportThemeString(cur, legacy)
	if !ok || got.Primary.Custom != "#3F0E40" && got.Primary.Palette == "" || got.Highlight2.Custom == "" && got.Highlight2.Palette == "" {
		t.Fatalf("legacy: %+v %v", got, ok)
	}
	for _, bad := range []string{"", "#12", "#124426,#350D36,#EEB317", "red,green,blue,white", "#GGGGGG,#350D36,#EEB317,#392104"} {
		if _, ok := ImportThemeString(cur, bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	// a palette swatch comes back as that palette
	c := namedRamp("jade", false)[6]
	if p, sh, ok := paletteOfHex(hexOf(c.R, c.G, c.B)); !ok || p != "jade" || sh != "50" {
		t.Fatalf("paletteOfHex %q %q %v", p, sh, ok)
	}
}

func hexOf(r, g, b uint8) string {
	const d = "0123456789ABCDEF"
	return string([]byte{'#', d[r>>4], d[r&15], d[g>>4], d[g&15], d[b>>4], d[b&15]})
}

func testSurpriseTheme(t *testing.T) {
	r := randv2.New(randv2.NewPCG(1, 2))
	for i := 0; i < 50; i++ {
		th := SurpriseTheme(r)
		if !th.UseCustomHex || th.Brightness < 1 || th.Brightness > 6 || th.SidebarInverted != (th.Brightness > 3) || th.Primary.Palette == "" {
			t.Fatalf("%+v", th)
		}
	}
}

// The Custom theme tab's four hexes for Slack's default Aubergine theme in
// light mode (darker sidebars on), as the live dialog shows them
// (2026-11-08).
func TestRoleHexAubergine(t *testing.T) {
	th := DefaultIATheme
	for role, want := range map[string]string{
		"primary": "#611F69", "highlight1": "#F9EDFF", "highlight2": "#4CC894", "important": "#EABDFB",
	} {
		if got := th.RoleHex(role, false); got != want {
			t.Errorf("%s = %s, want %s", role, got, want)
		}
	}
	th.UseCustomHex = true
	th.Primary.Custom = "#123abc"
	if got := th.RoleHex("primary", false); got != "#123ABC" {
		t.Errorf("custom primary = %s", got)
	}
	for in, want := range map[string]string{"#abc": "#AABBCC", "611f69": "#611F69", " #4CC894 ": "#4CC894"} {
		if got, ok := ParseHexColor(in); !ok || got != want {
			t.Errorf("ParseHexColor(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "#12", "#GGGGGG", "#1234567"} {
		if _, ok := ParseHexColor(in); ok {
			t.Errorf("ParseHexColor(%q) accepted", in)
		}
	}
}

// Slack's colours for the chrome (top nav, tab rail), the search pill and
// the sidebar under an account theme, from Slack's own code: the CDN
// build 43167bbd57a5's gantry-v2-vendors zTtO (getThemeVariables,
// getConicGradient, getCustomHexFlatBackgroundShade), iJEa (the custom
// colours' HCT ramps) and the variable sets 858H / qmPJ / lYwo, boot-shared
// zoFo (the Theme component's stylesheet, replicated) and vYdp
// (useInvertedTheme), run in node over the plt ramps of Slack Kit's
// stylesheet. Each value is the token a field paints in Slack, in the
// scope useInvertedTheme gives that surface: the rail's labels and icons
// and the top nav's are .p-tab_rail / .p-top_nav__button
// theme-content-inv-pry, the rail tiles and the search pill
// theme-surf-inv-pry, the sidebar's rows theme-content-inv-sec /
// -inv-pry, theme-surf-inv-ter on hover, theme-base-hgl-1 and
// theme-content-hgl-1 selected, the top nav buttons' :active
// theme-surf-inv-sec (ChromePressed). ChromeHoverTint is theme-surf-inv-pry-hover
// blended over theme-surf-inv-pry (--dt_blend-mode-interaction: multiply,
// lighten in dark mode), the W3C blend's (1-ab)*Cs + ab*B(Cb, Cs).
//
// The root scope's fields are the main pane's: ThemeImp / ThemeImpText
// (theme-base-imp / -content-imp, Activity's unread dots and count
// badges), which Slack's getThemeVariableDefinitions sets from the
// important role only, Accent (theme-base-pry, tab underlines),
// Presence (theme-base-inv-hgl-2) and ThemeInvSec / -InvTer /
// ThemeOtlInvPry (theme-content-inv-sec, -inv-ter and theme-otl-inv-pry:
// the DMs peek's timestamps and rows' rules).
// ChromeBasePry / ChromeContentTer are
// the control strip's :active and --active (theme-base-pry,
// theme-content-ter in the rail's scope), ChromeBasePryHover the
// surf-inv-pry-hover layer blended over that base-pry; SidebarTextTer is
// theme-content-inv-ter, SidebarRule Slack Kit's --sk_foreground_low at
// .13 in the sidebar's scope. The blends take the variable sets' own
// alphas (858H, qmPJ, lYwo).
//
// Not modelled (a known gap): ia_theme's highContrast beyond
// content-inv-pry. Slack's getThemeVariables also swaps in its
// high-contrast shade table (eM) and variable sets there; nothing in
// Slack's client writes the flag.
//
// Slack has no light-or-dark ink choice per colour: the ink is the scope's.
// A light client puts the chrome and rail in the inverted scope (white ink)
// whenever isSidebarInverted(brightness) (brightness > 3), whatever the
// custom colour; its Custom theme picker keeps them apart by setting a
// custom System navigation colour's brightness from its tone
// (getBrightnessFromCustomHex: #FED4BE, tone 88, is shade 10, brightness
// 2), so "karim picker" has the light scope's #1c0901 ink. Slack's Import
// (createPayloadFromHexStrings with four hexes) keeps the brightness of the
// preset the palettes match (Aubergine's 6) instead, and sets
// sidebarInverted = isSidebarInverted(6), which setIaThemePrefByApi keeps
// only on a light client: "karim import" (saved from a dark client, or
// Darker sidebars off since) is Slack's own white chrome ink over the pale
// #f5ccb6 gradient beside a light sidebar; "karim import light save" has
// white sidebar ink over it too. "focus gray" is focus mode's silent
// sidebar theme (K6OQ GRAY), whose control strip button is --active.
var slackInkCases = []struct {
	name            string
	ia              string // ia_theme; "" is no pref (Slack's eD, DefaultIATheme)
	dark            bool
	chrome, sidebar string // useInvertedTheme's scope for "chrome"/"tab-rail" and "sidebar"
	want            map[string]color.NRGBA
}{
	{"karim picker light", `{"primary":{"palette":"aubergine","custom":"#FED4BE"},"highlight1":{"palette":"aubergine"},"highlight2":{"palette":"jade"},"important":{"palette":"aubergine"},"brightness":2,"sidebarInverted":false,"useCustomHex":true}`, false, "light", "light", map[string]color.NRGBA{
		"ChromeText":         hx(0x1c0901),
		"ChromeTextDim":      hxa(0x1c0901, 0xcc),
		"ChromeActive":       hxa(0x1c0901, 0x21),
		"ChromeHover":        hxa(0x1c0901, 0x21),
		"ChromePressed":      hxa(0xffffff, 0xe6),
		"SearchBg":           hxa(0x1c0901, 0x21),
		"SearchText":         hx(0x1c0901),
		"RailBadge":          hx(0x83388a),
		"RailBadgeText":      hx(0xf9edff),
		"SidebarBg":          hxa(0xffffff, 0xe6),
		"SidebarText":        hxa(0x1c0901, 0xcc),
		"SidebarTextUnread":  hx(0x1c0901),
		"SidebarHover":       hxa(0x41281a, 0x21),
		"SidebarActive":      hx(0x611f69),
		"SidebarActiveText":  hx(0xf9edff),
		"SidebarDivider":     hxa(0x41281a, 0x21),
		"SidebarButton":      hxa(0x1c0901, 0x21),
		"Badge":              hx(0x83388a),
		"BadgeText":          hx(0xf9edff),
		"SidebarTextTer":     hxa(0x1c0901, 0x80),
		"ChromeBasePry":      hx(0x573c2c),
		"ChromeContentTer":   hx(0xfff4f0),
		"ChromeSurfInvTer":   hxa(0x41281a, 0x21),
		"ChromeOtlInvPry":    hxa(0x41281a, 0x21),
		"ThemeImp":           hx(0x83388a),
		"ThemeImpText":       hx(0xf9edff),
		"ThemeInvSec":        hxa(0x1c0901, 0xcc),
		"ThemeInvTer":        hxa(0x1c0901, 0x80),
		"ThemeOtlInvPry":     hxa(0x41281a, 0x21),
		"Accent":             hx(0x573c2c),
		"Presence":           hx(0x20a271),
		"ChromeHoverTint":    hxa(0x190801, 0x38),
		"ChromeBasePryHover": hx(0x462f22),
		"SidebarRule":        hxa(0x1d1c1d, 0x21),
		"ChromeA":            hx(0xf5ccb6),
		"ChromeB":            hx(0xeabdfb),
	}},
	{"karim picker dark", `{"primary":{"palette":"aubergine","custom":"#FED4BE"},"highlight1":{"palette":"aubergine"},"highlight2":{"palette":"jade"},"important":{"palette":"aubergine"},"brightness":2,"sidebarInverted":false,"useCustomHex":true}`, true, "dark", "dark", map[string]color.NRGBA{
		"ChromeText":         hx(0xf8f8f8),
		"ChromeTextDim":      hxa(0xffdfcf, 0xcc),
		"ChromeActive":       hxa(0xfff4f0, 0x40),
		"ChromeHover":        hxa(0xfff4f0, 0x40),
		"ChromePressed":      hxa(0x101214, 0x99),
		"SearchBg":           hxa(0xfff4f0, 0x40),
		"SearchText":         hx(0xf8f8f8),
		"RailBadge":          hx(0xcfa1de),
		"RailBadgeText":      hx(0x200221),
		"SidebarBg":          hxa(0x101214, 0x99),
		"SidebarText":        hxa(0xffdfcf, 0xcc),
		"SidebarTextUnread":  hx(0xf8f8f8),
		"SidebarHover":       hxa(0xfff4f0, 0x14),
		"SidebarActive":      hx(0x7d3986),
		"SidebarActiveText":  hx(0xefe1f5),
		"SidebarDivider":     hxa(0xfff4f0, 0x38),
		"SidebarButton":      hxa(0xfff4f0, 0x40),
		"Badge":              hx(0xcfa1de),
		"BadgeText":          hx(0x200221),
		"SidebarTextTer":     hxa(0xffdfcf, 0x99),
		"ChromeBasePry":      hx(0xffdfcf),
		"ChromeContentTer":   hx(0x1c0901),
		"ChromeSurfInvTer":   hxa(0xfff4f0, 0x14),
		"ChromeOtlInvPry":    hxa(0xfff4f0, 0x38),
		"ThemeImp":           hx(0xcfa1de),
		"ThemeImpText":       hx(0x200221),
		"ThemeInvSec":        hxa(0xffdfcf, 0xcc),
		"ThemeInvTer":        hxa(0xffdfcf, 0x99),
		"ThemeOtlInvPry":     hxa(0xfff4f0, 0x38),
		"Accent":             hx(0xffdfcf),
		"Presence":           hx(0x3daa7c),
		"ChromeHoverTint":    hxa(0xfff4f0, 0x14),
		"ChromeBasePryHover": hx(0xffe1d2),
		"SidebarRule":        hxa(0xe8e8e8, 0x21),
		"ChromeA":            hx(0x41281a),
		"ChromeB":            hx(0x200221),
	}},
	{"karim import light", `{"primary":{"palette":"aubergine","custom":"#FED4BE"},"highlight1":{"palette":"aubergine","custom":"#611F69"},"highlight2":{"palette":"jade","custom":"#2EB67D"},"important":{"palette":"aubergine","custom":"#E01E5A"},"brightness":6,"sidebarInverted":false,"useCustomHex":true}`, false, "inverted", "light", map[string]color.NRGBA{
		"ChromeText":         hx(0xffffff),
		"ChromeTextDim":      hxa(0xffdfcf, 0xe6),
		"ChromeActive":       hxa(0xfff4f0, 0x40),
		"ChromeHover":        hxa(0xfff4f0, 0x40),
		"ChromePressed":      hxa(0xfff4f0, 0x1c),
		"SearchBg":           hxa(0xfff4f0, 0x40),
		"SearchText":         hx(0xffffff),
		"RailBadge":          hx(0xe01e5a),
		"RailBadgeText":      hx(0xfff4f4),
		"SidebarBg":          hxa(0xffffff, 0xe6),
		"SidebarText":        hxa(0x1c0901, 0xcc),
		"SidebarTextUnread":  hx(0x1c0901),
		"SidebarHover":       hxa(0x41281a, 0x21),
		"SidebarActive":      hx(0x611f69),
		"SidebarActiveText":  hx(0xfff3fa),
		"SidebarDivider":     hxa(0x41281a, 0x21),
		"SidebarButton":      hxa(0x1c0901, 0x21),
		"Badge":              hx(0xe01e5a),
		"BadgeText":          hx(0xfff4f4),
		"SidebarTextTer":     hxa(0x1c0901, 0x80),
		"ChromeBasePry":      hx(0xfff4f0),
		"ChromeContentTer":   hx(0x1c0901),
		"ChromeSurfInvTer":   hxa(0xfff4f0, 0x14),
		"ChromeOtlInvPry":    hxa(0xfff4f0, 0x38),
		"ThemeImp":           hx(0xe01e5a),
		"ThemeImpText":       hx(0xfff4f4),
		"ThemeInvSec":        hxa(0x1c0901, 0xcc),
		"ThemeInvTer":        hxa(0x1c0901, 0x80),
		"ThemeOtlInvPry":     hxa(0x41281a, 0x21),
		"Accent":             hx(0x573c2c),
		"Presence":           hx(0x2eb67d),
		"ChromeHoverTint":    hxa(0x573b2b, 0x14),
		"ChromeBasePryHover": hx(0xf2e5e0),
		"SidebarRule":        hxa(0x1d1c1d, 0x21),
		"ChromeA":            hx(0xf5ccb6),
		"ChromeB":            hx(0xda8dde),
	}},
	{"karim import dark", `{"primary":{"palette":"aubergine","custom":"#FED4BE"},"highlight1":{"palette":"aubergine","custom":"#611F69"},"highlight2":{"palette":"jade","custom":"#2EB67D"},"important":{"palette":"aubergine","custom":"#E01E5A"},"brightness":6,"sidebarInverted":false,"useCustomHex":true}`, true, "dark", "dark", map[string]color.NRGBA{
		"ChromeText":         hx(0xf8f8f8),
		"ChromeTextDim":      hxa(0xffdfcf, 0xcc),
		"ChromeActive":       hxa(0xfff4f0, 0x40),
		"ChromeHover":        hxa(0xfff4f0, 0x40),
		"ChromePressed":      hxa(0x101214, 0x99),
		"SearchBg":           hxa(0xfff4f0, 0x40),
		"SearchText":         hx(0xf8f8f8),
		"RailBadge":          hx(0xe01e5a),
		"RailBadgeText":      hx(0xfff4f4),
		"SidebarBg":          hxa(0x101214, 0x99),
		"SidebarText":        hxa(0xffdfcf, 0xcc),
		"SidebarTextUnread":  hx(0xf8f8f8),
		"SidebarHover":       hxa(0xfff4f0, 0x14),
		"SidebarActive":      hx(0x611f69),
		"SidebarActiveText":  hx(0xfff3fa),
		"SidebarDivider":     hxa(0xfff4f0, 0x38),
		"SidebarButton":      hxa(0xfff4f0, 0x40),
		"Badge":              hx(0xe01e5a),
		"BadgeText":          hx(0xfff4f4),
		"SidebarTextTer":     hxa(0xffdfcf, 0x99),
		"ChromeBasePry":      hx(0xffdfcf),
		"ChromeContentTer":   hx(0x1c0901),
		"ChromeSurfInvTer":   hxa(0xfff4f0, 0x14),
		"ChromeOtlInvPry":    hxa(0xfff4f0, 0x38),
		"ThemeImp":           hx(0xe01e5a),
		"ThemeImpText":       hx(0xfff4f4),
		"ThemeInvSec":        hxa(0xffdfcf, 0xcc),
		"ThemeInvTer":        hxa(0xffdfcf, 0x99),
		"ThemeOtlInvPry":     hxa(0xfff4f0, 0x38),
		"Accent":             hx(0xffdfcf),
		"Presence":           hx(0x2eb67d),
		"ChromeHoverTint":    hxa(0xfff4f0, 0x14),
		"ChromeBasePryHover": hx(0xffe1d2),
		"SidebarRule":        hxa(0xe8e8e8, 0x21),
		"ChromeA":            hx(0x41281a),
		"ChromeB":            hx(0x200025),
	}},
	{"dark custom light", `{"primary":{"palette":"aubergine","custom":"#4A154B"},"highlight1":{"palette":"aubergine"},"highlight2":{"palette":"jade"},"important":{"palette":"aubergine"},"brightness":5,"sidebarInverted":true,"useCustomHex":true}`, false, "inverted", "inverted", map[string]color.NRGBA{
		"ChromeText":         hx(0xffffff),
		"ChromeTextDim":      hxa(0xffdbf8, 0xe6),
		"ChromeActive":       hxa(0xfff3f9, 0x40),
		"ChromeHover":        hxa(0xfff3f9, 0x40),
		"ChromePressed":      hxa(0xfff3f9, 0x1c),
		"SearchBg":           hxa(0xfff3f9, 0x40),
		"SearchText":         hx(0xffffff),
		"RailBadge":          hx(0xeabdfb),
		"RailBadgeText":      hx(0x39063a),
		"SidebarBg":          hxa(0xfff3f9, 0x1c),
		"SidebarText":        hxa(0xffdbf8, 0xe6),
		"SidebarTextUnread":  hx(0xffffff),
		"SidebarHover":       hxa(0xfff3f9, 0x14),
		"SidebarActive":      hx(0xf9edff),
		"SidebarActiveText":  hx(0x39063a),
		"SidebarDivider":     hxa(0xfff3f9, 0x38),
		"SidebarButton":      hxa(0xfff3f9, 0x40),
		"Badge":              hx(0xeabdfb),
		"BadgeText":          hx(0x39063a),
		"SidebarTextTer":     hxa(0xfff3f9, 0x99),
		"ChromeBasePry":      hx(0xfff3f9),
		"ChromeContentTer":   hx(0x210023),
		"ChromeSurfInvTer":   hxa(0xfff3f9, 0x14),
		"ChromeOtlInvPry":    hxa(0xfff3f9, 0x38),
		"ThemeImp":           hx(0x83388a),
		"ThemeImpText":       hx(0xf9edff),
		"ThemeInvSec":        hxa(0x210023, 0xcc),
		"ThemeInvTer":        hxa(0x210023, 0x80),
		"ThemeOtlInvPry":     hxa(0x4d184e, 0x21),
		"Accent":             hx(0x642d63),
		"Presence":           hx(0x20a271),
		"ChromeHoverTint":    hxa(0x642c62, 0x14),
		"ChromeBasePryHover": hx(0xf3e3ed),
		"SidebarRule":        hxa(0xe8e8e8, 0x21),
		"ChromeA":            hx(0x4d184e),
		"ChromeB":            hx(0x4a154b),
	}},
	{"dark custom dark", `{"primary":{"palette":"aubergine","custom":"#4A154B"},"highlight1":{"palette":"aubergine"},"highlight2":{"palette":"jade"},"important":{"palette":"aubergine"},"brightness":5,"sidebarInverted":true,"useCustomHex":true}`, true, "dark", "dark", map[string]color.NRGBA{
		"ChromeText":         hx(0xf8f8f8),
		"ChromeTextDim":      hxa(0xffdbf8, 0xcc),
		"ChromeActive":       hxa(0xfff3f9, 0x40),
		"ChromeHover":        hxa(0xfff3f9, 0x40),
		"ChromePressed":      hxa(0x101214, 0x99),
		"SearchBg":           hxa(0xfff3f9, 0x40),
		"SearchText":         hx(0xf8f8f8),
		"RailBadge":          hx(0xcfa1de),
		"RailBadgeText":      hx(0x200221),
		"SidebarBg":          hxa(0x101214, 0x99),
		"SidebarText":        hxa(0xffdbf8, 0xcc),
		"SidebarTextUnread":  hx(0xf8f8f8),
		"SidebarHover":       hxa(0xfff3f9, 0x14),
		"SidebarActive":      hx(0x7d3986),
		"SidebarActiveText":  hx(0xefe1f5),
		"SidebarDivider":     hxa(0xfff3f9, 0x38),
		"SidebarButton":      hxa(0xfff3f9, 0x40),
		"Badge":              hx(0xcfa1de),
		"BadgeText":          hx(0x200221),
		"SidebarTextTer":     hxa(0xffdbf8, 0x99),
		"ChromeBasePry":      hx(0xffdbf8),
		"ChromeContentTer":   hx(0x210023),
		"ChromeSurfInvTer":   hxa(0xfff3f9, 0x14),
		"ChromeOtlInvPry":    hxa(0xfff3f9, 0x38),
		"ThemeImp":           hx(0xcfa1de),
		"ThemeImpText":       hx(0x200221),
		"ThemeInvSec":        hxa(0xffdbf8, 0xcc),
		"ThemeInvTer":        hxa(0xffdbf8, 0x99),
		"ThemeOtlInvPry":     hxa(0xfff3f9, 0x38),
		"Accent":             hx(0xffdbf8),
		"Presence":           hx(0x3daa7c),
		"ChromeHoverTint":    hxa(0xfff3f9, 0x14),
		"ChromeBasePryHover": hx(0xffddf8),
		"SidebarRule":        hxa(0xe8e8e8, 0x21),
		"ChromeA":            hx(0x4d184e),
		"ChromeB":            hx(0x200221),
	}},
	{"karim import light save", `{"primary":{"palette":"aubergine","custom":"#FED4BE"},"highlight1":{"palette":"aubergine","custom":"#611F69"},"highlight2":{"palette":"jade","custom":"#2EB67D"},"important":{"palette":"aubergine","custom":"#E01E5A"},"brightness":6,"sidebarInverted":true,"useCustomHex":true}`, false, "inverted", "inverted", map[string]color.NRGBA{
		"ChromeText":         hx(0xffffff),
		"ChromeTextDim":      hxa(0xffdfcf, 0xe6),
		"ChromeActive":       hxa(0xfff4f0, 0x40),
		"ChromeHover":        hxa(0xfff4f0, 0x40),
		"ChromePressed":      hxa(0xfff4f0, 0x1c),
		"SearchBg":           hxa(0xfff4f0, 0x40),
		"SearchText":         hx(0xffffff),
		"RailBadge":          hx(0xe01e5a),
		"RailBadgeText":      hx(0xfff4f4),
		"SidebarBg":          hxa(0xfff4f0, 0x1c),
		"SidebarText":        hxa(0xffdfcf, 0xe6),
		"SidebarTextUnread":  hx(0xffffff),
		"SidebarHover":       hxa(0xfff4f0, 0x14),
		"SidebarActive":      hx(0x611f69),
		"SidebarActiveText":  hx(0xfff3fa),
		"SidebarDivider":     hxa(0xfff4f0, 0x38),
		"SidebarButton":      hxa(0xfff4f0, 0x40),
		"Badge":              hx(0xe01e5a),
		"BadgeText":          hx(0xfff4f4),
		"SidebarTextTer":     hxa(0xfff4f0, 0x99),
		"ChromeBasePry":      hx(0xfff4f0),
		"ChromeContentTer":   hx(0x1c0901),
		"ChromeSurfInvTer":   hxa(0xfff4f0, 0x14),
		"ChromeOtlInvPry":    hxa(0xfff4f0, 0x38),
		"ThemeImp":           hx(0xe01e5a),
		"ThemeImpText":       hx(0xfff4f4),
		"ThemeInvSec":        hxa(0x1c0901, 0xcc),
		"ThemeInvTer":        hxa(0x1c0901, 0x80),
		"ThemeOtlInvPry":     hxa(0x41281a, 0x21),
		"Accent":             hx(0x573c2c),
		"Presence":           hx(0x2eb67d),
		"ChromeHoverTint":    hxa(0x573b2b, 0x14),
		"ChromeBasePryHover": hx(0xf2e5e0),
		"SidebarRule":        hxa(0xe8e8e8, 0x21),
		"ChromeA":            hx(0xf5ccb6),
		"ChromeB":            hx(0xda8dde),
	}},
	{"ochin light", `{"primary":{"palette":"ocean"},"highlight1":{"palette":"ocean"},"highlight2":{"palette":"cilantro"},"important":{"palette":"mojito"},"brightness":5,"sidebarInverted":false,"useCustomHex":false}`, false, "inverted", "light", map[string]color.NRGBA{
		"ChromeText":         hx(0xffffff),
		"ChromeTextDim":      hxa(0xc2e6fd, 0xe6),
		"ChromeActive":       hxa(0xe6f5fe, 0x40),
		"ChromeHover":        hxa(0xe6f5fe, 0x40),
		"ChromePressed":      hxa(0xe6f5fe, 0x1c),
		"SearchBg":           hxa(0xe6f5fe, 0x40),
		"SearchText":         hx(0xffffff),
		"RailBadge":          hx(0x87dc9b),
		"RailBadgeText":      hx(0x004522),
		"SidebarBg":          hxa(0xffffff, 0xe6),
		"SidebarText":        hxa(0x122a59, 0xcc),
		"SidebarTextUnread":  hx(0x122a59),
		"SidebarHover":       hxa(0x0b4c8c, 0x21),
		"SidebarActive":      hx(0x0b4c8c),
		"SidebarActiveText":  hx(0xe6f5fe),
		"SidebarDivider":     hxa(0x0b4c8c, 0x21),
		"SidebarButton":      hxa(0x122a59, 0x21),
		"Badge":              hx(0x1a8343),
		"BadgeText":          hx(0xe9ffec),
		"SidebarTextTer":     hxa(0x122a59, 0x80),
		"ChromeBasePry":      hx(0xe6f5fe),
		"ChromeContentTer":   hx(0x122a59),
		"ChromeSurfInvTer":   hxa(0xe6f5fe, 0x14),
		"ChromeOtlInvPry":    hxa(0xe6f5fe, 0x38),
		"ThemeImp":           hx(0x1a8343),
		"ThemeImpText":       hx(0xe9ffec),
		"ThemeInvSec":        hxa(0x122a59, 0xcc),
		"ThemeInvTer":        hxa(0x122a59, 0x80),
		"ThemeOtlInvPry":     hxa(0x0b4c8c, 0x21),
		"Accent":             hx(0x1264a3),
		"Presence":           hx(0x379e15),
		"ChromeHoverTint":    hxa(0x1263a3, 0x14),
		"ChromeBasePryHover": hx(0xd5e9f7),
		"SidebarRule":        hxa(0x1d1c1d, 0x21),
		"ChromeA":            hx(0x1264a3),
		"ChromeB":            hx(0x093a73),
	}},
	{"focus gray light", `{"primary":{"palette":"gray"},"highlight1":{"palette":"gray"},"highlight2":{"palette":"mojito"},"important":{"palette":"gray"},"brightness":6,"sidebarInverted":true,"useCustomHex":false}`, false, "inverted", "inverted", map[string]color.NRGBA{
		"ChromeText":         hx(0xffffff),
		"ChromeTextDim":      hxa(0xeaeaea, 0xe6),
		"ChromeActive":       hxa(0xf8f8f8, 0x40),
		"ChromeHover":        hxa(0xf8f8f8, 0x40),
		"ChromePressed":      hxa(0xf8f8f8, 0x1c),
		"SearchBg":           hxa(0xf8f8f8, 0x40),
		"SearchText":         hx(0xffffff),
		"RailBadge":          hx(0xcbcccf),
		"RailBadgeText":      hx(0x1d1c1d),
		"SidebarBg":          hxa(0xf8f8f8, 0x1c),
		"SidebarText":        hxa(0xeaeaea, 0xe6),
		"SidebarTextUnread":  hx(0xffffff),
		"SidebarHover":       hxa(0xf8f8f8, 0x14),
		"SidebarActive":      hx(0xf8f8f8),
		"SidebarActiveText":  hx(0x1d1c1d),
		"SidebarDivider":     hxa(0xf8f8f8, 0x38),
		"SidebarButton":      hxa(0xf8f8f8, 0x40),
		"Badge":              hx(0xcbcccf),
		"BadgeText":          hx(0x1d1c1d),
		"SidebarTextTer":     hxa(0xf8f8f8, 0x99),
		"ChromeBasePry":      hx(0xf8f8f8),
		"ChromeContentTer":   hx(0x1d1c1d),
		"ChromeSurfInvTer":   hxa(0xf8f8f8, 0x14),
		"ChromeOtlInvPry":    hxa(0xf8f8f8, 0x38),
		"ThemeImp":           hx(0x454447),
		"ThemeImpText":       hx(0xf8f8f8),
		"ThemeInvSec":        hxa(0x1d1c1d, 0xcc),
		"ThemeInvTer":        hxa(0x1d1c1d, 0x80),
		"ThemeOtlInvPry":     hxa(0x333133, 0x21),
		"Accent":             hx(0x454447),
		"Presence":           hx(0x2fa659),
		"ChromeHoverTint":    hxa(0x454447, 0x14),
		"ChromeBasePryHover": hx(0xeae9ea),
		"SidebarRule":        hxa(0xe8e8e8, 0x21),
		"ChromeA":            hx(0x262426),
		"ChromeB":            hx(0x1d1c1d),
	}},
	{"focus gray dark", `{"primary":{"palette":"gray"},"highlight1":{"palette":"gray"},"highlight2":{"palette":"mojito"},"important":{"palette":"gray"},"brightness":6,"sidebarInverted":true,"useCustomHex":false}`, true, "dark", "dark", map[string]color.NRGBA{
		"ChromeText":         hx(0xf8f8f8),
		"ChromeTextDim":      hxa(0xe0e0e0, 0xcc),
		"ChromeActive":       hxa(0xf8f8f8, 0x40),
		"ChromeHover":        hxa(0xf8f8f8, 0x40),
		"ChromePressed":      hxa(0x101214, 0x99),
		"SearchBg":           hxa(0xf8f8f8, 0x40),
		"SearchText":         hx(0xf8f8f8),
		"RailBadge":          hx(0xb9babd),
		"RailBadgeText":      hx(0x101214),
		"SidebarBg":          hxa(0x101214, 0x99),
		"SidebarText":        hxa(0xe0e0e0, 0xcc),
		"SidebarTextUnread":  hx(0xf8f8f8),
		"SidebarHover":       hxa(0xf8f8f8, 0x14),
		"SidebarActive":      hx(0x414549),
		"SidebarActiveText":  hx(0xf8f8f8),
		"SidebarDivider":     hxa(0xf8f8f8, 0x38),
		"SidebarButton":      hxa(0xf8f8f8, 0x40),
		"Badge":              hx(0xb9babd),
		"BadgeText":          hx(0x101214),
		"SidebarTextTer":     hxa(0xe0e0e0, 0x99),
		"ChromeBasePry":      hx(0xe0e0e0),
		"ChromeContentTer":   hx(0x101214),
		"ChromeSurfInvTer":   hxa(0xf8f8f8, 0x14),
		"ChromeOtlInvPry":    hxa(0xf8f8f8, 0x38),
		"ThemeImp":           hx(0xb9babd),
		"ThemeImpText":       hx(0x101214),
		"ThemeInvSec":        hxa(0xe0e0e0, 0xcc),
		"ThemeInvTer":        hxa(0xe0e0e0, 0x99),
		"ThemeOtlInvPry":     hxa(0xf8f8f8, 0x38),
		"Accent":             hx(0xe0e0e0),
		"Presence":           hx(0x4dad68),
		"ChromeHoverTint":    hxa(0xf8f8f8, 0x14),
		"ChromeBasePryHover": hx(0xe2e2e2),
		"SidebarRule":        hxa(0xe8e8e8, 0x21),
		"ChromeA":            hx(0x212428),
		"ChromeB":            hx(0x101214),
	}},
	{"default light", ``, false, "inverted", "inverted", map[string]color.NRGBA{
		"ChromeText":         hx(0xffffff),
		"ChromeTextDim":      hxa(0xf6e4ff, 0xe6),
		"ChromeActive":       hxa(0xf9edff, 0x40),
		"ChromeHover":        hxa(0xf9edff, 0x40),
		"ChromePressed":      hxa(0xf9edff, 0x1c),
		"SearchBg":           hxa(0xf9edff, 0x40),
		"SearchText":         hx(0xffffff),
		"RailBadge":          hx(0xeabdfb),
		"RailBadgeText":      hx(0x39063a),
		"SidebarBg":          hxa(0xf9edff, 0x1c),
		"SidebarText":        hxa(0xf6e4ff, 0xe6),
		"SidebarTextUnread":  hx(0xffffff),
		"SidebarHover":       hxa(0xf9edff, 0x14),
		"SidebarActive":      hx(0xf9edff),
		"SidebarActiveText":  hx(0x39063a),
		"SidebarDivider":     hxa(0xf9edff, 0x38),
		"SidebarButton":      hxa(0xf9edff, 0x40),
		"Badge":              hx(0xeabdfb),
		"BadgeText":          hx(0x39063a),
		"SidebarTextTer":     hxa(0xf9edff, 0x99),
		"ChromeBasePry":      hx(0xf9edff),
		"ChromeContentTer":   hx(0x39063a),
		"ChromeSurfInvTer":   hxa(0xf9edff, 0x14),
		"ChromeOtlInvPry":    hxa(0xf9edff, 0x38),
		"ThemeImp":           hx(0x83388a),
		"ThemeImpText":       hx(0xf9edff),
		"ThemeInvSec":        hxa(0x39063a, 0xcc),
		"ThemeInvTer":        hxa(0x39063a, 0x80),
		"ThemeOtlInvPry":     hxa(0x611f69, 0x21),
		"Accent":             hx(0x83388a),
		"Presence":           hx(0x20a271),
		"ChromeHoverTint":    hxa(0x82378a, 0x14),
		"ChromeBasePryHover": hx(0xefdef6),
		"SidebarRule":        hxa(0xe8e8e8, 0x21),
		"ChromeA":            hx(0x4a154b),
		"ChromeB":            hx(0x39063a),
	}},
	{"default dark", ``, true, "dark", "dark", map[string]color.NRGBA{
		"ChromeText":         hx(0xf8f8f8),
		"ChromeTextDim":      hxa(0xe3ceeb, 0xcc),
		"ChromeActive":       hxa(0xefe1f5, 0x40),
		"ChromeHover":        hxa(0xefe1f5, 0x40),
		"ChromePressed":      hxa(0x101214, 0x99),
		"SearchBg":           hxa(0xefe1f5, 0x40),
		"SearchText":         hx(0xf8f8f8),
		"RailBadge":          hx(0xcfa1de),
		"RailBadgeText":      hx(0x200221),
		"SidebarBg":          hxa(0x101214, 0x99),
		"SidebarText":        hxa(0xe3ceeb, 0xcc),
		"SidebarTextUnread":  hx(0xf8f8f8),
		"SidebarHover":       hxa(0xefe1f5, 0x14),
		"SidebarActive":      hx(0x7d3986),
		"SidebarActiveText":  hx(0xefe1f5),
		"SidebarDivider":     hxa(0xefe1f5, 0x38),
		"SidebarButton":      hxa(0xefe1f5, 0x40),
		"Badge":              hx(0xcfa1de),
		"BadgeText":          hx(0x200221),
		"SidebarTextTer":     hxa(0xe3ceeb, 0x99),
		"ChromeBasePry":      hx(0xe3ceeb),
		"ChromeContentTer":   hx(0x200221),
		"ChromeSurfInvTer":   hxa(0xefe1f5, 0x14),
		"ChromeOtlInvPry":    hxa(0xefe1f5, 0x38),
		"ThemeImp":           hx(0xcfa1de),
		"ThemeImpText":       hx(0x200221),
		"ThemeInvSec":        hxa(0xe3ceeb, 0xcc),
		"ThemeInvTer":        hxa(0xe3ceeb, 0x99),
		"ThemeOtlInvPry":     hxa(0xefe1f5, 0x38),
		"Accent":             hx(0xe3ceeb),
		"Presence":           hx(0x3daa7c),
		"ChromeHoverTint":    hxa(0xefe1f5, 0x14),
		"ChromeBasePryHover": hx(0xe4d0ec),
		"SidebarRule":        hxa(0xe8e8e8, 0x21),
		"ChromeA":            hx(0x431349),
		"ChromeB":            hx(0x200221),
	}},
}

func inkScope(inverted, dark bool) string {
	switch {
	case inverted:
		return "inverted"
	case dark:
		return "dark"
	}
	return "light"
}

func inkHex(c color.NRGBA) string {
	if c.A == 0xff {
		return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
	}
	return fmt.Sprintf("#%02x%02x%02x%02x", c.R, c.G, c.B, c.A)
}

// The palette Clack draws the chrome and sidebar from (the mode's palette
// with the account theme applied) holds Slack's colours: the ink of the
// rail, the top nav and the sidebar, their hover, active and selected
// fills, the badges and the window gradient, for Karim's custom colour as
// Slack's picker and Slack's import store it, a dark custom colour, Ochin
// (a light sidebar beside an inverted rail) and the default theme, in
// light and dark mode.
func TestThemeInkMatchesSlack(t *testing.T) {
	for _, c := range slackInkCases {
		t.Run(c.name, func(t *testing.T) {
			th := DefaultIATheme
			if c.ia != "" {
				th = mustTheme(t, c.ia)
			}
			if got := inkScope(th.InvertedChrome(c.dark), c.dark); got != c.chrome {
				t.Errorf("chrome scope %s, Slack %s", got, c.chrome)
			}
			if got := inkScope(th.InvertedSidebar(c.dark), c.dark); got != c.sidebar {
				t.Errorf("sidebar scope %s, Slack %s", got, c.sidebar)
			}
			p := LightPalette
			if c.dark {
				p = DarkPalette
			}
			ApplyIATheme(&p, th, c.dark, true)
			for _, k := range slices.Sorted(maps.Keys(c.want)) {
				get := accountFields[k]
				if get == nil {
					t.Errorf("%s: not a palette field the account theme drives (Slack %s)", k, inkHex(c.want[k]))
					continue
				}
				got := *get(&p)
				if base := LightPalette; got.A == 0 {
					if c.dark {
						base = DarkPalette
					}
					if *get(&base) == (color.NRGBA{}) {
						// a field the palette leaves unset (ThemeImp, the
						// root scope's ThemeInv*): the default theme's
						// value, which the views keep as their own
						// (palette.go)
						got = CachedFields(DefaultIATheme, c.dark, true)[k]
					}
				}
				if got != c.want[k] {
					t.Errorf("%s = %s, Slack %s", k, inkHex(got), inkHex(c.want[k]))
				}
			}
		})
	}
}

// A stylesheet's --sk_foreground_low recolours the sidebar's rules where
// it reaches them: in dark mode, in a light sidebar scope and declared on
// .p-view_contents--sidebar itself. A light client's inverted scope
// redeclares the variable, so a root override leaves its rules alone.
func TestSidebarRuleFollowsSheets(t *testing.T) {
	want := color.NRGBA{R: 0x80, G: 0x10, B: 0x10, A: 0x21}
	tk := fakeTokens{"rgba(var(--sk_foreground_low),0.13)": want, "var(--sk_foreground_low)": want} // the sheet declares it
	dark := DarkPalette
	ApplyTokens(&dark, tk, true)
	if dark.SidebarRule != want {
		t.Errorf("dark: SidebarRule %s, the sheet's %s", inkHex(dark.SidebarRule), inkHex(want))
	}
	inverted := LightPalette // Slack's default theme: the inverted sidebar scope
	ApplyTokens(&inverted, tk, false)
	if inverted.SidebarRule != LightPalette.SidebarRule {
		t.Errorf("light, inverted sidebar: SidebarRule %s; the scope's own %s", inkHex(inverted.SidebarRule), inkHex(LightPalette.SidebarRule))
	}
	lightSide := LightPalette
	ApplyIATheme(&lightSide, mustTheme(t, slackInkCases[0].ia), false, true) // karim picker: a light sidebar
	ApplyTokens(&lightSide, tk, false)
	if lightSide.SidebarRule != want {
		t.Errorf("light sidebar scope: SidebarRule %s, the sheet's %s", inkHex(lightSide.SidebarRule), inkHex(want))
	}
	own := LightPalette
	ApplySidebarTokens(&own, tk)
	if own.SidebarRule != want {
		t.Errorf("declared on the sidebar: SidebarRule %s, the sheet's %s", inkHex(own.SidebarRule), inkHex(want))
	}
}
