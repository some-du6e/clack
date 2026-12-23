package views

// DMs tab: the "Direct messages" list (newest first, "Find a DM…" filter
// with directory people results, "Unreads" toggle) in the themed sidebar
// column, and the selected conversation in the white pane on the right
// (through the Host's Panes when it offers them).
//
// Measurements: /tmp/ui-views-spec/dms.md (Slack 2026, Aubergine theme).

import (
	"context"
	"image"
	"image/color"
	"log"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/ui/ctxclick"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Measurements of Slack's DMs list.
const (
	// list width: Slack's wide sidebar (Activity, DMs, To-dos; zfm1
	// tabHasWideSidebar, W2CY isWideWidth): .38 of the space beside the
	// rail within 320 … 720 (519 of the 1366 workspace). The app's
	// resizer and saved width are the Host's (WideSidebar, host.go).
	dmsPaneFrac         = 0.38
	dmsPaneMin  unit.Dp = 320
	dmsPaneMax  unit.Dp = 720
	dmsAvatar   unit.Dp = 36
	dmsPad      unit.Dp = 16 // row padding on all sides
	dmsAvGap    unit.Dp = 8  // avatar → text
	dmsNameSize unit.Sp = 15
	dmsTimeSize unit.Sp = 13
	dmsLine     unit.Sp = 22
	dmsSearchH  unit.Dp = 28
	dmsInsetX   unit.Dp = 8 // header button and search input side inset
)

// dmsPal holds the themed column's colors. Light values are the spec's
// Aubergine measurements; dark follows the shell's dark chrome palette
// (theme.DarkPalette), so the list matches the sidebar beside it.
type dmsPal struct {
	chrome  color.NRGBA // flat stand-in for the chrome gradient
	ter     color.NRGBA // muted timestamps (theme-content-inv-ter)
	tint    color.NRGBA // hover / selected row (#f9edff@.08)
	rule    color.NRGBA // row border, input border (@.22)
	inputBg color.NRGBA // "Find a DM…" fill (@.11)
	soft    color.NRGBA // labels, icons, placeholder (#f6e4ff@.9)
	preview color.NRGBA // read preview (white@.9)
	item    color.NRGBA // the item's own ink, which an activity_inbox preview takes
	time    color.NRGBA // timestamps (#f6e4ff@.7)
	white   color.NRGBA // names, unread text
	green   color.NRGBA
	pillBg  color.NRGBA
	pillFg  color.NRGBA
	skel    color.NRGBA
	caret   color.NRGBA // input selection
}

// scope takes the colours from the sidebar's theme scope, which the list
// sits in: Slack's .p-dms_list rows are p-activity_ia4_page__items
// (theme-content-inv-pry names and read and unread messages, a muted
// conversation's theme-content-inv-sec; theme-surf-inv-ter --selected,
// and :hover outside dark mode; theme-otl-inv-pry rules), its timestamps
// (.p-dms_channel__timestamp) and meta theme-content-inv-sec, a muted
// one's theme-content-inv-ter, and its search box a themed
// c-filter_input (theme-surf-inv-sec). The shell's sidebar fields carry
// those tokens in the account theme's sidebar scope, so a light sidebar
// (a light brightness, or Darker sidebars off) gets the primary's dark
// ink, not the inverted scope's white. The skeleton and the caret keep
// their measured alphas over the token.
func (p *dmsPal) scope(c *theme.Palette) {
	if c.SidebarTextUnread.A == 0 {
		return
	}
	p.white, p.soft = c.SidebarTextUnread, c.SidebarText
	p.tint, p.rule, p.inputBg = c.SidebarHover, c.SidebarDivider, c.SidebarBg
	p.preview, p.time, p.item = c.SidebarTextUnread, c.SidebarText, c.SidebarTextUnread
	if c.SidebarTextTer.A > 0 {
		p.ter = c.SidebarTextTer
	}
	p.skel = theme.WithAlpha(c.SidebarHover, p.skel.A)
	p.caret = theme.WithAlpha(c.SidebarHover, p.caret.A)
}

var dmsLight = dmsPal{
	chrome:  rgb(0x3f0e40),
	ter:     argb(0x99f9edff),
	tint:    argb(0x14f9edff),
	rule:    argb(0x38f9edff),
	inputBg: argb(0x1cf9edff),
	soft:    argb(0xe6f6e4ff),
	preview: argb(0xe6ffffff),
	item:    rgb(0xffffff),
	time:    argb(0xb3f6e4ff),
	white:   rgb(0xffffff),
	green:   rgb(0x20a271),
	pillBg:  rgb(0xeabdfb),
	pillFg:  rgb(0x39063a),
	skel:    argb(0x1af9edff),
	caret:   argb(0x66f9edff),
}

var dmsDark = dmsPal{
	chrome:  rgb(0x251627), // between DarkPalette.ChromeA and ChromeB
	ter:     argb(0x99e3ceeb),
	tint:    argb(0x14f9edff),
	rule:    argb(0x1affffff),
	inputBg: argb(0x14f9edff),
	soft:    argb(0xccf6e4ff),
	preview: argb(0xb3ffffff),
	item:    rgb(0xffffff),
	time:    argb(0x99f6e4ff),
	white:   rgb(0xffffff),
	green:   rgb(0x20a271),
	pillBg:  rgb(0xeabdfb),
	pillFg:  rgb(0x39063a),
	skel:    argb(0x14f9edff),
	caret:   argb(0x4df9edff),
}

// dmsColors picks the palette for the current theme (call after frame).
// Gio blends in linear RGB, so every translucent token is flattened in
// sRGB (flatten) over the opaque column color: the chrome with the
// shell's sidebar tint on top. Rows then draw opaque colors only.
func (d *DMs) dmsColors() {
	if d.peeking {
		d.c = dmsCardColors(d.th)
		return
	}
	d.c = dmsLight
	if d.th == nil {
		return
	}
	if d.th.Dark {
		d.c = dmsDark
	}
	d.c.scope(&d.th.C)
	if b := d.th.C.Badge; b.A > 0 {
		d.c.pillBg, d.c.pillFg = b, d.th.C.BadgeText
	}
	if g := d.th.C.Presence; g.A > 0 {
		d.c.green = g
	}
	if c := &d.th.C; c.ChromeA.A > 0 {
		d.c.chrome = theme.Mix(c.ChromeA, c.ChromeB, 0.5) // flat mid of the gradient
	}
	if sb := d.th.C.SidebarBg; sb.A > 0 {
		d.c.chrome = flatten(sb, d.c.chrome)
	}
	base := d.c.chrome
	for _, c := range []*color.NRGBA{&d.c.tint, &d.c.rule, &d.c.inputBg, &d.c.soft, &d.c.preview, &d.c.item, &d.c.time, &d.c.ter, &d.c.skel} {
		*c = flatten(*c, base)
	}
}

type dmsResult struct {
	page   core.DMPage
	seq    int
	cursor string
}

type dmsPeople struct {
	q     string
	users []core.User
	seq   int
}

type dmsOpened struct {
	conv core.Conv
	seq  int
}

type dmsSaved struct {
	err error
	seq int
}

// dmsEntry is one row of the visible list: a DM (dm ≥ 0), a section
// heading, or a directory person without a DM in the list.
type dmsEntry struct {
	dm   int
	head string
	user core.User
}

// dmsRow is the persistent per-row widget state.
type dmsRow struct {
	dlRowState
	todo, more, markRead widget.Clickable
	moreSz               int // the ⋮'s size last frame (px): the menu's anchor
	ctx                  int // the row's right-click target (DmsListAll's context menu)

	// This frame's row, read by the DmsListItem and DmsChannel boundaries.
	v       *DMs
	dm      *core.DM
	content W
}

// DMs is the Direct messages tab.
type DMs struct {
	base
	c dmsPal // per-frame colors (dmsColors)

	first  async[dmsResult]
	more   async[dmsResult]
	people async[dmsPeople]
	open   async[dmsOpened]
	save   async[dmsSaved]
	seq    int

	firstApplied, moreApplied, peopleApplied, openApplied, saveApplied int
	moreTried                                                          string

	items []core.DM
	index map[string]int // channel → index into items
	next  string
	pages int

	sel  string
	list widget.List
	view []dmsEntry

	rows    map[string]*dmsRow           // by channel
	pclicks map[string]*widget.Clickable // directory people, by user id
	find    *search
	deb     debounce
	unreads toggle
	compose widget.Clickable
	retry   widget.Clickable

	// The empty list (DmsList with no channelIds): which
	// getUnreadsEmptyPageData state shows and its "Show all DMs" link;
	// showAllFocus drops the ring once the list takes focus after it.
	emptyPick    int
	showAll      widget.Clickable
	showAllFocus bool

	dirty   bool
	autoSel bool // the newest DM was considered for auto-selection
	lastQ   string
	lastUnr bool

	// pview is the list as a DmsList patch left it (pviewOn: this
	// frame's list was patched); keyboard steps walk what is drawn.
	pview   []dmsEntry
	pviewOn bool

	kb    *vkList // DmsList's virtual list keyboard (vlist_keys.go)
	listH int     // the list's height last frame

	// The rail's DMs peek (dms_peek.go): peeking while the card draws
	// the list, its own scroll position and the close it runs before a
	// row navigates (maybeClosePeek).
	peeking   bool
	plist     widget.List
	peekView  []dmsEntry
	peekClose func()

	w     watcher
	evMu  sync.Mutex
	evq   []core.Event
	known map[string]bool // channels in items, read by the event goroutine (evMu)
	users map[string]bool // the people items show (partners, members, latest senders; evMu)
}

// NewDMs builds the DMs tab.
func NewDMs(h Host) *DMs {
	d := &DMs{
		base:    newBase(h),
		index:   map[string]int{},
		rows:    map[string]*dmsRow{},
		pclicks: map[string]*widget.Clickable{},
		find:    newSearchIn(nsRecent, "Find a DM…"), // DmsHeaderSearchBarSearcher
		known:   map[string]bool{},
		dirty:   true,
	}
	d.emptyPick = dmsEmptyPick()
	d.list.Axis = layout.Vertical
	d.kb = newVKList(&d.list)
	return d
}

// Selected returns the selected conversation id ("" when none).
func (d *DMs) Selected() string { return d.sel }

// Listed is the list as the last frame drew it: the DMs it lists, newest
// first, and the ones among them drawn unread (dmRow: dmsUnread, the
// selected row read). ok is false before the first client.dms answer.
func (d *DMs) Listed() (ids, unread []string, ok bool) {
	if _, done, _ := d.first.get(); !done && len(d.items) == 0 {
		return nil, nil, false
	}
	for _, e := range d.view {
		if e.dm < 0 {
			continue
		}
		dm := &d.items[e.dm]
		ids = append(ids, dm.Channel)
		if dmsUnread(dm) && (dm.Channel != d.sel || d.peeking) {
			unread = append(unread, dm.Channel)
		}
	}
	return ids, unread, true
}

// Layout draws the list pane in the themed column and the selected
// conversation in the white pane beside it.
func (d *DMs) Layout(gtx C) D {
	d.frame()
	d.dmsColors()
	size := gtx.Constraints.Max
	lw := wideSidebarWidth(gtx, d.h, size.X, false) // the Host's wide sidebar (host.go)
	gtx.Constraints = layout.Exact(size)
	defer wideSidebarHandle(gtx, d.h, lw, size.Y, false)
	return row(gtx, layout.Start,
		layout.Rigid(func(gtx C) D {
			// The column color: the chrome with the sidebar tint, flattened.
			fill(gtx, image.Rect(0, 0, lw, size.Y), d.c.chrome)
			return fixed(gtx, image.Pt(lw, size.Y), d.LayoutList)
		}),
		layout.Flexed(1, func(gtx C) D {
			sz := image.Pt(gtx.Constraints.Max.X, size.Y)
			fill(gtx, image.Rectangle{Max: sz}, d.p.Bg)
			return fixed(gtx, sz, d.layoutPane)
		}),
	)
}

// LayoutList draws only the list pane, filling the constraints. It paints
// no background so the shell can host it on its themed sidebar.
func (d *DMs) LayoutList(gtx C) D {
	d.frame()
	d.dmsColors()
	d.update(gtx)
	// the column is the sidebar's theme scope: its labels take the
	// chrome's light-text calibration, as the sidebar's do (App.Layout,
	// bbm.go; theme.LabelInk)
	if d.th != nil {
		prev := d.th.Chrome
		d.th.Chrome = true
		defer func() { d.th.Chrome = prev }()
	}
	size := gtx.Constraints.Max
	gtx.Constraints = layout.Exact(size)

	col(gtx,
		vgap(9),
		layout.Rigid(d.layoutHeader),
		vgap(8),
		layout.Rigid(func(gtx C) D {
			return layout.Inset{Left: dmsInsetX, Right: dmsInsetX}.Layout(gtx, d.layoutFind)
		}),
		vgap(4),
		layout.Flexed(1, func(gtx C) D {
			return slackc.Component(gtx, "DmsList", d, (*DMs).listProps, (*DMs).layoutRows)
		}),
	)
	return D{Size: size}
}

// LayoutPane draws only the selected conversation (the simplified
// layout shows the list and it one at a time).
func (d *DMs) LayoutPane(gtx C) D {
	d.frame()
	d.dmsColors()
	size := gtx.Constraints.Max
	gtx.Constraints = layout.Exact(size)
	fill(gtx, image.Rectangle{Max: size}, d.p.Bg)
	return d.layoutPane(gtx)
}

func (d *DMs) layoutPane(gtx C) D {
	if d.sel != "" {
		if p, ok := d.h.(Panes); ok {
			if w := p.ChannelPane(d.sel); w != nil {
				return w(gtx)
			}
		}
	}
	return d.emptyState(gtx, "dms", "Your direct messages",
		"Pick a conversation from the list, or use Find a DM to start one.", nil, "")
}

// rowTints are a row's fill and :hover fill: theme-surf-inv-ter when
// --selected, and on :hover except on the dark page, where
// .p-dms_list--dark makes an unselected row's hover transparent. On the
// peek card the hover is the card's own, in both modes (dmsCardColors).
func (d *DMs) rowTints(sel bool) (bg, hover color.NRGBA) {
	if sel {
		return d.c.tint, d.c.tint
	}
	if d.th != nil && d.th.Dark && !d.peeking {
		return color.NRGBA{}, color.NRGBA{}
	}
	return color.NRGBA{}, d.c.tint
}

// activityInbox is 5Ns/ Lh (isActivityInboxEnabled): activity_inbox on.
func (d *DMs) activityInbox() bool {
	if d.h == nil {
		return false
	}
	c := d.h.Core()
	return c != nil && c.ActivityInbox()
}

// ringColor is the opaque color under a row, for the presence ring and
// the group-avatar cutout.
func (d *DMs) ringColor(tinted bool) color.NRGBA {
	if tinted {
		return d.c.tint
	}
	return d.c.chrome
}

// ---- header and filter ----

func (d *DMs) layoutHeader(gtx C) D {
	gtx.Constraints.Min.Y = gtx.Dp(32)
	gtx.Constraints.Max.Y = gtx.Dp(32)
	return layout.Inset{Left: dmsInsetX, Right: dmsInsetX}.Layout(gtx, func(gtx C) D {
		return layout.W.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min.Y = 0
			return row(gtx, layout.Middle,
				layout.Flexed(1, func(gtx C) D {
					return layout.Inset{Left: 8, Right: 8, Top: 4, Bottom: 4}.Layout(gtx, func(gtx C) D {
						return row(gtx, layout.Middle,
							layout.Rigid(func(gtx C) D { return d.label(gtx, 18, wBlack, d.c.white, nsRecent.T("Direct messages")) }),
							hgap(4),
							layout.Rigid(func(gtx C) D { return d.icon(gtx, "caret-down", 16, d.c.white) }),
						)
					})
				}),
				layout.Rigid(d.layoutUnreads),
				hgap(6),
				layout.Rigid(func(gtx C) D {
					return d.compose.Layout(gtx, func(gtx C) D {
						pointerCursor(gtx)
						s := gtx.Dp(28)
						if d.compose.Hovered() {
							rrect(gtx, image.Rect(0, 0, s, s), gtx.Dp(8), d.c.tint)
						}
						g := gtx
						g.Constraints = layout.Exact(image.Pt(s, s))
						layout.Center.Layout(g, func(gtx C) D { return d.icon(gtx, "compose", 20, d.c.soft) })
						return D{Size: image.Pt(s, s)}
					})
				}),
			)
		})
	})
}

// layoutUnreads is the themed "Unreads" switch: 12px bold label, 8px gap,
// a 28x18 outlined track with a 12px handle inset 3px.
func (d *DMs) layoutUnreads(gtx C) D {
	return d.unreads.Layout(gtx, func(gtx C) D {
		pointerCursor(gtx)
		return row(gtx, layout.Middle,
			layout.Rigid(func(gtx C) D { return d.label(gtx, 12, wBold, d.c.soft, nsMentions.T("Unreads")) }), // DMsUnreadsToggleButton
			hgap(8),
			layout.Rigid(func(gtx C) D {
				w, h := gtx.Dp(28), gtx.Dp(18)
				r := image.Rect(0, 0, w, h)
				k, in := gtx.Dp(12), gtx.Dp(3)
				knob := d.c.soft
				if d.unreads.Value {
					rrect(gtx, r, h/2, d.c.soft)
					knob = d.c.pillFg
				} else {
					border(gtx, r, h/2, max(1, gtx.Dp(1)), d.c.soft)
				}
				x := in
				if d.unreads.Value {
					x = w - in - k
				}
				theme.Circle(gtx, image.Pt(x+k/2, h/2), k, knob)
				return D{Size: image.Pt(w, h)}
			}),
		)
	})
}

// layoutFind is the themed "Find a DM…" input: h 28, radius 8, 16px icon,
// 13px text.
func (d *DMs) layoutFind(gtx C) D {
	s := d.find
	w, h := gtx.Constraints.Max.X, gtx.Dp(dmsSearchH)
	r := image.Rect(0, 0, w, h)
	rad := gtx.Dp(8)
	rrect(gtx, r, rad, d.c.inputBg)
	bc := d.c.rule
	if gtx.Focused(&s.ed) {
		bc = d.c.soft
	}
	border(gtx, r, rad, max(1, gtx.Dp(1)), bc)
	g := gtx
	g.Constraints = layout.Exact(image.Pt(w, h))
	layout.Inset{Left: 8, Right: 8}.Layout(g, func(gtx C) D {
		return row(gtx, layout.Middle,
			layout.Rigid(func(gtx C) D { return d.icon(gtx, "filter", 16, d.c.soft) }),
			hgap(8),
			layout.Flexed(1, func(gtx C) D {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return layout.Stack{Alignment: layout.W}.Layout(gtx,
					layout.Stacked(func(gtx C) D {
						if s.ed.Len() > 0 {
							return D{}
						}
						return d.label(gtx, 13, wReg, d.c.soft, s.placeholder())
					}),
					layout.Stacked(func(gtx C) D {
						// Stack resets Min; an empty editor would be only
						// as wide as its caret and miss clicks.
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						return d.th.Editor(gtx, &s.ed, 13, d.c.white, d.c.caret)
					}),
				)
			}),
		)
	})
	return D{Size: image.Pt(w, h)}
}

// ---- state ----

func (d *DMs) update(gtx C) {
	if !d.first.started() {
		d.reload()
		d.w.watch(d.h, d.match)
	}
	if d.w.due(gtx, 2*time.Second) {
		d.reload()
	}
	d.apply()
	d.drainEvents()

	q, changed, submitted := d.find.update(gtx)
	if changed {
		d.dirty = true
		d.deb.set(q, gtx.Now)
	}
	if dq, ok := d.deb.due(gtx, 250*time.Millisecond); ok && dq != "" {
		d.searchPeople(dq)
	}
	d.unreads.Update(gtx)
	if d.showAll.Clicked(gtx) {
		// "Show all DMs": the ALL filter (setDmsFilter), then the list
		// takes focus (transitionFocusTo DmsList)
		d.unreads.Value = false
		if !d.peeking { // the peek's list never takes the focus
			d.kb.focusIt, d.showAllFocus = true, true
		}
	}
	if d.unreads.Value != d.lastUnr {
		d.lastUnr, d.dirty = d.unreads.Value, true
		d.list.Position = layout.Position{}
		// the filtered and the full list are different DmsLists, so the
		// empty state is picked again (its useMemo runs on mount)
		d.emptyPick = dmsEmptyPick()
	}
	if q != d.lastQ {
		d.lastQ, d.dirty = q, true
		d.list.Position = layout.Position{}
	}
	if d.dirty {
		d.rebuild()
	}

	if d.compose.Clicked(gtx) {
		gtx.Execute(key.FocusCmd{Tag: &d.find.ed})
	}
	for id, r := range d.rows {
		// the hover actions and the context menu (dms_menu.go)
		i, ok := d.index[id]
		if r.markRead.Clicked(gtx) && ok {
			d.dmMarkRead(&d.items[i])
		}
		if r.todo.Clicked(gtx) && ok {
			d.dmToggleTodo(&d.items[i])
		}
		if r.more.Clicked(gtx) && ok {
			d.dmMenuOpen(&d.items[i], &r.more)
		}
		for {
			ev, got := gtx.Event(pointer.Filter{Target: &r.ctx, Kinds: pointer.Press})
			if !got {
				break
			}
			if e, isPtr := ev.(pointer.Event); isPtr && ctxclick.Press(e) && ok {
				d.dmMenuOpen(&d.items[i], nil)
			}
		}
		if r.click.Clicked(gtx) {
			if d.peeking { // DmsList's onItemClick: maybeClosePeek, then the DM in the DMs tab
				d.openFromPeek(id)
				continue
			}
			d.choose(id) // the press focused the list (vkList)
		}
	}
	for id, c := range d.pclicks {
		if c.Clicked(gtx) {
			d.openDM(id)
		}
	}
	if d.retry.Clicked(gtx) {
		d.reload()
	}
	if submitted {
		for _, e := range d.visible() {
			if e.dm >= 0 {
				d.choose(d.items[e.dm].Channel)
				break
			}
			if e.user.ID != "" {
				d.openDM(e.user.ID)
				break
			}
		}
	}
	if !d.peeking { // the hover peek never takes the keyboard
		d.keys(gtx)
	}

	// With Panes, Slack opens the newest DM on the right. Showing a
	// conversation marks it read, so only do that when the newest DM has
	// nothing unread; otherwise wait for the user to pick one.
	if d.sel == "" && !d.autoSel && len(d.items) > 0 && !d.peeking { // isPeekView: no preselect
		if _, ok := d.h.(Panes); ok {
			d.autoSel = true
			if !dmsUnread(&d.items[0]) {
				d.sel = d.items[0].Channel
			}
		}
	}
}

func (d *DMs) reload() {
	d.seq++
	seq := d.seq
	c := d.h.Core()
	d.first.load(d.h, true, func(ctx context.Context) (dmsResult, error) {
		p, err := c.DMs(ctx, "")
		return dmsResult{page: p, seq: seq}, err
	})
}

func (d *DMs) loadMore() {
	if d.next == "" || d.next == d.moreTried || d.more.busy() || d.first.busy() {
		return
	}
	d.seq++
	seq, cur := d.seq, d.next
	d.moreTried = cur
	c := d.h.Core()
	d.more.load(d.h, true, func(ctx context.Context) (dmsResult, error) {
		p, err := c.DMs(ctx, cur)
		return dmsResult{page: p, seq: seq, cursor: cur}, err
	})
}

func (d *DMs) searchPeople(q string) {
	d.seq++
	seq := d.seq
	c := d.h.Core()
	d.people.load(d.h, true, func(ctx context.Context) (dmsPeople, error) {
		us, err := c.SearchUsers(ctx, q, 20)
		return dmsPeople{q: q, users: us, seq: seq}, err
	})
}

// openDM opens (or resumes) a DM with a directory person, then selects it.
// Runs only from a user click.
func (d *DMs) openDM(userID string) {
	if d.open.busy() {
		return
	}
	d.seq++
	seq := d.seq
	c := d.h.Core()
	d.open.load(d.h, false, func(ctx context.Context) (dmsOpened, error) {
		cv, err := c.OpenDM(ctx, userID)
		return dmsOpened{conv: cv, seq: seq}, err
	})
}

// addTodo is the row's "Add to-do" action: the DM's latest message becomes a
// to-do (core.AddTodo). Runs only from a user click.
func (d *DMs) addTodo(ch string) {
	i, ok := d.index[ch]
	if !ok || d.items[i].Latest == nil || d.save.busy() {
		return
	}
	ts := d.items[i].Latest.TS
	d.seq++
	seq := d.seq
	c := d.h.Core()
	d.save.load(d.h, false, func(ctx context.Context) (dmsSaved, error) {
		err := c.AddTodo(ctx, ch, ts, 0)
		return dmsSaved{err: err, seq: seq}, err
	})
}

func (d *DMs) choose(id string) {
	if id == "" {
		return
	}
	d.sel = id
	if d.unreads.Value {
		d.dirty = true
	}
	if _, ok := d.h.(Panes); !ok {
		d.h.Navigate("c/" + id)
	}
	if c, ok := d.h.(PaneChooser); ok {
		c.PaneChosen()
	}
	d.h.Invalidate()
}

// apply takes finished loads into the list.
func (d *DMs) apply() {
	if v, ok, _ := d.first.get(); ok && v.seq != 0 && v.seq != d.firstApplied {
		d.firstApplied = v.seq
		d.mergeFirst(v.page)
	}
	if v, ok, _ := d.more.get(); ok && v.seq != 0 && v.seq != d.moreApplied {
		d.moreApplied = v.seq
		if v.cursor == d.next {
			d.appendPage(v.page)
		}
	}
	if v, ok, _ := d.people.get(); ok && v.seq != 0 && v.seq != d.peopleApplied {
		d.peopleApplied, d.dirty = v.seq, true
	}
	if v, ok, _ := d.save.get(); ok && v.seq != 0 && v.seq != d.saveApplied {
		d.saveApplied = v.seq
		if v.err != nil {
			d.h.Toast(popups.TodoToast(core.TodoAdded, v.err)) // LaterTodoErrorToast
		} else {
			d.h.Toast(nsLater.T("To-do added")) // LaterTodoToast
		}
	}
	if v, ok, err := d.open.get(); ok && v.seq != 0 && v.seq != d.openApplied {
		d.openApplied = v.seq
		if err != nil {
			log.Printf("views: conversations.open: %v", err) // openConversation logs "failed to open conversation" and rethrows: nothing on screen
		} else if v.conv.ID != "" {
			if _, have := d.index[v.conv.ID]; !have {
				dm := core.DM{Channel: v.conv.ID, Conv: v.conv, Count: d.h.Core().Count(v.conv.ID)}
				d.items = append([]core.DM{dm}, d.items...)
				d.changed()
			}
			d.find.ed.SetText("")
			d.choose(v.conv.ID)
			d.reload()
		}
	}
}

func (d *DMs) mergeFirst(p core.DMPage) {
	seen := make(map[string]bool, len(p.DMs)+len(d.items))
	out := make([]core.DM, 0, len(p.DMs)+len(d.items))
	for _, dm := range p.DMs {
		if !seen[dm.Channel] {
			seen[dm.Channel] = true
			out = append(out, dm)
		}
	}
	if d.pages > 1 {
		// Keep the older pages already scrolled in.
		for _, dm := range d.items {
			if !seen[dm.Channel] {
				seen[dm.Channel] = true
				out = append(out, dm)
			}
		}
		dmsSort(out)
	} else {
		d.next, d.pages, d.moreTried = p.Next, 1, ""
	}
	// A DM opened from Find a DM may not be in the server's recent list
	// yet (an empty self-DM never is); keep the selected one listed.
	if d.sel != "" && !seen[d.sel] {
		if i, ok := d.index[d.sel]; ok {
			out = append(out, d.items[i])
			dmsSort(out)
		}
	}
	d.items = out
	d.changed()
}

func (d *DMs) appendPage(p core.DMPage) {
	for _, dm := range p.DMs {
		if _, ok := d.index[dm.Channel]; ok {
			continue
		}
		d.index[dm.Channel] = len(d.items)
		d.items = append(d.items, dm)
	}
	d.next = p.Next
	d.pages++
	d.changed()
}

// changed reindexes after items changed.
func (d *DMs) changed() {
	clear(d.index)
	for i := range d.items {
		d.index[d.items[i].Channel] = i
	}
	d.evMu.Lock()
	clear(d.known)
	for id := range d.index {
		d.known[id] = true
	}
	if d.users == nil {
		d.users = map[string]bool{}
	}
	clear(d.users)
	for i := range d.items {
		it := &d.items[i]
		if it.Conv.User != "" {
			d.users[it.Conv.User] = true
		}
		for _, u := range it.Conv.Members {
			d.users[u] = true
		}
		if it.Latest != nil && it.Latest.User != "" {
			d.users[it.Latest.User] = true
		}
	}
	d.evMu.Unlock()
	d.dirty = true
}

func dmsLatestTS(dm *core.DM) string {
	if dm.Latest != nil {
		return dm.Latest.TS
	}
	return dm.Count.Latest
}

func dmsSort(s []core.DM) {
	sort.SliceStable(s, func(i, j int) bool {
		return tsTime(dmsLatestTS(&s[i])).After(tsTime(dmsLatestTS(&s[j])))
	})
}

func dmsUnread(dm *core.DM) bool { return dm.Count.Unread || dm.Count.Mentions > 0 }

// dmsIsDMID guesses from the id alone (D… are IMs; G… may be MPIMs).
func dmsIsDMID(id string) bool { return strings.HasPrefix(id, "D") || strings.HasPrefix(id, "G") }

// ---- realtime ----

// match runs on the event goroutine.
func (d *DMs) match(ev core.Event) bool {
	switch ev.Type {
	case "message", "update", "delete":
		if !isDMKind(ev.ConvKind) && !dmsIsDMID(ev.Channel) {
			return false
		}
		d.evMu.Lock()
		known := d.known[ev.Channel]
		if known {
			d.evq = append(d.evq, ev)
		}
		d.evMu.Unlock()
		if !known {
			// A DM that isn't listed yet: fetch the first page again.
			return ev.Type == "message" && !ev.Reply
		}
		d.h.Invalidate()
		return ev.Type == "delete" // the preview needs the previous message
	case "marked", "counts":
		d.evMu.Lock()
		d.evq = append(d.evq, ev)
		d.evMu.Unlock()
		d.h.Invalidate()
	case "presence", "user":
		// presence and names are read live from core: redraw for the
		// people the list shows only (a busy workspace's socket brings
		// everyone's, many a second)
		d.evMu.Lock()
		shown := d.users[ev.UserID]
		if ev.User != nil {
			shown = shown || d.users[ev.User.ID]
		}
		for _, u := range ev.Users {
			shown = shown || d.users[u]
		}
		d.evMu.Unlock()
		if shown {
			d.h.Invalidate()
		}
	case "resync":
		return true
	case "conv":
		return ev.Conv != nil && isDMKind(ev.Conv.Kind)
	}
	return false
}

// drainEvents applies simple in-place updates on the UI goroutine.
func (d *DMs) drainEvents() {
	d.evMu.Lock()
	evs := d.evq
	d.evq = nil
	d.evMu.Unlock()
	for _, ev := range evs {
		switch ev.Type {
		case "message":
			i, ok := d.index[ev.Channel]
			if !ok || ev.Msg == nil || (ev.Reply && ev.Msg.Subtype != "thread_broadcast") {
				continue
			}
			m := *ev.Msg
			d.items[i].Latest = &m
			if m.User != "" {
				d.evMu.Lock()
				if d.users != nil {
					d.users[m.User] = true // the preview names its sender
				}
				d.evMu.Unlock()
			}
			if ev.Count != nil {
				d.items[i].Count = *ev.Count
			}
			if i > 0 {
				dm := d.items[i]
				copy(d.items[1:i+1], d.items[:i])
				d.items[0] = dm
				for j := 0; j <= i; j++ {
					d.index[d.items[j].Channel] = j
				}
			}
			d.dirty = true
		case "update":
			i, ok := d.index[ev.Channel]
			if ok && ev.Msg != nil && d.items[i].Latest != nil && d.items[i].Latest.TS == ev.TS {
				m := *ev.Msg
				d.items[i].Latest = &m
				d.dirty = true
			}
		case "marked":
			if i, ok := d.index[ev.Channel]; ok && ev.Count != nil {
				d.items[i].Count = *ev.Count
				d.dirty = true
			}
		case "counts":
			counts := d.h.Core().Counts()
			for i := range d.items {
				if c, ok := counts[d.items[i].Channel]; ok {
					d.items[i].Count = c
				}
			}
			d.dirty = true
		}
	}
}

// ---- keyboard ----

// keys is DmsList's virtual list (FSLM, useGlobalKeyboardShortcuts):
// only DM rows are focusable (isFocusableItem: type "channel"), the
// selected DM is the initial active item (setInitialActiveItem), and
// Enter on the active row opens it (onItemClick). The arrows move the
// focus ring, not the selection.
func (d *DMs) keys(gtx C) {
	view := d.visible()
	items := make([]vkItem, 0, len(view))
	for i, e := range view {
		switch {
		case e.dm >= 0:
			items = append(items, vkItem{key: d.items[e.dm].Channel, elem: i, focusable: true})
		case e.user.ID != "":
			items = append(items, vkItem{key: "user:" + e.user.ID, elem: i})
		default:
			items = append(items, vkItem{key: "head:" + e.head, elem: i})
		}
	}
	d.kb.setItems(items)
	if d.sel != "" && d.kb.validInitial(d.sel) {
		d.kb.initial = d.sel
	}
	d.kb.update(gtx, d.listH, vkOpts{Click: d.choose})
	if d.showAllFocus && d.kb.focused && len(d.kb.sizes) > 0 {
		// a click focused the list (focus(): the initial row, else the
		// first in view, once the rows are measured): no keyboard ring
		if d.kb.active == "" {
			if k := d.kb.initial; d.kb.validInitial(k) && d.kb.inView(k) {
				d.kb.setActive(k, false)
			} else {
				d.kb.setActive(d.kb.firstInView(), false)
			}
		}
		d.kb.ring, d.showAllFocus = false, false
	}
}

// ---- list ----

func (d *DMs) dmName(dm *core.DM) string {
	switch {
	case dm.Conv.User != "":
		return d.userName(dm.Conv.User)
	case len(dm.Conv.Members) > 0:
		return d.groupNames(dm.Conv.Members)
	}
	return d.convTitle(dm.Channel, nil)
}

// matchText is what "Find a DM" searches: names, real names and handles.
func (d *DMs) matchText(dm *core.DM) string {
	ids := dm.Conv.Members
	if dm.Conv.User != "" {
		ids = []string{dm.Conv.User}
	}
	var sb strings.Builder
	sb.WriteString(d.dmName(dm))
	for _, id := range ids {
		if u, ok := d.user(id); ok {
			sb.WriteString(" " + u.RealName + " " + u.Handle)
		}
	}
	return strings.ToLower(sb.String())
}

func (d *DMs) rebuild() {
	d.dirty = false
	q := strings.ToLower(d.find.text())
	d.view = d.view[:0]
	have := map[string]bool{}
	for i := range d.items {
		dm := &d.items[i]
		if d.unreads.Value && !dmsUnread(dm) && dm.Channel != d.sel {
			continue
		}
		if q != "" && !strings.Contains(d.matchText(dm), q) {
			continue
		}
		d.view = append(d.view, dmsEntry{dm: i})
		if dm.Conv.User != "" {
			have[dm.Conv.User] = true
		}
	}
	if q == "" {
		return
	}
	v, ok, _ := d.people.get()
	if !ok || v.q == "" || !strings.HasPrefix(q, strings.ToLower(v.q)) {
		return
	}
	head := false
	for _, u := range v.users {
		if have[u.ID] {
			continue
		}
		t := strings.ToLower(displayName(u) + " " + u.RealName + " " + u.Handle)
		if !strings.Contains(t, q) {
			continue
		}
		if !head {
			d.view = append(d.view, dmsEntry{dm: -1, head: i18n.T("search", "People")})
			head = true
		}
		d.view = append(d.view, dmsEntry{dm: -1, user: u})
	}
}

func (d *DMs) rowState(id string) *dmsRow {
	r, ok := d.rows[id]
	if !ok {
		r = new(dmsRow)
		d.rows[id] = r
	}
	return r
}

func (d *DMs) personClick(id string) *widget.Clickable {
	c, ok := d.pclicks[id]
	if !ok {
		c = new(widget.Clickable)
		d.pclicks[id] = c
	}
	return c
}

// layoutRows is the list (DmsList's native, see slick.go): under a patch
// it draws only the DMs whose channel ids the plugin left in channelIds
// and dms.
func (d *DMs) layoutRows(gtx C, p slackc.Props) D {
	view := d.view
	d.pviewOn = p != nil
	if p != nil {
		view = d.listOverride(p)
	}
	_, loaded, err := d.first.get()
	q := d.find.text()
	switch {
	case len(d.items) == 0 && !loaded:
		return d.dmsSkeleton(gtx, 8)
	case len(d.items) == 0 && err != nil:
		return d.notice(gtx, "Couldn’t load your direct messages", friendlyErr(err), &d.retry, nsSearch.T("Try again"))
	case len(view) == 0 && q != "":
		if d.people.busy() || d.deb.q != d.deb.sent {
			return d.dmsSkeleton(gtx, 2)
		}
		return d.notice(gtx, nsSearch.T("No results"), "Nothing matches “"+q+"”.", nil, "")
	case len(view) == 0:
		return d.dmsEmpty(gtx)
	}
	n := len(view)
	extra := 0
	if d.more.busy() {
		extra = 1
	}
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	d.kb.begin()
	dims := d.scrollList(gtx, &d.list, n+extra, func(gtx C, i int) D {
		if i >= n {
			return d.dmsSkeleton(gtx, 1)
		}
		e := view[i]
		switch {
		case e.dm >= 0:
			ch := d.items[e.dm].Channel
			r := d.rowState(ch)
			r.v, r.dm = d, &d.items[e.dm]
			dd := slackc.Component(gtx, "DmsListItem", r, (*dmsRow).itemProps, (*dmsRow).layoutItem)
			if d.kb.ringOn(ch) { // .c-virtual_list__item--focus:focus:after, inset 4px
				in := gtx.Dp(4)
				d.vkRing(gtx, image.Rect(in, in, dd.Size.X-in, dd.Size.Y-in), gtx.Dp(8))
			}
			return d.kb.elem(i, dd)
		case e.head != "":
			return d.kb.elem(i, layout.Inset{Top: 16, Bottom: 4, Left: dmsPad, Right: dmsPad}.Layout(gtx, func(gtx C) D {
				return d.label(gtx, 13, wBold, d.c.soft, e.head)
			}))
		default:
			return d.kb.elem(i, d.personRow(gtx, e.user))
		}
	})
	d.listH = dims.Size.Y
	d.kb.area(gtx, image.Rectangle{Max: dims.Size})
	d.kb.after()
	if p := d.list.Position; p.First+p.Count >= n-3 {
		d.loadMore()
	}
	return dims
}

// dmRow: padding 16, 36px avatar + 8px gap, name 15/22 bold with the time
// right-aligned (13px), up to two preview lines, 1px bottom rule.
func (d *DMs) dmRow(gtx C, dm *core.DM) D {
	r := d.rowState(dm.Channel)
	sel := dm.Channel == d.sel && !d.peeking // isActive: eg === s.id && !isPeekView
	unread := dmsUnread(dm) && !sel
	bg, hoverBg := d.rowTints(sel)
	ring := d.ringColor(sel || r.hovered && hoverBg.A > 0)
	muted := dm.Conv.Muted || dm.Count.Muted

	name := d.dmName(dm)
	self := d.selfID()
	isSelf := dm.Conv.User != "" && dm.Conv.User == self
	var statusURL string
	if dm.Conv.User != "" {
		if u, ok := d.user(dm.Conv.User); ok {
			statusURL = u.StatusEmojiURL
		}
	}
	when, txt := "", ""
	if dm.Latest != nil {
		when = listTime(tsTime(dm.Latest.TS))
		txt = d.preview(dm.Latest)
		if dm.Latest.User != "" && dm.Latest.User == self {
			txt = nsRecent.T("You: ") + txt // ActivityMessage
		}
	}
	// ActivityMessage: with activity_inbox on (client-boot 5Ns/ Lh) the
	// preview span has no state class and takes the item's colour (the
	// page's theme-content-inv-pry, the card's content-sec); without it
	// --muted beats --read and --unread (both need !isMuted)
	prevC := d.c.preview
	switch {
	case d.activityInbox():
		prevC = d.c.item
	case muted: // __message--muted: theme-content-inv-sec on the page
		prevC = d.c.soft
	case unread:
		prevC = d.c.white
	}
	timeC := d.c.time
	if muted { // .p-dms_channel__timestamp--muted: theme-content-inv-ter
		timeC = d.c.ter
	}

	// WbG1 Actions with isDmTab: Mark as read while unread, the to-do
	// button, More actions (dms_menu.go)
	var bar W
	if dm.Latest != nil {
		bar = func(gtx C) D {
			var btns []layout.FlexChild
			if dmsUnread(dm) {
				btns = append(btns, layout.Rigid(func(gtx C) D { return d.iconButton(gtx, &r.markRead, "mark-as-read", 32, 18, d.p.Sec) }))
			}
			if icon, _, ok := d.dmTodo(dm); ok {
				btns = append(btns, layout.Rigid(func(gtx C) D { return d.iconButton(gtx, &r.todo, icon, 32, 18, d.p.Sec) }))
			}
			btns = append(btns, layout.Rigid(func(gtx C) D {
				r.moreSz = gtx.Dp(32)
				return d.iconButton(gtx, &r.more, "ellipsis-vertical-filled", 32, 18, d.p.Sec)
			}))
			return d.dlActionBar(gtx, btns...)
		}
	}

	var mods uint64
	if sel {
		mods = 1
	}
	st := dmRowClass.Enter(gtx, hoverState(r.hovered), mods)
	defer st.Leave()
	if st.Hidden() {
		return D{}
	}
	r.content = func(gtx C) D {
		return layout.UniformInset(dmsPad).Layout(gtx, func(gtx C) D {
			align := layout.Start
			if txt == "" {
				align = layout.Middle
			}
			return row(gtx, align,
				layout.Rigid(func(gtx C) D { return d.dmAvatar(gtx, dm, ring) }),
				hgap(dmsAvGap),
				layout.Flexed(1, func(gtx C) D {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					return col(gtx,
						layout.Rigid(func(gtx C) D {
							return d.nameLine(gtx, name, isSelf, unread, muted, statusURL, when, timeC)
						}),
						layout.Rigid(func(gtx C) D {
							if txt == "" {
								return D{}
							}
							return row(gtx, layout.Start,
								layout.Flexed(1, func(gtx C) D {
									ms := dmMsgClass.Enter(gtx, 0, 0)
									defer ms.Leave()
									if ms.Hidden() {
										return D{}
									}
									lines := 2 // ActivityMessage's, on the card too
									if !ms.Active() {
										return d.para(gtx, 15, dmsLine, wReg, prevC, lines, txt)
									}
									return ms.Wrap(gtx, func(gtx C) D { return d.para(gtx, 15, dmsLine, wReg, ms.Color(prevC), lines, txt) })
								}),
								layout.Rigid(func(gtx C) D {
									if !unread || dm.Count.Mentions <= 0 {
										return D{}
									}
									return layout.Inset{Left: 8, Top: 1}.Layout(gtx, func(gtx C) D {
										return d.dmsPill(gtx, dm.Count.Mentions)
									})
								}),
							)
						}),
					)
				}),
			)
		})
	}
	rd := d.dlHoverRow(gtx, &r.dlRowState, dlRowOpts{Bg: bg, HoverBg: hoverBg, Rule: d.c.rule, Bar: bar, BarTop: 4, BarRight: 12, Content: func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return slackc.Component(gtx, "DmsChannel", r, (*dmsRow).channelProps, (*dmsRow).layoutChannel)
	}})
	// renderContextMenuForItem: a right-click anywhere on the row
	cs := clip.Rect{Max: rd.Size}.Push(gtx.Ops)
	pass := pointer.PassOp{}.Push(gtx.Ops)
	event.Op(gtx.Ops, &r.ctx)
	pass.Pop()
	cs.Pop()
	return rd
}

// nameLine is line 1 of a row: bold name (truncated), optional " (you)"
// and 16px status emoji, then the timestamp at the right. DmsChannel's
// classes: an unread conversation's name is .p-dms_channel__name--unread
// (900) and its timestamp --unread (700, while not muted); a muted one's
// name, " (you)" with it, is --muted, later in the sheet:
// --dt_color-content-ter (not a theme token: the root's grey even in the
// inverted sidebar) at 700.
func (d *DMs) nameLine(gtx C, name string, isSelf, unread, muted bool, statusURL, when string, timeC color.NRGBA) D {
	nameC, nameW, timeW := d.c.white, wBold, wReg
	if muted && d.p != nil {
		nameC = d.p.Muted
	}
	if unread && !muted {
		nameW, timeW = wBlack, wBold
	}
	gtx.Constraints.Min.Y = 0
	youW := 0
	you := " " + nsRecent.T("(you)") // DmsChannel
	if isSelf {
		youW = d.th.Measure(gtx, dmsNameSize, wReg, you)
	}
	emW := 0
	if statusURL != "" {
		emW = gtx.Dp(24)
	}
	return row(gtx, layout.Middle,
		layout.Flexed(1, func(gtx C) D {
			gtx.Constraints.Min.X = 0
			nameMax := max(0, gtx.Constraints.Max.X-youW-emW)
			full := gtx.Constraints.Max.X
			dims := row(gtx, layout.Middle,
				layout.Rigid(func(gtx C) D {
					gtx.Constraints.Max.X = nameMax
					ns := dmNameClass.Enter(gtx, 0, 0)
					defer ns.Leave()
					if ns.Hidden() {
						return D{}
					}
					if !ns.Active() {
						return d.para(gtx, dmsNameSize, dmsLine, nameW, nameC, 1, name)
					}
					return ns.Wrap(gtx, func(gtx C) D { return d.para(gtx, dmsNameSize, dmsLine, nameW, ns.Color(nameC), 1, name) })
				}),
				layout.Rigid(func(gtx C) D {
					if !isSelf {
						return D{}
					}
					return d.para(gtx, dmsNameSize, dmsLine, wReg, nameC, 1, you)
				}),
				layout.Rigid(func(gtx C) D {
					if statusURL == "" {
						return D{}
					}
					return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return d.emojiImg(gtx, statusURL, 16) })
				}),
			)
			// Fill the flexed space so the time lands at the right edge.
			dims.Size.X = full
			return dims
		}),
		layout.Rigid(func(gtx C) D {
			if when == "" {
				return D{}
			}
			return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return d.label(gtx, dmsTimeSize, timeW, timeC, when) })
		}),
	)
}

// dmAvatar draws the 36px avatar with the presence badge (a 20x20 badge
// centered 32px in, ringed in the sidebar color), or the stacked group
// avatar for group DMs.
func (d *DMs) dmAvatar(gtx C, dm *core.DM, ring color.NRGBA) D {
	if dm.Conv.User != "" || dm.Conv.Kind == "im" {
		u, _ := d.user(dm.Conv.User)
		dims := d.avatar(gtx, u.Avatar, dmsAvatar)
		d.presenceBadge(gtx, image.Pt(gtx.Dp(32), gtx.Dp(32)), u.Presence, ring)
		return dims
	}
	self := d.selfID()
	urls := make([]string, 0, 2)
	for _, id := range dm.Conv.Members {
		if id == self {
			continue
		}
		u, _ := d.user(id)
		urls = append(urls, u.Avatar)
		if len(urls) == 2 {
			break
		}
	}
	for len(urls) < 2 {
		urls = append(urls, "")
	}
	gs := dmStackClass.Enter(gtx, 0, 0)
	defer gs.Leave()
	// Two 24px avatars: the back one top-left, the front one bottom-right
	// with a ring cut out in the sidebar color.
	s := gtx.Dp(dmsAvatar)
	sub := unit.Dp(24)
	sp := gtx.Dp(sub)
	d.avatar(gtx, urls[0], sub)
	off := s - sp
	st := opOffset(gtx, image.Pt(off, off))
	rw := gtx.Dp(2)
	rrect(gtx, image.Rect(-rw, -rw, sp+rw, sp+rw), avatarRadius(gtx, sub)+rw, ring)
	d.avatar(gtx, urls[1], sub)
	st.Pop()
	return D{Size: image.Pt(s, s)}
}

func (d *DMs) presenceBadge(gtx C, c image.Point, presence string, ring color.NRGBA) {
	if presence == "" {
		return
	}
	theme.Circle(gtx, c, gtx.Dp(14), ring)
	dot := gtx.Dp(9)
	if presence == "active" {
		theme.Circle(gtx, c, dot, d.c.green)
		return
	}
	theme.Circle(gtx, c, dot, d.c.soft)
	theme.Circle(gtx, c, dot-2*gtx.Dp(1.5), ring)
}

// dmsPill is the unread count pill in the themed list.
func (d *DMs) dmsPill(gtx C, n int) D {
	s := humanCount(n)
	if n > 99 {
		s = "99+"
	}
	tw := d.th.Measure(gtx, 12, wBold, s)
	h := gtx.Dp(20)
	w := max(gtx.Dp(22), tw+gtx.Dp(16))
	rrect(gtx, image.Rect(0, 0, w, h), h/2, d.c.pillBg)
	g := gtx
	g.Constraints = layout.Exact(image.Pt(w, h))
	layout.Center.Layout(g, func(gtx C) D { return d.label(gtx, 12, wBold, d.c.pillFg, s) })
	return D{Size: image.Pt(w, h)}
}

func (d *DMs) personRow(gtx C, u core.User) D {
	u = d.viewUser(u)
	c := d.personClick(u.ID)
	sub := u.RealName
	if sub == "" || sub == displayName(u) {
		sub = u.Title
	}
	return c.Layout(gtx, func(gtx C) D {
		pointerCursor(gtx)
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		_, hov := d.rowTints(false)
		hovered := c.Hovered() && hov.A > 0 // .p-dms_list--dark: no :hover tile, so no tinted ring
		ring := d.ringColor(hovered)
		m := op.Record(gtx.Ops)
		dims := layout.UniformInset(dmsPad).Layout(gtx, func(gtx C) D {
			return row(gtx, layout.Middle,
				layout.Rigid(func(gtx C) D {
					ad := d.avatar(gtx, u.Avatar, dmsAvatar)
					d.presenceBadge(gtx, image.Pt(gtx.Dp(32), gtx.Dp(32)), u.Presence, ring)
					return ad
				}),
				hgap(dmsAvGap),
				layout.Flexed(1, func(gtx C) D {
					return col(gtx,
						layout.Rigid(func(gtx C) D {
							return d.para(gtx, dmsNameSize, dmsLine, wBold, d.c.white, 1, displayName(u))
						}),
						layout.Rigid(func(gtx C) D {
							if sub == "" {
								return D{}
							}
							return d.label(gtx, 13, wReg, d.c.time, sub)
						}),
					)
				}),
			)
		})
		call := m.Stop()
		if hovered {
			fill(gtx, image.Rectangle{Max: dims.Size}, hov)
		}
		call.Add(gtx.Ops)
		hl := max(1, gtx.Dp(1))
		fill(gtx, image.Rect(0, dims.Size.Y, dims.Size.X, dims.Size.Y+hl), d.c.rule)
		return D{Size: image.Pt(dims.Size.X, dims.Size.Y+hl)}
	})
}

// notice is the list pane's own empty/error state (white text on the
// themed column).
// dmsEmptyPick is DmsList's useMemo: a random index into
// getUnreadsEmptyPageData's five states.
func dmsEmptyPick() int { return rand.IntN(len(actUnreadsEmpty)) }

// dmsEmpty is DmsList with no channelIds (boot-render eLDn, build
// d3de3a487b1c): EmptyState (gkKy) isExtended with one of
// getUnreadsEmptyPageData's states (boot-shared MmpO FS, the mentions
// namespace: "🙌 You’re all caught up / Nice work!", "🌞 Nothing new /
// Carry on.", "🎉 Ta-da! / You’re up to date.", "🐴 You’ve read all the
// unreads / Here’s a pony.", "🦦 No unread activity / Isn’t that nice?";
// raised_hands in your skin tone) and "Show all DMs" (recent_page), which
// turns Unreads off and focuses the list. Slack draws it whenever the list
// has no DMs, so with Unreads off too.
//
// CSS (client-boot-styles): .c-empty_state--extended is a centred column
// (max-width 420, height 100%); .p-activity_ia4_page__empty_unreads_container
// pads it 0 24px 100px; the emoji (.p-activity_ia4_page__unreads_emoji) is
// a 32px block with 8px under it, the title 16/22 bold with 4px, the
// description 15/22 with 12px, the link 15/22. The text inherits the
// column's content-inv-pry; the link is content-inv-hgl-1 under the light
// theme's inverted sidebar (.sk-client-theme--light-inverted-sidebar
// .c-empty_state_secondary_action_link), the link colour in dark.
func (d *DMs) dmsEmpty(gtx C) D {
	e := actUnreadsEmpty[d.emptyPick%len(actUnreadsEmpty)].local()
	if e.emoji == "raised_hands" {
		e.emoji = d.skinTone(e.emoji) // getSkinToneModifiedName (QMob)
	}
	link := rgb(0x1d9bd1) // content-inv-hgl-1
	if d.th.Dark {
		link = d.p.Link
	}
	size := gtx.Constraints.Max
	gtx.Constraints.Min = image.Point{}
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints.Max.X = min(size.X, gtx.Dp(420)) - 2*gtx.Dp(24)
	g.Constraints.Max.Y = max(0, size.Y-gtx.Dp(100))
	inner := layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(g,
		layout.Rigid(func(gtx C) D {
			return layout.Inset{Bottom: 8}.Layout(gtx, func(gtx C) D {
				if u, _, ok := d.h.Core().Emoji(e.emoji); ok && u != "" {
					return d.emojiImg(gtx, u, 32)
				}
				return D{Size: image.Pt(gtx.Dp(32), gtx.Dp(32))}
			})
		}),
		layout.Rigid(func(gtx C) D {
			return layout.Inset{Bottom: 4}.Layout(gtx, func(gtx C) D {
				return popups.TextBox(gtx, d.th, theme.TextStyle{Size: 16, LineHeight: 22, Weight: wBold, Color: d.c.white, Align: text.Middle}, e.title)
			})
		}),
		layout.Rigid(func(gtx C) D {
			return layout.Inset{Bottom: 12}.Layout(gtx, func(gtx C) D {
				return popups.TextBox(gtx, d.th, theme.TextStyle{Size: 15, LineHeight: 22, Color: d.c.white, Align: text.Middle}, e.body)
			})
		}),
		layout.Rigid(func(gtx C) D {
			return d.showAll.Layout(gtx, func(gtx C) D {
				pointerCursor(gtx)
				ld := popups.TextBox(gtx, d.th, theme.TextStyle{Size: 15, LineHeight: 22, Color: link, MaxLines: 1}, nsRecent.T("Show all DMs"))
				if d.showAll.Hovered() {
					fill(gtx, image.Rect(0, ld.Size.Y-gtx.Dp(3), ld.Size.X, ld.Size.Y-gtx.Dp(2)), link)
				}
				return ld
			})
		}),
	)
	call := m.Stop()
	// justify-content: center in the height above the 100px padding
	x := (size.X - inner.Size.X) / 2
	y := max(0, (size.Y-gtx.Dp(100)-inner.Size.Y)/2)
	defer op.Offset(image.Pt(x, y)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return D{Size: size}
}

// skinTone is getSkinToneModifiedName: name in your preferred_skin_tone
// (2–6) when it takes one.
func (d *DMs) skinTone(name string) string {
	c := d.h.Core()
	if c == nil {
		return name
	}
	t := c.PrefString("preferred_skin_tone")
	if t == "" {
		if n := c.PrefInt("preferred_skin_tone", 0); n > 0 {
			t = strconv.Itoa(n)
		}
	}
	if n, err := strconv.Atoi(t); err == nil && n >= 2 && n <= 6 {
		return name + "::skin-tone-" + t
	}
	return name
}

func (d *DMs) notice(gtx C, title, body string, btn *widget.Clickable, btnLabel string) D {
	return layout.Inset{Top: 32, Left: 24, Right: 24}.Layout(gtx, func(gtx C) D {
		return layout.N.Layout(gtx, func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return d.centered(gtx, 15, wBold, d.c.white, title) }),
				vgap(4),
				layout.Rigid(func(gtx C) D {
					return popups.TextBox(gtx, d.th, theme.TextStyle{Size: 13, LineHeight: 18, Color: d.c.soft, Align: text.Middle}, body)
				}),
				layout.Rigid(func(gtx C) D {
					if btn == nil {
						return D{}
					}
					return layout.Inset{Top: 12}.Layout(gtx, func(gtx C) D {
						return btn.Layout(gtx, func(gtx C) D {
							pointerCursor(gtx)
							ld := d.label(gtx, 13, wBold, d.c.white, btnLabel)
							if btn.Hovered() {
								fill(gtx, image.Rect(0, ld.Size.Y-gtx.Dp(1), ld.Size.X, ld.Size.Y), d.c.white)
							}
							return ld
						})
					})
				}),
			)
		})
	})
}

func (d *DMs) dmsSkeleton(gtx C, rows int) D {
	ch := make([]layout.FlexChild, 0, rows)
	for i := 0; i < rows; i++ {
		i := i
		ch = append(ch, layout.Rigid(func(gtx C) D {
			return layout.UniformInset(dmsPad).Layout(gtx, func(gtx C) D {
				w := gtx.Constraints.Max.X
				a := gtx.Dp(dmsAvatar)
				rrect(gtx, image.Rect(0, 0, a, a), avatarRadius(gtx, dmsAvatar), d.c.skel)
				x := a + gtx.Dp(dmsAvGap)
				w1 := (w - x) * (35 + (i*17)%30) / 100
				w2 := (w - x) * (55 + (i*23)%35) / 100
				rrect(gtx, image.Rect(x, gtx.Dp(4), x+w1, gtx.Dp(16)), gtx.Dp(4), d.c.skel)
				rrect(gtx, image.Rect(x, gtx.Dp(24), x+w2, gtx.Dp(34)), gtx.Dp(4), d.c.skel)
				return D{Size: image.Pt(w, a)}
			})
		}))
	}
	return col(gtx, ch...)
}
