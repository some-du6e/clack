package slackc

import (
	"image"
	"image/color"
	"math"
	"slices"
	"strconv"
	"sync/atomic"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/ui/slackc/css"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// View lays out one root's host trees and keeps per-node UI state (hover,
// focus, editors, scroll offsets) keyed by Node.K across trees.
type View struct {
	page         *pageEnv // a Page's view: an isolated document
	intr         uint8    // a table is measuring intrinsic widths (intrMin, intrMax)
	unplaced     uint32   // bumped where a table is sized without placing its cells
	learnPending bool     // a new tree: learn its original's insets after the next layout (reserve.go)
	root         uint64
	hosted       []nsKey // cached native elements under this view's boxes (dropHosted)
	overlay      bool
	layer        jsLayer // the overlay root as a window layer (LayoutOverlays)
	sheet        string  // text of the tree's <style> elements, installed as "root:<id>"

	fr   frame
	name string
	// ownRoot: the native the tree renders as its root "@" node draws
	// that element's box itself (ComponentBox), as a Slot.OwnBox does
	ownRoot bool

	nodes []*Node
	top   []*box
	byK   map[int64]*box
	ns    map[int64]*nodeState
	main  scope
	subs  map[any]*scope
	// prevSubs holds the sub scopes of the tree setTree replaced, by
	// their nodes' stable ids (subStable): the new tree's scope for the
	// same host and nodes takes the old one's place, so its Gio pointer
	// tag (&scope.ptag) lives on. A press under way keeps its release
	// then; a new tag got a Cancel instead, and the release went to the
	// outer scope, which hit-tested an ancestor and clicked that: a JS
	// re-render between a press and its release (the patched Menu's, a
	// mousedown's) lost the click on a plugin's menu row
	// (TestMessageMenuOldMenuRows, alpha.135's release test job).
	prevSubs map[subStable]*scope
	extra    map[*Node]*extraTree

	topEl     css.Element
	topKey    uint64
	hasTop    bool
	topFlex   bool // the parent native's flex items (ClassDef.FlexItems)
	topEls    []css.Element
	topElsOK  bool
	topKids   topKidsStyle // a FlexItems parent's style as :has() on it sees the tree
	stateGen  uint32       // bumped by every box state change (setState)
	anyNone   bool         // a tree had a host without an element (buildBox): positions as selectors see them
	rootStyle css.Style
	rootsGen  uint64 // nativeRootsGen the styles were computed with
	topStyle  *css.Style
	cenv      css.Env

	styleGen  uint32
	styleVer  uint64
	styleDark bool
	styleFont uint32 // theme.FontGen the styles were computed for
	styleWin  image.Point
	needStyle bool
	dirtyGen  uint32 // bumps force a relayout (images arriving, state)

	dp, sp, vw, vh float32
	maxH           int
	pendingImg     bool
	frameNo        uint64
	paintSeq       uint64 // numbers scope paints (scope.paintSeq)
	layGen         uint32 // generation of the scope being laid out
	genSeq         uint32

	// events
	hover    []*box // innermost first
	hoverK   int64
	pressK   int64
	pressBtn pointer.Buttons
	activeK  []int64
	focusK   int64
	seen     [16]evSig
	seenN    int
	lastClk  struct {
		k int64
		t int64
		n int
	}
	// clickDetail is the click (or dblclick) being dispatched's detail: the
	// mouse click's count, 0 for a keyboard's (Blink's simulated click)
	clickDetail int

	dragK    int64
	rangeK   int64
	chainBuf []*box
	filtBuf  []css.Filter
	tip      tipState
	svgCSS   map[*Node]*svgCSS
	svgStyFn func(*Node) *svgCSS
	cmap     colorMap
	cmapFn   func(color.NRGBA) color.NRGBA
}

// colorMap applies the color filters in effect (for the svg renderer).
type colorMap struct{ filt []css.Filter }

func (m *colorMap) apply(c color.NRGBA) color.NRGBA {
	for i := len(m.filt) - 1; i >= 0; i-- {
		c = applyFilter(m.filt[i], c)
	}
	return c
}

// frame is the per-Layout-call context. It must not outlive the call:
// native and orig are cleared before Layout returns.
type frame struct {
	name   string
	orig   Props
	native Native
}

// nodeState is a host node's UI state that survives new trees.
type nodeState struct {
	k                int64
	layer            jsLayer // an in-page modal <dialog> as a window layer (painter.fixed)
	st               css.State
	scrollX, scrollY float32
	hover            bool
	dragging         bool
	dragOff          float32
	thumb            rectF
	ed               *widget.Editor
	edNode           *Node
	sent             []string
	lastText         string
	checked          bool
	checkedSet       bool
	value            string
	valueSet         bool
	open             bool // select dropdown
	rangeV           float64
	rangeDrag        bool
	focused          bool
	autoFocused      bool
	jsFocused        bool // a JS focus() in a modal dialog was applied
	tag              int  // focus tag for non-editor focusables (address used)
	filters          []event.Filter
	focusVal         string // input value when focused (change fires on blur if it differs)
	chkNode          *Node
	host             any
	rect             [4]float32
	rectSent         bool
}

// extraTree is a React-element prop's nodes (not part of the tree).
type extraTree struct {
	boxes []*box
	used  uint64
	up    css.Element // the roots' CSS parent (nil: the patched component's box)
	upKey uint64
	// ps is the parent style the boxes were styled with (psOK: one was
	// given): a different one (LayoutElementText, a theme change)
	// restyles them.
	ps   css.Style
	psOK bool
	els  []css.Element // the roots as selectors see them (elements)
}

// elements is the tree's roots as selectors see them (appendElementKids):
// the children of the element they're laid out in, in Slack's DOM.
func (x *extraTree) elements() []css.Element {
	if x.els == nil {
		x.els = appendElementKids(make([]css.Element, 0, len(x.boxes)), x.boxes)
	}
	return x.els
}

// scope is one independent layout root: the View's tree, or a subtree a
// host component lays out (Host.Children, Element, Nodes, text).
type scope struct {
	v     *View
	root  box
	host  *box // the "@" box of a sub scope (nil for the main scope)
	boxes []*box

	gtx  layout.Context
	key  scopeKey
	ok   bool
	gen  uint32
	dims layout.Dimensions

	natives []*box
	hits    []hitEntry
	// painted is the boxes the scope painted this frame (flushRects),
	// reset by its first paint in a frame only: a scope painted again in
	// the same frame (its host drawn again) paints boxes already listed,
	// which painter.rect doesn't list twice. paintSeq numbers the paint
	// (View.paintSeq), so a box painted again takes the later paint's rect
	painted   []*box
	paintedFr uint64
	paintSeq  uint64
	bounds    rectF

	ptag, ctag, stag int // pointer handler, cursor areas, shields (addresses used)

	origin     f32.Point
	originOK   bool
	otag       byte // marks where the scope paints (WindowPos)
	ptr        f32.Point
	ptrIn      bool
	out        bool // the pointer left it since the last frame, which nothing shows (KeepMove)
	used       uint64
	exact      bool
	fit        bool      // as wide as its content (Host.FitChildren)
	src        css.Style // the style a sub scope's root inherits from
	srcOK      bool
	rectsDirty bool
	rehover    bool
	dropdown   dropState
	// kids marks a scope laying out its host's own children
	// (Host.Children), or the children a native lays out inside its own
	// element (ClassDef.LayoutChildren; src is then that element's
	// style): when CSS makes that box a flex or grid container, its root
	// is that container (hostContainer).
	kids bool
	// place is where the host's native drew this scope, from the host
	// box's content edge (Host.PlaceChildren): window origins and the
	// rects JS reads follow it.
	place f32.Point
	// rectsAt is the window origin the rects JS has were flushed at
	rectsAt f32.Point
}

type scopeKey struct {
	cons     layout.Constraints
	styleGen uint32
	dirtyGen uint32
	dp, sp   float32
	win      image.Point
}

// NewView returns the view for root.
func NewView(root uint64) *View {
	v := &View{root: root, byK: map[int64]*box{}, ns: map[int64]*nodeState{}}
	v.svgStyFn = v.svgSty
	v.cmapFn = v.cmap.apply
	v.main.v = v
	v.main.root.kind = kAnon
	v.main.root.v = v
	return v
}

func (v *View) setMetrics(gtx layout.Context) {
	v.dp = gtx.Metric.PxPerDp
	if v.dp == 0 {
		v.dp = 1
	}
	v.sp = gtx.Metric.PxPerSp
	if v.sp == 0 {
		v.sp = v.dp
	}
	ws := windowSize
	if ws == (image.Point{}) {
		ws = gtx.Constraints.Max
		if ws.X > 1<<20 {
			ws.X = 1920
		}
		if ws.Y > 1<<20 {
			ws.Y = 1080
		}
	}
	v.vw, v.vh = float32(ws.X), float32(ws.Y)
	if v.page != nil {
		v.vw = float32(gtx.Constraints.Max.X) // a page's viewport is its box
	}
	v.maxH = gtx.Constraints.Max.Y
}

// Layout lays out nodes; "@" nodes named name call native.
// treeKidsEl is a FlexItems native as its own selectors see it under a
// patched tree: in Slack's DOM the tree's top elements are its children
// (OnlineCount's count beside the avatar stack in .p-autoclog__hook).
type treeKidsEl struct {
	css.Element // the native (*nativeEl, or *kidsEl with declared kids)
	v           *View
}

func (e *treeKidsEl) Kids() []css.Element {
	top := e.v.topElements()
	k, ok := e.Element.(css.KidsElement)
	if !ok || len(k.Kids()) == 0 {
		return top
	}
	return append(append([]css.Element(nil), k.Kids()...), top...)
}

// HasText reports text among the tree's top nodes (its children, so
// :empty doesn't match).
func (e *treeKidsEl) HasText() bool {
	var text func(bs []*box) bool
	text = func(bs []*box) bool {
		for _, b := range bs {
			if b.kind == kText && b.text != "" || b.none && text(b.kids) {
				return true
			}
		}
		return false
	}
	return text(e.v.top)
}

// topKidsStyle is View.withTopKids' cache.
type topKidsStyle struct {
	gen            uint64 // bumped by setTree
	ok             bool
	forGen, forKey uint64 // what it was computed for: the tree, the native's stack key,
	forVer         uint64 // the style sheets,
	forState       uint32 // the boxes' states (stateGen)
	forDark        bool
	el             *treeKidsEl
	decls          css.Decls // the native's declarations as cascaded
	st             css.Style
	set            propSet
	key            uint64
}

// topKidsSeq numbers withTopKids' styles across views.
var topKidsSeq atomic.Uint64

// withTopKids is a FlexItems native's element, style and stack key as a
// :has() rule on it sees this tree's top elements as its children:
// .p-autoclog__hook:has(> .slick-online-count) makes the hook a flex row
// once OnlineCount's count is in the tree. It is cascaded again when the
// tree, the native or the sheets change; the key changes with it. A box
// changing state (:has(> .x:hover)) cascades it again too, and keeps its
// style and key when the same declarations win.
func (v *View) withTopKids(el css.Element, key uint64) (css.Element, *css.Style, uint64) {
	tk := &v.topKids
	ver := Styles.Version()
	dark := env().Theme != nil && env().Theme.Dark
	if tk.ok && tk.forGen == tk.gen && tk.forKey == key && tk.forVer == ver && tk.forDark == dark {
		v.topEl = tk.el
		if tk.forState == v.stateGen {
			return tk.el, &tk.st, tk.key
		}
		if c := Styles.Cascade(tk.el, css.PseudoNone, nil, cssEnv()); slices.Equal(c.Decls, tk.decls) {
			tk.forState = v.stateGen
			return tk.el, &tk.st, tk.key
		}
	}
	kel := &treeKidsEl{Element: el, v: v}
	v.topEl = kel // the top elements' parent while the cascade matches them
	var ps *css.Style
	if n := len(stack); n >= 2 {
		ps = stack[n-2].style
	}
	e := cssEnv()
	c := Styles.Cascade(kel, css.PseudoNone, nil, e)
	tk.decls = slices.Clone(c.Decls)
	tk.st = css.Compute(&c, ps, e)
	tk.set = propsOf(&c)
	ne, _ := el.(*nativeEl)
	if k, ok := el.(*kidsEl); ok {
		ne = k.nativeEl
	}
	if ne != nil {
		if vs := scopeVarsOf(ne, tk.st.Vars); vs != nil {
			tk.st.Vars = vs // a theme scope's tokens (scopevars.go), as lookupNative gives them
		}
	}
	tk.ok, tk.forGen, tk.forKey, tk.forVer, tk.forState, tk.forDark = true, tk.gen, key, ver, v.stateGen, dark
	// a key no other view's has had: natives under it (callNative pushes
	// it) are cached by it, and another header's tree differs
	tk.el, tk.key = kel, mix(key^topKidsSeq.Add(1)*0x9e3779b97f4a7c15)
	return kel, &tk.st, tk.key
}

func (v *View) Layout(gtx layout.Context, nodes []*Node, name string, orig Props, native Native) layout.Dimensions {
	v.fr = frame{name: name, orig: orig, native: native}
	v.frameNo++
	v.setMetrics(gtx)
	if name != v.name {
		v.name = name
		v.needStyle = true
	}
	if !sameNodes(v.nodes, nodes) {
		v.setTree(nodes)
	}
	el, st, key := stackParent()
	if v.page != nil {
		el, st, key = nil, nil, 0 // inherits nothing from the app
		if w := gtx.Constraints.Max.X; w != v.page.width {
			v.page.width, v.needStyle = w, true
		}
	}
	if f := flexParent(el); f != v.topFlex {
		v.topFlex = f
		v.needStyle = true
	}
	if v.topFlex && st != nil {
		el, st, key = v.withTopKids(el, key)
	}
	if key != v.topKey || (st != nil) != v.hasTop {
		v.topKey, v.hasTop = key, st != nil
		if st != nil {
			v.rootStyle = *st
			v.topStyle = &v.rootStyle
		} else {
			v.topStyle = nil
		}
		v.needStyle = true
	}
	v.topEl = el
	if ver := v.engine().Version(); ver != v.styleVer {
		v.styleVer = ver
		v.needStyle = true
	}
	if g := nativeRootsGen.Load(); g != v.rootsGen {
		v.rootsGen = g // a native's root became known: "@" displays follow it
		v.needStyle = true
	}
	if g := theme.FontGen(); g != v.styleFont {
		v.styleFont = g // the UI font changed: its tracking variables (tracking.go)
		v.needStyle = true
	}
	dark := v.page == nil && env().Theme != nil && env().Theme.Dark
	if dark != v.styleDark {
		v.styleDark = dark
		v.needStyle = true
	}
	if !Styles.Empty() && windowSize != v.styleWin {
		v.styleWin = windowSize
		v.needStyle = true
	}
	if v.needStyle {
		v.needStyle = false
		v.restyle()
	}
	if v.pendingImg {
		v.pendingImg = false
		v.dirtyGen++
	}
	s := &v.main
	s.exact = v.overlay
	dims := s.run(gtx)
	v.drawTip(gtx)
	v.sweep()
	v.topEl = nil
	v.fr = frame{}
	return dims
}

func sameNodes(a, b []*Node) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return a != nil || b == nil
}

// setTree installs a new delivered tree.
func (v *View) setTree(nodes []*Node) {
	v.nodes = nodes
	v.learnPending = true // where its original sits (reserve.go)
	v.syncSheet(nodes)
	clear(v.byK)
	v.top = v.buildBoxes(nodes, nil)
	v.topElsOK = false
	v.topKids.gen++
	v.main.boxes = v.top
	v.main.root.lk = v.top
	v.main.ok = false
	v.prevSubs = nil
	for key, sc := range v.subs {
		if st, ok := key.(subKey); ok {
			if id, ok := st.stable(); ok {
				if v.prevSubs == nil {
					v.prevSubs = map[subStable]*scope{}
				}
				v.prevSubs[id] = sc
				// only its address is reused (sub): the replaced
				// tree's boxes go now, not at the next tree
				*sc = scope{v: v}
			}
		}
	}
	v.subs = nil
	v.extra = nil
	v.svgCSS = nil
	for k, ns := range v.ns {
		b := v.byK[k]
		if b == nil {
			delete(v.ns, k)
			continue
		}
		b.ns = ns
		b.state = ns.st
	}
	clear(v.hover[:cap(v.hover)])
	v.hover = v.hover[:0]
	clear(v.chainBuf[:cap(v.chainBuf)])
	v.tip = tipState{} // its box is the old tree's; the next hover sets it again
	if b := v.byK[v.hoverK]; b != nil {
		for x := b; x != nil; x = x.parent {
			if x.isElem() {
				v.hover = append(v.hover, x)
			}
		}
	}
	v.needStyle = true
}

// state returns (creating) the node state for b.
func (v *View) state(b *box) *nodeState {
	if b.ns != nil {
		return b.ns
	}
	k := b.k()
	if k == 0 {
		b.ns = &nodeState{}
		return b.ns
	}
	ns := v.ns[k]
	if ns == nil {
		ns = &nodeState{k: k}
		v.ns[k] = ns
	}
	b.ns = ns
	return ns
}

// Close releases the view's state.
func (v *View) Close() {
	v.dropHosted()
	if v.sheet != "" {
		v.sheet = ""
		RemoveStyle(v.sheetKey())
	}
	v.nodes = nil
	v.top = nil
	clear(v.byK)
	clear(v.ns)
	v.subs = nil
	v.prevSubs = nil
	v.extra = nil
	v.hover = nil
	v.chainBuf, v.tip = nil, tipState{}
	v.main = scope{v: v}
	v.fr = frame{}
	v.topEl = nil
}

func (v *View) hostState(k int64, mk func() any) any {
	b := v.byK[k]
	var ns *nodeState
	if b != nil {
		ns = v.state(b)
	} else {
		ns = v.ns[k]
		if ns == nil {
			ns = &nodeState{k: k}
			v.ns[k] = ns
		}
	}
	if ns.host == nil {
		ns.host = mk()
	}
	return ns.host
}

// sweep drops sub scopes and element trees not drawn for a while.
func (v *View) sweep() {
	if v.frameNo%64 != 0 {
		return
	}
	for k, s := range v.subs {
		if v.frameNo-s.used > 120 {
			delete(v.subs, k)
		}
	}
	for k, x := range v.extra {
		if v.frameNo-x.used > 120 {
			delete(v.extra, k)
		}
	}
}

// --- scopes ---

// windowOrigin is where the scope is in the window. What is drawn by it
// follows it (WindowPos): a move asks for the frame that sees it.
func (s *scope) windowOrigin() (float32, float32) { return s.originBy(WindowPos) }

// originBy is windowOrigin read with pos: WindowPos, WindowPosSettled or
// windowPosNow, by what a move of the scope has to ask for.
func (s *scope) originBy(pos func(layout.Context, event.Tag) (image.Point, bool)) (float32, float32) {
	if s.v.overlay && s.host == nil {
		return 0, 0
	}
	// where the router had it last frame, else what pointer events taught
	if p, ok := pos(s.gtx, &s.otag); ok {
		return float32(p.X), float32(p.Y)
	}
	if s.originOK {
		return s.origin.X, s.origin.Y
	}
	if s.host != nil && s.host.scope != nil && s.host.scope != s {
		hx, hy := s.host.scope.originBy(pos)
		return hx + s.host.ax + s.host.bd[3] + s.host.pad[3] + s.place.X, hy + s.host.ay + s.host.bd[0] + s.host.pad[0] + s.place.Y
	}
	return 0, 0
}

func (s *scope) run(gtx layout.Context) layout.Dimensions {
	v := s.v
	s.gtx = gtx
	s.used = v.frameNo
	saveGen := v.layGen
	key := scopeKey{cons: gtx.Constraints, styleGen: v.styleGen, dirtyGen: v.dirtyGen, dp: v.dp, sp: v.sp, win: windowSize}
	if !s.ok || key != s.key {
		s.key = key
		s.layout()
	}
	v.layGen = s.gen
	for pass := 0; pass < 3; pass++ {
		if !s.drawNatives() {
			break
		}
		s.layout()
	}
	v.layGen = saveGen
	s.paint()
	s.events()
	s.flushRects()
	s.gtx = layout.Context{}
	return s.dims
}

// layout lays out the scope's tree under s.gtx's constraints.
func (s *scope) layout() {
	v := s.v
	saveGen := v.layGen
	v.genSeq++
	s.gen = v.genSeq
	v.layGen = s.gen
	s.ok = true
	s.rectsDirty = true
	cs := s.gtx.Constraints
	root := &s.root
	root.scope = s
	root.lp = nil
	for _, b := range s.boxes {
		setScope(b, s)
	}
	root.lk = flatContents(s.boxes)
	maxW := float32(cs.Max.X)
	if cs.Max.X >= 1<<24 {
		maxW = inf
	}
	maxH := float32(cs.Max.Y)
	exact := s.exact || cs.Min.Y == cs.Max.Y && cs.Max.Y < 1<<24
	c := lc{availW: maxW, cbW: maxW, cbH: -1, bfc: true}
	if exact {
		c.cbH = maxH
		c.fixedH, c.fixH = true, maxH
	}
	// A tree of inline-level content (a patched sender name, a badge)
	// is as wide as its content; block-level roots fill the width like
	// they would in their DOM parent. The flex items of a FlexItems
	// native are as wide as their content too: the native places the
	// tree as one more item (the help button's caller right-aligns it).
	flexItems := s == &v.main && v.topFlex && v.topStyle != nil && (v.topStyle.Display == css.DisplayFlex || v.topStyle.Display == css.DisplayInlineFlex)
	// A native's own children are its items when CSS makes its box a flex
	// or grid container (hostContainer); the native places them, so the
	// container is as wide as they are, like FlexItems' root.
	hostBox := s.hostContainer()
	if s.exact || !s.fit && !flexItems && !hostBox && !s.inlineRoot() && maxW < inf/2 {
		c.fixedW, c.fixW = true, maxW
	} else {
		c.shrink = true
	}
	if s.root.st.FontSize == 0 {
		s.root.st = v.initialStyle(v.cssEnv().Fg)
	}
	root.st.Display = css.DisplayBlock
	if ps := v.topStyle; flexItems {
		// the parent native's flex items (ClassDef.FlexItems)
		root.st.Display = css.DisplayFlex
		root.st.FlexDirection, root.st.FlexWrap = ps.FlexDirection, ps.FlexWrap
		root.st.JustifyContent, root.st.AlignItems, root.st.AlignContent = ps.JustifyContent, ps.AlignItems, ps.AlignContent
		root.st.JustifyItems = ps.JustifyItems
		root.st.RowGap, root.st.ColGap = ps.RowGap, ps.ColGap
	} else if ps := &s.src; hostBox {
		root.st.Display = css.DisplayFlex
		if isGrid(ps.Display) {
			root.st.Display = css.DisplayGrid
		}
		root.st.FlexDirection, root.st.FlexWrap = ps.FlexDirection, ps.FlexWrap
		root.st.JustifyContent, root.st.AlignItems, root.st.AlignContent = ps.JustifyContent, ps.AlignItems, ps.AlignContent
		root.st.JustifyItems = ps.JustifyItems
		root.st.RowGap, root.st.ColGap, root.st.GridColumns = ps.RowGap, ps.ColGap, ps.GridColumns
	}
	root.lastOK = false
	v.layout(root, c)
	if !s.exact && root.w < float32(cs.Min.X) {
		c.shrink = false
		c.fixedW, c.fixW = true, float32(cs.Min.X)
		v.layout(root, c)
	}
	s.natives = s.natives[:0]
	s.postLayout()
	w := ceilI(root.w)
	h := ceilI(root.h)
	if h < cs.Min.Y {
		h = cs.Min.Y
	}
	if w < cs.Min.X {
		w = cs.Min.X
	}
	if w > cs.Max.X {
		w = cs.Max.X
	}
	if h > cs.Max.Y {
		h = cs.Max.Y
	}
	s.dims = layout.Dimensions{Size: image.Pt(w, h)}
	if root.base >= 0 {
		s.dims.Baseline = h - int(math.Round(float64(root.base)))
	}
	v.layGen = saveGen
}

// flatContents is a scope's top-level boxes with display:contents ones
// replaced by their layout kids, as buildLayoutKids does below the root:
// a contents wrapper around a tree's top (Slick ChatTabs' layout div)
// leaves its children laid out against the scope, so percentages and
// flex sizes resolve as in a browser. boxes itself when there are none.
func flatContents(boxes []*box) []*box {
	n := -1
	for i, b := range boxes {
		if b.kind != kText && b.st.Display == css.DisplayContents {
			n = i
			break
		}
	}
	if n < 0 {
		return boxes
	}
	out := append(make([]*box, 0, len(boxes)+4), boxes[:n]...)
	for _, b := range boxes[n:] {
		if b.kind != kText && b.st.Display == css.DisplayContents {
			out = append(out, b.lk...) // its pseudos and kids, contents already flattened
			continue
		}
		out = append(out, b)
	}
	return out
}

// hostContainer reports a Host.Children scope whose host box CSS makes a
// flex or grid container, or a ClassDef.LayoutChildren scope whose
// element is one: in the browser the element lays its children out as
// its items (Slack's .c-button is inline-flex; OwlMode's Save in Taut is
// display:flex with gap 6px, an icon and a bare text run; the reaction
// pill's .c-reaction is inline-flex, its emoji and count 4px apart and
// centred). buildLayoutKids already wrapped the host's text runs into
// anonymous items, which a block root would stack.
func (s *scope) hostContainer() bool {
	if !s.kids || !s.srcOK {
		return false
	}
	d := s.src.Display
	return isFlex(d) && s.src.LineClamp == 0 || isGrid(d)
}

// inlineRoot reports a scope whose in-flow top-level boxes are all
// inline-level.
func (s *scope) inlineRoot() bool {
	for _, b := range s.root.lk {
		if b.kind == kText {
			continue
		}
		if b.st.Display == css.DisplayNone || outOfFlow(&b.st) {
			continue
		}
		if !isInlineLevel(b.st.Display) {
			return false
		}
	}
	return true
}

func setScope(b *box, s *scope) {
	b.scope = s
	if b.native {
		return // its children belong to the host's sub scopes
	}
	for _, k := range b.lk {
		setScope(k, s)
	}
}

func (s *scope) addNative(b *box) { s.natives = append(s.natives, b) }

// measureNative measures a native widget under cs without delivering
// input. This frame's real draw under the same constraints is reused.
func (s *scope) measureNative(b *box, cs layout.Constraints) dimsF {
	v := s.v
	k := ck(cs)
	if b.natDrawn && b.natFrame == v.frameNo && b.natDrawCons == k {
		return b.natReal
	}
	if k.minW == k.maxW && k.minH == k.maxH && fills(b.n) {
		// its size is known. The primary view is such a native under a
		// plugin's layout (ChatTabs): each restyle of the plugin's tree laid
		// the whole channel out here, threw it away and laid it out again
		// to draw. One that doesn't fill after all is laid out again with
		// its real size (drawNatives).
		return dimsF{float32(k.maxW), float32(k.maxH), -1}
	}
	if b.natMeasFr != v.frameNo {
		b.natMeasFr = v.frameNo
		for i := range b.natMeas {
			b.natMeas[i].ok = false
		}
	}
	for i := range b.natMeas {
		if b.natMeas[i].ok && b.natMeas[i].ck == k {
			return b.natMeas[i].d
		}
	}
	g := s.gtx.Disabled()
	g.Constraints = cs
	m := op.Record(g.Ops)
	d := s.measureCall(g, b)
	m.Stop()
	df := dimsOf(d)
	e := &b.natMeas[b.natMeasN%uint8(len(b.natMeas))]
	b.natMeasN++
	e.ok, e.ck, e.d = true, k, df
	return df
}

// measureCall is callNative inside a measure pass (measuring), which ends
// even if the native panics.
func (s *scope) measureCall(g layout.Context, b *box) layout.Dimensions {
	measuring++
	defer func() { measuring-- }()
	return s.callNative(g, b)
}

func dimsOf(d layout.Dimensions) dimsF {
	base := float32(-1)
	if d.Baseline > 0 {
		base = float32(d.Size.Y - d.Baseline)
	}
	return dimsF{float32(d.Size.X), float32(d.Size.Y), base}
}

// drawNatives draws every native widget once for real (recorded, placed
// by paint). It reports whether some size differs from the layout's.
func (s *scope) drawNatives() bool {
	v := s.v
	changed := false
	for _, b := range s.natives {
		// Reuse this frame's draw unless it ran without input (inside a
		// parent native's measure pass, gtx.Disabled()) and this pass has
		// input: natives nested under a patch must see their events.
		live := s.gtx.Source.Enabled()
		if b.natDrawn && b.natFrame == v.frameNo && b.natDrawCons == b.natCons && (b.natLive || !live) {
			continue
		}
		g := s.gtx
		g.Constraints = b.natCons.cons()
		m := op.Record(g.Ops)
		d := s.callNative(g, b)
		b.natCall = m.Stop()
		b.natDrawn, b.natFrame, b.natDrawCons, b.natLive = true, v.frameNo, b.natCons, live
		b.natReal = dimsOf(d)
		if b.natReal != b.natLaid {
			changed = true
		}
	}
	return changed
}

// callNative calls the widget behind an "@" box with its host ancestors
// on the element stack.
func (s *scope) callNative(gtx layout.Context, b *box) layout.Dimensions {
	v := s.v
	var chain [64]*box
	n := 0
	// Climb to the root of b's tree, or to the root of the extra tree it
	// belongs to when that root is anchored (up): the elements above an
	// anchored root are the ones already on the stack.
	for p := b; p.up == nil && n < len(chain); {
		if p = p.parent; p == nil {
			break
		}
		if p.isElem() {
			chain[n] = p
			n++
		}
	}
	// a native at the top of a FlexItems parent's tree has that parent as
	// selectors see it with the tree (withTopKids), not the bare native the
	// stack holds: its rules' :has() on the parent see the tree
	root := b
	for root.parent != nil && root.up == nil {
		root = root.parent
	}
	pushed := n
	if tk, ok := v.topEl.(*treeKidsEl); ok && root.up == nil && v.topKids.ok {
		pushHost(tk, &v.topKids.st, v.topKids.set, v.topKids.key)
		pushed++
	}
	for i := n - 1; i >= 0; i-- {
		p := chain[i]
		pushHost(p, &p.st, p.set, p.key)
	}
	var d layout.Dimensions
	prev := curRender
	b.rctx = renderCtx{view: v, fr: &v.fr, st: &b.st, n: b.n, depth: len(stack)}
	curRender = &b.rctx
	d = probeNative(b.n.N, func() layout.Dimensions {
		switch slot, isSlot := SlotOf(b.n); {
		case isSlot:
			if slot.Native != nil {
				return slot.Native(gtx, nativeProps(b))
			}
		case b.n.N == v.fr.name && v.fr.name != "":
			if v.fr.native != nil {
				return v.fr.native(gtx, nativeProps(b))
			}
		case b.hostFn != nil:
			b.host = Host{Node: b.n, Props: b.n.P, Style: &b.st, view: v, fr: &v.fr, set: b.set}
			return b.hostFn(gtx, &b.host)
		}
		return layout.Dimensions{}
	})
	curRender = prev
	for i := 0; i < pushed; i++ {
		popHost()
	}
	return d
}

// nativeProps is what a native gets from <Original {...props}>{children}:
// the props, plus the rendered children as an Element under "children"
// (PropChildren) when the plugin passed any. Built once per tree.
func nativeProps(b *box) Props {
	n := b.n
	if len(n.C) == 0 {
		return n.P
	}
	if b.nprops == nil {
		p := make(Props, len(n.P)+1)
		for k, x := range n.P {
			p[k] = x
		}
		p["children"] = Element{Nodes: n.C}
		b.nprops = p
	}
	return b.nprops
}

// paint paints the scope at the current op origin and registers its
// input areas.
func (s *scope) paint() {
	gtx := s.gtx
	p := painter{v: s.v, s: s, gtx: gtx, ops: gtx.Ops, clip: noClip}
	s.hits = s.hits[:0]
	if measuring == 0 {
		if s.paintedFr != s.v.frameNo {
			s.painted, s.paintedFr = s.painted[:0], s.v.frameNo
		}
		s.v.paintSeq++
		s.paintSeq = s.v.paintSeq
	}
	s.bounds = rectF{}
	p.filt = s.v.filtBuf[:0]
	MarkOrigin(gtx, &s.otag)
	p.paintBox(&s.root, 0, 0)
	s.v.filtBuf = p.filt[:0]
	s.drawDropdown(&p)
	// The scope's pointer handler sits on top of everything it drew,
	// pass-through, so natives below get their events and so do we.
	if !s.bounds.empty() {
		r := irect(s.bounds)
		ar := clip.Rect(r).Push(gtx.Ops)
		pp := pointer.PassOp{}.Push(gtx.Ops)
		event.Op(gtx.Ops, &s.ptag)
		pp.Pop()
		ar.Pop()
		if f := CurrentInspectFrame(); f != nil {
			f.tree(gtx, s, r) // the inspect tool (inspect.go)
		}
	}
}

// --- host component entry points (host.go) ---

func (v *View) boxOf(n *Node) *box {
	if n == nil {
		return nil
	}
	if n.K != 0 {
		if b := v.byK[n.K]; b != nil && b.n == n {
			return b
		}
	}
	for _, x := range v.extra {
		for _, b := range x.boxes {
			if r := findBox(b, n); r != nil {
				return r
			}
		}
	}
	for _, b := range v.top {
		if r := findBox(b, n); r != nil {
			return r
		}
	}
	return nil
}

func findBox(b *box, n *Node) *box {
	if b.n == n {
		return b
	}
	for _, k := range b.kids {
		if r := findBox(k, n); r != nil {
			return r
		}
	}
	return nil
}

type subKey struct {
	b    *box
	kind uint8
	ptr  any
}

// subStable is a subKey by the stable host-instance ids (Node.K) of its
// host and first node, which a new tree from JS keeps for the same
// elements (React's reconciliation) while its boxes and nodes are new.
type subStable struct {
	host, first int64
	kind        uint8
}

func (k subKey) stable() (subStable, bool) {
	id := subStable{kind: k.kind}
	if k.b != nil {
		id.host = k.b.k()
	}
	if n, ok := k.ptr.(*Node); ok && n != nil {
		id.first = n.K
	}
	switch k.kind {
	case 1: // a host's own children: the host's id
		return id, id.host != 0
	case 2: // nodes a native lays out: those nodes' id
		return id, id.first != 0
	}
	return id, false // text: nothing to click, keyed by its content
}

func (v *View) sub(key subKey, host *box, st *css.Style) *scope {
	if v.subs == nil {
		v.subs = map[any]*scope{}
	}
	s := v.subs[key]
	if s == nil {
		if id, ok := key.stable(); ok && v.prevSubs[id] != nil {
			// the replaced tree's scope for these elements, as new but
			// at its address: its pointer tag stays the handler Gio
			// routes the pointer's press, drag and release to
			s = v.prevSubs[id]
			delete(v.prevSubs, id)
			*s = scope{}
		} else {
			s = &scope{}
		}
		s.v, s.host = v, host
		s.root.kind = kAnon
		s.root.v = v
		v.subs[key] = s
	}
	if st != nil && (!s.srcOK || !sameStyleShallow(&s.src, st)) {
		s.src, s.srcOK = *st, true
		s.root.st = inheritOnly(st, cssEnv().Fg)
		s.root.st.Display = css.DisplayBlock
		s.ok = false
	}
	return s
}

// sameStyleShallow compares the fields a sub root inherits.
func sameStyleShallow(a, b *css.Style) bool {
	return a.Color == b.Color && a.FontSize == b.FontSize && a.FontWeight == b.FontWeight && a.Italic == b.Italic &&
		a.LineHeight == b.LineHeight && a.WhiteSpace == b.WhiteSpace && a.TextAlign == b.TextAlign &&
		a.FontFamily == b.FontFamily && a.LetterSpacing == b.LetterSpacing && a.Display == b.Display &&
		a.FlexDirection == b.FlexDirection && a.AlignItems == b.AlignItems && a.JustifyContent == b.JustifyContent && a.JustifyItems == b.JustifyItems &&
		a.ColGap == b.ColGap && a.RowGap == b.RowGap && a.TextTransform == b.TextTransform && a.Cursor == b.Cursor &&
		a.FlexWrap == b.FlexWrap && a.AlignContent == b.AlignContent && a.GridColumns == b.GridColumns && a.LineClamp == b.LineClamp
}

func (v *View) runSub(gtx layout.Context, s *scope, host *box) layout.Dimensions {
	if v.dp == 0 {
		v.setMetrics(gtx)
	}
	if host != nil {
		pushHost(host, &host.st, host.set, host.key)
		defer popHost()
	}
	return s.run(gtx)
}

func (v *View) layoutKids(gtx layout.Context, fr *frame, n *Node, st *css.Style, fit bool) layout.Dimensions {
	b := v.boxOf(n)
	if b == nil {
		return layout.Dimensions{}
	}
	s := v.sub(subKey{b: b, kind: 1}, b, st)
	s.kids, s.fit = true, fit
	if s.boxes == nil || len(s.boxes) != len(b.lk) || len(b.lk) > 0 && &s.boxes[0] != &b.lk[0] {
		s.boxes = b.lk
		s.root.lk = b.lk
		s.ok = false
	}
	return v.runSub(gtx, s, b)
}

func (v *View) layoutNodes(gtx layout.Context, fr *frame, nodes []*Node, parent *Node, st *css.Style) layout.Dimensions {
	return v.layoutNodesIn(gtx, fr, nodes, parent, st, false)
}

// layoutNodesIn is layoutNodes; kids: the nodes are the children of a
// native's own element whose style is st (ClassDef.LayoutChildren), a
// flex container's flex items (hostContainer).
func (v *View) layoutNodesIn(gtx layout.Context, fr *frame, nodes []*Node, parent *Node, st *css.Style, kids bool) layout.Dimensions {
	if len(nodes) == 0 {
		return layout.Dimensions{}
	}
	pb := v.boxOf(parent)
	if v.extra == nil {
		v.extra = map[*Node]*extraTree{}
	}
	up, upKey := nativeAnchor()
	x := v.extra[nodes[0]]
	restyled := x == nil || x.up != up || x.upKey != upKey || st != nil && (!x.psOK || !sameStyleShallow(&x.ps, st))
	if x == nil {
		x = &extraTree{boxes: v.buildBoxes(nodes, pb)}
		for _, b := range x.boxes {
			b.xt = x
		}
		v.extra[nodes[0]] = x
	}
	if restyled {
		x.up, x.upKey = up, upKey
		if st != nil {
			x.ps, x.psOK = *st, true
		}
		for _, b := range x.boxes {
			b.up = up
		}
		e := cssEnv()
		ps := st
		if ps == nil && pb != nil {
			ps = &pb.st
		}
		if ps == nil {
			s := v.initialStyle(e.Fg)
			ps = &s
		}
		for _, b := range x.boxes {
			v.styleBox(b, ps, &e)
		}
	}
	x.used = v.frameNo
	s := v.sub(subKey{b: pb, kind: 2, ptr: nodes[0]}, pb, st)
	if s.boxes == nil || restyled {
		s.boxes = x.boxes
		s.root.lk = x.boxes
		s.ok = false
	}
	if s.kids != kids {
		s.kids, s.ok = kids, false
	}
	if up != nil {
		// The stack already ends in the native's own elements; pushing
		// pb would put the patched component's host chain on top of them.
		return v.runSub(gtx, s, nil)
	}
	return v.runSub(gtx, s, pb)
}

// nativeAnchor is the CSS parent for nodes a native lays out after
// entering its own elements (ClassDef.Enter), as Slack's DOM has them:
// TextyButtons' Original draws .c-texty_buttons and lays the
// TextyButtonOverflow children out inside it, so SlimMessageBox's
// `.c-texty_buttons [data-qa=emoji_toolbar_button]` reaches the emoji
// button. nil when the native entered nothing (or none is drawing): the
// nodes keep the patched component's box as their parent.
func nativeAnchor() (css.Element, uint64) {
	c := curRender
	if c == nil || len(stack) <= c.depth {
		return nil, 0
	}
	e := &stack[len(stack)-1]
	return e.el, e.key
}

type textKey struct {
	st *css.Style
	s  string
}

func (v *View) layoutText(gtx layout.Context, fr *frame, txt string, st *css.Style) layout.Dimensions {
	s := v.sub(subKey{kind: 3, ptr: textKey{st, txt}}, nil, st)
	if s.boxes == nil {
		t := &box{kind: kText, text: txt, v: v, parent: &s.root}
		s.boxes = []*box{t}
		s.root.lk = s.boxes
		s.ok = false
	}
	return v.runSub(gtx, s, nil)
}

// --- rects for getBoundingClientRect / ResizeObserver ---

var pendingRects map[int64][4]float32

// measuring counts the native measure passes in progress (measureNative;
// UI goroutine): what they lay out and paint is discarded, so the scopes
// they run (a host's children) leave the boxes' rects, and the rects JS
// has, as the frame's draw put them.
var measuring int

func (s *scope) flushRects() {
	if bridge() == nil || measuring > 0 || s.v.page != nil {
		return
	}
	// A sub scope's origin follows its host, painted after the native
	// that runs the scope: when only the host moved (its first frame, a
	// placement after the measures), its boxes' rects move too. Nothing is
	// drawn by them: a move's last rects reach JS once it is over.
	ox, oy := s.originBy(WindowPosSettled)
	if !s.rectsDirty && ox == s.rectsAt.X && oy == s.rectsAt.Y {
		return
	}
	s.rectsDirty = false
	s.rectsAt = f32.Pt(ox, oy)
	v := s.v
	for _, b := range s.painted {
		k := b.k()
		if k == 0 || b.rectFr != v.frameNo {
			continue
		}
		r := b.rect
		w := [4]float32{(r.x0 + ox) / v.dp, (r.y0 + oy) / v.dp, (r.x1 - r.x0) / v.dp, (r.y1 - r.y0) / v.dp}
		ns := v.state(b)
		if ns.rectSent && ns.rect == w {
			continue
		}
		ns.rect, ns.rectSent = w, true
		if pendingRects == nil {
			pendingRects = map[int64][4]float32{}
		}
		pendingRects[k] = w
	}
}

func flushRects(b Bridge) {
	if len(pendingRects) == 0 {
		return
	}
	r := pendingRects
	pendingRects = nil
	b.SetRects(r)
}

// syncSheet installs the text of <style> elements a plugin renders inside
// its tree as a sheet that lives as long as the root (React apps put
// their CSS there).
func (v *View) syncSheet(nodes []*Node) {
	var sb []byte
	var walk func(ns []*Node)
	walk = func(ns []*Node) {
		for _, n := range ns {
			if n.T == "style" {
				for _, c := range n.C {
					if c.IsText() {
						sb = append(sb, c.V...)
					}
				}
				sb = append(sb, '\n')
				continue
			}
			if !n.IsText() {
				walk(n.C)
			}
		}
	}
	walk(nodes)
	if string(sb) == v.sheet {
		return
	}
	v.sheet = string(sb)
	if v.sheet == "" {
		RemoveStyle(v.sheetKey())
	} else {
		SetStyle(v.sheetKey(), v.sheet)
	}
}

func (v *View) sheetKey() string { return "root:" + strconv.FormatUint(v.root, 10) }
