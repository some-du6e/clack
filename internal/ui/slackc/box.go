package slackc

import (
	"image/color"
	"slices"
	"strings"

	"gioui.org/op"

	"github.com/some-du6e/clack/internal/ui/slackc/css"
)

// The box tree mirrors a delivered host tree: one box per node, plus
// generated boxes (::before/::after, anonymous flex items). Trees are
// immutable, so a box tree is built once per delivered tree and keeps
// its computed styles, measurements and last layout until the tree, the
// style sheets or some node's state change.

type boxKind uint8

const (
	kElem   boxKind = iota // host element (div, span, img, svg, input…)
	kText                  // "#" text, or the text of a ::before/::after box
	kComp                  // "@" Slack component
	kPseudo                // ::before / ::after
	kAnon                  // anonymous block wrapping text runs in flex/grid containers
)

// replaced element kinds (their content isn't laid out from children).
type replKind uint8

const (
	rNone replKind = iota
	rImg
	rSVG
	rInput // text-like input
	rTextarea
	rCheck // checkbox
	rRadio
	rRange
	rSelect
	rProgress
	rBr
	rEmbed // iframe/video/canvas/object: empty box
)

type box struct {
	n      *Node // nil for anonymous and pseudo boxes
	parent *box
	kids   []*box // tree children (text and elements)
	lk     []*box // layout children: kids + pseudos, anonymous-wrapped for flex/grid
	kind   boxKind
	repl   replKind
	text   string // kText: the text (generated content for pseudo text)
	v      *View
	scope  *scope // scope the box was last laid out in
	ns     *nodeState

	// style
	st         css.Style
	set        propSet
	state      css.State
	key        uint64
	cursor     css.Cursor
	before     *box
	after      *box
	ph         *css.Style // ::placeholder (inputs)
	listMarker int8       // 0 none, 1 disc, 2 decimal, 3 circle, 4 square; -1 pending
	listIndex  int
	ekids      []css.Element
	ekidsOK    bool
	listens    uint32 // listened event groups (On on this node)
	subListens uint32 // listens of this node and its descendants
	native     bool   // "@" drawn by a Clack widget (<Original> or a registered host)
	hostFn     HostComponent
	host       Host
	// hostEl is the DOM element a registered host draws as (Slack's
	// button.c-button for Button); cls is then its classes, Slack's
	// component's own and then the className a plugin passed.
	hostEl *HostElement
	cls    []string
	// slotOwn: the Slot behind the "@" box draws its own box (Slot.OwnBox)
	slotOwn bool
	// none: an "@" host that renders no element of its own in Slack
	// (RegisterHostNoElement: Tooltip): selectors see through it; tip is
	// the hidden span Slack's puts after its child
	none   bool
	wraps  bool // a none box that is a wrapper (RegisterHostWrapper)
	tip    *tipSpanEl
	nprops Props     // n.P plus "children" (the rendered children) for natives
	rctx   renderCtx // curRender while this native draws

	// topLayer: a modal <dialog> (showModal): positioned against the
	// window and painted above everything else in its tree, over
	// backdrop (its ::backdrop), which covers the window.
	topLayer bool
	backdrop *box

	// up is the CSS parent of an extra tree's root laid out inside the
	// elements a native entered (nativeAnchor); nil: parent.
	up css.Element
	// xt is the extra tree whose root b is (layoutNodesIn): its roots are
	// b's siblings.
	xt *extraTree

	tc  *textCache // text node shaping cache
	svg *svgDoc

	// layout output, device px. x, y is the border box relative to the
	// layout parent lp's border box (before relative offsets and scrolling).
	x, y               float32
	w, h               float32
	m, pad, bd         [4]float32 // used margins, padding, borders (t r b l)
	mtc, mbc           float32    // collapsed top/bottom margins (block flow)
	relX, relY         float32
	base, lastBase     float32 // first/last baseline from the border-box top; <0 none
	contentW, contentH float32 // scrollable overflow size
	runs               []*run
	runPool            []*run
	lp                 *box // layout parent
	staticX, staticY   float32
	staticLP           *box
	fixedVP            bool // fixed to the viewport
	layered            bool // painted by its stacking context
	ctxRoot            bool // establishes a stacking context
	neg, pos           []*box
	fitems             []fitem
	flines             []fline

	// a table cell's intrinsic widths (View.intrinsic), for layout intrGen
	intrGen          uint32
	intrMin, intrMax float32
	// unplaced: the last layout holds a table that was only sized, so it
	// can't stand in for a final one
	unplaced bool

	// layout caches
	last    lc
	lastGen uint32
	lastOK  bool
	lastRes lres
	mcache  [4]measEntry
	mnext   uint8

	// natives
	natCons     consKey // final constraints
	natLaid     dimsF   // size the layout used
	natCall     op.CallOp
	natDrawn    bool
	natLive     bool // natDrawn with an input source (not a measure pass)
	natFrame    uint64
	natDrawCons consKey
	natReal     dimsF
	natMeas     [4]natMeas
	natMeasFr   uint64
	natMeasN    uint8

	// paint output (scope coordinates)
	ax, ay float32
	vis    bool
	rect   rectF
	rectFr uint64
	// rectPaint is the scope paint (scope.paintSeq) rect is from
	rectPaint uint64
}

type rectF struct{ x0, y0, x1, y1 float32 }

func (r rectF) empty() bool { return r.x1 <= r.x0 || r.y1 <= r.y0 }

func (r rectF) contains(x, y float32) bool { return x >= r.x0 && x < r.x1 && y >= r.y0 && y < r.y1 }

func (r rectF) inter(o rectF) rectF {
	if o.x0 > r.x0 {
		r.x0 = o.x0
	}
	if o.y0 > r.y0 {
		r.y0 = o.y0
	}
	if o.x1 < r.x1 {
		r.x1 = o.x1
	}
	if o.y1 < r.y1 {
		r.y1 = o.y1
	}
	return r
}

func (r rectF) union(o rectF) rectF {
	if r.empty() {
		return o
	}
	if o.empty() {
		return r
	}
	if o.x0 < r.x0 {
		r.x0 = o.x0
	}
	if o.y0 < r.y0 {
		r.y0 = o.y0
	}
	if o.x1 > r.x1 {
		r.x1 = o.x1
	}
	if o.y1 > r.y1 {
		r.y1 = o.y1
	}
	return r
}

func (r rectF) off(dx, dy float32) rectF { return rectF{r.x0 + dx, r.y0 + dy, r.x1 + dx, r.y1 + dy} }

// --- css.Element ---

func (b *box) Tag() string {
	switch b.kind {
	case kElem:
		return b.n.T
	case kComp:
		if b.hostEl != nil && b.hostEl.Tag != "" {
			return b.hostEl.Tag
		}
		return "div"
	}
	return ""
}

func (b *box) ID() string {
	if b.n == nil {
		return ""
	}
	return b.n.ID
}

func (b *box) HasClass(c string) bool {
	for _, x := range b.Classes() {
		if x == c {
			return true
		}
	}
	return false
}

func (b *box) Classes() []string {
	if b.hostEl != nil {
		return b.cls
	}
	if b.n == nil {
		return nil
	}
	return b.n.Class
}

func (b *box) Attr(name string) (string, bool) {
	if b.n == nil {
		return "", false
	}
	if name == "data-sk" && b.parent != nil && b.parent.none && !b.parent.wraps && b.xt == nil {
		return "tooltip_parent", true // BaseTooltip's clone of its child sets it last
	}
	return b.n.AttrString(name)
}

func (b *box) Parent() css.Element {
	if b.up != nil {
		return b.up
	}
	p := b.parent
	for p != nil && (p.kind == kAnon || p.kind == kPseudo || p.none) {
		if p.none && p.up != nil {
			return p.up // an extra tree's root without an element of its own
		}
		p = p.parent
	}
	if p != nil {
		return p
	}
	if b.v != nil && b.v.topEl != nil {
		return b.v.topEl
	}
	return nil
}

// Prev is the element before b among its parent's children, as selectors
// see them (a host without an element stands for its own).
func (b *box) Prev() css.Element {
	if b.n == nil {
		return nil
	}
	return prevIn(b, siblingsOf(b))
}

func (b *box) Index() (int, int) {
	if b.n == nil {
		return 0, 0
	}
	if b.v != nil && b.v.anyNone { // a host without an element: positions as selectors see the siblings
		return flatIndex(b, siblingsOf(b), "")
	}
	return b.n.index, b.n.nsib
}

func (b *box) TypeIndex() (int, int) {
	if b.n == nil {
		return 0, 0
	}
	if b.v != nil && b.v.anyNone {
		return flatIndex(b, siblingsOf(b), b.Tag())
	}
	return b.n.tindex, b.n.ntsib
}

func (b *box) State() css.State { return b.state }

// HostNode marks a plugin's own elements for the host base sheet
// (Slack's rules for the classes plugins put on them, pluginElementCSS);
// a Slack component ("@") in the tree draws its own look, unless its host
// declares the element it stands for (RegisterHostElement: kit's Button
// is Slack's button.c-button, which those rules style in Slack).
func (b *box) HostNode() bool { return b.kind == kElem || b.kind == kComp && b.hostEl != nil }

// OwnBox keeps the host element sheet's rules (Slack's full c-button
// look) off a host component that draws its own box (kit's Button): it
// draws that look itself, and would take Slack's rules as a plugin's.
func (b *box) OwnBox() bool { return b.kind == kComp && b.hostEl != nil && b.hostEl.OwnBox }

// Modal reports an open <dialog> JS showed with showModal() (:modal).
func (b *box) Modal() bool {
	if b.kind != kElem || b.n == nil || !b.n.Modal || b.n.T != "dialog" {
		return false
	}
	_, open := b.n.AttrString("open")
	return open
}

func (b *box) Kids() []css.Element {
	if !b.ekidsOK {
		b.ekidsOK = true
		b.ekids = appendElementKids(b.ekids, b.kids)
	}
	return b.ekids
}

// appendElementKids appends the elements among kids, as selectors see
// them: a host without an element of its own (Tooltip) by its children and
// the hidden span Slack's BaseTooltip puts after them.
func appendElementKids(out []css.Element, kids []*box) []css.Element {
	for _, k := range kids {
		switch {
		case k.none:
			out = appendElementKids(out, k.kids)
			if k.wraps {
				continue
			}
			if k.tip == nil {
				k.tip = &tipSpanEl{tip: k}
			}
			out = append(out, k.tip)
		case k.kind == kElem || k.kind == kComp:
			out = append(out, k)
		}
	}
	return out
}

// siblingsOf is the elements of b's parent as selectors see them (b among
// them): its element parent's children, the roots of the extra tree it's
// in, or the tree's top elements.
func siblingsOf(b *box) []css.Element {
	c, p := b, b.parent
	for c.xt == nil && p != nil && (p.kind == kAnon || p.kind == kPseudo || p.none) {
		c, p = p, p.parent
	}
	switch {
	case c.xt != nil:
		return c.xt.elements()
	case p != nil:
		return p.Kids()
	case b.v != nil:
		return b.v.topElements()
	}
	return nil
}

// prevIn is the element before el in sibs (nil: first, or not in them).
func prevIn(el css.Element, sibs []css.Element) css.Element {
	var prev css.Element
	for _, s := range sibs {
		if s == el {
			return prev
		}
		prev = s
	}
	return nil
}

// flatIndex is el's position among sibs (of tag's elements only, for
// :nth-of-type, when tag isn't ""), and their number.
func flatIndex(el css.Element, sibs []css.Element, tag string) (int, int) {
	i, n := 0, 0
	for _, s := range sibs {
		if tag != "" && s.Tag() != tag {
			continue
		}
		if s == el {
			i = n
		}
		n++
	}
	return i, n
}

// tipSpanEl is the hidden span[data-sk=tooltip] Slack's BaseTooltip
// renders after the child it clones (client-boot F2XN): no box of its own
// (it's hidden), but one of the Tooltip's parent's children to selectors,
// so its child isn't :last-child there and "+" doesn't reach past it.
type tipSpanEl struct{ tip *box }

func (e *tipSpanEl) Tag() string          { return "span" }
func (e *tipSpanEl) ID() string           { return "" }
func (e *tipSpanEl) HasClass(string) bool { return false }
func (e *tipSpanEl) Classes() []string    { return nil }
func (e *tipSpanEl) Attr(name string) (string, bool) {
	switch name {
	case "hidden":
		return "", true
	case "data-sk":
		return "tooltip", true
	}
	return "", false
}
func (e *tipSpanEl) Parent() css.Element   { return e.tip.Parent() }
func (e *tipSpanEl) Prev() css.Element     { return prevIn(e, siblingsOf(e.tip)) }
func (e *tipSpanEl) Index() (int, int)     { return flatIndex(e, siblingsOf(e.tip), "") }
func (e *tipSpanEl) TypeIndex() (int, int) { return flatIndex(e, siblingsOf(e.tip), "span") }
func (e *tipSpanEl) State() css.State      { return css.StateEmpty }

// topElements is the tree's top-level elements as selectors see them
// (appendElementKids): a FlexItems native's children in Slack's DOM.
func (v *View) topElements() []css.Element {
	if !v.topElsOK {
		v.topElsOK = true
		v.topEls = appendElementKids(v.topEls[:0], v.top)
	}
	return v.topEls
}

// HasText reports text children (so :empty doesn't match).
func (b *box) HasText() bool {
	for _, k := range b.kids {
		if k.kind == kText && k.text != "" {
			return true
		}
	}
	return false
}

// isElem reports a host element or component (event targets, CSS).
func (b *box) isElem() bool { return b.kind == kElem || b.kind == kComp }

// ownBox reports a native that draws its own box from its CSS
// (HostElement.OwnBox, Slot.OwnBox): the engine leaves its padding,
// borders, background and shadows to it.
func (b *box) ownBox() bool { return b.native && (b.slotOwn || b.hostEl != nil && b.hostEl.OwnBox) }

// k returns the node's host id (0 for text/generated boxes).
func (b *box) k() int64 {
	if b.n == nil {
		return 0
	}
	return b.n.K
}

// elem returns the nearest element box at or above b.
func (b *box) elem() *box {
	for b != nil && !b.isElem() {
		b = b.parent
	}
	return b
}

// --- tree building ---

// listened event groups.
const (
	lMove = 1 << iota
	lWheel
	lKey
	lHover
)

func listenBits(on map[string]int64) uint32 {
	var l uint32
	for name := range on {
		switch strings.TrimSuffix(name, "capture") {
		case "mousemove", "pointermove":
			l |= lMove
		case "wheel":
			l |= lWheel
		case "keydown", "keyup", "keypress":
			l |= lKey
		case "mouseenter", "mouseleave", "mouseover", "mouseout", "pointerenter", "pointerleave", "pointerover", "pointerout":
			l |= lHover
		}
	}
	return l
}

func (v *View) buildBoxes(nodes []*Node, parent *box) []*box {
	out := make([]*box, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, v.buildBox(n, parent))
	}
	return out
}

func (v *View) buildBox(n *Node, parent *box) *box {
	b := &box{n: n, parent: parent, v: v}
	switch {
	case n.IsText():
		b.kind = kText
		b.text = n.V
		return b
	case n.IsComponent():
		b.kind = kComp
		// a host without an element (Tooltip), unless it stands for a
		// native here: a slot, or the patched component's <Original>
		if wraps := hostWraps(n.N); (wraps || hostWithoutElement(n.N)) && n.N != v.name {
			if _, slot := SlotOf(n); !slot {
				b.none, b.wraps = true, wraps
				v.anyNone = true
			}
		}
	default:
		b.kind = kElem
		b.repl = replFor(n)
	}
	b.listens = listenBits(n.On)
	if b.repl != rSVG { // svg children are drawn by the svg renderer
		b.kids = v.buildBoxes(n.C, b)
	}
	b.subListens = b.listens
	for _, k := range b.kids {
		b.subListens |= k.subListens
	}
	if v.byK != nil && n.K != 0 {
		v.byK[n.K] = b
	}
	return b
}

func replFor(n *Node) replKind {
	switch n.T {
	case "img":
		return rImg
	case "svg":
		return rSVG
	case "br":
		return rBr
	case "textarea":
		return rTextarea
	case "select":
		return rSelect
	case "progress", "meter":
		return rProgress
	case "iframe", "video", "canvas", "object", "embed", "audio":
		return rEmbed
	case "input":
		t, _ := n.AttrString("type")
		switch strings.ToLower(t) {
		case "checkbox":
			return rCheck
		case "radio":
			return rRadio
		case "range":
			return rRange
		case "hidden":
			return rNone
		case "button", "submit", "reset":
			return rNone
		}
		return rInput
	}
	return rNone
}

// --- styles ---

// styleHook lets tests supply computed styles directly (the CSS engine
// may be a stub). It returns ok=false to fall back to the cascade.
var styleHook func(n *Node, parent *css.Style) (css.Style, bool)

// slackLineHeight is Slack's body line height (sk.base), which every
// element of a plugin's DOM inherits.
var slackLineHeight = css.Length{Pct: 146.668}

// initialStyle is the style a View's root inherits from: in the app,
// Slack's body; in a Page, the browser's initial style.
func (v *View) initialStyle(fg color.NRGBA) css.Style {
	if v.page != nil {
		return css.Initial(fg)
	}
	return slackInitial(fg)
}

// slackInitial is css.Initial as Slack's body passes it down.
func slackInitial(fg color.NRGBA) css.Style {
	s := css.Initial(fg)
	s.LineHeight = slackLineHeight
	return s
}

// slackBase applies Slack's sk.base element rules (slack-kit styles),
// which replace the browser's margins and heading sizes everywhere in
// the app's DOM: margin and padding reset to 0, then p, ul, ol 16px
// below, lists 20px in, items 4px below, a quote 16px below and in, and
// h1 to h4 on their own type scale.
func (v *View) slackBase(b *box, c *css.Cascaded) {
	st := &b.st
	px := func(dst *css.Length, n float32, long string, short ...string) {
		if !has(c, append(short, long)...) {
			*dst = css.Px(n)
		}
	}
	mb := func(n float32) { px(&st.Margin[2], n, "margin-bottom", "margin", "margin-block", "margin-block-end") }
	ml := func(n float32) {
		px(&st.Margin[3], n, "margin-left", "margin", "margin-inline", "margin-inline-start")
	}
	pl := func(n float32) {
		px(&st.Padding[3], n, "padding-left", "padding", "padding-inline", "padding-inline-start")
	}
	head := func(size, line float32, weight int) {
		if !has(c, "font-size", "font") {
			st.FontSize = size
		}
		if !has(c, "line-height", "font") {
			st.LineHeight = css.Length{Pct: line * 100}
		}
		if !has(c, "font-weight", "font") {
			st.FontWeight = weight
		}
	}
	switch b.n.T {
	case "h1":
		head(28, 1.2143, 900)
	case "h2":
		head(22, 1.36365, 900)
	case "h3":
		head(18, 1.33334, 900)
	case "h4":
		head(15, 1.46668, 400)
	case "h5", "h6":
		if !has(c, "font-weight", "font") {
			st.FontWeight = 400
		}
	case "p":
		mb(16)
	case "ul", "ol":
		mb(16)
		ml(20)
	case "li":
		mb(4)
	case "blockquote":
		mb(16)
		pl(16)
	case "hr":
		mb(16)
	}
}

// formControl reports an element whose line-height the browser resets to
// normal (its font shorthand), which Slack's base leaves alone.
func formControl(t string) bool {
	switch t {
	case "button", "input", "select", "textarea":
		return true
	}
	return false
}

// inheritOnly is the initial style with parent's inherited properties.
func inheritOnly(parent *css.Style, fg color.NRGBA) css.Style {
	s := css.Initial(fg)
	if parent == nil {
		return s
	}
	p := parent
	s.Visibility = p.Visibility
	s.Color = p.Color
	s.FontFamily = p.FontFamily
	s.FontSize = p.FontSize
	s.FontWeight = p.FontWeight
	s.Italic = p.Italic
	s.LineHeight = p.LineHeight
	s.LetterSpacing = p.LetterSpacing
	s.WordSpacing = p.WordSpacing
	s.TextAlign = p.TextAlign
	s.TextTransform = p.TextTransform
	s.WhiteSpace = p.WhiteSpace
	s.WordBreakAll = p.WordBreakAll
	s.TextShadow = p.TextShadow
	s.Cursor = p.Cursor
	s.PointerEvents = p.PointerEvents
	s.UserSelect = p.UserSelect
	s.Fill, s.FillNone = p.Fill, p.FillNone
	s.Stroke, s.StrokeNone, s.StrokeWidth = p.Stroke, p.StrokeNone, p.StrokeWidth
	s.Vars = p.Vars
	return s
}

// restyle recomputes every box's style (tree, sheet, state or env change).
func (v *View) restyle() {
	v.dropHosted() // under the last styleGen's box keys
	v.styleGen++
	e := v.cssEnv()
	v.cenv = e
	pst := v.topStyle
	if pst == nil {
		v.rootStyle = v.initialStyle(e.Fg)
		pst = &v.rootStyle
	}
	v.main.root.st = inheritOnly(pst, e.Fg)
	v.main.root.st.Display = css.DisplayBlock
	v.svgCSS = nil
	for _, b := range v.top {
		v.styleBox(b, pst, &e)
	}
	for _, x := range v.extra {
		for _, b := range x.boxes {
			if b.parent != nil {
				v.styleBox(b, &b.parent.st, &e)
			} else {
				v.styleBox(b, pst, &e)
			}
		}
	}
}

func (v *View) styleBox(b *box, parent *css.Style, e *css.Env) {
	if b.kind == kText {
		return
	}
	v.computeStyle(b, parent, e)
	li := 0
	for _, k := range b.kids {
		v.styleBox(k, &b.st, e)
		if k.kind != kText && k.st.Display == css.DisplayListItem {
			k.listIndex = li
			li++
		}
	}
	v.buildLayoutKids(b, e)
	if b.repl == rSVG {
		v.svgStyles(b, e)
	}
}

func (v *View) computeStyle(b *box, parent *css.Style, e *css.Env) {
	n := b.n
	b.ph = nil
	b.before, b.after = nil, nil
	b.topLayer, b.backdrop = false, nil
	b.listMarker = 0
	b.key = mix(uint64(n.K)*0x9e3779b97f4a7c15 ^ v.root<<17 ^ uint64(v.styleGen)<<1 ^ uint64(b.n.index))
	b.native, b.hostFn, b.slotOwn = false, nil, false
	el := b.hostEl
	b.hostEl = nil
	if b.kind == kComp {
		if sl, ok := SlotOf(n); ok {
			b.native, b.slotOwn = true, sl.OwnBox
		} else if v.name != "" && n.N == v.name {
			b.native, b.slotOwn = true, v.ownRoot
		} else if fn, ok := LookupHost(n.N); ok {
			b.native, b.hostFn = true, fn
			if he := lookupHostElement(n.N); he != nil {
				if he != el || b.cls == nil {
					b.cls = hostClasses(he, n)
				}
				b.hostEl = he
			}
		}
	}
	if styleHook != nil {
		if st, ok := styleHook(n, parent); ok {
			b.st = st
			b.set = 0
			b.cursor = st.Cursor
			v.uaPost(b, nil, parent)
			return
		}
	}
	if b.none {
		// no element of its own (RegisterHostNoElement): no rule reaches
		// it, its children inherit their parent's, and it is as big as
		// what it holds (an inline-flex box of one child)
		b.st = inheritOnly(parent, e.Fg)
		b.set = 0
		b.st.Display = css.DisplayInlineFlex
		if b.wraps {
			b.st.Display = css.DisplayBlock
		}
		b.cursor = b.st.Cursor
		return
	}
	if v.page == nil && Styles.Empty() && len(n.Style) == 0 && !Styles.HostStyled(b) {
		// No CSS anywhere: the UA style alone.
		b.st = inheritOnly(parent, e.Fg)
		b.set = 0
		v.uaDefaults(b, nil, parent)
		v.uaPost(b, nil, parent)
		b.hostStyle()
		v.topLayerStyle(b, e)
		return
	}
	styles := v.engine()
	c := styles.Cascade(b, css.PseudoNone, n.Style, *e)
	stripNative(&c, b.kind == kComp)
	withHints(&c, n.hints)
	b.st = css.Compute(&c, parent, *e)
	b.set = propsOf(&c)
	v.uaDefaults(b, &c, parent)
	if !styles.Empty() {
		if bc := styles.Cascade(b, css.PseudoBefore, nil, *e); len(bc.Decls) > 0 {
			if s := css.Compute(&bc, &b.st, *e); s.HasContent && s.Display != css.DisplayNone {
				b.before = v.pseudoBox(b, s)
			}
		}
		if ac := styles.Cascade(b, css.PseudoAfter, nil, *e); len(ac.Decls) > 0 {
			if s := css.Compute(&ac, &b.st, *e); s.HasContent && s.Display != css.DisplayNone {
				b.after = v.pseudoBox(b, s)
			}
		}
		if b.repl == rInput || b.repl == rTextarea {
			if pc := styles.Cascade(b, css.PseudoPlaceholder, nil, *e); len(pc.Decls) > 0 {
				s := css.Compute(&pc, &b.st, *e)
				b.ph = &s
			}
		}
		if n.T == "li" || b.st.Display == css.DisplayListItem {
			if lt, ok := c.Get("list-style-type"); ok {
				b.listMarker = markerFor(lt, -1)
			} else if ls, ok := c.Get("list-style"); ok {
				b.listMarker = markerFor(ls, -1)
			} else {
				b.listMarker = -1
			}
		}
	}
	v.uaPost(b, &c, parent)
	b.hostStyle()
	v.topLayerStyle(b, e)
}

// hostStyle gives a declared host element its own look where no rule set
// a property (HostElement.Style), before its children inherit from it.
func (b *box) hostStyle() {
	if b.hostEl == nil || b.hostEl.Style == nil {
		return
	}
	set := b.set
	b.hostEl.Style(b.n.P, &b.st, func(prop string) bool { return set&propBits[prop] != 0 })
	b.cursor = b.st.Cursor
}

// hostClasses is the class list of a host element: the classes Slack's
// component adds for n's props, then the className the plugin passed (as
// clsx joins them: Button's "c-button", its modifiers, then className).
// Never nil, so it is computed once per box.
func hostClasses(e *HostElement, n *Node) []string {
	var own []string
	if e.Classes != nil {
		own = e.Classes(n.P)
	}
	out := make([]string, 0, len(own)+len(n.Class))
	out = append(out, own...)
	for _, c := range n.Class {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// topLayerStyle puts an open modal dialog in the top layer and computes
// its ::backdrop (UA: a 10% black veil over the window). ::backdrop
// inherits from no element.
func (v *View) topLayerStyle(b *box, e *css.Env) {
	if !b.Modal() || b.st.Display == css.DisplayNone {
		return
	}
	b.topLayer = true
	if b.st.Position != css.PosFixed {
		// top layer boxes are absolutely positioned against the window
		b.st.Position = css.PosFixed
	}
	var bs css.Style
	var c *css.Cascaded
	if !Styles.Empty() {
		bc := Styles.Cascade(b, css.PseudoBackdrop, nil, *e)
		c = &bc
		bs = css.Compute(&bc, nil, *e)
	} else {
		bs = css.Initial(e.Fg)
	}
	if !has(c, "background", "background-color") {
		bs.Background.Color = color.NRGBA{A: 0x1a}
	}
	b.backdrop = &box{kind: kPseudo, parent: b, v: v, st: bs}
}

func markerFor(v string, def int8) int8 {
	switch {
	case strings.Contains(v, "none"):
		return 0
	case strings.Contains(v, "decimal"):
		return 2
	case strings.Contains(v, "circle"):
		return 3
	case strings.Contains(v, "square"):
		return 4
	case strings.Contains(v, "disc"):
		return 1
	}
	return def
}

func (v *View) pseudoBox(b *box, s css.Style) *box {
	v.pageStyle(&s)
	p := &box{kind: kPseudo, parent: b, v: v, st: s}
	t := &box{kind: kText, parent: p, v: v, text: s.Content}
	p.kids = []*box{t}
	p.lk = p.kids
	return p
}

// has reports whether the cascade set prop (nil cascade: nothing set).
func has(c *css.Cascaded, props ...string) bool {
	if c == nil {
		return false
	}
	for _, p := range props {
		if c.Has(p) {
			return true
		}
	}
	return false
}

// uaDefaults applies the user-agent stylesheet for properties no rule set.
func (v *View) uaDefaults(b *box, c *css.Cascaded, parent *css.Style) {
	st := &b.st
	if b.kind == kComp {
		if !has(c, "display") {
			st.Display = css.DisplayInlineBlock
			if blockRoot(b.n.N) {
				st.Display = css.DisplayBlock
			}
		}
		return
	}
	t := b.n.T
	if !has(c, "display") {
		st.Display = uaDisplay(t, b.repl)
	}
	if formControl(t) && !has(c, "line-height", "font") {
		st.LineHeight = css.Auto
	}
	em := st.FontSize
	// the browser's margins and heading sizes are a Page's only; the
	// app's elements get Slack's (slackBase)
	page := v.page != nil
	if !page {
		v.slackBase(b, c)
	}
	setM := func(top, bottom float32) {
		if !page {
			return
		}
		if !has(c, "margin", "margin-top", "margin-block", "margin-block-start") {
			st.Margin[0] = css.Px(top)
		}
		if !has(c, "margin", "margin-bottom", "margin-block", "margin-block-end") {
			st.Margin[2] = css.Px(bottom)
		}
	}
	bold := func() {
		if !has(c, "font-weight", "font") {
			st.FontWeight = 700
		}
	}
	size := func(f float32) {
		if !page && len(t) == 2 && t[0] == 'h' {
			return
		}
		if !has(c, "font-size", "font") {
			ps := float32(15)
			if parent != nil {
				ps = parent.FontSize
			}
			st.FontSize = ps * f
			em = st.FontSize
		}
	}
	switch t {
	case "b", "strong", "th":
		bold()
	case "i", "em", "cite", "var", "dfn", "address":
		if !has(c, "font-style", "font") {
			st.Italic = true
		}
	case "h1":
		size(2)
		if page {
			bold()
		}
		setM(0.67*em, 0.67*em)
	case "h2":
		size(1.5)
		if page {
			bold()
		}
		setM(0.83*em, 0.83*em)
	case "h3":
		size(1.17)
		if page {
			bold()
		}
		setM(em, em)
	case "h4":
		if page {
			bold()
		}
		setM(1.33*em, 1.33*em)
	case "h5":
		size(0.83)
		if page {
			bold()
		}
		setM(1.67*em, 1.67*em)
	case "h6":
		size(0.67)
		if page {
			bold()
		}
		setM(2.33*em, 2.33*em)
	case "p", "dl":
		setM(em, em)
	case "blockquote", "figure":
		setM(em, em)
		if page && !has(c, "margin", "margin-left", "margin-inline", "margin-inline-start") {
			st.Margin[3] = css.Px(40)
		}
		if page && !has(c, "margin", "margin-right", "margin-inline", "margin-inline-end") {
			st.Margin[1] = css.Px(40)
		}
	case "ul", "ol", "menu":
		if parent == nil || parent.Display != css.DisplayListItem {
			setM(em, em)
		}
		if page && !has(c, "padding", "padding-left", "padding-inline", "padding-inline-start") {
			st.Padding[3] = css.Px(40)
		}
	case "dd":
		if page && !has(c, "margin", "margin-left", "margin-inline", "margin-inline-start") {
			st.Margin[3] = css.Px(40)
		}
	case "pre":
		setM(em, em)
		if !has(c, "white-space") {
			st.WhiteSpace = css.WSPre
		}
		fallthrough
	case "code", "kbd", "samp", "tt":
		if !has(c, "font-family", "font") {
			st.FontFamily = "monospace"
		}
	case "small":
		size(0.83)
	case "big":
		size(1.2)
	case "sub", "sup":
		size(0.83)
		if !has(c, "vertical-align") {
			if t == "sub" {
				st.VerticalAlign = css.VASub
			} else {
				st.VerticalAlign = css.VASuper
			}
		}
	case "u", "ins":
		if !has(c, "text-decoration", "text-decoration-line") {
			st.TextDecoration |= css.DecoUnderline
		}
	case "s", "strike", "del":
		if !has(c, "text-decoration", "text-decoration-line") {
			st.TextDecoration |= css.DecoLineThrough
		}
	case "center":
		if !has(c, "text-align") {
			st.TextAlign = css.TextCenter
		}
	case "a":
		if _, ok := b.n.AttrString("href"); ok {
			if !has(c, "color") {
				if th := env().Theme; th != nil {
					st.Color = th.C.Link
				}
			}
			if !has(c, "cursor") {
				st.Cursor = css.CursorPointer
			}
		}
	case "button":
		if !has(c, "cursor") {
			st.Cursor = css.CursorPointer
		}
		if !has(c, "text-align") {
			st.TextAlign = css.TextCenter
		}
		// Chromium's html.css sizes a button's border box (button
		// {box-sizing: border-box}): Slack's .c-button--small height:28px
		// is 28 with its padding and border
		if !has(c, "box-sizing") {
			st.BoxSizing = css.BorderBox
		}
	case "hr":
		setM(0.5*em, 0.5*em)
		if !has(c, "border", "border-top", "border-width", "border-top-width", "border-style", "border-color") {
			col := color.NRGBA{A: 0x30}
			if th := env().Theme; th != nil {
				col = th.C.Border
			}
			for i := 0; i < 4; i++ {
				st.BorderWidth[i] = 0
			}
			st.BorderWidth[0] = 1
			st.BorderStyle[0] = css.BorderSolid
			st.BorderColor[0] = col
		}
	case "input", "textarea", "select":
		if b.repl == rInput || b.repl == rTextarea || b.repl == rSelect {
			if !has(c, "border", "border-width", "border-style", "border-color", "border-top", "border-top-width") {
				col := color.NRGBA{A: 0x50}
				if th := env().Theme; th != nil {
					col = th.C.Border
				}
				for i := 0; i < 4; i++ {
					st.BorderWidth[i] = 1
					st.BorderStyle[i] = css.BorderSolid
					st.BorderColor[i] = col
				}
			}
			if !has(c, "padding", "padding-top", "padding-left", "padding-right", "padding-bottom", "padding-inline", "padding-block") {
				st.Padding = [4]css.Length{css.Px(2), css.Px(4), css.Px(2), css.Px(4)}
			}
		}
		if !has(c, "cursor") {
			switch b.repl {
			case rInput, rTextarea:
				st.Cursor = css.CursorText
			case rCheck, rRadio, rRange, rSelect:
				st.Cursor = css.CursorDefault
			}
		}
		if b.repl == rTextarea && !has(c, "white-space") {
			st.WhiteSpace = css.WSPreWrap
		}
	case "label":
		if !has(c, "cursor") {
			st.Cursor = css.CursorDefault
		}
	case "dialog":
		v.uaDialog(b, c, em)
	}
}

// uaDialog is the HTML UA stylesheet for <dialog>: closed ones aren't
// rendered; an open one is absolutely positioned, centred across its
// containing block, sized to its content, with a border and 1em of
// padding on Canvas colours; a modal one (:modal) is fixed, centred both
// ways in the window, at most the window less 2em + 6px, and scrolls.
//
//	dialog:not([open]) { display: none }
//	dialog { position: absolute; inset-inline: 0; width: fit-content; height: fit-content;
//	         margin: auto; border: solid; padding: 1em; background: Canvas; color: CanvasText }
//	dialog:modal { position: fixed; overflow: auto; inset-block: 0;
//	               max-width: calc(100% - 6px - 2em); max-height: calc(100% - 6px - 2em) }
func (v *View) uaDialog(b *box, c *css.Cascaded, em float32) {
	st := &b.st
	if _, open := b.n.AttrString("open"); !open {
		if !has(c, "display") {
			st.Display = css.DisplayNone
		}
		return
	}
	modal := b.Modal()
	if !has(c, "position") {
		st.Position = css.PosAbsolute
		if modal {
			st.Position = css.PosFixed
		}
	}
	if !has(c, "inset", "inset-inline", "inset-inline-start", "left") {
		st.Left = css.Zero
	}
	if !has(c, "inset", "inset-inline", "inset-inline-end", "right") {
		st.Right = css.Zero
	}
	if modal {
		if !has(c, "inset", "inset-block", "inset-block-start", "top") {
			st.Top = css.Zero
		}
		if !has(c, "inset", "inset-block", "inset-block-end", "bottom") {
			st.Bottom = css.Zero
		}
		if !has(c, "overflow", "overflow-x") {
			st.OverflowX = css.OverflowAuto
		}
		if !has(c, "overflow", "overflow-y") {
			st.OverflowY = css.OverflowAuto
		}
		limit := css.Length{Pct: 100, Px: -(2*em + 6)}
		if !has(c, "max-width", "max-inline-size") {
			st.MaxWidth = limit
		}
		if !has(c, "max-height", "max-block-size") {
			st.MaxHeight = limit
		}
	}
	if !has(c, "width", "inline-size") {
		st.Width = css.Length{Kind: css.LenFitContent}
	}
	if !has(c, "height", "block-size") {
		st.Height = css.Length{Kind: css.LenFitContent}
	}
	sides := [4][]string{
		{"margin", "margin-top", "margin-block", "margin-block-start"},
		{"margin", "margin-right", "margin-inline", "margin-inline-end"},
		{"margin", "margin-bottom", "margin-block", "margin-block-end"},
		{"margin", "margin-left", "margin-inline", "margin-inline-start"},
	}
	for i, props := range sides {
		if !has(c, props...) {
			st.Margin[i] = css.Auto
		}
	}
	pads := [4][]string{
		{"padding", "padding-top", "padding-block", "padding-block-start"},
		{"padding", "padding-right", "padding-inline", "padding-inline-end"},
		{"padding", "padding-bottom", "padding-block", "padding-block-end"},
		{"padding", "padding-left", "padding-inline", "padding-inline-start"},
	}
	for i, props := range pads {
		if !has(c, props...) {
			st.Padding[i] = css.Px(em)
		}
	}
	th := env().Theme
	if !has(c, "color") && th != nil {
		st.Color = th.C.Fg
	}
	if !has(c, "border", "border-width", "border-style", "border-color", "border-top", "border-right", "border-bottom", "border-left",
		"border-top-width", "border-right-width", "border-bottom-width", "border-left-width",
		"border-top-style", "border-right-style", "border-bottom-style", "border-left-style") {
		for i := 0; i < 4; i++ {
			st.BorderWidth[i] = 3 // medium
			st.BorderStyle[i] = css.BorderSolid
			st.BorderColor[i] = st.Color
		}
	}
	if !has(c, "background", "background-color") && th != nil {
		st.Background.Color = th.C.Bg
	}
}

// uaPost fixes up style facts the layout engine relies on.
func (v *View) uaPost(b *box, c *css.Cascaded, parent *css.Style) {
	st := &b.st
	if st.Display == css.DisplayListItem && b.listMarker == 0 && c == nil {
		b.listMarker = -1
	}
	if b.listMarker == -1 { // inherit from the list
		b.listMarker = 1
		if p := b.parent; p != nil && p.n != nil {
			switch p.n.T {
			case "ol":
				b.listMarker = 2
			}
			if p.listMarker == 0 && p.n.T != "ul" && p.n.T != "ol" {
				b.listMarker = 0
			}
		}
	}
	if b.n != nil && truthy(b.n.P["hidden"]) && !has(c, "display") {
		st.Display = css.DisplayNone
	}
	if b.kind == kElem && b.n.T == "input" {
		if t, _ := b.n.AttrString("type"); strings.EqualFold(t, "hidden") {
			st.Display = css.DisplayNone
		}
	}
	v.pageStyle(st)
	b.cursor = st.Cursor
}

func uaDisplay(t string, r replKind) css.Display {
	switch t {
	case "div", "p", "section", "article", "header", "footer", "nav", "main", "aside", "ul", "ol", "menu",
		"form", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "pre", "figure", "figcaption", "hr",
		"dl", "dt", "dd", "fieldset", "details", "summary", "address", "center", "legend", "dialog", "html", "body", "hgroup", "search":
		return css.DisplayBlock
	case "li":
		return css.DisplayListItem
	case "table":
		return css.DisplayTable
	case "tr":
		return css.DisplayTableRow
	case "td", "th":
		return css.DisplayTableCell
	case "thead", "tbody", "tfoot", "caption", "colgroup":
		return css.DisplayBlock
	case "head", "script", "style", "template", "title", "meta", "link", "noscript", "base", "col", "datalist", "param", "source", "track", "option", "optgroup":
		return css.DisplayNone
	case "button", "input", "select", "textarea", "progress", "meter":
		return css.DisplayInlineBlock
	}
	return css.DisplayInline
}

// isInlineLevel reports whether a box with display d takes part in its
// parent's inline formatting context.
func isInlineLevel(d css.Display) bool {
	switch d {
	case css.DisplayInline, css.DisplayInlineBlock, css.DisplayInlineFlex, css.DisplayInlineGrid:
		return true
	}
	return false
}

func isFlex(d css.Display) bool { return d == css.DisplayFlex || d == css.DisplayInlineFlex }
func isGrid(d css.Display) bool { return d == css.DisplayGrid || d == css.DisplayInlineGrid }

// outOfFlow reports absolute and fixed boxes.
func outOfFlow(st *css.Style) bool {
	return st.Position == css.PosAbsolute || st.Position == css.PosFixed
}

// buildLayoutKids fills b.lk: pseudos and kids, with display:contents
// flattened and, in flex/grid containers, runs of text wrapped in
// anonymous blocks.
func (v *View) buildLayoutKids(b *box, e *css.Env) {
	b.lk = b.lk[:0]
	b.ekidsOK = false
	b.ekids = b.ekids[:0]
	add := func(k *box) { b.lk = append(b.lk, k) }
	if b.before != nil {
		add(b.before)
	}
	var walk func(kids []*box)
	walk = func(kids []*box) {
		for _, k := range kids {
			if k.kind != kText && k.st.Display == css.DisplayContents {
				if k.before != nil {
					add(k.before)
				}
				walk(k.kids)
				if k.after != nil {
					add(k.after)
				}
				continue
			}
			add(k)
		}
	}
	walk(b.kids)
	if b.after != nil {
		add(b.after)
	}
	if b.kind == kText || !(isFlex(b.st.Display) && b.st.LineClamp == 0 || isGrid(b.st.Display) || b.st.Display == css.DisplayTableRow) {
		return
	}
	// Flex/grid: wrap consecutive text runs into anonymous blocks; drop
	// whitespace-only runs.
	out := b.lk[:0:0]
	var run []*box
	flush := func() {
		if len(run) == 0 {
			return
		}
		ws := true
		for _, t := range run {
			if strings.TrimSpace(t.text) != "" {
				ws = false
			}
		}
		if !ws || b.st.WhiteSpace == css.WSPre || b.st.WhiteSpace == css.WSPreWrap {
			a := &box{kind: kAnon, parent: b, v: v, st: inheritOnly(&b.st, e.Fg)}
			a.st.Display = css.DisplayBlock
			a.kids = append([]*box(nil), run...)
			a.lk = a.kids
			out = append(out, a)
		}
		run = run[:0]
	}
	for _, k := range b.lk {
		if k.kind == kText {
			run = append(run, k)
			continue
		}
		flush()
		out = append(out, k)
	}
	flush()
	b.lk = out
}
