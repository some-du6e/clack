// Package theme holds yoloslack's look: the Slack 2026 light and dark
// palettes, the embedded Lato typeface, metric constants and small drawing
// helpers shared by every UI package.
//
// A *Theme is used only on the UI goroutine (text.Shaper is not safe for
// concurrent use).
package theme

import (
	"image"
	"image/color"
	"math"
	"sync"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/font/opentype"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"golang.org/x/image/math/fixed"

	"github.com/some-du6e/clack/assets/fonts"
)

// Typeface is the UI font: Family (the embedded Lato, or the font chosen
// in Preferences > Appearance, uifont.go), then ExtFamily for the glyphs
// only its unicode-range companions have. Family is not "Lato" so that a
// system-installed Lato (Ubuntu's fonts-lato, a different build) can never
// win the family match: Gio's font map lists system fonts before the
// embedded collection, so with the plain name every label rendered with
// the system files (and parsed them into the heap). KeysFamily, last,
// draws the Mac key symbols (⌃⌥⇧⌘) the UI font lacks (keysface.go).
const Typeface font.Typeface = Family + ", " + ExtFamily + ", " + ExtFamily + "2, " + KeysFamily

// Font weights in Gio units (CSS weight minus 400).
const (
	Light   = font.Light  // 300
	Regular = font.Normal // 400
	Bold    = font.Bold   // 700
	Black   = font.Black  // 900
	Medium  = font.Medium // 500, rendered with the nearest Lato face
	Semi    = font.SemiBold
)

// Theme is the shared look. Swap palettes with SetDark; everything reads
// colors through t.C each frame so a toggle repaints instantly.
type Theme struct {
	Dark bool
	// Chrome is set by the ui root while it draws the aubergine chrome
	// (top nav, rail, sidebar): light text there needs a different fade
	// than light text on the dark-mode main pane (see lightTextColor).
	Chrome bool
	C      Palette
	Shaper *text.Shaper
	// textScale is the last SetTextScale (tracking.go), given to shapers
	// SetShapers installs later.
	textScale float32
	// Images, when set (the ui root sets the app's imgcache), lets labels
	// draw unicode emoji as Slack CDN images.
	Images EmojiImages
	// EmojiStyle is the emoji set, "apple" or "google"; "" (the app's) is
	// Slack's for this platform (emoji.Style: Apple's only on macOS).
	EmojiStyle string

	// Restyle, when set, adjusts each freshly selected palette before
	// Flatten: the ui root lays the stylesheets' design tokens (Slick
	// themes, user CSS) over it. See tokens.go.
	Restyle func(t *Theme, p *Palette)
	// Tokens are the active stylesheets' root design tokens, set by
	// Restyle (nil: no sheet overrides one). Packages with their own
	// palettes (views, richview) map them too; Gen says when to rebuild.
	Tokens Tokens
	// Gen increases whenever the mode, C or Tokens change (cache key for
	// palettes derived from the theme).
	Gen     uint64
	genInit bool

	shapers    [2]*text.Shaper // light, dark (may be the same shaper)
	shaperDark bool
}

var (
	parseMu sync.Mutex
	parsed  = map[*byte]font.Face{}
)

func parseFace(b []byte) font.Face {
	parseMu.Lock()
	f, ok := parsed[&b[0]]
	parseMu.Unlock()
	if ok {
		return f
	}
	face, err := opentype.Parse(b) // outside the lock: faces parse in parallel
	if err != nil {
		panic("theme: bad embedded font: " + err.Error())
	}
	parseMu.Lock()
	defer parseMu.Unlock()
	if f, ok := parsed[&b[0]]; ok {
		return f // a concurrent parse won; keep one Face per font
	}
	parsed[&b[0]] = face
	return face
}

// FacesFor returns the Lato collection (the same for both modes; text
// weight is matched to Chrome with the Embolden stroke instead).
func FacesFor(dark bool) []font.FontFace {
	var (
		lato, keys, mono []font.FontFace
		emojiSlot        font.Face
		wg               sync.WaitGroup
	)
	wg.Add(4)
	go func() { defer wg.Done(); lato = latoFaces() }()
	go func() { defer wg.Done(); keys = keysFaces() }()
	go func() { defer wg.Done(); mono = MonoFaces() }()
	go func() { defer wg.Done(); emojiSlot = parseFace(emojiSlotTTF) }()
	wg.Wait()
	out := make([]font.FontFace, 0, len(lato)+len(keys)+len(mono)+1)
	out = append(out, lato...)
	out = append(out, keys...)
	// after Lato: the first face is the shaper's default. The emoji slot
	// face goes last (slotIndex reads its index from the collection).
	out = append(out, mono...)
	return append(out, font.FontFace{Font: font.Font{Typeface: EmojiSlotTypeface}, Face: emojiSlot})
}

// latoFaces are the embedded Lato's eight faces under Family, in Slots
// order.
func latoFaces() []font.FontFace {
	type src struct {
		b []byte
		w font.Weight
		s font.Style
	}
	srcs := []src{
		{fonts.Regular, font.Normal, font.Regular},
		{fonts.Bold, font.Bold, font.Regular},
		{fonts.Black, font.Black, font.Regular},
		{fonts.Light, font.Light, font.Regular},
		{fonts.Italic, font.Normal, font.Italic},
		{fonts.BoldItalic, font.Bold, font.Italic},
		{fonts.BlackItalic, font.Black, font.Italic},
		{fonts.LightItalic, font.Light, font.Italic},
	}
	// Parse the eight faces in parallel (they dominate shaper creation,
	// which the first frame waits for); parseFace memoizes.
	var wg sync.WaitGroup
	for _, f := range srcs {
		wg.Add(1)
		go func(b []byte) { defer wg.Done(); parseFace(b) }(f.b)
	}
	wg.Wait()
	out := make([]font.FontFace, 0, len(srcs))
	for _, f := range srcs {
		out = append(out, font.FontFace{Font: font.Font{Typeface: Family, Weight: f.w, Style: f.s}, Face: parseFace(f.b)})
	}
	return out
}

// Faces returns the light-mode collection (compatibility).
func Faces() []font.FontFace { return FacesFor(false) }

// New builds a theme with both mode shapers.
func New(dark bool) *Theme {
	t := Bare(dark)
	t.SetShapers(NewShaperFor(false), NewShaperFor(true))
	return t
}

// Bare returns a theme without shapers (call SetShapers before drawing
// text). Lets the app build them concurrently with window creation.
func Bare(dark bool) *Theme {
	t := &Theme{}
	t.SetDark(dark)
	return t
}

// NewShaperFor builds a mode's shaper (Lato + the system font index as a
// fallback for scripts Lato lacks). Safe to call from any goroutine.
func NewShaperFor(dark bool) *text.Shaper {
	if u := defaultUI.Load(); u != nil {
		if coll, err := facesWith(u, nil); err == nil {
			sh := newShaper(coll)
			setTracking(sh, u)
			return sh
		}
	}
	return newShaper(FacesFor(dark))
}

// NewShaper is the light-mode shaper (compatibility).
func NewShaper() *text.Shaper { return NewShaperFor(false) }

// SetShapers installs both mode shapers; Shaper follows the mode.
func (t *Theme) SetShapers(light, dark *text.Shaper) {
	t.shapers = [2]*text.Shaper{light, dark}
	if t.textScale > 0 {
		for _, sh := range t.shapers {
			if sh != nil {
				shaperSetTrackingScale(sh, t.textScale)
			}
		}
	}
	shaperThemes.Store(light, t)
	shaperThemes.Store(dark, t)
	t.pickShaper()
}

func (t *Theme) pickShaper() {
	i := 0
	if t.Dark {
		i = 1
	}
	if t.shapers[i] != nil {
		t.Shaper = t.shapers[i]
		t.shaperDark = t.Dark
	}
}

// SetDark switches palettes.
func (t *Theme) SetDark(dark bool) {
	oldDark, oldC, oldTok := t.Dark, t.C, tokensKey(t.Tokens)
	t.Dark = dark
	notePrimaryDark(t, dark)
	defer t.pickShaper()
	p := LightPalette
	if dark {
		p = DarkPalette
	}
	if t.Restyle != nil {
		t.Restyle(t, &p)
	}
	t.C = Flatten(p)
	notePrimaryPalette(t)
	if !t.genInit || oldDark != dark || oldC != t.C || oldTok != tokensKey(t.Tokens) {
		t.genInit = true
		t.Gen++
	}
}

// Refresh re-selects the palette (call when stylesheets change, so
// Restyle sees the new tokens).
func (t *Theme) Refresh() { t.SetDark(t.Dark) }

// Over composites fg over an opaque bg in sRGB space, the way browsers (and
// so Slack) blend. Gio blends in linear light, which makes translucent
// colors look roughly twice as strong; drawing pre-composited opaque colors
// keeps us pixel-identical to Slack.
func Over(fg, bg color.NRGBA) color.NRGBA {
	a := float32(fg.A) / 255
	l := func(f, b uint8) uint8 { return uint8(float32(f)*a + float32(b)*(1-a) + .5) }
	return color.NRGBA{R: l(fg.R, bg.R), G: l(fg.G, bg.G), B: l(fg.B, bg.B), A: 0xff}
}

// OnBg pre-mixes a translucent Slack color over the primary background
// (what CSS rgba() over white/#1a1d21 looks like in Chrome).
func (t *Theme) OnBg(c color.NRGBA) color.NRGBA { return Over(c, t.C.Bg) }

// OnHover pre-mixes c over the message-hover background.
func (t *Theme) OnHover(c color.NRGBA) color.NRGBA { return Over(c, t.C.BgHover) }

// OnRaised pre-mixes c over menus/popovers.
func (t *Theme) OnRaised(c color.NRGBA) color.NRGBA { return Over(c, t.C.BgRaised) }

// LinearAlpha adjusts c's alpha so that Gio's linear-light blend of c over
// bg lands on the color a browser's sRGB blend produces (translucent colors
// that must stay translucent: scrims, selection, shadows). From ui-popups.
func LinearAlpha(c, bg color.NRGBA) color.NRGBA {
	if c.A == 0 || c.A == 255 {
		return c
	}
	a := float64(c.A) / 255
	best, bestD := a, 0.0
	for _, ch := range [][2]uint8{{c.R, bg.R}, {c.G, bg.G}, {c.B, bg.B}} {
		lc, lb := srgbLin(ch[0]), srgbLin(ch[1])
		d := math.Abs(lc - lb)
		if d < 1e-3 || d <= bestD {
			continue
		}
		want := float64(ch[0])*a + float64(ch[1])*(1-a)
		w8 := math.Round(want)
		lw := srgbLin(uint8(w8))
		if w8 == float64(ch[0]) || w8 == float64(ch[1]) {
			// The 8-bit blend lands on c or bg itself (c close to bg,
			// or an alpha near 0 or 1), so the rounded value says the
			// alpha is 1 or 0: Verdant Circuit's scrim rgba(13,24,16,.98)
			// over its #101d14 card came out opaque and hid the app.
			// The exact blend keeps the alpha.
			lw = srgbLinF(want / 255)
		}
		best, bestD = (lw-lb)/(lc-lb), d
	}
	best = math.Max(0, math.Min(1, best))
	c.A = uint8(math.Round(best * 255))
	return c
}

func srgbLin(v uint8) float64 { return srgbLinF(float64(v) / 255) }

// srgbLinF is srgbLin for c in [0, 1].
func srgbLinF(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

// Flatten pre-composites the panel-content colors that Slack defines as
// translucent over the primary background (borders, code, reactions, …).
// Window chrome and sidebar colors stay translucent; the shell composites those itself.
func Flatten(p Palette) Palette {
	for _, c := range []*color.NRGBA{&p.BgHover, &p.BgInset, &p.Border, &p.BorderStrong, &p.Skeleton,
		&p.MentionBg, &p.SelfMention, &p.Highlight, &p.CodeBg, &p.CodeBorder, &p.PreBg, &p.QuoteBar,
		&p.Reaction, &p.ReactionSelf, &p.ScrollThumb, &p.FgMuted, &p.FgSubtle} {
		if c.A != 0xff {
			*c = Over(*c, p.Bg)
		}
	}
	// still translucent, alpha corrected for linear blending
	p.Overlay = LinearAlpha(p.Overlay, p.Bg)
	p.Selection = LinearAlpha(p.Selection, p.Bg)
	p.PanelShadow = LinearAlpha(p.PanelShadow, p.Bg)
	return p
}

// Font returns a Lato font of the given weight.
func Font(w font.Weight) font.Font { return font.Font{Typeface: Typeface, Weight: w} }

// ItalicFont returns an italic Lato font.
func ItalicFont(w font.Weight) font.Font {
	return font.Font{Typeface: Typeface, Weight: w, Style: font.Italic}
}

// Material records a solid color material for text widgets.
func Material(gtx layout.Context, c color.NRGBA) op.CallOp {
	m := op.Record(gtx.Ops)
	paint.ColorOp{Color: c}.Add(gtx.Ops)
	return m.Stop()
}

// TextStyle describes a run of label text.
type TextStyle struct {
	Size       unit.Sp
	Weight     font.Weight
	Italic     bool
	Color      color.NRGBA
	MaxLines   int     // 0 = unlimited
	LineHeight unit.Sp // 0 = SlackLineHeight(Size)
	Align      text.Alignment
	Wrap       text.WrapPolicy
}

// Layout draws txt with style s.
func (t *Theme) Layout(gtx layout.Context, s TextStyle, txt string) layout.Dimensions {
	f := Font(s.Weight)
	if s.Italic {
		f.Style = font.Italic
	}
	return t.Text(gtx, LabelOpts{Font: f, Size: s.Size, LineHeight: s.LineHeight, MaxLines: s.MaxLines, Align: s.Align, Wrap: s.Wrap, Color: s.Color}, txt)
}

// Label draws single-line text (ellipsized when it overflows).
func (t *Theme) Label(gtx layout.Context, size unit.Sp, weight font.Weight, col color.NRGBA, txt string) layout.Dimensions {
	return t.Layout(gtx, TextStyle{Size: size, Weight: weight, Color: col, MaxLines: 1}, txt)
}

// Para draws wrapping text with a line height.
func (t *Theme) Para(gtx layout.Context, size, lineHeight unit.Sp, weight font.Weight, col color.NRGBA, txt string) layout.Dimensions {
	return t.Layout(gtx, TextStyle{Size: size, Weight: weight, Color: col, LineHeight: lineHeight}, txt)
}

// Measure returns the pixel width of single-line txt without drawing it.
func (t *Theme) Measure(gtx layout.Context, size unit.Sp, weight font.Weight, txt string) int {
	return t.MeasureFont(gtx, size, Font(weight), txt)
}

// MeasureFont is Measure in font f (ItalicFont's advances aren't Font's).
func (t *Theme) MeasureFont(gtx layout.Context, size unit.Sp, f font.Font, txt string) int {
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(1<<20, 1<<20)}
	d := t.text(g, LabelOpts{Font: f, Size: size, MaxLines: 1}, txt, false) // = Label, unrecorded
	m.Stop()
	return d.Size.X
}

// Editor draws a widget.Editor with Lato. Unicode emoji draw as Slack's
// emoji images (editoremoji.go).
func (t *Theme) Editor(gtx layout.Context, e *widget.Editor, size unit.Sp, col, selection color.NRGBA) layout.Dimensions {
	f := EditorFont(Font(Regular))
	if !e.SingleLine && e.LineHeight == 0 {
		// wrapped input is spaced as Slack's text, not at 1.2× the size
		e.LineHeight, e.LineHeightScale = SlackLineHeight(size), 1
	}
	scanEditor(gtx, t.Shaper, e, f, size)
	d := e.Layout(gtx, t.Shaper, f, size, TextMaterial(gtx, col), Material(gtx, selection))
	EditorEmoji(gtx, t.Shaper, e, size, d)
	return d
}

// EditorPlaceholder draws txt (Regular, one ellipsized line) on the
// baseline a single-line Editor laid out with the same gtx puts its
// line: an editor in a box taller than its line centres the line (Gio
// patch 54: widget/text.go lineShift), and Blink puts an input's
// placeholder on its editor's first baseline (BlockLayoutAlgorithm::
// HandleTextControlPlaceholder). A label draws at its box's top whatever
// the minimum height, so a placeholder drawn as a Label in the editor's
// own box would sit above the text. Draw it just before the editor.
func (t *Theme) EditorPlaceholder(gtx layout.Context, size unit.Sp, col color.NRGBA, txt string) layout.Dimensions {
	minY := gtx.Constraints.Min.Y
	g := gtx
	g.Constraints.Min = image.Point{}
	m := op.Record(gtx.Ops)
	d := t.Label(g, size, Regular, col, txt)
	call := m.Stop()
	shift := 0
	if free := minY - d.Size.Y; free > 0 {
		asc, desc := t.lineMetrics(gtx, size)
		b0 := d.Size.Y - d.Baseline
		shift = min(max((minY-asc-desc)/2+asc-b0, 0), free)
	}
	st := op.Offset(image.Pt(0, shift)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	st.Pop()
	h := max(minY, d.Size.Y)
	return layout.Dimensions{Size: image.Pt(d.Size.X, h), Baseline: h - (d.Size.Y - d.Baseline + shift)}
}

// lineMetrics is the UI font's ascent and descent at size, each rounded
// (Blink's FontMetrics), as an editor's line has them.
func (t *Theme) lineMetrics(gtx layout.Context, size unit.Sp) (asc, desc int) {
	sh := t.Shaper
	if sh == nil {
		return 0, 0
	}
	sh.LayoutString(text.Parameters{Font: EditorFont(Font(Regular)), PxPerEm: fixed.I(gtx.Sp(size)), MaxWidth: 1 << 20, MaxLines: 1}, "x")
	first := true
	for g, ok := sh.NextGlyph(); ok; g, ok = sh.NextGlyph() {
		if first {
			asc, desc, first = g.Ascent.Round(), g.Descent.Round(), false
		}
	}
	return asc, desc
}

// ---- drawing helpers ----

// Fill fills r with c.
func Fill(gtx layout.Context, r image.Rectangle, c color.NRGBA) {
	defer clip.Rect(r).Push(gtx.Ops).Pop()
	paint.ColorOp{Color: c}.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
}

// RRect fills a rounded rectangle.
//
// The path is cached at the origin by size and radius and translated (see
// PathPen): a path recorded where it's drawn is a new op every frame, so
// Gio built and uploaded its vertices (a vertex buffer of its own) every
// frame for every pill, button and avatar.
func RRect(gtx layout.Context, r image.Rectangle, radius int, c color.NRGBA) {
	if radius <= 0 || r.Empty() || legacyShapes {
		defer clip.UniformRRect(r, radius).Push(gtx.Ops).Pop()
		paint.ColorOp{Color: c}.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
		return
	}
	defer op.Offset(r.Min).Push(gtx.Ops).Pop()
	paint.FillShape(gtx.Ops, c, clip.Outline{Path: CachedRRect(clip.UniformRRect(image.Rectangle{Max: r.Size()}, radius))}.Op())
}

// rrClip is the clip of the rounded rectangle (0,0)-size: clip.RRect's
// own with no radius (a rect clip), else its path cached by size and
// radius (see RRect).
func rrClip(ops *op.Ops, size image.Point, radius int) clip.Op {
	rr := clip.UniformRRect(image.Rectangle{Max: size}, radius)
	if radius <= 0 || size.X <= 0 || size.Y <= 0 || legacyShapes {
		return rr.Op(ops)
	}
	return clip.Outline{Path: CachedRRect(rr)}.Op()
}

// Border draws a w px border just inside r, as a CSS border does: the
// same width along the sides and round the corners, whatever clips at r
// (a Clickable's area). A stroke centred on r's edge lost its outer half
// along the sides under such a clip and kept it round the corners, so
// every bordered button and card had thick corner "bumpers".
//
// The sides are rectangle fills and the corners one cached ring, so a big
// outline's middle is never touched.
func Border(gtx layout.Context, r image.Rectangle, radius, w int, c color.NRGBA) {
	dx, dy := r.Dx(), r.Dy()
	if w <= 0 || dx <= 0 || dy <= 0 {
		return
	}
	radius = max(0, min(radius, dx/2, dy/2))
	if 2*w >= dx || 2*w >= dy { // no hole left
		RRect(gtx, r, radius, c)
		return
	}
	k := max(radius, w) // the side of each corner's square
	Fill(gtx, image.Rect(r.Min.X+k, r.Min.Y, r.Max.X-k, r.Min.Y+w), c)
	Fill(gtx, image.Rect(r.Min.X+k, r.Max.Y-w, r.Max.X-k, r.Max.Y), c)
	Fill(gtx, image.Rect(r.Min.X, r.Min.Y+k, r.Min.X+w, r.Max.Y-k), c)
	Fill(gtx, image.Rect(r.Max.X-w, r.Min.Y+k, r.Max.X, r.Max.Y-k), c)
	ring := cachedRing(2*k, radius, w)
	corner := func(at, quad image.Point) {
		defer op.Offset(at.Sub(quad)).Push(gtx.Ops).Pop()
		defer clip.Rect(image.Rectangle{Min: quad, Max: quad.Add(image.Pt(k, k))}).Push(gtx.Ops).Pop()
		paint.FillShape(gtx.Ops, c, clip.Outline{Path: ring}.Op())
	}
	corner(r.Min, image.Pt(0, 0))
	corner(image.Pt(r.Max.X-k, r.Min.Y), image.Pt(k, 0))
	corner(image.Pt(r.Min.X, r.Max.Y-k), image.Pt(0, k))
	corner(image.Pt(r.Max.X-k, r.Max.Y-k), image.Pt(k, k))
}

// FillPanel fills the rounded panel rr, whose clip the caller pushed,
// with c, in one fill: Gio draws its interior without the clip and its
// edges through it, in whole pixels, at a whole-pixel offset (Gio
// patches 38 and 42), and the fill whole under any other transform.
func FillPanel(gtx layout.Context, rr clip.RRect, c color.NRGBA) {
	Fill(gtx, rr.Rect, c)
}

// legacyShapes records rounded rects, circles and rounded image clips
// where they're drawn, as before the frame-cost work (2026-11-16), for
// tests that compare.
var legacyShapes bool

// SetLegacyFrameCost turns the old way of drawing rounded rects, circles
// and rounded image clips (recorded where drawn, not cached at the origin)
// on or off, for before/after comparisons in tests. Gio's own changes have
// gpu.ClackLegacyClips. Use on the UI goroutine.
func SetLegacyFrameCost(on bool) { legacyShapes = on }

// frameCostProbe is a transparent ellipse FrameCostProbe draws.
var frameCostProbe image.Rectangle

// SetFrameCostProbe makes FrameCostProbe draw a transparent ellipse r
// (empty: none), for tests measuring what moving every later path in
// Gio's coverage atlas changes, when nothing else does: the pixels stay as
// they are. Use on the UI goroutine.
func SetFrameCostProbe(r image.Rectangle) { frameCostProbe = r }

// FrameCostProbe draws SetFrameCostProbe's ellipse, if any; the window
// calls it after the workspace's shadow.
func FrameCostProbe(gtx layout.Context) {
	if !frameCostProbe.Empty() {
		paint.FillShape(gtx.Ops, color.NRGBA{}, clip.Ellipse(frameCostProbe).Op(gtx.Ops))
	}
}

// Circle fills a circle with the given center and diameter, from a path
// cached at the origin by size (see RRect).
func Circle(gtx layout.Context, center image.Point, d int, c color.NRGBA) {
	r := image.Rect(center.X-d/2, center.Y-d/2, center.X-d/2+d, center.Y-d/2+d)
	if d <= 0 || legacyShapes {
		defer clip.Ellipse(r).Push(gtx.Ops).Pop()
		paint.ColorOp{Color: c}.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
		return
	}
	defer op.Offset(r.Min).Push(gtx.Ops).Pop()
	paint.FillShape(gtx.Ops, c, clip.Outline{Path: CachedEllipse(d, d)}.Op())
}

// Image draws img scaled to fill size (cover), clipped to a rounded rect.
func Image(gtx layout.Context, img paint.ImageOp, size image.Point, radius int) layout.Dimensions {
	defer rrClip(gtx.Ops, size, radius).Push(gtx.Ops).Pop()
	is := img.Size()
	if is.X > 0 && is.Y > 0 {
		sx := float32(size.X) / float32(is.X)
		sy := float32(size.Y) / float32(is.Y)
		s := sx
		if sy > s {
			s = sy
		}
		off := layout.FPt(size).Sub(layout.FPt(is).Mul(s)).Div(2)
		defer op.Affine(f32Aff(s, off.X, off.Y)).Push(gtx.Ops).Pop()
		img.Filter = paint.FilterLinear
		img.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
	}
	return layout.Dimensions{Size: size}
}

// BorderRRect is Border for a panel with its own radius at each corner
// (the first and last rows of a list, the ends of a split button): a
// stroke twice as wide on rr's edge, clipped to rr, so the same w px show
// along the sides and round the corners whatever else clips at rr.
func BorderRRect(gtx layout.Context, rr clip.RRect, w int, c color.NRGBA) {
	if w <= 0 || rr.Rect.Empty() {
		return
	}
	path := CachedRRect(rr)
	defer clip.Outline{Path: path}.Op().Push(gtx.Ops).Pop()
	paint.FillShape(gtx.Ops, c, clip.Stroke{Path: path, Width: float32(2 * w)}.Op())
}

// Placeholder draws the neutral tile shown while an image loads.
func (t *Theme) Placeholder(gtx layout.Context, size image.Point, radius int) layout.Dimensions {
	RRect(gtx, image.Rectangle{Max: size}, radius, t.C.Skeleton)
	return layout.Dimensions{Size: size}
}

// Shadow draws a soft drop shadow around r as concentric 1px rings of
// decreasing alpha, spread of them. Only the perimeter is touched: Gio
// draws a stroked rounded rectangle in the bands around its hole (Gio
// patch 42), so a ring the size of the window costs its outline, not its
// box. The area under r itself is not painted; draw r on top.
func Shadow(gtx layout.Context, r image.Rectangle, radius int, spread int, c color.NRGBA) {
	if spread < 1 {
		return
	}
	for i := 1; i <= spread; i++ {
		// quadratic falloff approximates a gaussian blur's tail
		f := float32(spread-i+1) / float32(spread)
		a := uint8(float32(c.A) * f * f)
		if a == 0 {
			continue
		}
		// cached ring path at the origin (stable op identity: Gio
		// tessellates each ring once, not every frame; see PathPen)
		ri := r.Inset(-i)
		t := op.Offset(ri.Min).Push(gtx.Ops)
		paint.FillShape(gtx.Ops, color.NRGBA{R: c.R, G: c.G, B: c.B, A: a}, clip.Stroke{Path: RRectPath(ri.Dx(), ri.Dy(), radius+i), Width: 1.5}.Op())
		t.Pop()
	}
}

// WithAlpha returns c with alpha a (0..255).
func WithAlpha(c color.NRGBA, a uint8) color.NRGBA { c.A = a; return c }

// Mix linearly blends a toward b by t (0..1), alpha included.
func Mix(a, b color.NRGBA, t float32) color.NRGBA {
	l := func(x, y uint8) uint8 { return uint8(float32(x) + (float32(y)-float32(x))*t + 0.5) }
	return color.NRGBA{R: l(a.R, b.R), G: l(a.G, b.G), B: l(a.B, b.B), A: l(a.A, b.A)}
}

func f32Aff(s, dx, dy float32) f32.Affine2D {
	return f32.Affine2D{}.Scale(f32.Point{}, f32.Pt(s, s)).Offset(f32.Pt(dx, dy))
}
