package ui

import (
	"context"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/ui/theme"
)

// The Custom CSS editor: Preferences > Themes > Custom CSS, the one place
// custom CSS is written. A native code box: line numbers, highlighting
// (css_highlight.go), Tab and Enter indentation, and a status bar.
//
// widget.Editor paints its text in one colour, so its glyphs are drawn
// transparent and each coloured run is drawn over them, where the editor
// says the run is (Regions); the caret, which takes the text's colour, is
// drawn here too.

type cssColors struct {
	bg, gutter, gutterFg, line, status, fg, caret, sel, err color.NRGBA
	kinds                                                   [cssImportant + 1]color.NRGBA
}

func cssPalette(dark bool) cssColors {
	v := [...]uint32{ // VS Code's Dark+ and Light+
		0x1e1e1e, 0x1e1e1e, 0x858585, 0x404040, 0x252526, 0xd4d4d4, 0xaeafad, 0x264f78, 0xf48771,
		0xd4d4d4, 0x6a9955, 0xd7ba7d, 0x9cdcfe, 0xce9178, 0xce9178, 0x4ec9b0, 0xc586c0, 0x569cd6,
	}
	if !dark {
		v = [...]uint32{
			0xffffff, 0xf8f8f8, 0x6e7781, 0xd8d8d8, 0xf3f3f3, 0x1f1f1f, 0x000000, 0xadd6ff, 0xc72e0f,
			0x1f1f1f, 0x008000, 0x800000, 0xe50000, 0x0451a5, 0xa31515, 0x09704f, 0xaf00db, 0x0000ff,
		}
	}
	c := cssColors{bg: rgbT(v[0]), gutter: rgbT(v[1]), gutterFg: rgbT(v[2]), line: rgbT(v[3]), status: rgbT(v[4]),
		fg: rgbT(v[5]), caret: rgbT(v[6]), sel: rgbT(v[7]), err: rgbT(v[8])}
	for i := range c.kinds {
		c.kinds[i] = rgbT(v[9+i])
	}
	return c
}

type cssEditor struct {
	a  *App
	ed widget.Editor

	src string
	doc *cssDoc

	blink   time.Time
	sel     [2]int
	regions []widget.Region
}

func newCSSEditor(a *App, css string) *cssEditor {
	e := &cssEditor{a: a}
	e.ed.TabStop = len(cssIndent)
	e.ed.SetText(css)
	return e
}

func (e *cssEditor) parsed() *cssDoc {
	if s := e.ed.Text(); e.doc == nil || s != e.src {
		e.src, e.doc = s, parseCSSDoc(s)
	}
	return e.doc
}

// keys takes Tab and Enter while the editor has the focus. It runs before
// anything else in the frame (App.codeKeys): a dialog takes any Tab to
// move the focus.
func (e *cssEditor) keys(gtx layout.Context) {
	filters := []event.Filter{
		key.Filter{Focus: &e.ed, Name: key.NameTab, Optional: key.ModShift},
		key.Filter{Focus: &e.ed, Name: key.NameReturn, Optional: key.ModShift},
		key.Filter{Focus: &e.ed, Name: key.NameEnter, Optional: key.ModShift},
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			return
		}
		k, ok := ev.(key.Event)
		if !ok || k.State != key.Press {
			continue
		}
		if k.Name == key.NameTab {
			e.tab(k.Modifiers.Contain(key.ModShift))
		} else {
			e.newline()
		}
		gtx.Execute(op.InvalidateCmd{})
	}
}

func (e *cssEditor) selection() (lo, hi int) {
	lo, hi = e.ed.Selection()
	return min(lo, hi), max(lo, hi)
}

func (e *cssEditor) tab(back bool) {
	lo, hi := e.selection()
	from, to, repl, selLo, selHi := cssTab([]rune(e.ed.Text()), lo, hi, back)
	e.ed.SetCaret(to, from)
	e.ed.Insert(repl)
	e.ed.SetCaret(selHi, selLo)
}

func (e *cssEditor) newline() {
	lo, hi := e.selection()
	r := []rune(e.ed.Text())
	typed := append(append(append([]rune(nil), r[:lo]...), '\n'), r[hi:]...)
	indent, closing := cssNewlineIndent(typed, lo+1)
	e.ed.Insert("\n" + indent + closing)
	caret := lo + 1 + len(indent)
	e.ed.SetCaret(caret, caret)
}

// label draws s in the code font and returns its baseline from the top.
func (e *cssEditor) label(gtx layout.Context, col color.NRGBA, s string) (layout.Dimensions, int) {
	gtx.Constraints = layout.Constraints{Max: image.Pt(1<<20, 1<<20)}
	d := e.a.th.Text(gtx, theme.LabelOpts{Font: codeMono, Size: 12, LineHeight: 18, Color: col, MaxLines: 1}, s)
	return d, d.Size.Y - d.Baseline
}

// labelAt draws s with its baseline on base.
func (e *cssEditor) labelAt(gtx layout.Context, x, base int, col color.NRGBA, s string) {
	m := op.Record(gtx.Ops)
	_, b := e.label(gtx, col, s)
	call := m.Stop()
	defer op.Offset(image.Pt(x, base-b)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
}

// region is where the editor put runes [a,b): one per line it's drawn on,
// none when it's scrolled out of view.
func (e *cssEditor) region(a, b int) []widget.Region {
	e.regions = e.ed.Regions(a, b, e.regions)
	return e.regions
}

// layout draws the code box, size big.
func (e *cssEditor) layout(gtx layout.Context, size image.Point) layout.Dimensions {
	cl := cssPalette(e.a.th.Dark)
	box := image.Rectangle{Max: size}
	rad := gtx.Dp(8)
	doc := e.parsed()

	mw := op.Record(gtx.Ops)
	digit, _ := e.label(gtx, cl.gutterFg, "0")
	mw.Stop()
	digits := max(2, len(strconv.Itoa(len(doc.lines))))
	gw := digits*digit.Size.X + gtx.Dp(20)
	pad := gtx.Dp(8)
	view := image.Pt(max(1, size.X-gw-2*pad), max(1, size.Y-2*pad))

	e.ed.LineHeight, e.ed.LineHeightScale = 18, 1
	mt := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = layout.Exact(view)
	e.ed.Layout(g, e.a.th.Shaper, theme.EditorFont(codeMono), 12, theme.Material(gtx, color.NRGBA{}), theme.Material(gtx, cl.sel))
	txt := mt.Stop()
	doc = e.parsed() // what was just typed

	defer clip.UniformRRect(box, rad).Push(gtx.Ops).Pop()
	theme.Fill(gtx, box, cl.bg)
	theme.Fill(gtx, image.Rect(0, 0, gw, size.Y), cl.gutter)
	theme.Fill(gtx, image.Rect(gw, 0, gw+gtx.Dp(1), size.Y), cl.line)

	func() { // line numbers, beside each line's first row as scrolled
		defer op.Offset(image.Pt(0, pad)).Push(gtx.Ops).Pop()
		defer clip.Rect(image.Rect(0, 0, gw, view.Y)).Push(gtx.Ops).Pop()
		for i, at := range doc.lines {
			rs := e.region(at, at)
			if len(rs) == 0 {
				continue
			}
			base := rs[0].Bounds.Max.Y - rs[0].Baseline
			n := strconv.Itoa(i + 1)
			col := cl.gutterFg
			if doc.warn != "" && i == doc.warnAt {
				col = cl.err
			}
			e.labelAt(gtx, gw-gtx.Dp(10)-len(n)*digit.Size.X, base, col, n)
		}
	}()

	func() {
		defer op.Offset(image.Pt(gw+pad, pad)).Push(gtx.Ops).Pop()
		txt.Add(gtx.Ops)
		defer clip.Rect(image.Rectangle{Max: view}).Push(gtx.Ops).Pop()
		r := []rune(e.src)
		if len(r) == 0 {
			m := op.Record(gtx.Ops)
			_, b := e.label(gtx, cl.gutterFg, "x")
			m.Stop()
			e.labelAt(gtx, 0, b, cl.gutterFg, "/* your CSS */")
		}
		draw := func(a, b int, col color.NRGBA, at widget.Region) {
			e.labelAt(gtx, at.Bounds.Min.X, at.Bounds.Max.Y-at.Baseline, col, string(r[a:b]))
		}
		for i, spans := range doc.spans {
			if len(spans) == 0 || len(e.region(doc.lines[i], spans[len(spans)-1].end)) == 0 {
				continue // scrolled out of view
			}
			for _, s := range spans {
				switch rs := e.region(s.start, s.end); {
				case len(rs) == 1:
					draw(s.start, s.end, cl.kinds[s.kind], rs[0])
				case len(rs) > 1: // wrapped: rune by rune
					for j := s.start; j < s.end; j++ {
						// at a wrap there's also an empty region on the
						// other row: the rune is in the wide one
						for _, at := range e.region(j, j+1) {
							if at.Bounds.Dx() > 0 {
								draw(j, j+1, cl.kinds[s.kind], at)
							}
						}
					}
				}
			}
		}
		e.paintCaret(gtx, cl)
	}()
	return layout.Dimensions{Size: size}
}

func (e *cssEditor) paintCaret(gtx layout.Context, cl cssColors) {
	a, b := e.ed.Selection()
	if s := [2]int{a, b}; s != e.sel || e.blink.IsZero() {
		e.sel, e.blink = s, gtx.Now
	}
	if !gtx.Focused(&e.ed) {
		return
	}
	if iv := widget.CaretBlinkInterval(); iv > 0 {
		dt := gtx.Now.Sub(e.blink)
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(iv - dt%iv)})
		if dt%(2*iv) >= iv {
			return
		}
	}
	if rs := e.region(a, a); len(rs) > 0 {
		c := rs[0].Bounds
		x := max(0, c.Min.X)
		theme.Fill(gtx, image.Rect(x, c.Min.Y, x+max(1, gtx.Dp(1)), c.Max.Y), cl.caret)
	}
}

// ---- the dialog ----

// cssFile is one of the two files custom CSS can live in. Slick's and
// Taut's plugins each read their own, and both are applied, so existing
// files stay where they are.
type cssFile struct {
	id, tab, path string
	css           string
	save          func(ctx context.Context, css string) error
}

// customCSSFiles are the files the editor offers: Slick's user.css, and
// Taut's only when it has CSS in it (or there is no Slick), so there is one
// box unless an existing config needs two.
func customCSSFiles(slickFile, tautFile *cssFile) []cssFile {
	var out []cssFile
	if slickFile != nil {
		out = append(out, *slickFile)
	}
	if tautFile != nil && (slickFile == nil || strings.TrimSpace(tautFile.css) != "") {
		out = append(out, *tautFile)
	}
	return out
}

// preferredCSSFile is the one shown first: the first with CSS in it.
func preferredCSSFile(files []cssFile) int {
	for i, f := range files {
		if strings.TrimSpace(f.css) != "" {
			return i
		}
	}
	return 0
}

type cssDialog struct {
	a      *App
	files  []cssFile
	eds    []*cssEditor
	tabs   []widget.Clickable
	cur    int
	saved  []string // what was last handed to the writer
	stored []string // what the writer last wrote
	errs   []string
	since  time.Time
	writes chan func()
	focus  bool
	closed bool
	k      *tautPage // labels and colours
}

func newCSSDialog(a *App, files []cssFile) *cssDialog {
	d := &cssDialog{a: a, files: files, cur: preferredCSSFile(files), tabs: make([]widget.Clickable, len(files)),
		errs: make([]string, len(files)), writes: make(chan func(), 64), focus: true, k: newTautPage(a)}
	for _, f := range files {
		d.eds = append(d.eds, newCSSEditor(a, f.css))
		d.saved, d.stored = append(d.saved, f.css), append(d.stored, f.css)
	}
	go func() { // writes run in order
		for w := range d.writes {
			w()
		}
	}()
	return d
}

func (d *cssDialog) save() {
	for i := range d.files {
		s := d.eds[i].ed.Text()
		if s == d.saved[i] {
			continue
		}
		d.saved[i] = s
		write := d.files[i].save
		d.writes <- func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			err := write(ctx, s)
			d.a.Post(func() {
				d.errs[i] = ""
				if err != nil {
					d.errs[i] = err.Error()
				} else {
					d.stored[i] = s
				}
				d.a.Invalidate()
			})
		}
	}
}

func (d *cssDialog) close() {
	if d.closed {
		return
	}
	d.closed = true
	for i := range d.errs {
		if d.errs[i] != "" {
			d.saved[i] = d.stored[i] // one more try
		}
	}
	d.save()
	close(d.writes)
}

func (d *cssDialog) state() string {
	switch {
	case d.errs[d.cur] != "":
		return "Not saved: " + d.errs[d.cur]
	case d.eds[d.cur].ed.Text() != d.saved[d.cur]:
		return "Unsaved changes"
	case d.saved[d.cur] != d.stored[d.cur]:
		return "Saving…"
	}
	return "Saved"
}

func (d *cssDialog) layout(gtx layout.Context) layout.Dimensions {
	k := d.k
	pc := k.colors()
	w := gtx.Constraints.Max.X
	y := k.para(gtx, 13, 18, pc.fg2, "Applied on top of the selected theme as you type. Clack applies Slack's class names, like Slick.").Size.Y + gtx.Dp(10)

	for i := range d.tabs {
		if d.tabs[i].Clicked(gtx) {
			d.cur, d.focus = i, true
		}
	}
	if len(d.files) > 1 { // both files have a place; each is a tab
		x, h := 0, gtx.Dp(28)
		for i, f := range d.files {
			tw := d.a.th.Measure(gtx, 13, theme.Bold, f.tab) + gtx.Dp(24)
			at(gtx, image.Pt(x, y), image.Pt(tw, h), func(gtx layout.Context) layout.Dimensions {
				return d.tabs[i].Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					r := image.Rect(0, 0, tw, h)
					fg := pc.fg2
					if i == d.cur {
						theme.RRect(gtx, r, gtx.Dp(6), pc.pillBg)
						fg = pc.pillFg
					}
					at(gtx, image.Pt(gtx.Dp(12), 0), image.Pt(tw, h), func(gtx layout.Context) layout.Dimensions {
						return vcenter(gtx, h, func(gtx layout.Context) layout.Dimensions { return k.label(gtx, 13, theme.Bold, fg, f.tab) })
					})
					return layout.Dimensions{Size: r.Max}
				})
			})
			x += tw + gtx.Dp(4)
		}
		y += h + gtx.Dp(8)
	}

	e := d.eds[d.cur]
	h, sh := gtx.Dp(400), gtx.Dp(26)
	if gtx.Enabled() {
		d.a.codeKeys = e.keys
		if d.focus {
			d.focus = false
			gtx.Execute(key.FocusCmd{Tag: &e.ed})
		}
	}
	at(gtx, image.Pt(0, y), image.Pt(w, h), func(gtx layout.Context) layout.Dimensions { return e.layout(gtx, image.Pt(w, h)) })
	theme.Border(gtx, image.Rect(0, y, w, y+h), gtx.Dp(8), gtx.Dp(1), pc.border)
	y += h + gtx.Dp(4)

	doc := e.parsed()
	cl := cssPalette(d.a.th.Dark)
	left := pc.fg2
	if doc.warn != "" || d.errs[d.cur] != "" {
		left = cl.err
	}
	path := d.files[d.cur].path
	if home, err := os.UserHomeDir(); err == nil && home != "/" && strings.HasPrefix(path, home+string(filepath.Separator)) {
		path = "~" + path[len(home):]
	}
	status := func(x, max int, col color.NRGBA, s string, align text.Alignment) {
		at(gtx, image.Pt(x, y), image.Pt(max, sh), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = max
			return vcenter(gtx, sh, func(gtx layout.Context) layout.Dimensions {
				return d.a.th.Layout(gtx, theme.TextStyle{Size: 12, LineHeight: 16, Color: col, MaxLines: 1, Align: align}, s)
			})
		})
	}
	lw := w / 2
	status(0, lw, left, doc.status()+"  ·  "+d.state(), text.Start)
	status(lw, w-lw, pc.fg3, path, text.End)
	y += sh

	// autosave once typing pauses
	if e.ed.Text() != d.saved[d.cur] {
		if d.since.IsZero() {
			d.since = gtx.Now
		}
		if gtx.Now.Sub(d.since) > 600*time.Millisecond {
			d.save()
			d.since = time.Time{}
		} else {
			gtx.Execute(op.InvalidateCmd{At: d.since.Add(650 * time.Millisecond)})
		}
	}
	return layout.Dimensions{Size: image.Pt(w, y)}
}

// openCSSEditor opens the custom CSS dialog.
func (a *App) openCSSEditor() {
	if mkModal == nil || a.singleUp(singleCSS) {
		return
	}
	var sf, tf *cssFile
	if s := a.Slick(); s != nil {
		sf = &cssFile{id: "slick", tab: "user.css", path: filepath.Join(s.Dir(), "user.css"), css: s.UserCSS(),
			save: func(_ context.Context, css string) error { return s.SetUserCSS(css) }}
	}
	if t := a.Taut(); t != nil {
		tf = &cssFile{id: "taut", tab: "Taut user.css", path: filepath.Join(t.Dir(), "user.css"), css: t.Settings().UserCSS,
			save: func(_ context.Context, css string) error { return t.SetUserCSS(css) }}
	}
	files := customCSSFiles(sf, tf)
	if len(files) == 0 {
		return
	}
	d := newCSSDialog(a, files)
	if cssDialogTap != nil {
		cssDialogTap(d)
	}
	a.showOnce(singleCSS, func() Overlay { return mkModal(a, "Custom CSS", d.layout, d.close) })
}

// cssDialogTap, set by tests, sees the dialog openCSSEditor makes.
var cssDialogTap func(*cssDialog)
