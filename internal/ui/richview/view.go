package richview

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"strings"
	"time"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/ctxclick"
	"github.com/some-du6e/clack/internal/ui/hovercard"
	"github.com/some-du6e/clack/internal/ui/keepmove"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

// View lays out and draws one Doc. Keep one View per message and reuse it
// across frames; the layout is cached until the doc, the width, the scale
// or the Style generation changes.
type View struct {
	// hitImgs is the last Layout's image cache, for HitAt (an
	// AttachmentImage's PlayPauseAnimations turns on once its image
	// decodes as an animation)
	hitImgs Images
	doc     richtext.Doc
	opts    Options
	// under is the opaque fill the View sits on when it isn't its
	// palette's panel (SetUnder): the boxes' see-through fills (box.see)
	// composite over it
	under color.NRGBA

	d       display
	laidW   int
	laidPx  float32
	laidSp  float32
	laidGen uint32
	laidEl  uint32 // Options.Elements version the layout was made with
	laidPf  uint32 // uipref.Gen the layout was made with (jumbomoji, swatches, link underlines, inline media)
	laidXp  uint64 // the expandables' generation it was made with (expander.go: collapsed previews)
	dirty   bool

	ops      op.Ops
	call     op.CallOp // the recording under the images it doesn't hold (liveImgs)
	callTop  op.CallOp // … and over them
	callEll  op.CallOp // a clamp's "…", over the components too
	recorded bool
	// recHover is the hovered target whose text the recording drew in
	// Slack's hover color (a pill's: hoverText), -1 none
	recHover int16
	pending  []int32 // imgs (>=0) or ^frag index of images not yet decoded
	live     []int32 // frags of animated emoji: drawn every frame, not recorded
	liveImgs []int32 // imgs of animated GIFs (animated.go): drawn every frame, not recorded
	// playing: the stills the viewer played (PlayPauseAnimations with
	// animations off; animated.go), by the animated source's URL
	playing map[string]bool
	// the Expand buttons (animated.go): index+1 under the press and the
	// pointer, and when the pointer reached one (its tooltip's delay)
	expPress, expHot int
	expTipAt         time.Time

	// Slack components (comps.go): the mode the layout was made in, each
	// component's state and its props/natives receiver.
	laidMode uint8
	cs       []compState
	refs     []compRef

	// css: plugin/user CSS on the body's parts (css.go); empty while no
	// CSS is installed.
	css cssParts

	hover    int16 // hovered target
	hovPaint int16 // the hover layer paint is drawing (drawHoverLayers), 0 none
	press    int16 // target under the press
	pressPos f32.Point
	moved    bool
	dragging bool
	selA     int32
	selB     int32
	focused  bool
	// clicks counts the view's presses (the window's count, Gio patch 48;
	// gio_patch48.go), tapCount the last press's, and gran the granule it
	// selected by (a double click's word, a triple's paragraph), granA and
	// granB that first granule, which a drag extends by gran
	clicks       clickCounter
	tapCount     int
	gran         uint8
	granA, granB int32
	// clicks on a link target sent to the DOM (clickLink): its click count
	// on stock Gio, which has no window count
	clickT   int16
	clickAt  time.Duration
	clickN   int
	hovering bool
	ptr      f32.Point       // last pointer position (view coordinates)
	tipFrag  int             // emoji frag under the pointer, -1 none
	tipAt    time.Time       // when the pointer reached it (gtx.Now)
	tipGen   uint64          // the TooltipManager generation then (theme.HideTooltips)
	tipOrg   theme.TipOrigin // the view's window origin, so tooltips keep inside the window
	dark     bool            // the last layout's Palette.Dark (MemberSlug's c-member_slug--dark)
	hovMen   mentionKey      // the @mention last reported to the hover card
	hovOn    bool
	probe    hovercard.Probe // keeps ptr and hover honest when the layout moves (hovercard/anchor.go)
	side     map[any]bool    // each trigger's Popover side (hovercard Request.Opposite), while drawn
	origin   int             // a tag: the view's area, for its window origin as the layout put it (follow)
	// the link preview whose hover trigger was last reported, and each
	// preview's hover card content (unfurl_hover.go)
	prevKey  previewKey
	prevOn   bool
	previews map[*richtext.Attachment]*Preview

	// code blocks' copy buttons (codecopy.go): run index+1 under the
	// press, the run last copied and when, and when the pointer reached a
	// button (its tooltip's delay)
	copyPress int
	copied    int
	copiedAt  time.Time
	copyTipAt time.Time
	copyGen   uint64 // the TooltipManager generation at copyTipAt
	copyHot   int
	// the file cards' section buttons (filesection.go): card index+1
	// under the press, and under the pointer
	secPress, secHot int
	// the files' FileActions (file_actions.go): the button under the
	// press (barKey; -1 the group between its buttons) and the pointer
	barPress, barHot int
	// the chart under the pointer (index+1, 0 none) and what it points
	// at there (dataviz.go)
	vizHot, vizIdx int
	// remHot is the attachment remove button under the pointer (its
	// index in removes, +1), for its "Remove preview" tooltip
	remHot int
	// spinHot is the pending upload spinner under the pointer (its index
	// in pendSpins, +1), for its "Uploading… n%" tooltip
	spinHot int

	// Origin, if set by the owner, is added to click anchors so they are in
	// window coordinates.
	Origin image.Point

	// expanded: attachments whose collapsed text was expanded (truncate.go)
	expanded map[*richtext.Attachment]bool
	// collapsed: image blocks hidden with their title-row toggle (keys
	// *richtext.Image), and call cards and containers toggled by the
	// viewer, by keys that outlive a rebuilt Doc ("call:" + the call id,
	// "container:" + Container.Key): the row's View keeps them through
	// reactions, replies and chat.update, as Slack's component state and
	// its redux expandables do. collapseDefs is the is_collapsible and
	// default_collapsed each container key was last laid out with: a
	// change resets its toggle (ContainerBlock's useEffect).
	collapsed    map[any]bool
	collapseDefs map[string]uint8
	// tables: each data_table's page, sort and filter (datatable.go), by
	// its block_id
	tables map[any]*tableState
	// carousels: each carousel's scroller (carousel.go), by block_id
	carousels map[string]*carouselState
	// layH is the handler of the Layout under way (its carousels' cards
	// lay out with it)
	layH   Handler
	redraw bool // ask for a frame after this frame's events
	// imgMenu: the handler opens AttachmentImageActions' menu
	// (ImageMenuHandler), so the hover group has its More actions; a
	// host without one gets no More (a button that would do nothing)
	imgMenu bool
	// imgDL: the handler downloads an image's Slack file
	// (ImageDownloadHandler), so the group can lead with Download
	imgDL bool
	// menuImg is the image whose group's More menu is open: the group
	// stays up until the host says the menu went
	// (p-attachment_image_actions--menu-open)
	menuImg *richtext.Image

	// lead: the first line's start (SetLead)
	lead int

	// External hands text selection to the owner (cross-message selection
	// in a list): the View still handles clicks and hover but never changes
	// its selection or takes focus; the owner calls SetSelection.
	External bool

	// win is where the owner says the View is on screen (SetWindow); a
	// View taller than three screens records [clipA, clipB) of itself
	// only (clipOn: the last recording did; giant.go)
	win          Window
	clipOn       bool
	clipA, clipB int
}

// OffsetAt maps a point in View coordinates to a plain-text offset (valid
// after the first Layout).
func (v *View) OffsetAt(p f32.Point) int32 { return v.offsetAt(p) }

// PlainLen is the length of the selectable plain text.
func (v *View) PlainLen() int32 { return int32(len(v.d.plain)) }

// TextRange returns plain text [a, b) (clamped).
func (v *View) TextRange(a, b int32) string {
	n := int32(len(v.d.plain))
	a, b = min(max(a, 0), n), min(max(b, 0), n)
	if a >= b {
		return ""
	}
	return string(v.d.plain[a:b])
}

// SetSelection sets the selected range (External mode).
func (v *View) SetSelection(a, b int32) {
	n := int32(len(v.d.plain))
	v.selA, v.selB = min(max(a, 0), n), min(max(b, 0), n)
}

// WordAt returns the word range around off (double-click).
func (v *View) WordAt(off int32) (int32, int32) {
	sa, sb := v.selA, v.selB
	v.selectWord(off)
	a, b := v.selA, v.selB
	v.selA, v.selB = sa, sb
	return a, b
}

// WordAtPoint returns what a double click at p selects (the message
// list's): the image or emoji under p whole, else the word around p's
// offset, the last word of a line that wraps when p is at or past its end
// (wordAtPoint).
func (v *View) WordAtPoint(p f32.Point) (int32, int32) { return v.wordAtPoint(p) }

// LineAt returns the line (paragraph) range around off (triple-click).
func (v *View) LineAt(off int32) (int32, int32) {
	sa, sb := v.selA, v.selB
	v.selectLine(off)
	a, b := v.selA, v.selB
	v.selA, v.selB = sa, sb
	return a, b
}

// New returns a View for doc.
func New(doc richtext.Doc, o Options) *View {
	v := &View{hover: -1, press: -1, tipFrag: -1, recHover: -1}
	v.Set(doc, o)
	return v
}

// Set replaces the document. Call it only when the message changed.
func (v *View) Set(doc richtext.Doc, o Options) {
	v.doc = doc
	v.opts = o
	v.dirty = true
	v.cs = v.cs[:0]
	v.selA, v.selB = 0, 0
	v.hover, v.press = -1, -1
	v.tipFrag = -1
	v.vizHot, v.vizIdx = 0, -1 // a chart's hover from the doc before
}

// SetOptions changes only the options (e.g. edited flag, pending state).
func (v *View) SetOptions(o Options) {
	if o != v.opts {
		v.opts = o
		v.dirty = true
	}
}

// SetLead starts the first line of the doc's first paragraph px in, the
// rest of it wrapping at the left edge: the message's sender sits inline
// before it in Compact (Message.getCompactMessageBody: the sender, a
// no-break space, then .p-rich_text_block--inline). A doc that opens with
// anything else (a list, a quote, code, a card) ignores it.
func (v *View) SetLead(px int) {
	px = max(px, 0)
	if px != v.lead {
		v.lead = px
		v.dirty = true
	}
}

// Lead is the first line's start SetLead gave (px).
func (v *View) Lead() int { return v.lead }

// Options returns the current options.
func (v *View) Options() Options { return v.opts }

// Doc returns the current document.
func (v *View) Doc() richtext.Doc { return v.doc }

// Release drops the layout and its recorded paint ops (glyph paths, the
// bulk of a message's memory). The next Layout lays the doc out again;
// state (selection, component states) is kept. For rows that have been
// off screen for a while.
func (v *View) Release() {
	for _, c := range v.carousels { // the cards' views hold their own
		for _, cv := range c.cards {
			if cv != nil {
				cv.Release()
			}
		}
	}
	if !v.recorded && len(v.d.frags) == 0 {
		return
	}
	v.d = display{}
	v.ops = op.Ops{}
	v.call, v.callTop, v.callEll = op.CallOp{}, op.CallOp{}, op.CallOp{}
	v.recorded = false
	v.pending, v.liveImgs = nil, nil
	v.dirty = true
}

// HasSelection reports whether some text is selected.
func (v *View) HasSelection() bool { return v.selA != v.selB }

// ClearSelection drops the selection.
func (v *View) ClearSelection() { v.selA, v.selB = 0, 0 }

// SelectedText returns the selected text.
func (v *View) SelectedText() string {
	a, b := v.selRange()
	if a == b || int(b) > len(v.d.plain) {
		return ""
	}
	return string(v.d.plain[a:b])
}

// Hovered reports whether the pointer is over a clickable item. A canvas's
// date isn't one: an editor's pointer is the hand over it (HandCursors),
// but it has no click here, so a press on it is the text's (canvasview's
// press area: the editor, or its can't-edit feedback).
func (v *View) Hovered() bool {
	return v.hover >= 0 && (int(v.hover) >= len(v.d.targets) || v.d.targets[v.hover].kind != tDate)
}

// Pointer reports whether the pointer is inside the view.
func (v *View) Pointer() bool { return v.hovering }

// HandCursors adds the hand over v's links, mentions, cards and buttons
// once more, in areas that pass every event on: for an input area laid
// out over the view after its Layout, at the same origin (a canvas
// editor's press area, which takes the text cursor for presses on plain
// text), whose cursor would otherwise win over the view's own. dates
// gives a canvas's dates the hand too: an editor's (Quip's
// control.c68 .slack-date-contents:not(.read-only)).
func (v *View) HandCursors(gtx layout.Context, dates bool) {
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	v.handAreas(gtx, dates)
}

// handAreas sets the hand over everything a click acts on (Layout's own
// cursors, after its text cursor for the whole view).
func (v *View) handAreas(gtx layout.Context, dates bool) {
	for i := range v.d.hits {
		hr := &v.d.hits[i]
		if hr.r.Empty() {
			continue
		}
		if hr.t >= 0 && int(hr.t) < len(v.d.targets) && v.d.targets[hr.t].menuOnly || v.inert(hr.t) {
			continue // no click: the text cursor stays
		}
		s := clip.Rect(hr.r).Push(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		s.Pop()
	}
	v.barCursors(gtx, false) // the shown FileActions' buttons
	for i := range v.d.codes {
		if c := &v.d.codes[i]; c.block {
			s := clip.Rect(v.copyButton(c)).Push(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)
			s.Pop()
		}
	}
	for i := range v.d.frags {
		f := &v.d.frags[i]
		if v.handFrag(f, dates) && v.inClip(f.top, f.bot) {
			s := clip.Rect(fragRect(f)).Push(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)
			s.Pop()
		}
	}
}

// handFrag reports whether frag f takes the hand: a link, a mention or a
// card does; a chip that isn't a link (a channel the viewer can't see)
// only in a canvas, where Quip draws it as an <a> all the same
// (ChannelMentionView; .document a:not(.c-link):hover{cursor:pointer});
// a canvas's date only for an editor (dates).
func (v *View) handFrag(f *frag, dates bool) bool {
	if f.target < 0 || v.inert(f.target) {
		return false
	}
	if int(f.target) >= len(v.d.targets) {
		return true
	}
	switch tg := &v.d.targets[f.target]; {
	case tg.kind == tDate:
		return dates
	case tg.cardOnly:
		return v.opts.Canvas
	}
	return true
}

func (v *View) selRange() (int32, int32) {
	if v.selA <= v.selB {
		return v.selA, v.selB
	}
	return v.selB, v.selA
}

// Layout draws the doc at the constraints' max width and returns its size.
func (v *View) Layout(gtx layout.Context, st *Style, h Handler) layout.Dimensions {
	v.layH = h
	v.dark = st != nil && st.Palette.Dark
	_, v.imgMenu = h.(ImageMenuHandler)
	_, v.imgDL = h.(ImageDownloadHandler)
	if st != nil {
		v.hitImgs = st.Images
	}
	w := gtx.Constraints.Max.X
	if v.opts.MaxWidth > 0 {
		if mw := gtx.Dp(dpUnit(v.opts.MaxWidth)); mw < w {
			w = mw
		}
	}
	if w <= 0 {
		w = 1
	}
	mode := compMode()
	if el := v.opts.Elements; el != nil && el.ElementsVersion() != v.laidEl {
		v.dirty = true
	}
	if !v.opts.EmailBody { // the iframe's page: the client's CSS doesn't reach it
		if relay, rec := v.css.sync(slackc.CurrentScope()); relay {
			v.dirty = true
		} else if rec {
			v.recorded = false
		}
	}
	if v.namesChanged() {
		v.dirty = true // a mention's plugin label changed (members.go)
	}
	if v.groupsChanged() {
		v.dirty = true // the viewer joined or left a mentioned group (groups.go)
	}
	if v.slugsChanged() {
		v.dirty = true // a message slug's label reads otherwise now (slugs.go)
	}
	if v.tablesChanged() {
		v.dirty = true // a data_table's menu sorted it (datatable.go)
	}
	if v.dirty || w != v.laidW || gtx.Metric.PxPerDp != v.laidPx || gtx.Metric.PxPerSp != v.laidSp || st.gen != v.laidGen || mode != v.laidMode || uipref.Gen() != v.laidPf || expGen() != v.laidXp {
		v.relayout(st, w, gtx.Metric.PxPerDp, gtx.Metric.PxPerSp)
	} else if len(v.pending) > 0 && v.anyReady(st) {
		v.recorded = false
	}
	v.css.scope = slackc.Scope{} // laid out: only which one it was stays (css.in)
	if !v.recorded || v.windowStale() {
		v.record(st)
	}
	if v.probe.Missed() {
		// not laid out for a frame: Gio forgot the handler and the Leave
		// it was owed (Slack's spans unmounted, and mount unhovered, with
		// new Popovers)
		clear(v.side)
		if v.hovering {
			v.left()
		}
	}
	v.events(gtx, st, h)
	v.hoverCard(st, h)
	if v.opts.EmailBody {
		return v.draw(gtx, st)
	}

	// Slack's .p-rich_text_block > .p-rich_text_section, for CSS.
	bs := richBlockClass.Enter(gtx, 0, 0)
	defer bs.Leave()
	ss := richSectionClass.Enter(gtx, 0, 0)
	defer ss.Leave()
	if bs.Hidden() || ss.Hidden() {
		return layout.Dimensions{}
	}
	if bs.Active() || ss.Active() {
		return bs.Wrap(gtx, func(gtx layout.Context) layout.Dimensions {
			return ss.Wrap(gtx, func(gtx layout.Context) layout.Dimensions { return v.draw(gtx, st) })
		})
	}
	return v.draw(gtx, st)
}

// DrawnHook, when set (tests: a message body's frame, edit_latency_test.go),
// sees the doc of every View as it paints it. UI goroutine.
var DrawnHook func(doc richtext.Doc)

// PaintedHook, when set (tests: which surface painted a body,
// thread_reply_latency_test.go), sees every View as it paints. UI
// goroutine.
var PaintedHook func(v *View)

// draw paints the laid-out doc and registers its input areas.
func (v *View) draw(gtx layout.Context, st *Style) layout.Dimensions {
	if h := DrawnHook; h != nil {
		h(v.doc)
	}
	if h := PaintedHook; h != nil {
		h(v)
	}
	size := v.d.size
	if gtx.Constraints.Min.X > size.X {
		size.X = gtx.Constraints.Min.X
	}
	// the v1/v2 remove buttons' rail sits left of the View's box
	v.drawRails(gtx, st)
	v.railInput(gtx)
	defer clip.Rect{Min: image.Pt(-v.d.overhang, 0), Max: size}.Push(gtx.Ops).Pop()
	var opac paint.OpacityStack
	if v.opts.Dim {
		opac = paint.PushOpacity(gtx.Ops, 0.5)
	}
	if h := v.hoverText(st); h != v.recHover {
		// a pill's text takes the hover color in the recording, not
		// painted again over it
		if v.staticText(h) || v.staticText(v.recHover) {
			v.record(st)
		} else {
			v.recHover = h
		}
	}
	// Hover backgrounds for buttons and cards draw under the content.
	if v.hover >= 0 {
		for i := range v.d.boxes {
			b := &v.d.boxes[i]
			if b.hov != 0 || b.hoverOver {
				continue // a hover layer's: drawn with its layer (drawHoverLayers); a pill's: over its fill
			}
			if (b.target == v.hover || b.tgTo > b.target && v.hover > b.target && v.hover <= b.tgTo) && b.hover.A > 0 {
				switch b.kind {
				case bBorder:
					// Card hover: stronger border on top.
					strokeRRect(gtx.Ops, b.r, b.radius, b.bw, b.hover)
				default:
					fillRadii(gtx.Ops, b.r, b.radii(), v.overUnder(b.hover, b.seeHover)) // a wrapped pill's lines: square where it broke
				}
			}
		}
	}
	v.call.Add(gtx.Ops)
	v.drawChartHover(gtx, st)
	v.chartSemantics(gtx)
	for _, i := range v.liveImgs { // animated GIFs: their frame now, over what's under them
		v.drawImg(gtx.Ops, st, int(i), false)
	}
	// A hovered pill's background takes its fill's place, on each line
	// it runs on (.c-member_slug--link:hover, .p-rich_text_slug:hover):
	// over the recorded fill, under its text. Components draw their own.
	if v.hover >= 0 {
		for i := range v.d.boxes {
			if b := &v.d.boxes[i]; v.hoverOverShown(b) {
				fillRadii(gtx.Ops, b.r, b.radii(), v.overUnder(b.hover, b.seeHover))
			}
		}
	}
	// The selection over the backgrounds, under the text: Chromium paints
	// ::selection with the text (the text fragment's selection rect, then
	// its glyphs), after every background below it, so it shows over a
	// code block, a code chip and a mention pill (their fills are opaque
	// here: Palette.flat). Drawn under v.call, those boxes hid it.
	if v.selA != v.selB {
		v.paintSelection(gtx, st)
	}
	v.callTop.Add(gtx.Ops)
	for _, i := range v.live {
		if f := &v.d.frags[i]; st.Images != nil {
			if img, ok := st.Images.Get(f.url, f.size); ok {
				r := image.Rect(int(f.x+0.5), f.y, int(f.x+0.5)+f.size, f.y+f.size)
				if ps := v.css.get(f.part); ps != nil && ps.alpha < 1 { // CSS opacity on the emoji (css.go)
					o := paint.PushOpacity(gtx.Ops, max(ps.alpha, 0))
					drawImage(gtx.Ops, img, r, [4]int{}, false)
					o.Pop()
				} else {
					drawImage(gtx.Ops, img, r, [4]int{}, false)
				}
			}
		}
	}
	if len(v.d.comps) > 0 {
		v.layoutComps(gtx, st)
	}
	// over the components: a play button sits on its media, a spinner on
	// its tile or a pillow's corner, which a MessageFile or attachment
	// component (any theme or plugin stylesheet, a patch) paints after
	// the static pass and would hide, as it hid the svgicons
	v.drawPlays(gtx, st)
	for i := range v.d.spinners {
		v.d.spinners[i].draw(gtx, st)
	}
	if v.d.ells > 0 {
		v.callEll.Add(gtx.Ops)
	}
	if v.hover >= 0 && int(v.hover) < len(v.d.targets) {
		switch tg := &v.d.targets[v.hover]; {
		case tg.inset:
			v.insetLine(gtx.Ops, v.hover, max(1, gtx.Dp(1)))
		case tg.underline:
			for i := range v.d.frags {
				f := &v.d.frags[i]
				if f.target == v.hover && f.kind == fText {
					underline(gtx.Ops, f, f.w+f.ulT, v.textCol(f))
				}
			}
		}
	}
	v.drawCopyButtons(gtx, st)
	v.drawFileSecs(gtx, st)
	v.drawExpands(gtx, st)
	v.drawPills(gtx, st)           // snippet.go
	v.drawFileBars(gtx, st, false) // file_actions.go
	v.drawHoverLayers(gtx, st)
	v.drawRemoves(gtx, st)
	v.pendSpinTip(gtx, st) // pending.go
	if v.opts.Dim {
		opac.Pop()
	}
	v.emojiTip(gtx, st)

	// Input areas: the whole view takes text-selection input; clickable
	// things show the hand cursor.
	event.Op(gtx.Ops, v)
	if v.hovering {
		v.probe.Layout(gtx, v.ptr)
	}
	v.mounted(gtx, size)
	v.textCursors(gtx, size) // the text cursor, the card blocks' boxes left to their own (cursors.go)
	v.regionCursors(gtx)     // the card blocks' text's I-beam, hands and the charts' items (cursors.go)
	v.handAreas(gtx, false)
	v.drawCarousels(gtx, st, v.layH) // the carousels' cards and arrows (carousel.go)
	v.drawBusy(gtx, st)              // the writing buttons whose call is out (writes.go)
	v.drawEventRefresh(gtx)          // an event card's next change of state (event.go)
	// Element runs (Options.Elements) go last: their input areas must be
	// above the cursor/hit areas of cards and links registered above.
	if el := v.opts.Elements; el != nil && len(v.d.slots) > 0 {
		var opac paint.OpacityStack
		if v.opts.Dim {
			opac = paint.PushOpacity(gtx.Ops, 0.5)
		}
		for i := range v.d.slots {
			s := &v.d.slots[i]
			off := op.Offset(s.r.Min).Push(gtx.Ops)
			g := gtx
			g.Constraints = layout.Exact(s.r.Size())
			el.LayoutElements(g, s.bs, s.acc)
			off.Pop()
		}
		if v.opts.Dim {
			opac.Pop()
		}
	}
	v.layoutMedia(gtx) // video tiles (Options.Media), likewise over the rest
	// an audio card's FileActions, over its player (Slack's absolutely
	// placed hover actions)
	if v.opts.Dim {
		opac = paint.PushOpacity(gtx.Ops, 0.5)
	}
	v.drawFileBars(gtx, st, true)
	if v.opts.Dim {
		opac.Pop()
	}
	v.barCursors(gtx, true)
	d := layout.Dimensions{Size: size}
	if b := v.d.firstBaseline(); b >= 0 && b <= size.Y {
		d.Baseline = size.Y - b
	}
	return d
}

// firstBaseline is the first line's baseline from the top (px), the way
// a browser aligns inline content: text sits on its baseline, an
// image-only line (emoji) on the image's bottom edge. -1 when nothing
// was laid out. Hosts that put the doc inline (MrkdwnElement in a plugin
// tree) align it to the surrounding text with it.
func (d *display) firstBaseline() int {
	if len(d.lines) == 0 {
		return -1
	}
	ln := d.lines[0]
	base, img := -1, -1
	for i := ln.f0; i < ln.f1 && i < len(d.frags); i++ {
		f := &d.frags[i]
		switch f.kind {
		case fText:
			base = max(base, f.y)
		case fImage:
			img = max(img, f.y+f.size)
		}
	}
	if base >= 0 {
		return base
	}
	return img
}

func fragRect(f *frag) image.Rectangle {
	return image.Rect(int(f.x), f.top, int(f.x+f.w+0.999), f.bot)
}

// fragSpan is frag f's extent across as hit tests take it, half-open like
// Chromium's hit test rects ([left, right)). Where two frags touch
// (consecutive emoji), the edge and the pixel column it falls in belong to
// one frag only, the one that starts there. An image's box is where it is
// painted (whole pixels, as Layout draws it). fragRect's floor and ceiling
// gave a shared column to both, and the earlier one took it.
func fragSpan(f *frag) (x0, x1 float32) {
	if f.kind == fImage {
		x := float32(int(f.x + 0.5))
		return x, x + float32(f.size)
	}
	return f.x, f.x + f.w
}

// fragHas reports whether p is on frag f: fragSpan across, its line box
// down.
func fragHas(f *frag, p f32.Point) bool {
	x0, x1 := fragSpan(f)
	return p.X >= x0 && p.X < x1 && p.Y >= float32(f.top) && p.Y < float32(f.bot)
}

func (v *View) relayout(st *Style, w int, pxdp, pxsp float32) {
	mode := compMode()
	if el := v.opts.Elements; el != nil {
		v.laidEl = el.ElementsVersion()
	}
	v.d.reset()
	v.laidPf = uipref.Gen()
	v.laidXp = expGen()
	v.tipFrag = -1
	if v.expanded == nil {
		v.expanded = map[*richtext.Attachment]bool{}
	}
	if v.collapsed == nil {
		v.collapsed = map[any]bool{}
		v.collapseDefs = map[string]uint8{}
	}
	if v.playing == nil {
		v.playing = map[string]bool{}
	}
	if v.carousels == nil {
		v.carousels = map[string]*carouselState{}
	}
	if v.tables == nil {
		v.tables = map[any]*tableState{}
	}
	// JUMBOMOJI is off under Compact (client-boot Y9zX: jumbomoji &&
	// messages_theme != "dense")
	pf := uipref.Get()
	l := lay{st: st, d: &v.d, scale: pxdp, spx: pxsp, jumbo: v.doc.Jumbo && pf.Jumbomoji && !pf.Dense, lead: float32(v.lead), opts: v.opts, mode: mode, cs: &v.cs,
		expanded: v.expanded, collapsed: v.collapsed, collapseDefs: v.collapseDefs, playing: v.playing, noAnim: uipref.Get().NoAnimations, tables: v.tables, carousels: v.carousels}
	if v.opts.FillBlocks {
		l.filled = 1 // a view's blocks (FillBlocks)
	}
	v.css.parts = v.css.parts[:0]
	v.css.in = v.css.scope.ID()
	if v.css.scope.Active() {
		l.css = &v.css
		l.curPart = l.partFor(&l.ctr)
	}
	if l.scale <= 0 {
		l.scale = 1
	}
	if l.spx <= 0 {
		l.spx = l.scale
	}
	var h int
	if v.opts.HoverCard {
		h = l.hoverCardDoc(v.doc.Blocks, w)
	} else if v.opts.EmailBody {
		h = l.emailBody(v.doc.Blocks, w)
	} else {
		h = l.blocks(v.doc.Blocks, 0, 0, w, true)
	}
	v.d.pillRects()
	for i := range v.d.boxes {
		if y := v.d.boxes[i].r.Max.Y; y > h {
			h = y
		}
	}
	for i := range v.d.imgs {
		if y := v.d.imgs[i].r.Max.Y; y > h {
			h = y
		}
	}
	for i := range v.d.carousels { // the cards are Views of their own: the scroller is the carousel's box
		if y := v.d.carousels[i].r.Max.Y; y > h {
			h = y
		}
	}
	v.d.size = image.Pt(v.d.contentWidth(w), h)
	v.laidW, v.laidPx, v.laidSp, v.laidGen, v.laidMode = w, pxdp, pxsp, st.gen, mode
	v.dirty = false
	v.recorded = false
	if int(v.selB) > len(v.d.plain) || int(v.selA) > len(v.d.plain) {
		v.selA, v.selB = 0, 0
	}
	if int(v.hover) >= len(v.d.targets) {
		v.hover = -1
	}
}

// contentWidth is how wide what's laid out reaches, at most w: its words,
// boxes, images and remove buttons (one sits 9px past its card).
func (d *display) contentWidth(w int) int {
	maxX := 0
	for i := range d.frags {
		if x := int(d.frags[i].x + d.frags[i].w + 0.999); x > maxX {
			maxX = x
		}
	}
	for i := range d.boxes {
		maxX = max(maxX, d.boxes[i].r.Max.X)
	}
	for i := range d.imgs {
		maxX = max(maxX, d.imgs[i].r.Max.X)
	}
	for i := range d.removes {
		maxX = max(maxX, d.removes[i].r.Max.X)
	}
	for i := range d.carousels { // the cards are Views of their own: the scroller is the carousel's box
		maxX = max(maxX, d.carousels[i].r.Max.X)
	}
	return min(maxX, w)
}

func (v *View) anyReady(st *Style) bool {
	if st.Images == nil {
		return false
	}
	for _, p := range v.pending {
		if p >= 0 {
			im := &v.d.imgs[p]
			// one whose own image failed is ready once its fallback is
			if _, ok := st.Images.Get(imgSource(st.Images, im), im.px); ok {
				return true
			}
		} else {
			f := &v.d.frags[^p]
			if _, ok := st.Images.Get(f.url, f.size); ok {
				return true
			}
			if f.alt && !f.broken && imgFailed(st.Images, f.url, f.size) {
				return true // it failed since: its broken icon
			}
		}
	}
	return false
}

// record paints the static content into v.ops: what's under the images
// (and the images that don't animate) into call, what's over them into
// callTop, so an animated image drawn between them each frame keeps its
// place in the stack (a gallery tile's outline, video pill and overflow
// scrim over it).
func (v *View) record(st *Style) {
	v.setClip() // giant.go: a tall View near the screen only
	v.materialize(st)
	v.ops.Reset()
	v.pending = v.pending[:0]
	v.live = v.live[:0]
	v.liveImgs = v.liveImgs[:0]
	ops := &v.ops
	m := op.Record(ops)
	v.paintBelow(ops, st, 0)
	v.call = m.Stop()
	v.recHover = v.hoverText(st)
	m = op.Record(ops)
	v.paintAbove(ops, st, 0, nil)
	v.callTop = m.Stop()
	m = op.Record(ops)
	if v.d.ells > 0 {
		v.paintEllipses(ops, st)
	}
	v.callEll = m.Stop()
	v.recorded = true
}

// paint draws the primitives tagged comp (0: the static content, which
// also tracks images still loading); fg, if set, recolors text. Only
// the primitives of hover layer v.hovPaint draw (0: none of a layer's;
// drawHoverLayers paints each layer over the recording).
func (v *View) paint(ops *op.Ops, st *Style, comp int16, fg *color.NRGBA) {
	v.paintBelow(ops, st, comp)
	v.paintAbove(ops, st, comp, fg)
}

// paintBelow is paint up to and including the images.
func (v *View) paintBelow(ops *op.Ops, st *Style, comp int16) {
	css := len(v.css.parts) > 0
	hp := v.hovPaint
	static := comp == 0 && hp == 0 // the recording: it tracks pending and animated images
	for i := range v.d.boxes {
		if b := &v.d.boxes[i]; b.layer == 0 && b.comp == comp && b.hov == hp && v.rectInClip(b.r) {
			v.drawBox(ops, b, css)
			if hp != 0 && b.target >= 0 && b.target == v.hover && b.hover.A > 0 { // a hover layer's hovered button
				fillRadii(ops, b.r, b.radii(), v.overUnder(b.hover, b.seeHover))
			}
		}
	}
	if static {
		v.paintCharts(ops, st)
	}
	if css && hp == 0 {
		v.partBackgrounds(func(r image.Rectangle, c color.NRGBA) { fillRadii(ops, r, [4]int{}, c) }, comp)
	}
	for i := range v.d.imgs {
		im := &v.d.imgs[i]
		if im.comp != comp || im.hov != hp || !v.rectInClip(im.r) {
			continue
		}
		if static && v.liveImg(st, im) { // a recording would freeze it
			v.liveImgs = append(v.liveImgs, int32(i))
			continue
		}
		v.drawImg(ops, st, i, static)
	}
}

// paintAbove is paint over the images.
func (v *View) paintAbove(ops *op.Ops, st *Style, comp int16, fg *color.NRGBA) {
	css := len(v.css.parts) > 0
	hp := v.hovPaint
	static := comp == 0 && hp == 0
	for i := range v.d.boxes { // over images, under text (gallery scrims, video pills)
		if b := &v.d.boxes[i]; b.layer == 2 && b.comp == comp && b.hov == hp && v.rectInClip(b.r) {
			v.drawBox(ops, b, css)
		}
	}
	if hp == 0 {
		for i := range v.d.overlayIcons {
			o := &v.d.overlayIcons[i]
			if o.comp != comp || !v.rectInClip(o.r) {
				continue
			}
			if o.art {
				paintArtAt(ops, o.name, o.r, o.alpha)
				continue
			}
			paintIconAt(ops, o.name, o.r, o.col)
		}
	}
	ul := uipref.Get().UnderlineLinks
	for i := range v.d.frags {
		f := &v.d.frags[i]
		if f.comp != comp || f.hov != hp || f.ell && static {
			continue // a clamp's "…" is recorded on its own (paintEllipses)
		}
		if !v.inClip(f.top, f.bot) {
			continue // far from the screen (giant.go)
		}
		switch f.kind {
		case fImage:
			if name, ok := strings.CutPrefix(f.url, iconURL); ok { // a vector icon (pills)
				if f.target >= 0 && f.target == v.recHover {
					g := *f
					g.col = st.Palette.SlugHoverText
					paintIcon(ops, name, &g)
					continue
				}
				paintIcon(ops, name, f)
				continue
			}
			if static && animated(st.Images, f.url, f.size) {
				v.live = append(v.live, int32(i)) // a recording would freeze it
				continue
			}
			var img paint.ImageOp
			ok := false
			if st.Images != nil {
				img, ok = st.Images.Get(f.url, f.size)
			}
			if !ok {
				if static {
					v.pending = append(v.pending, ^int32(i)) // drawn once it loads (a retry)
				}
				// a message emoji that failed: Chromium's broken <img>
				// (brokenimage.go)
				// once shown it stays until the image loads (a retry that's
				// busy decoding isn't Failed, and drew a blank gap)
				if f.broken = f.alt && (f.broken || imgFailed(st.Images, f.url, f.size)); f.broken {
					paintBrokenEmoji(ops, int(f.x+0.5), f.y, f.size, v.laidPx)
				}
				continue
			}
			r := image.Rect(int(f.x+0.5), f.y, int(f.x+0.5)+f.size, f.y+f.size)
			if ps := v.css.get(f.part); ps != nil && ps.alpha < 1 {
				o := paint.PushOpacity(ops, max(ps.alpha, 0))
				drawImage(ops, img, r, [4]int{}, false)
				o.Pop()
				continue
			}
			drawImage(ops, img, r, [4]int{}, false)
		case fText:
			col := f.col
			if f.target >= 0 && f.target == v.recHover {
				// a hovered pill's text in Slack's hover color
				// (.p-rich_text_slug:hover, .c-member_slug--link:hover and
				// the channel and group links': --sk_highlight_hover),
				// painted once
				col = st.Palette.SlugHoverText
			} else if fg != nil {
				col = *fg
			} else if css && f.part != 0 {
				col = v.textCol(f)
			}
			v.paintText(ops, st, i, col, css, ul)
		}
	}
	for i := range v.d.boxes {
		if b := &v.d.boxes[i]; b.layer == 1 && b.comp == comp && b.hov == hp && v.rectInClip(b.r) {
			v.drawBox(ops, b, css)
		}
	}
}

// paintText paints text frag i in col with its decorations.
func (v *View) paintText(ops *op.Ops, st *Style, i int, col color.NRGBA, css, ul bool) {
	f := &v.d.frags[i]
	if f.sh == nil || len(f.sh.glyphs) == 0 {
		return
	}
	v.paintGlyphs(ops, st, f, col)
	if f.style&(richtext.Strike|richtext.Underline) != 0 {
		thick := max(1, f.size/14)
		w := f.w + f.ulU // over the spaces of the same style
		if f.style&richtext.Strike != 0 {
			y := f.y - int(float32(f.size)*0.3+0.5)
			paint.FillShape(ops, col, clip.Rect(image.Rect(int(f.x), y, int(f.x+w+0.5), y+thick)).Op())
		}
		if f.style&richtext.Underline != 0 {
			underline(ops, f, w, col)
		}
	} else if ul && f.target >= 0 && int(f.target) < len(v.d.targets) && v.d.targets[f.target].website {
		underline(ops, f, f.w+f.ulT, col) // Accessibility > "Underline links to websites"
	}
	if css && f.part != 0 {
		v.partDeco(ops, i, col)
	}
}

// paintEllipses paints the clamps' "…", which go over everything on
// their line (a component pill's box under them too): Chromium appends
// the ellipsis to the line box after every child (PlaceEllipsisNextTo).
// Only the static ones: a component card's or a hover layer's "…" is its
// owner's (paintAbove draws it with the owner), so it goes when the owner
// is hidden and isn't painted twice.
func (v *View) paintEllipses(ops *op.Ops, st *Style) {
	css := len(v.css.parts) > 0
	for i := range v.d.frags {
		if f := &v.d.frags[i]; staticEllipsis(f) {
			col := f.col
			if css && f.part != 0 {
				col = v.textCol(f)
			}
			v.paintText(ops, st, i, col, css, false)
		}
	}
}

// staticEllipsis reports a clamp's "…" no component or hover layer owns.
func staticEllipsis(f *frag) bool { return f.ell && f.comp == 0 && f.hov == 0 }

// hoverText is the hovered target whose text takes Slack's hover color
// (hoverRecolors), -1 none.
func (v *View) hoverText(st *Style) int16 {
	if v.hover >= 0 && int(v.hover) < len(v.d.targets) && st.Palette.SlugHoverText.A > 0 && v.hoverRecolors(v.hover) {
		return v.hover
	}
	return -1
}

// staticText reports that target t has text or an icon in the recording.
func (v *View) staticText(t int16) bool {
	if t < 0 {
		return false
	}
	for i := range v.d.frags {
		if f := &v.d.frags[i]; f.target == t && f.comp == 0 && f.hov == 0 {
			return true
		}
	}
	return false
}

// hoverOverShown reports whether b's hover fill takes its fill's place
// now: a pill's whose target is hovered, or a data_table row's when its
// target or one inside it (target..tgTo) is. A box without a target (a
// hidden channel's chip, a URL-less message or canvas slug) never shows
// it.
func (v *View) hoverOverShown(b *box) bool {
	if !b.hoverOver || b.hov != 0 || b.comp != 0 || b.hover.A == 0 || b.target < 0 || v.hover < 0 {
		return false
	}
	if b.target != v.hover && !(b.tgTo > b.target && v.hover > b.target && v.hover <= b.tgTo) {
		return false
	}
	return v.pillHoverFill(b)
}

// pillHoverFill reports that b's own hover fill shows: no rule gives the
// pill a background of its own (its component's WrapInline paints that).
func (v *View) pillHoverFill(b *box) bool {
	if b.part == 0 || len(v.css.parts) == 0 {
		return true
	}
	ps := v.css.get(b.part)
	return ps == nil || !ps.hasBg
}

// hoverRecolors reports that target t's text takes the hover color: a
// message or link slug, or a member, channel or group pill (a system
// message's names underline instead; a chip that only opens a card
// doesn't change).
func (v *View) hoverRecolors(t int16) bool {
	tg := &v.d.targets[t]
	if tg.slug {
		return true
	}
	if tg.underline || tg.cardOnly || tg.kind != tUser && tg.kind != tChannel && tg.kind != tUsergroup {
		return false
	}
	for i := range v.d.boxes {
		if b := &v.d.boxes[i]; b.target == t && b.inline {
			return true // it's a pill
		}
	}
	return false
}

// targetBounds is target t's box: its words and images and its line
// boxes (a pill's, also one holding only its picture where it wrapped
// after it), the element's bounding rect an anchored card or a plugin's
// click sees.
func (v *View) targetBounds(t int16) image.Rectangle {
	var r image.Rectangle
	for i := range v.d.frags {
		if f := &v.d.frags[i]; f.target == t {
			r = r.Union(fragRect(f))
		}
	}
	for i := range v.d.boxes {
		if b := &v.d.boxes[i]; b.target == t && b.inline {
			r = r.Union(b.r)
		}
	}
	return r
}

// drawBox draws b, with its CSS part's fill when it has one.
// SetUnder is the opaque fill the View is drawn over this frame, when it
// isn't its palette's panel (a hovered or flashing message row; the zero
// color: the panel). The palette's see-through fills (a mention's, code's,
// a pre block's) composite over it, as Slack's rgba fills blend over the
// row's own background: the jump highlight's yellow shows through them.
func (v *View) SetUnder(c color.NRGBA) {
	if c.A != 255 {
		c = color.NRGBA{}
	}
	if c != v.under {
		v.under = c
		v.recorded = false // the fills are in the recording
	}
}

// overUnder is fill over the View's under: see, the rgba a see-through
// fill of the palette is flattened from (box.see), composited over it
// (sRGB) instead of over the panel. An opaque fill (see zero) stays,
// whatever its color.
func (v *View) overUnder(fill, see color.NRGBA) color.NRGBA {
	if v.under.A != 255 || see.A == 0 {
		return fill
	}
	return Over(see, v.under)
}

// drawnFill is box b's fill as drawBox paints it (outside a hovered
// component pill): its CSS part's background in its place (css), else its
// own, composited over the View's under when it's see-through.
func (v *View) drawnFill(b *box, css bool) color.NRGBA {
	if !css || b.part == 0 {
		return v.overUnder(b.fill, b.see)
	}
	if f := v.boxFill(b); f != b.fill {
		return f // the part's own background, color or opacity, not the palette's fill
	}
	return v.overUnder(b.fill, b.see)
}

func (v *View) drawBox(ops *op.Ops, b *box, css bool) {
	if b.hoverOver && b.comp != 0 && b.target >= 0 && b.target == v.hover && b.hover.A > 0 && v.pillHoverFill(b) {
		// a component pill, drawn each frame: hovered, its hover fill in
		// place of its fill
		bb := *b
		bb.fill = v.overUnder(b.hover, b.seeHover)
		drawBox(ops, &bb)
		return
	}
	if !css || b.part == 0 {
		if f := v.drawnFill(b, false); f != b.fill {
			bb := *b
			bb.fill = f
			drawBox(ops, &bb)
			return
		}
		drawBox(ops, b)
		return
	}
	bb := *b
	bb.fill = v.drawnFill(b, true)
	if ps := v.css.get(b.part); ps != nil {
		bb.stroke = mulAlpha(bb.stroke, ps.alpha)
	}
	drawBox(ops, &bb)
}

// partDeco draws the text-decoration CSS gives frag i's part (its own or
// propagated from the row), joined over the space to the next word of
// the same part on the line.
func (v *View) partDeco(ops *op.Ops, i int, col color.NRGBA) {
	f := &v.d.frags[i]
	ps := v.css.get(f.part)
	if ps == nil || ps.deco.Lines() == 0 {
		return
	}
	w := f.w
	if j := i + 1; j < len(v.d.frags) {
		if n := &v.d.frags[j]; n.kind == fText && n.line == f.line && n.part == f.part && n.x > f.x {
			w = n.x - f.x
		}
	}
	dc := col
	if ps.decoCol.A > 0 {
		dc = mulAlpha(ps.decoCol, ps.alpha)
	}
	slackc.DrawDecoration(ops, ps.deco, dc, f.x, float32(f.y), w, float32(f.size))
}

// underline draws f's underline w px long (the word, plus the spaces
// after it its decoration covers: frag.ulT, ulU) in col, its painted (CSS)
// color.
func underline(ops *op.Ops, f *frag, w float32, col color.NRGBA) {
	thick := max(1, f.size/14)
	y := f.y + max(1, f.size/8)
	paint.FillShape(ops, col, clip.Rect(image.Rect(int(f.x), y, int(f.x+w+0.5), y+thick)).Op())
}

// insetLine is a hovered target's box-shadow: inset 0 -1px: a thick px
// line on the bottom edge of each of its inline boxes (baseline plus the
// font's descent), from its first frag on the line to its last, icons
// included, in the text's color.
func (v *View) insetLine(ops *op.Ops, t int16, thick int) {
	var x0, x1 float32
	y, on := 0, false
	var col color.NRGBA
	line := int32(-1)
	flush := func() {
		if on && y > 0 && x1 > x0 {
			paint.FillShape(ops, col, clip.Rect(image.Rect(int(x0+0.5), y-thick, int(x1+0.5), y)).Op())
		}
		on, y = false, 0
	}
	for i := range v.d.frags {
		f := &v.d.frags[i]
		if f.target != t || f.line < 0 {
			if on && f.line == line {
				flush() // another element between: a new box
			}
			continue
		}
		if !on || f.line != line {
			flush()
			on, line, x0, x1 = true, f.line, f.x, f.x+f.w
		}
		x0, x1 = min(x0, f.x), max(x1, f.x+f.w)
		if y == 0 && f.kind == fText && f.sh != nil {
			y = f.y + int(f.sh.desc+0.5)
			col = v.textCol(f)
		}
	}
	flush()
}

func (v *View) paintSelection(gtx layout.Context, st *Style) {
	v.paintSelectionComp(gtx, st, -1)
}

// paintSelectionComp is paintSelection for the frags of component comp
// (c.i+1), or every frag for -1.
func (v *View) paintSelectionComp(gtx layout.Context, st *Style, comp int16) {
	a, b := v.selRange()
	col := st.Palette.Selection
	fr := v.d.frags
	for i := range fr {
		f := &fr[i]
		if comp >= 0 && f.comp != comp {
			continue
		}
		if f.line < 0 || f.p1 <= a || f.p0 >= b || f.p0 == f.p1 || !v.inClip(f.top, f.bot) {
			continue
		}
		x0, x1 := f.x, f.x+f.w
		if f.kind == fText && f.sh != nil {
			if a > f.p0 {
				x0 = f.x + f.sh.caretX(runesIn(f.sh.str, int(a-f.p0)))
			}
			if b < f.p1 {
				x1 = f.x + f.sh.caretX(runesIn(f.sh.str, int(b-f.p0)))
			}
		}
		// Extend over the gap to the next selected frag on the same line.
		if b >= f.p1 && i+1 < len(fr) && fr[i+1].line == f.line && fr[i+1].p0 < b && fr[i+1].x > x1 {
			x1 = fr[i+1].x
		}
		// Round both edges the same way so adjacent rects never overlap
		// (overlapping translucent fills show as darker seams).
		r := image.Rect(int(x0+0.5), f.top, int(x1+0.5), f.bot)
		paint.FillShape(gtx.Ops, col, clip.Rect(r).Op())
	}
}

// runesIn counts the runes in the first n bytes of s.
func runesIn(s string, n int) int {
	if n > len(s) {
		n = len(s)
	}
	return utf8.RuneCountInString(s[:n])
}

// offsetAt maps a point to a plain-text offset.
func (v *View) offsetAt(p f32.Point) int32 {
	lines := v.d.lines
	if len(lines) == 0 {
		return 0
	}
	x, y := p.X, int(p.Y)
	best := v.lineAt(p)
	if best < 0 {
		return 0
	}
	ln := lines[best]
	if y < ln.top && best == 0 {
		return v.d.frags[ln.f0].p0
	}
	for fi := ln.f0; fi < ln.f1; fi++ {
		f := &v.d.frags[fi]
		if f.p0 < 0 {
			continue
		}
		if x < f.x {
			return f.p0
		}
		if x <= f.x+f.w {
			if f.kind == fText && f.sh != nil {
				r := f.sh.runeAt(x - f.x)
				return min(f.p1, f.p0+int32(bytesForRunes(f.sh.str, r)))
			}
			if x < f.x+f.w/2 {
				return f.p0
			}
			return f.p1
		}
	}
	return v.d.frags[ln.f1-1].p1
}

// lineAt is the line a point is on, or nearest to (-1 without lines).
func (v *View) lineAt(p f32.Point) int {
	lines := v.d.lines
	x, y := p.X, int(p.Y)
	best := -1
	bestD := 1 << 62
	for i, ln := range lines {
		if ln.f1 <= ln.f0 {
			continue
		}
		var dy int
		switch {
		case y < ln.top:
			dy = ln.top - y
		case y >= ln.bot:
			dy = y - ln.bot + 1
		}
		// Prefer lines whose horizontal span contains x (side-by-side fields).
		f0, f1 := &v.d.frags[ln.f0], &v.d.frags[ln.f1-1]
		dx := 0
		if x < f0.x {
			dx = int(f0.x - x)
		} else if x > f1.x+f1.w {
			dx = int(x - f1.x - f1.w)
		}
		// the nearest line by its block offset, as Chromium's
		// PositionForPoint takes it (InlineCursor::PositionForPoint
		// InInlineFormattingContext); the horizontal distance only between
		// lines as near (side-by-side fields on one row): a press right of
		// a short line takes that line's end, never a longer neighbour's
		d := dy<<16 + min(dx, 1<<16-1)
		if d < bestD {
			bestD, best = d, i
		}
	}
	return best
}

func bytesForRunes(s string, r int) int {
	b := 0
	for i := 0; i < r && b < len(s); i++ {
		_, sz := utf8.DecodeRuneInString(s[b:])
		b += sz
	}
	return b
}

// noLinkingKind reports whether a target of kind k is one noLinking takes
// the pointer from: a mention's, a link's, a date's.
func noLinkingKind(k targetKind) bool {
	switch k {
	case tLink, tUser, tChannel, tUsergroup, tDate:
		return true
	}
	return false
}

// targetAt returns the clickable target under p.
func (v *View) targetAt(p f32.Point) int16 {
	pt := image.Pt(int(p.X), int(p.Y))
	for i := range v.d.frags {
		f := &v.d.frags[i]
		if f.target >= 0 && fragHas(f, p) {
			if v.inert(f.target) {
				continue // noLinking: drawn, not a link (Options.NoLinking)
			}
			return f.target
		}
	}
	// Later hits are on top (cards contain their images).
	for i := len(v.d.hits) - 1; i >= 0; i-- {
		if pt.In(v.d.hits[i].r) && !v.inert(v.d.hits[i].t) { // a mention's pill too
			return v.d.hits[i].t
		}
	}
	return -1
}

// inert reports whether Options.NoLinking takes target t's pointer.
func (v *View) inert(t int16) bool {
	return v.opts.NoLinking && t >= 0 && int(t) < len(v.d.targets) && noLinkingKind(v.d.targets[t].kind)
}

// selectWord selects what a double click at off does (HandleDoubleClick):
// an image's or emoji's frag whole, else the word, whitespace or
// character there (wordRange, words.go).
func (v *View) selectWord(off int32) {
	off = min(max(off, 0), int32(len(v.d.plain)))
	for i := range v.d.frags {
		if f := &v.d.frags[i]; f.kind != fText && f.p0 >= 0 && f.p0 <= off && off < f.p1 {
			v.selA, v.selB = f.p0, f.p1
			return
		}
	}
	a, b := wordRange(v.d.plain, int(off))
	v.selA, v.selB = int32(a), int32(b)
}

// wordAtPoint is what a double click at p selects: the image or emoji
// under p whole, whichever half the press lands on (Blink's word around
// an image takes the image; the right half's caret offset is after it),
// else the word around p's offset (selectWord), the line's last word when
// p is after the last word of a line that wraps (lineEndWord).
func (v *View) wordAtPoint(p f32.Point) (int32, int32) {
	for i := range v.d.frags {
		if f := &v.d.frags[i]; f.kind != fText && f.p0 >= 0 && f.p1 > f.p0 && fragHas(f, p) {
			return f.p0, f.p1
		}
	}
	off := v.offsetAt(p)
	if w, ok := v.lineEndWord(p, off); ok {
		off = w
	}
	sa, sb := v.selA, v.selB
	v.selectWord(off)
	a, b := v.selA, v.selB
	v.selA, v.selB = sa, sb
	return a, b
}

// lineEndWord is the offset whose word a double click at p takes when p's
// offset off is after the last word of a line that wraps (its paragraph
// goes on on the next line): that word's last byte, as Blink's
// ChooseWordSide picks kPreviousWordIfOnBoundary at the end of a line
// that isn't its paragraph's ("If the caret is after the last word in a
// soft-wrapped line ... select that last word", selection_adjuster.cc),
// not the space the line wraps at nor the next line's first word.
func (v *View) lineEndWord(p f32.Point, off int32) (int32, bool) {
	li := v.lineAt(p)
	if li < 0 || li+1 >= len(v.d.lines) {
		return 0, false
	}
	textEnd := func(ln lineInfo) int32 {
		for fi := ln.f1 - 1; fi >= ln.f0; fi-- {
			if f := &v.d.frags[fi]; f.p0 >= 0 {
				return f.p1
			}
		}
		return -1
	}
	textStart := func(ln lineInfo) int32 {
		for fi := ln.f0; fi < ln.f1; fi++ {
			if f := &v.d.frags[fi]; f.p0 >= 0 {
				return f.p0
			}
		}
		return -1
	}
	ln, next := v.d.lines[li], v.d.lines[li+1]
	start, end, nextStart := textStart(ln), textEnd(ln), textStart(next)
	pl := v.d.plain
	if start < 0 || end <= start || nextStart < end || int(nextStart) > len(pl) || bytes.IndexByte(pl[end:nextStart], '\n') >= 0 {
		return 0, false // not a soft wrap: the line ends its paragraph
	}
	wordEnd := end
	for wordEnd > start && (pl[wordEnd-1] == ' ' || pl[wordEnd-1] == '\t') {
		wordEnd--
	}
	if wordEnd == start || off < wordEnd {
		return 0, false
	}
	return wordEnd - 1, true
}

func (v *View) selectLine(off int32) {
	pl := v.d.plain
	off = min(max(off, 0), int32(len(pl)))
	if a, b, ok := v.codeRange(off); ok { // selectContentsOnTripleMouseDown
		v.selA, v.selB = a, b
		return
	}
	a, b := paragraphRange(pl, int(off)) // with its break (words.go)
	v.selA, v.selB = int32(a), int32(b)
}

func (v *View) events(gtx layout.Context, st *Style, h Handler) {
	defer func() {
		if v.redraw { // a click changed the layout (Show more): next frame now
			v.redraw = false
			gtx.Execute(op.InvalidateCmd{})
		}
	}()
	// the layout moved the view under a resting pointer (the probe's
	// Leave, at the pointer's position then): Chromium's hover update
	// after a layout, as a Move there would. First, before the view's own
	// events: those are newer (a Move after the layout moved it, or the
	// later Moves of several between frames, the probe hearing only the
	// first), so they win. Not during a drag, whose Drag events carry the
	// pointer.
	if pos, ok := v.probe.Moved(gtx); ok && v.hovering && !v.dragging {
		v.pointerAt(gtx, st, pos)
	}
	keepmove.Moves(gtx, v, v)
	for {
		ev, ok := gtx.Event(
			pointer.Filter{Target: v, Kinds: pointer.Press | pointer.Release | pointer.Drag | pointer.Move | pointer.Enter | pointer.Leave | pointer.Cancel},
			key.FocusFilter{Target: v},
			key.Filter{Focus: v, Name: "C", Required: key.ModShortcut},
			key.Filter{Focus: v, Name: "A", Required: key.ModShortcut},
		)
		if !ok {
			break
		}
		switch e := ev.(type) {
		case key.FocusEvent:
			v.focused = e.Focus
			if !e.Focus && !v.dragging && !v.External {
				v.selA, v.selB = 0, 0
			}
		case key.Event:
			if e.State != key.Press {
				continue
			}
			switch e.Name {
			case "C":
				if s := v.SelectedText(); s != "" {
					a, b := v.selRange()
					sh, ch := v.HTMLRange(a, b)
					CopyRich(gtx, s, sh, ch) // Slack's copy handler (copyrich.go)
				}
			case "A":
				v.selA, v.selB = 0, int32(len(v.d.plain))
			}
		case pointer.Event:
			switch e.Kind {
			case pointer.Enter, pointer.Move:
				v.pointerAt(gtx, st, e.Position)
			case pointer.Leave:
				v.left()
			case pointer.Cancel:
				v.dragging = false
				v.press = -1
				v.copyPress = 0
				v.expPress = 0
				v.barPress = 0
			case pointer.Press:
				if autoscrollPress(e) {
					// Chromium starts no middle-click autoscroll on a link
					// (Node::DefaultEventHandler, EnclosingLinkEventParentOrSelf)
					if t := v.targetAt(e.Position); t >= 0 && int(t) < len(v.d.targets) && v.d.targets[t].kind == tLink {
						autoscrollVeto(gtx.Source, e)
					}
				}
				if !ctxclick.Primary(e) || v.inSlot(e.Position) && !v.onMediaBar(e.Position) {
					// element widgets take their own presses (but an audio
					// card's FileActions, over its player, are the doc's); a
					// macOS Ctrl+click opens the owner's context menu instead
					continue
				}
				if b := v.copyButtonAt(e.Position); b >= 0 { // a code block's copy button
					v.copyPress = b + 1
					continue
				}
				if b := v.fileSecAt(e.Position); b >= 0 && v.hovering { // a file card's section button
					v.secPress = b + 1
					continue
				}
				if bar, btn, ok := v.barAt(e.Position); ok { // a file's FileActions (its onClick stops the click)
					v.barPress = -1
					if btn >= 0 {
						v.barPress = barKey(bar, btn)
					}
					continue
				}
				if b := v.expandAt(st, e.Position); b >= 0 { // an image's Expand (animated.go)
					v.expPress = b + 1
					continue
				}
				if b := v.playAt(st, e.Position); b >= 0 { // PlayPauseAnimations: its mousedown plays or stops it
					v.togglePlay(b)
					continue
				}
				v.press = v.targetAt(e.Position)
				v.pressPos = e.Position
				if c := hovercard.Default(); c != nil && (v.isMention(v.press) || v.isChannelCard(v.press) || v.isURLCard(v.press)) {
					c.Pressed(mentionKey{v, v.press}) // Slack's handleClick closes the card
				}
				v.pressPreview(e.Position)
				v.moved = false
				if v.External {
					v.dragging = true
					v.tapCount = 1
					continue
				}
				off := v.offsetAt(e.Position)
				// the press's count (the window's, Gio patch 48); taps take
				// no multi-click selection in text that isn't editable
				// (Blink's mouse_down_allows_multi_click_)
				v.tapCount = v.clicks.press(gtx.Source, e)
				if e.Source != pointer.Mouse {
					v.tapCount = 1
				}
				v.gran = granChar
				switch {
				case v.tapCount == 2:
					v.selA, v.selB = v.wordAtPoint(e.Position)
					v.gran = granWord
				case v.tapCount >= 3:
					v.selectLine(off)
					v.gran = granParagraph
				case e.Modifiers.Contain(key.ModShift) && v.HasSelection():
					v.selB = off
				default:
					v.selA, v.selB = off, off
				}
				v.granA, v.granB = v.selA, v.selB
				v.dragging = true
				gtx.Execute(key.FocusCmd{Tag: v})
			case pointer.Drag:
				if !v.dragging {
					continue
				}
				if d := e.Position.Sub(v.pressPos); d.X*d.X+d.Y*d.Y > 9 {
					v.moved = true
				}
				switch {
				case !v.moved || v.External:
				case v.gran != granChar:
					v.extendBy(v.offsetAt(e.Position))
				case v.tapCount == 1:
					v.selB = v.offsetAt(e.Position)
				}
			case pointer.Release:
				if b := v.barPress; b != 0 {
					v.barPress = 0
					if bar, btn, ok := v.barAt(e.Position); ok && b > 0 && barKey(bar, btn) == b {
						v.barAction(bar, btn, h)
					}
					continue
				}
				if b := v.expPress; b != 0 {
					v.expPress = 0
					if v.expandAt(st, e.Position)+1 == b {
						v.expand(st, b-1, h)
					}
					continue
				}
				if b := v.secPress; b != 0 {
					v.secPress = 0
					if v.fileSecAt(e.Position)+1 == b && h != nil {
						if o, ok := h.(FileSectionOpener); ok {
							s := &v.d.fileSecs[b-1]
							_, btn := v.secBar(s)
							o.OpenFileSection(s.f, btn.Add(v.Origin))
						}
					}
					continue
				}
				if b := v.copyPress; b != 0 {
					v.copyPress = 0
					if v.copyButtonAt(e.Position)+1 == b {
						v.copyBlock(gtx, b-1)
					}
					continue
				}
				wasDrag := v.dragging
				v.dragging = false
				if !wasDrag {
					continue
				}
				if !v.moved {
					if v.tapCount == 1 && !v.External {
						v.selA, v.selB = 0, 0
					}
					// every click acts, the second of a double click too
					// (Blink's click: a link's default handler doesn't look
					// at the detail)
					if t := v.targetAt(e.Position); t >= 0 && t == v.press && h != nil {
						anchor := image.Pt(int(e.Position.X), int(e.Position.Y)).Add(v.Origin)
						if !v.clickLink(gtx, t, anchor, e, h) {
							v.activate(t, anchor, h)
						}
					}
				}
				if pc, ok := h.(PlainClicker); ok && (v.press < 0 || v.menuOnlyAt(v.press)) && v.tapCount == 1 && !e.Modifiers.Contain(key.ModShift) && !v.inCarousel(v.pressPos) {
					if d := e.Position.Sub(v.pressPos); d.X*d.X+d.Y*d.Y <= 16 {
						pc.PlainClick()
					}
				}
				v.press = -1
			}
		}
	}
}

// pointerAt is the pointer over the view at p (an Enter or a Move, or
// the layout moving the view under it): what it is on, and where.
func (v *View) pointerAt(gtx layout.Context, st *Style, p f32.Point) {
	v.hovering = true
	v.hover = v.targetAt(p)
	v.ptr = p
	v.tipOrg.Learn(p)
	if b := v.copyButtonAt(p) + 1; b != v.copyHot {
		v.copyHot, v.copyTipAt = b, gtx.Now
		v.copyGen = theme.TipGen()
	}
	if b := v.fileSecAt(p) + 1; b != v.secHot {
		v.secHot, v.copyTipAt = b, gtx.Now
		v.copyGen = theme.TipGen()
	}
	if b := v.expandAt(st, p) + 1; b != v.expHot {
		v.expHot, v.copyTipAt = b, gtx.Now
		v.copyGen = theme.TipGen()
	}
	if ci, h := v.chartAt(p); ci+1 != v.vizHot || h != v.vizIdx {
		v.vizHot, v.vizIdx = ci+1, h
	}
	if bar, btn, _ := v.barAt(p); barKey(bar, btn) != v.barHot {
		v.barHot, v.copyTipAt = barKey(bar, btn), gtx.Now
		v.copyGen = theme.TipGen()
	}
	if b := v.removeAt() + 1; b != v.remHot {
		v.remHot, v.copyTipAt = b, gtx.Now
		v.copyGen = theme.TipGen()
	}
	if b := v.pendSpinAt(p) + 1; b != v.spinHot {
		v.spinHot, v.copyTipAt = b, gtx.Now
		v.copyGen = theme.TipGen()
	}
	if f := v.emojiAt(p); f != v.tipFrag {
		v.tipFrag, v.tipAt = f, gtx.Now
		v.tipGen = theme.TipGen()
	}
}

// KeepMove: a move over the same link, emoji and box as the last changes
// nothing (keepmove), nor does coming to or leaving plain text in a view
// whose owner has a hover of its own (External). What it doesn't know draws
// by where the pointer is (charts, preview cards' buttons, animations'
// players) gets a frame.
func (v *View) KeepMove(e pointer.Event) bool {
	d, p := &v.d, e.Position
	if v.dragging || v.dirty || len(d.fileSecs)+len(d.expands)+len(d.charts)+len(d.removes)+len(d.pendSpins)+len(d.pills)+len(d.plays) > 0 {
		return false
	}
	in := true
	switch e.Kind {
	case pointer.Move, pointer.Enter:
	case pointer.Leave:
		in = false
	default:
		return false
	}
	if in != v.hovering && !v.External {
		return false // Pointer: a search result's card shows the hover
	}
	// what is under the pointer now, and what the last frame drew under it
	target, emoji, copyb, pop, bar := int16(-1), -1, 0, -1, barKey(-1, -1)
	if in {
		target, emoji, copyb, pop = v.targetAt(p), v.emojiAt(p), v.copyButtonAt(p)+1, v.popoverAt(p)
	}
	hover, tip, wasPop, hot := int16(-1), -1, -1, barKey(-1, -1)
	if v.hovering {
		hover, tip, wasPop, hot = v.hover, v.tipFrag, v.popoverAt(v.ptr), v.barHot
		if in {
			b, btn, _ := v.barAt(p)
			bar = barKey(b, btn)
		}
	}
	if target != hover || emoji != tip || copyb != v.copyHot || pop != wasPop || bar != hot {
		return false
	}
	pt, was := image.Pt(int(p.X), int(p.Y)), image.Pt(int(v.ptr.X), int(v.ptr.Y))
	for i := range d.codes {
		if c := &d.codes[i]; c.block && (in && pt.In(c.r)) != (v.hovering && was.In(c.r)) {
			return false
		}
	}
	for i := range d.bars {
		if r := d.bars[i].card; (in && pt.In(r)) != (v.hovering && was.In(r)) {
			return false
		}
	}
	return true
}

// left is the pointer leaving the view (a Leave, or the view missing a
// frame: Probe.Missed).
func (v *View) left() {
	v.hovering = false
	v.tipFrag = -1
	v.vizHot, v.vizIdx = 0, -1
	// the buttons under it are left too: a return waits their tooltip's
	// delay again (mouseleave)
	v.copyHot, v.secHot, v.expHot, v.barHot, v.remHot, v.spinHot = 0, 0, 0, 0, 0, 0
	if !v.dragging {
		v.hover = -1
	}
}

// mounted tells the hover card controller this view is drawn, when the
// open or pending card is one of its triggers' (Controller.Mounted). size
// is the view's laid-out size.
func (v *View) mounted(gtx layout.Context, size image.Point) {
	c := hovercard.Default()
	if c == nil {
		return
	}
	for _, k := range [2]any{c.OpenKey(), c.PendingKey()} {
		switch k := k.(type) {
		case mentionKey:
			if k.v == v {
				c.Mounted(k)
				v.keepSide(c, k)
				v.follow(gtx, c, k, size)
			}
		case previewKey:
			if k.v == v {
				c.Mounted(k)
				v.keepSide(c, k)
			}
		}
	}
}

// follow tells an open canvas card where its mention is this frame
// (Controller.Follow): Quip's positioners place the bubble again after
// any change to the document, so it goes with its mention while the
// pointer rests on it. The mention's window bounds come from the layout,
// not the pointer: the view's area as the last frame put it (Gio patch
// 53), whose frame asks for the next one when it moved the view (patch
// 57: a block inserted above it, the canvas scrolling, the pane
// resizing). The origin learned from pointer events is stale exactly
// then: a collaborator's edit moves the mention under a pointer resting
// on the card, and no pointer event reaches the view.
func (v *View) follow(gtx layout.Context, c *hovercard.Controller, k mentionKey, size image.Point) {
	if !c.Follows(k) || k.t < 0 || int(k.t) >= len(v.d.targets) {
		return
	}
	func() {
		defer pointer.PassOp{}.Push(gtx.Ops).Pop()
		defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
		event.Op(gtx.Ops, &v.origin)
	}()
	if org, ok := areaOrigin(gtx, &v.origin); ok {
		// the router's coordinates include Gio's own title bar; the
		// card's are the frame's
		c.Follow(k, v.targetBounds(k.t).Add(org.Sub(c.FrameOrigin())))
	}
}

// keepSide keeps the side k's open card was placed on (its Popover's
// state, which lasts while the trigger is mounted).
func (v *View) keepSide(c *hovercard.Controller, k any) {
	if o, ok := c.Placed(k); ok {
		if v.side == nil {
			v.side = map[any]bool{}
		}
		v.side[k] = o
	}
}

// WindowOrigin is the view's window origin as the pointer last showed it
// (its tooltips' TipOrigin; tests).
func (v *View) WindowOrigin() (image.Point, bool) {
	b := v.tipOrg.Bounds()
	if b.Empty() {
		return image.Point{}, false
	}
	return b.Min.Mul(-1), true
}

// mentionKey identifies one @mention of a View to the hover card.
type mentionKey struct {
	v *View
	t int16
}

func (v *View) isMention(t int16) bool {
	return t >= 0 && int(t) < len(v.d.targets) && v.d.targets[t].kind == tUser && v.d.targets[t].id != ""
}

// isChannelCard reports whether t is a #channel with Slack's channel
// hover card (BaseMrkdwnChannel's HoverCardTrigger), or a channel-tab
// slug whose card Slack shows (TabSlugCard).
func (v *View) isChannelCard(t int16) bool {
	if t < 0 || int(t) >= len(v.d.targets) {
		return false
	}
	tg := &v.d.targets[t]
	if tg.kind == tLink && tg.tab != "" {
		return tg.id != "" && TabSlugCard != nil && TabSlugCard(tg.id, tg.tab)
	}
	return tg.kind == tChannel && tg.id != "" && !tg.cardless
}

// isURLCard reports whether t is a message link whose hover opens
// UrlHoverCard: BaseMrkdwnLink's renderDefaultLink wraps a link that
// shows a tooltip (rich text's Link passes showTooltip for every valid
// URL; mrkdwn's renderLink its showTooltips) in UrlHoverCardTrigger with
// truncated_url_hover_card on (URLHoverCard). A canvas's links are
// Quip's, not BaseMrkdwnLink, and an email body's are the email's
// (EmailIframe: no hover card, and an http(s) one asks first).
func (v *View) isURLCard(t int16) bool {
	if t < 0 || int(t) >= len(v.d.targets) || URLHoverCard == nil || v.opts.Canvas {
		return false
	}
	tg := &v.d.targets[t]
	return tg.kind == tLink && tg.urlCard && !tg.emailLink && tg.url != "" && URLHoverCard(tg.url)
}

// URLHoverCard, set by the ui root, reports whether a message link to
// url opens UrlHoverCard (kQRT: experimentTruncatedUrlHoverCardGroupOn,
// for a link renderDefaultLink draws: an external link, not a message
// permalink, whose hover is the message preview, nor a Slack action or
// javascript: link). nil: none does.
var URLHoverCard func(url string) bool

// TabSlugCard, set by the ui root, reports whether a channel-tab slug
// (channel ch, tab id tab) opens Slack's channel hover card: NY16's
// MrkdwnChannelTab falls back to BaseMrkdwnChannel's trigger for a tab it
// can't resolve, and ResolvedChannelTabSlug's ChannelTabSlugPeekTrigger
// shows the tab's own peek instead of the card for a tab type with one
// (core.ChannelTabSlugCard). nil: no card.
var TabSlugCard func(ch, tab string) bool

// TabSlugPeek, set by the ui root, reports whether a channel-tab slug
// (channel ch, tab id tab) shows its tab's peek instead of the channel
// card (core.ChannelTabSlugPeek: ChannelTabSlugPeekTrigger with
// session_channels_slug_peek on and a tab type with a peek). nil: none.
var TabSlugPeek func(ch, tab string) bool

// tabPeek is the tab id of the channel-tab slug t when it shows its
// tab's peek, "" otherwise.
func (v *View) tabPeek(t int16) string {
	if t < 0 || int(t) >= len(v.d.targets) || TabSlugPeek == nil {
		return ""
	}
	tg := &v.d.targets[t]
	if tg.kind != tLink || tg.tab == "" || tg.id == "" || !TabSlugPeek(tg.id, tg.tab) {
		return ""
	}
	return tg.tab
}

// tabOfSlug is the tab id in a channel-tab slug's link
// (/archives/<C>/tabs/<tab>, richtext's getChannelTabPermalink).
func tabOfSlug(u string) string {
	_, tab, ok := strings.Cut(u, "/tabs/")
	if !ok {
		return ""
	}
	return tab
}

// hoverCard reports the @mention under the pointer to the profile hover
// card: Slack's MemberLink is a ProfileHoverTrigger, anchored at the
// mention's bounds (all its line boxes when it wraps).
func (v *View) hoverCard(st *Style, h Handler) {
	c := hovercard.Default()
	if c == nil {
		return
	}
	if v.opts.HoverCard || v.opts.NoHoverCards {
		return // the hover card's own content triggers nothing
	}
	t := v.hover
	channel := v.hovering && v.isChannelCard(t)
	if channel && v.opts.Canvas && v.d.targets[t].cardOnly {
		channel = false // the canvas's ChannelMentionView: a tooltip, no card, for a channel it can't name
	}
	tab := ""
	if v.hovering && !channel {
		tab = v.tabPeek(t)
	}
	on := v.hovering && v.isMention(t) || channel || tab != ""
	urlCard := v.hovering && !on && v.isURLCard(t)
	on = on || urlCard
	defer func() {
		if !on {
			v.reportPreview(c, st, h)
		}
	}()
	k := mentionKey{v, t}
	if v.hovOn && (!on || k != v.hovMen) {
		c.Left(v.hovMen)
	}
	v.hovOn, v.hovMen = on, k
	if !on {
		return
	}
	r := v.targetBounds(t)
	defer func() { c.ReportSide(k, v.side[k]) }() // its Popover's side
	if urlCard {
		c.ReportURL(k, v.d.targets[t].url, r, v.ptr) // UrlHoverCardTrigger: UrlHoverCard, position "top"
		return
	}
	if tab != "" {
		c.ReportTabPeek(k, v.d.targets[t].id, tab, r, v.ptr) // ChannelTabSlugPeekTrigger: the tab's peek, position "top"
		return
	}
	if channel && v.opts.Canvas && v.d.targets[t].kind == tChannel {
		c.ReportCanvasMention(k, v.d.targets[t].id, v.opts.CanvasFile, v.opts.CanvasSection, r, v.ptr) // the canvas's ChannelHovercard (CardViewHovercardTrigger)
		return
	}
	if channel {
		c.ReportChannel(k, v.d.targets[t].id, r, v.ptr) // ChannelHoverCard, position "top"
		return
	}
	c.Report(k, v.d.targets[t].id, r, v.ptr)
}

// inSlot reports whether p is on an element run drawn by Options.Elements
// or a video tile Options.Media draws: their widgets take their own
// presses.
func (v *View) inSlot(p f32.Point) bool {
	pt := image.Pt(int(p.X), int(p.Y))
	for i := range v.d.slots {
		if pt.In(v.d.slots[i].r) {
			return true
		}
	}
	return v.inMedia(pt)
}

// targetText is the text a link target draws (its frags' plain text).
func (v *View) targetText(t int16) string {
	var b strings.Builder
	for i := range v.d.frags {
		if f := &v.d.frags[i]; f.target == t && f.p1 > f.p0 && int(f.p1) <= len(v.d.plain) {
			b.WriteString(string(v.d.plain[f.p0:f.p1]))
		}
	}
	return b.String()
}

// clickLink sends a click on a link target to plugins that listen for
// clicks on the document (slackc.ClickLink), at the element Slack's DOM
// has for it. It reports whether it did: the link then activates when the
// click isn't canceled, possibly later (a replayed click), and never
// twice for one click.
func (v *View) clickLink(gtx layout.Context, t int16, anchor image.Point, e pointer.Event, h Handler) bool {
	if !slackc.WantsGlobal("click") {
		return false
	}
	tg := v.d.targets[t]
	if tg.cardOnly {
		return false // a chip, not a link
	}
	text := v.targetText(t)
	var l slackc.NativeLink
	switch tg.kind {
	case tLink:
		if tg.url == "" {
			return false
		}
		l.Attrs = map[string]string{"class": "c-link", "href": tg.url, "target": "_blank", "rel": "noopener noreferrer"}
		if tg.slug {
			l.Attrs["class"] = "c-link p-rich_text_slug"
		}
	case tUser:
		l.Attrs = map[string]string{"class": memberSlugClass(tg.self, v.dark).ClassAttr(), "data-member-id": tg.id, "data-stringify-type": "mention",
			"href": "/team/" + tg.id}
	case tChannel:
		l.Attrs = map[string]string{"class": channelClass.ClassAttr(), "data-channel-id": tg.id, "data-qa": "channel_link", "data-stringify-type": "channel",
			"href": "/archives/" + tg.id}
	case tUsergroup:
		l.Attrs = map[string]string{"class": usergroupClassFor(tg.self).ClassAttr(), "data-user-group-id": tg.id, "data-stringify-type": "mention"}
	default:
		return false
	}
	l.Rect = v.targetBounds(t).Add(v.Origin)
	l.Text = text
	l.Key = fmt.Sprintf("%p/%d/%s%s", v, t, tg.id, tg.url)
	// the click count Slack's event carries (detail): the window's (Gio
	// patch 48, gio_patch48.go), on stock Gio this target's within the
	// double-click time
	if t == v.clickT && e.Time-v.clickAt <= doubleClickTime() {
		v.clickN++
	} else {
		v.clickN = 1
	}
	v.clickT, v.clickAt = t, e.Time
	n := clicksOf(e)
	if n <= 0 {
		n = v.clickN
	}
	return slackc.ClickLink(l, n, e.Modifiers, gtx.Metric.PxPerDp, func() { v.activateTarget(&tg, text, anchor, h) })
}

func (v *View) activate(t int16, anchor image.Point, h Handler) {
	v.activateTarget(&v.d.targets[t], v.targetText(t), anchor, h)
}

// menuOnlyAt reports whether target t takes no click (a data_table row, a
// snippet's or an email card's menu-only area): a click there is the
// view's plain click (a search card opens its result).
func (v *View) menuOnlyAt(t int16) bool {
	return t >= 0 && int(t) < len(v.d.targets) && v.d.targets[t].menuOnly
}

// actionRect is r (view coordinates) for a handler: in window coordinates
// (true) when the view knows its window origin, which the pointer's last
// move over it taught it, else plus Origin (false: the owner maps it, as
// messages' rows do with their origin).
func (v *View) actionRect(r image.Rectangle) (image.Rectangle, bool) {
	if org, ok := v.WindowOrigin(); ok {
		return r.Add(org), true
	}
	return r.Add(v.Origin), false
}

// targetRect is tg's (first) hit box, in the View's coordinates.
func (v *View) targetRect(tg *target) (image.Rectangle, bool) {
	for _, h := range v.d.hits {
		if h.t >= 0 && int(h.t) < len(v.d.targets) && &v.d.targets[h.t] == tg {
			return h.r, true
		}
	}
	return image.Rectangle{}, false
}

// activateTarget is a click on tg (text: what it draws).
func (v *View) activateTarget(tg *target, text string, anchor image.Point, h Handler) {
	if tg.cardOnly || tg.menuOnly {
		return // not a link; a file card with no click
	}
	switch tg.kind {
	case tLink, tCard:
		if tg.kind == tLink && tg.slug && tg.msgCh != "" && tg.id != "" {
			if mh, ok := h.(MessageMentionHandler); ok {
				mh.OpenMessageMention(tg.msgCh, tg.id, tg.msgThread, tg.url)
				break
			}
		}
		if tg.url == "" {
			break
		}
		// an email body's links (laid out as mrkdwn links, then marked)
		// go through EmailIframe's onMessage, not BaseMrkdwnLink
		if eh, ok := h.(EmailLinkHandler); ok && tg.emailLink {
			eh.OpenEmailLink(tg.url)
			break
		}
		if mh, ok := h.(MrkdwnLinkHandler); ok && tg.kind == tLink && tg.mrkdwn {
			mh.OpenMrkdwnLink(tg.url, text)
			break
		}
		if lh, ok := h.(LinkTextHandler); ok && tg.kind == tLink {
			lh.OpenLink(tg.url, text)
			break
		}
		h.OpenURL(tg.url)
	case tUser:
		h.OpenUser(tg.id, anchor)
	case tChannel:
		h.OpenChannel(tg.id)
	case tUsergroup:
		h.OpenUsergroup(tg.id, anchor)
	case tImage:
		if tg.img != nil {
			h.OpenImage(*tg.img)
		}
	case tFile:
		if tg.file != nil {
			h.OpenFile(tg.file)
		}
	case tButton:
		if tg.btn != nil {
			h.Button(*tg.btn)
		}
	case tRemove:
		if rm, ok := h.(AttachmentRemover); ok && tg.id != "" {
			rm.RemoveAttachment(tg.id)
		}
	case tRemoveFile:
		if rm, ok := h.(FileRemover); ok && tg.file != nil {
			rm.RemoveFile(tg.file, tg.id == "delete")
		}
	case tBot:
		if bo, ok := h.(BotOpener); ok && tg.id != "" {
			bo.OpenBot(tg.id, anchor)
		}
	case tHuddleJoin:
		if hj, ok := h.(HuddleJoiner); ok && tg.id != "" {
			hj.JoinHuddle(tg.id)
		}
	case tWorkObject:
		if wh, ok := h.(WorkObjectHandler); ok && tg.att != nil {
			wh.WorkObject(v.woEvent(tg, anchor))
		}
	case tWorkflowCard: // a share_shortcut card (shortcut.go)
		if wh, ok := h.(WorkflowCardHandler); ok {
			if c, ok := tg.key.(*richtext.ShortcutCard); ok {
				r := image.Rectangle{Min: anchor, Max: anchor}
				if tg.id == "more" { // the menu opens from the ⋮ button itself (uJed: LeftBottom)
					if hr, ok := v.targetRect(tg); ok {
						r = hr
					}
				}
				wh.WorkflowCard(tg.id, c, r)
			}
		}
	case tDataTable: // a data_table's buttons (datatable.go)
		v.dataTableClick(tg, h)
	case tContact: // a contact card: its member's profile (contact.go)
		h.OpenUser(tg.id, anchor)
	case tSharePrompt: // a share_prompt's Send to {agentName} (shareprompt.go)
		if sh, ok := h.(SharePromptHandler); ok && tg.prompt != nil {
			sh.SharePromptSend(tg.prompt)
		}
	case tEvent: // an event card's RSVP option or Copy to Your Calendar (event.go)
		if eh, ok := h.(EventHandler); ok && tg.event != nil {
			r, _ := v.targetRect(tg)
			wr, win := v.actionRect(r)
			eh.EventAction(tg.id, tg.event, v.opts.Channel, v.opts.TS, wr, win)
		}
	case tTimeline: // a timeline section's (Sources) (timeline.go)
		if th, ok := h.(TimelineHandler); ok && tg.timeline != nil {
			r, _ := v.targetRect(tg)
			th.TimelineSources(tg.timeline, r.Add(v.Origin))
		}
	case tSnippet: // a snippet's Show more / Show less (snippet.go)
		if fh, ok := h.(FileActionHandler); ok && tg.file != nil {
			fh.FileAction(tg.act, tg.file, image.Rectangle{Min: anchor, Max: anchor})
		}
	case tCollapse:
		var k any = tg.img
		if tg.key != nil {
			k = tg.key
		}
		if (tg.img != nil || tg.key != nil) && v.collapsed != nil {
			v.collapsed[k] = !v.collapsed[k]
			v.dirty = true
			v.redraw = true
		}
	case tExpandable: // a key of the expandables store (expander.go)
		xp().SetExpanded(tg.id, tg.on)
		v.dirty = true
		v.redraw = true
	case tAllowPreviews: // the sender joins allowed_unfurl_senders (expander.go)
		xp().AllowPreviewsFrom(tg.id)
	case tExpand:
		if tg.id != "" {
			setKitExpanded(tg.id, !kitIsExpanded(tg.id))
			v.dirty = true
			v.redraw = true
		} else if tg.att != nil && v.expanded != nil {
			v.expanded[tg.att] = !v.expanded[tg.att]
			v.dirty = true
			v.redraw = true
		}
	}
}

// FirstBaseline is the first line's baseline from the view's top (px),
// as a browser aligns inline content (firstBaseline); -1 before layout or
// when the first line holds nothing.
func (v *View) FirstBaseline() int { return v.d.firstBaseline() }

// FirstTextTop is the top of the first text the view laid out, in its
// own coordinates (-1 for none): where its first line that says
// something starts.
func (v *View) FirstTextTop() int {
	for i := range v.d.frags {
		if f := &v.d.frags[i]; f.kind == fText {
			return f.top
		}
	}
	return -1
}

// ElementSlots are the boxes Options.Elements drew its element runs in
// (actions blocks, accessories), view-local, as of the last layout.
func (v *View) ElementSlots() []image.Rectangle {
	out := make([]image.Rectangle, len(v.d.slots))
	for i := range v.d.slots {
		out[i] = v.d.slots[i].r
	}
	return out
}

// Baselines returns the text baseline of each laid-out line, in px from
// the view's top (tests: row geometry against Slack's line boxes).
func (v *View) Baselines() []int {
	var out []int
	for _, ln := range v.d.lines {
		for i := ln.f0; i < ln.f1; i++ {
			if f := &v.d.frags[i]; f.kind == fText {
				out = append(out, f.y)
				break
			}
		}
	}
	return out
}

// paintGlyphs paints text frag f in col (emboldened like the static
// content), at its place.
func (v *View) paintGlyphs(ops *op.Ops, st *Style, f *frag, col color.NRGBA) {
	// Browsers render Lato visibly heavier than Gio's linear
	// coverage. Under the legacy text model dark text gets the missing
	// ink (st.Embolden px, ~0.45 at 1x and 2x) from an emboldened
	// outline: one fill, no stroke tessellation (theme.EmboldenedShape).
	// Under Skia's (Windows) it gets Skia's contrast from theme.FillText
	// instead, and no outline growth (theme.GlyphEmbolden).
	var emb clip.PathSpec
	embOK := false
	embW := theme.GlyphEmbolden(st.Embolden)
	if embW == 0 {
		embW = theme.GlyphEmbolden(st.lightEmbolden(col, v.laidPx))
	}
	if embW > 0 {
		emb, embOK = st.emboldenedOf(f.sh, embW)
	}
	path, bm := st.pathOf(f.sh, !embOK)
	if embOK {
		path = emb
	}
	// Whole-pixel pen positions: Gio's path cache snaps fractional
	// offsets, which makes word spacing uneven.
	t := op.Offset(image.Pt(int(f.x+0.5), f.y)).Push(ops)
	theme.FillText(ops, st.textColor(col, v.laidPx), path)
	if embW > 0 && !embOK { // fallback-font run
		// Browsers render Lato visibly heavier than Gio's linear
		// coverage; a hairline stroke of the outline matches it.
		// Width is in pixels, not dp: measured against Chrome, the
		// missing ink is ~0.45px at both 1x and 2x (thinning comes
		// from coverage at the pixel level, not from glyph size).
		paint.FillShape(ops, col, clip.Stroke{Path: path, Width: embW}.Op())
	}
	if f.sh.color {
		bm.Add(ops)
	}
	t.Pop()
}
