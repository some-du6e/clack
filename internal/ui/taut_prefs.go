package ui

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"log"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/pluginconf"
	"github.com/some-du6e/clack/internal/pluginlib"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slick"
	"github.com/some-du6e/clack/internal/taut"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/openurl"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Taut's settings, drawn natively from taut.Settings: a plugin's own cards
// on its page (plugin_detail.go) with one control per option kind, a reset
// button, React editors through Bridge.RenderEditor and its data panel
// through Bridge.RenderDataPanel; and the screens over the list in
// Preferences > Plugins, for both systems: Advanced (installing from a
// file or a URL, plugins.json), About (how plugins work, credits) and
// Bring over your plugins (plugin_import.go).

type tautPage struct {
	a       *App
	pcc     prefsColorsCache // colors()
	screen  string           // main (none: the list, or a plugin's page) | advanced | about | import
	list    widget.List
	clicks  map[string]*widget.Clickable
	eds     map[string]*widget.Editor
	subs    map[string]*slackc.Sub
	handles map[string]*taut.GoHandle
	subGen  int // App.tautGen the subs were mounted for

	imp importScreen // Bring over your plugins (plugin_import.go)

	// async state
	busy    string
	errText string
	errFor  string // the run errText came from

	urlEd    widget.Editor
	cfg      configEditor // Advanced's plugins.json
	jsonEdit bool
	replace  bool
	reveal   map[string]bool
	text     prefsText // mrkdwn lines (credits, links) through richview

	gtxNow   layout.Context // this frame's context (editor events)
	focusWas map[*widget.Editor]bool

	cards   *slickPage              // the cards About is drawn with (the Plugins tab's)
	install *pluginInstaller        // Advanced > Install a plugin, for both systems
	open    func(system, id string) // a plugin's own page (pluginsPage.openPlugin)
}

// configEditor is the plugins.json box.
type configEditor struct {
	ed    widget.Editor
	base  string    // the file as the edit began
	ready bool      // base is read
	read  time.Time // when the file was last looked at
	stale bool      // the file changed under unsaved edits
}

// dirty reports unsaved edits.
func (c *configEditor) dirty() bool { return c.ready && c.ed.Text() != c.base }

// follow keeps the box on the file as it is until it's edited; an edit
// stays, with stale saying the file has moved on under it.
func (c *configEditor) follow(conf *pluginconf.Store) {
	now := time.Now()
	if c.ready && now.Sub(c.read) >= 500*time.Millisecond { // an edit outside Clack, before the store's own poll
		c.read = now
		_ = conf.Refresh()
	}
	file := conf.Text()
	switch {
	case !c.dirty() || c.ed.Text() == file:
		if !c.ready || file != c.base {
			c.set(file)
		}
		c.stale = false
	default:
		c.stale = file != c.base
	}
}

func (c *configEditor) set(file string) {
	if c.ed.Text() != file {
		c.ed.SetText(file)
	}
	c.base, c.ready, c.stale = file, true, false
}

func newTautPage(a *App) *tautPage {
	p := &tautPage{a: a, screen: "main", clicks: map[string]*widget.Clickable{},
		eds: map[string]*widget.Editor{}, subs: map[string]*slackc.Sub{}, handles: map[string]*taut.GoHandle{},
		reveal: map[string]bool{}, focusWas: map[*widget.Editor]bool{}}
	p.urlEd.SingleLine = true
	p.urlEd.Submit = true
	p.list.Axis = layout.Vertical
	return p
}

// close unmounts every JS root the page mounted.
func (p *tautPage) close() {
	for k, s := range p.subs {
		s.Close()
		delete(p.subs, k)
	}
	for k, h := range p.handles {
		h.Release()
		delete(p.handles, k)
	}
}

func (p *tautPage) btn(k string) *widget.Clickable {
	b := p.clicks[k]
	if b == nil {
		b = new(widget.Clickable)
		p.clicks[k] = b
	}
	return b
}

func (p *tautPage) ed(k string, single bool) *widget.Editor {
	e := p.eds[k]
	if e == nil {
		e = &widget.Editor{SingleLine: single, Submit: single}
		p.eds[k] = e
	}
	return e
}

// go_ shows a screen ("main" for none).
func (p *tautPage) go_(screen string) {
	p.reset()
	p.screen = screen
	p.list.Position = layout.Position{}
	p.a.Invalidate()
}

// reset forgets what belongs to the page that was open.
func (p *tautPage) reset() {
	p.close()
	p.errText, p.errFor, p.replace, p.jsonEdit = "", "", false, false
}

// remount drops the JS roots once their runtime is gone.
func (p *tautPage) remount() {
	if p.subGen != p.a.tautGen {
		p.close()
		p.subGen = p.a.tautGen
	}
}

// run does a Taut action off the UI goroutine and shows its error.
func (p *tautPage) run(busy string, f func(ctx context.Context, t *taut.Taut) error, done func()) {
	t := p.a.Taut()
	if t == nil || p.busy != "" {
		return
	}
	p.busy, p.errText, p.errFor = busy, "", busy
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		err := f(ctx, t)
		p.a.Post(func() {
			p.busy = ""
			if err != nil {
				p.errText = err.Error()
			} else if done != nil {
				done()
			}
			p.a.Invalidate()
		})
	}()
}

// ---- colors and drawing primitives (the Preferences dialog's tokens) ----

type tpColors struct {
	fg, fg2, fg3, link, err, imp, border, bg, hover, pillBg, pillFg, focus, offFill color.NRGBA
}

// colors are Clack's plugin pages' colours, the Slack tokens the rest of
// Preferences is painted with (prefsColors): body text, content-sec and
// content-ter notes, content-hgl-1 links, otl-pry field borders on base-pry,
// otl-hgl-1 focus, and the browser's checkbox.
func (p *tautPage) colors() tpColors {
	th := p.a.th
	c := &th.C
	pc := p.pcc.get(th)
	o := func(v color.NRGBA) color.NRGBA { return pc.on(th, v) }
	cl := tpColors{fg: c.Fg, fg2: pc.disText, fg3: pc.subtext, link: pc.link, err: rgbT(0xc01343), imp: rgbT(0xc01343),
		border: o(pc.fieldBorder), bg: pc.field, focus: pc.focus}
	if th.Dark {
		cl.err, cl.imp = rgbT(0xde678a), rgbT(0xde678a)
		cl.hover = o(rgbaT(0xd1d2d3, .04))
		cl.pillBg, cl.pillFg = o(rgbaT(0x1d9bd1, .15)), rgbT(0x1d9bd1)
		cl.offFill = o(rgbaT(0xd1d2d3, .06))
	} else {
		cl.hover = o(rgbaT(0x1d1c1d, .04))
		cl.pillBg, cl.pillFg = o(rgbaT(0x1d9bd1, .1)), rgbT(0x1264a3)
		cl.offFill = o(rgbaT(0x1d1c1d, .06))
	}
	return cl
}

func rgbT(v uint32) color.NRGBA {
	return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 255}
}
func rgbaT(v uint32, a float32) color.NRGBA {
	c := rgbT(v)
	c.A = uint8(a*255 + .5)
	return c
}

// flow is a top-to-bottom cursor over the page width.
type flow struct {
	gtx layout.Context
	w   int
	y   int
}

func (f *flow) gap(dp unit.Dp) { f.y += f.gtx.Dp(dp) }

// put lays out w at the cursor and advances by its height.
func (f *flow) put(x int, w layout.Widget) layout.Dimensions {
	d := at(f.gtx, image.Pt(x, f.y), image.Pt(f.w-x, 1<<20), func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min = image.Point{}
		return w(gtx)
	})
	f.y += d.Size.Y
	return d
}

func (p *tautPage) label(gtx layout.Context, size unit.Sp, w font.Weight, col color.NRGBA, s string) layout.Dimensions {
	return p.a.th.Label(gtx, size, w, col, s)
}

func (p *tautPage) para(gtx layout.Context, size, lh unit.Sp, col color.NRGBA, s string) layout.Dimensions {
	return p.a.th.Layout(gtx, theme.TextStyle{Size: size, LineHeight: lh, Color: col, Wrap: text.WrapWords}, s)
}

// linkButton is Taut's LinkButton: link-colored text, underlined on hover.
func (p *tautPage) linkButton(gtx layout.Context, k, label, icon string) (layout.Dimensions, bool) {
	return p.linkButtonW(gtx, k, label, icon, theme.Regular, 4) // taut-settings__back: gap 4
}

// linkButtonW is linkButton with a weight and an icon gap (Slick's back
// button is bold with a 6px gap).
func (p *tautPage) linkButtonW(gtx layout.Context, k, label, icon string, weight font.Weight, gap unit.Dp) (layout.Dimensions, bool) {
	cl := p.colors()
	b := p.btn(k)
	d := clickArea(gtx, b, nil, func(gtx layout.Context) layout.Dimensions {
		x := 0
		if icon != "" {
			at(gtx, image.Pt(0, gtx.Dp(3)), image.Pt(gtx.Dp(16), gtx.Dp(16)), func(gtx layout.Context) layout.Dimensions {
				return icons.Get(icon)(gtx, 16, cl.link)
			})
			x = gtx.Dp(16 + gap)
		}
		ld := at(gtx, image.Pt(x, 0), image.Pt(1<<20, gtx.Dp(22)), func(gtx layout.Context) layout.Dimensions {
			return p.label(gtx, 15, weight, cl.link, label)
		})
		if b.Hovered() {
			theme.Fill(gtx, image.Rect(x, ld.Size.Y-gtx.Dp(3), x+ld.Size.X, ld.Size.Y-gtx.Dp(2)), cl.link)
		}
		return layout.Dimensions{Size: image.Pt(x+ld.Size.X, gtx.Dp(22))}
	})
	return d, clicked(b)
}

// checkbox is Slack's 16px checkbox; reports a toggle.
func (p *tautPage) checkbox(gtx layout.Context, k string, on bool) (layout.Dimensions, bool) {
	b := p.btn(k)
	s := gtx.Dp(16)
	d := clickArea(gtx, b, nil, func(gtx layout.Context) layout.Dimensions {
		// the browser's checkbox, as on Slack's own pages, centred in the
		// 16px slot the rows lay out around
		n := gtx.Dp(theme.NativeCheckSize)
		at(gtx, image.Pt((s-n)/2, (s-n)/2), image.Pt(n, n), func(gtx layout.Context) layout.Dimensions {
			return theme.NativeCheck(gtx, p.a.th.Dark, theme.NativeCheckState{On: on, Hover: b.Hovered()})
		})
		return layout.Dimensions{Size: image.Pt(s, s)}
	})
	return d, clicked(b)
}

// button is a Slack button (popups.Button: outline/primary/danger, small 28px).
func (p *tautPage) button(gtx layout.Context, k, label string, kind popups.BtnKind) (layout.Dimensions, bool) {
	b := p.btn(k)
	disabled := p.busy != ""
	if disabled {
		kind = popups.BtnDisabled
	}
	hit := b.Clicked(gtx) // popups.Button lays the Clickable out itself
	d := popups.Button(gtx, p.a.th, b, kind, popups.BtnSmall, label, "", 0)
	return d, hit && !disabled
}

// input draws Slack's c-input_text around an editor (36px, or the given
// height for multi-line boxes); mono is a code box, 12/17 in codeMono.
func (p *tautPage) input(gtx layout.Context, e *widget.Editor, w, h int, placeholder string, mono bool) layout.Dimensions {
	cl := p.colors()
	r := image.Rect(0, 0, w, h)
	rad := gtx.Dp(8)
	theme.RRect(gtx, r, rad, cl.bg)
	if gtx.Focused(e) {
		// .c-input_text:focus: box-shadow 0 0 0 1px otl-hgl-1, 0 0 0 5px
		// of it at 30%, outside the box (the panel's padding has room for
		// it), and the border transparent
		popups.FocusRingColors(gtx, cl.focus, theme.WithAlpha(cl.focus, 0x4d), r, rad)
	} else {
		richview.StrokeRRect(gtx.Ops, r, rad, gtx.Dp(1), cl.border) // a CSS border: inside the box
	}
	size := unit.Sp(15)
	if mono {
		size = 12
	}
	padX, padY := gtx.Dp(12), gtx.Dp(8)
	if e.SingleLine {
		padY = (h - gtx.Sp(size)*4/3) / 2
	}
	at(gtx, image.Pt(padX, padY), image.Pt(w-2*padX, h-2*padY), func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		if e.Len() == 0 && placeholder != "" {
			p.label(gtx, size, theme.Regular, p.a.th.C.FgSubtle, placeholder)
		}
		if mono {
			e.LineHeight, e.LineHeightScale = 17, 1
			return e.Layout(gtx, p.a.th.Shaper, theme.EditorFont(codeMono), size, theme.TextMaterial(gtx, cl.fg), theme.Material(gtx, p.a.th.C.Selection))
		}
		return p.a.th.Editor(gtx, e, size, cl.fg, p.a.th.C.Selection)
	})
	return layout.Dimensions{Size: r.Max}
}

// alert is Slack's InlineAlert: warning icon and red 13px text.
func (p *tautPage) alert(gtx layout.Context, s string) layout.Dimensions {
	cl := p.colors()
	w := gtx.Constraints.Max.X
	at(gtx, image.Pt(0, gtx.Dp(1)), image.Pt(gtx.Dp(16), gtx.Dp(16)), func(gtx layout.Context) layout.Dimensions {
		return icons.Get("warning")(gtx, 16, cl.err)
	})
	d := at(gtx, image.Pt(gtx.Dp(22), 0), image.Pt(w-gtx.Dp(22), 1<<20), func(gtx layout.Context) layout.Dimensions {
		return p.para(gtx, 13, 18, cl.err, s)
	})
	return layout.Dimensions{Size: image.Pt(w, max(d.Size.Y, gtx.Dp(18)))}
}

// legend is a FieldSet legend (Slack: 15/700, 8px below).
func (p *tautPage) legend(f *flow, s string) {
	f.put(0, func(gtx layout.Context) layout.Dimensions {
		return p.label(gtx, 15, theme.Bold, p.colors().fg, s)
	})
	f.gap(8)
}

func (p *tautPage) muted(f *flow, s string) {
	f.put(0, func(gtx layout.Context) layout.Dimensions {
		return p.para(gtx, 15, 22, p.colors().fg2, s)
	})
}

// ---- page entry ----

// layout draws the current screen inside the Preferences panel.
func (p *tautPage) layout(gtx layout.Context) layout.Dimensions {
	p.remount()
	sz := gtx.Constraints.Max
	return panelList(gtx, &p.list.List, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Constraints{Min: image.Pt(sz.X, 0), Max: image.Pt(sz.X-gtx.Dp(8), 1<<24)}
		f := &flow{gtx: gtx, w: gtx.Constraints.Max.X}
		p.gtxNow = gtx
		t := p.a.Taut()
		if t == nil {
			p.muted(f, "Plugins start once Clack has signed in to Slack.")
			return layout.Dimensions{Size: image.Pt(f.w, f.y)}
		}
		switch p.screen {
		case "advanced":
			p.advancedScreen(f, t)
		case "about":
			p.aboutScreen(f)
		case "import":
			p.importScreenLayout(f)
		}
		f.gap(24)
		return layout.Dimensions{Size: image.Pt(f.w, f.y)}
	})
}

// subScreen is Taut's SubScreen: the back link (.taut-settings__back,
// margin-bottom 12px), the title (.taut-settings__title: 18px 700) and
// 16px above the content.
func (p *tautPage) subScreen(f *flow, title, back string) {
	f.put(0, func(gtx layout.Context) layout.Dimensions {
		d, c := p.linkButton(gtx, "back", back, "back")
		if c {
			p.go_("main")
		}
		return d
	})
	f.gap(12)
	f.put(0, func(gtx layout.Context) layout.Dimensions {
		return p.label(gtx, 18, theme.Bold, p.colors().fg, title)
	})
	f.gap(16)
}

// ---- a plugin's cards ----

func findTautPlugin(s taut.Settings, id string) (taut.PluginInfo, bool) {
	for _, c := range s.Categories {
		for _, pl := range c.Plugins {
			if pl.ID == id {
				return pl, true
			}
		}
	}
	return taut.PluginInfo{}, false
}

// pluginCards are a Taut plugin's own cards on its page, drawn with sp's:
// its settings, as rows or as one JSON object, and what it has stored.
func (p *tautPage) pluginCards(f *flow, sp *slickPage, pl taut.PluginInfo) {
	t := p.a.Taut()
	if len(pl.Options) > 0 {
		var rows []cardRowFn
		var action func(gtx layout.Context) layout.Dimensions
		if p.jsonEdit {
			rows = []cardRowFn{func(gtx layout.Context, w int) layout.Dimensions {
				return cardPad(gtx, w, func(gtx layout.Context, w int) layout.Dimensions { return p.jsonEditor(gtx, w, pl) })
			}}
		} else {
			for _, o := range pl.Options {
				rows = append(rows, func(gtx layout.Context, w int) layout.Dimensions { return p.optionRow(gtx, w, sp, t, pl, o) })
			}
			action = func(gtx layout.Context) layout.Dimensions {
				d, c := p.button(gtx, "jsonedit", "Edit as JSON", popups.BtnOutline)
				if c {
					p.jsonEdit, p.errText = true, ""
					delete(p.eds, "json."+pl.ID)
				}
				return d
			}
		}
		sp.card(f, "Settings", "", action, rows)
	}
	p.dataCard(f, sp, t, pl)
	if p.errText != "" && p.errFor != "import" {
		f.put(0, func(gtx layout.Context) layout.Dimensions { return p.alert(gtx, p.errText) })
		f.gap(24)
	}
}

// optionRow is one option: its label and comment, its control with a reset
// button, and what is wrong with its saved value.
func (p *tautPage) optionRow(gtx layout.Context, w int, sp *slickPage, t *taut.Taut, pl taut.PluginInfo, o taut.OptionState) layout.Dimensions {
	cl := p.colors()
	key := pl.ID + "/" + o.Key
	label := orStr(o.Label, o.Key)
	comment := ""
	if o.Comment != nil {
		comment = *o.Comment
	}
	if o.Problem != "" { // plugins.json has something its check refuses
		comment = strings.TrimSpace(comment + "\n" + "The saved value isn't valid (" + o.Problem + "), so the default is used.")
	}
	set := func(v any) {
		p.run("opt", func(ctx context.Context, t *taut.Taut) error { return t.SetOption(ctx, pl.ID, o.Key, v) }, nil)
	}
	resetBtn := func(gtx layout.Context) layout.Dimensions {
		b := p.btn("reset." + key)
		s := gtx.Dp(36)
		d := clickArea(gtx, b, nil, func(gtx layout.Context) layout.Dimensions {
			r := image.Rect(0, 0, s, s)
			col := cl.fg
			if o.Set {
				bg := cl.bg
				if b.Hovered() {
					bg = p.a.th.C.BgHover
				}
				theme.RRect(gtx, r, gtx.Dp(8), bg)
				theme.Border(gtx, r, gtx.Dp(8), gtx.Dp(1), cl.border)
			} else {
				theme.RRect(gtx, r, gtx.Dp(8), cl.offFill)
				col = cl.fg3
			}
			at(gtx, image.Pt((s-gtx.Dp(16))/2, (s-gtx.Dp(16))/2), image.Pt(gtx.Dp(16), gtx.Dp(16)), func(gtx layout.Context) layout.Dimensions {
				return icons.Get("refresh")(gtx, 16, col)
			})
			return layout.Dimensions{Size: image.Pt(s, s)}
		})
		if clicked(b) && o.Set {
			p.run("opt", func(ctx context.Context, t *taut.Taut) error { return t.ResetOption(ctx, pl.ID, o.Key) }, func() {
				delete(p.eds, "opt."+key)
				delete(p.eds, "code."+key)
			})
		}
		return d
	}
	below := func(control func(gtx layout.Context, w int) layout.Dimensions) layout.Dimensions {
		return sp.field(gtx, w, label, comment, "", true, control)
	}
	withReset := func(control func(gtx layout.Context, w int) layout.Dimensions) layout.Dimensions {
		return below(func(gtx layout.Context, w int) layout.Dimensions {
			s := gtx.Dp(36)
			d := control(gtx, w-s-gtx.Dp(8))
			at(gtx, image.Pt(w-s, 0), image.Pt(s, s), resetBtn)
			return layout.Dimensions{Size: image.Pt(w, max(d.Size.Y, s))}
		})
	}
	switch {
	case o.HasEditor:
		return below(func(gtx layout.Context, w int) layout.Dimensions { return p.editorSub(gtx, w, t, pl, o) })
	case o.Kind.Type == "boolean":
		var on bool
		_ = json.Unmarshal(o.Current, &on)
		return sp.field(gtx, w, label, comment, "", false, func(gtx layout.Context, _ int) layout.Dimensions {
			return inRow(gtx, 8, resetBtn, func(gtx layout.Context) layout.Dimensions {
				d, c := sp.sw(gtx, "opt."+key, on, false)
				if c {
					set(!on)
				}
				return d
			})
		})
	case o.Kind.Type == "select":
		var cur string
		_ = json.Unmarshal(o.Current, &cur)
		var opts []slick.SelectOption
		for _, ch := range o.Kind.Options {
			opts = append(opts, slick.SelectOption{Value: ch.Value, Label: ch.Label})
		}
		return withReset(func(gtx layout.Context, w int) layout.Dimensions {
			return sp.sselect(gtx, "sel."+key, w, gtx.Dp(36), cur, opts, false, func(v string) { set(v) })
		})
	case o.Kind.Type == "list":
		return below(func(gtx layout.Context, w int) layout.Dimensions { return p.listControl(gtx, w, pl, o, set) })
	case o.Kind.Type == "json":
		return below(func(gtx layout.Context, w int) layout.Dimensions { return p.codeControl(gtx, w, key, o, set) })
	case o.Kind.Type == "secret":
		e := p.ed("opt."+key, true)
		reveal := p.reveal[key]
		e.Mask = '•'
		if reveal {
			e.Mask = 0
		}
		if e.Len() == 0 && reveal && o.SecretSet {
			e.SetText(t.Secret(pl.ID, o.Key))
		}
		p.submitOn(e, func(v string) {
			if v == "" || reveal && v == t.Secret(pl.ID, o.Key) {
				return // reset clears it; unchanged isn't a save
			}
			p.run("opt", func(ctx context.Context, t *taut.Taut) error { return t.SetSecret(ctx, pl.ID, o.Key, v) }, nil)
		})
		return withReset(func(gtx layout.Context, w int) layout.Dimensions {
			ph := "Not set"
			if o.SecretSet {
				ph = "•••••••• (saved)"
			}
			bw := gtx.Dp(70)
			d := p.input(gtx, e, w-bw-gtx.Dp(8), gtx.Dp(36), ph, false)
			at(gtx, image.Pt(w-bw, gtx.Dp(4)), image.Pt(bw, gtx.Dp(28)), func(gtx layout.Context) layout.Dimensions {
				lbl := "Show"
				if reveal {
					lbl = "Hide"
				}
				d, c := p.button(gtx, "reveal."+key, lbl, popups.BtnOutline)
				if c {
					p.reveal[key] = !reveal
					e.SetText("")
				}
				return d
			})
			return d
		})
	}
	// number | string | color
	e := p.ed("opt."+key, true)
	cur := jsonScalar(o.Current)
	if !gtx.Focused(e) && e.Text() != cur {
		e.SetText(cur)
	}
	p.submitOn(e, func(v string) {
		if v == cur {
			return
		}
		if o.Kind.Type != "number" {
			set(v)
			return
		}
		n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			p.errText, p.errFor = label+": not a number", "opt"
			return
		}
		if o.Kind.Min != nil && n < *o.Kind.Min || o.Kind.Max != nil && n > *o.Kind.Max {
			p.errText, p.errFor = label+": "+rangeText(o.Kind.Min, o.Kind.Max), "opt"
			return
		}
		set(n)
	})
	return withReset(func(gtx layout.Context, w int) layout.Dimensions {
		x, h := 0, gtx.Dp(36)
		if o.Kind.Type == "color" { // its swatch beside the field, like Taut
			r := image.Rect(0, 0, h, h)
			theme.RRect(gtx, r, gtx.Dp(8), cl.bg)
			theme.Border(gtx, r, gtx.Dp(8), gtx.Dp(1), cl.border)
			theme.RRect(gtx, r.Inset(gtx.Dp(5)), gtx.Dp(4), parseHexColor(e.Text()))
			x = h + gtx.Dp(8)
		}
		at(gtx, image.Pt(x, 0), image.Pt(w-x, h), func(gtx layout.Context) layout.Dimensions {
			return p.input(gtx, e, w-x, h, "", false)
		})
		if o.Kind.Type == "number" && (o.Kind.Min != nil || o.Kind.Max != nil) {
			h += gtx.Dp(4)
			h += at(gtx, image.Pt(0, h), image.Pt(w, 1<<20), func(gtx layout.Context) layout.Dimensions {
				return p.para(gtx, 13, 18, cl.fg3, rangeText(o.Kind.Min, o.Kind.Max))
			}).Size.Y
		}
		return layout.Dimensions{Size: image.Pt(w, h)}
	})
}

// submitOn commits an editor's text on Enter or when it loses focus.
func (p *tautPage) submitOn(e *widget.Editor, commit func(string)) {
	for {
		ev, ok := e.Update(p.gtxNow)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			commit(e.Text())
		}
	}
	k := e
	was := p.focusWas[k]
	now := p.gtxNow.Focused(e)
	if was && !now {
		commit(e.Text())
	}
	p.focusWas[k] = now
}

// listControl: one text row per item with a remove button, plus Add.
func (p *tautPage) listControl(gtx layout.Context, w int, pl taut.PluginInfo, o taut.OptionState, set func(any)) layout.Dimensions {
	var items []string
	_ = json.Unmarshal(o.Current, &items)
	key := pl.ID + "/" + o.Key
	f := &flow{gtx: gtx, w: w}
	for i := range items {
		e := p.ed("list."+key+"."+strconv.Itoa(i), true)
		if !gtx.Focused(e) && e.Text() != items[i] {
			e.SetText(items[i])
		}
		p.submitOn(e, func(v string) {
			if v == items[i] {
				return
			}
			next := append([]string(nil), items...)
			next[i] = v
			set(next)
		})
		f.put(0, func(gtx layout.Context) layout.Dimensions {
			s := gtx.Dp(36)
			p.input(gtx, e, w-s-gtx.Dp(8), s, "", false)
			rm := p.btn("rm." + key + "." + strconv.Itoa(i))
			at(gtx, image.Pt(w-s, 0), image.Pt(s, s), func(gtx layout.Context) layout.Dimensions {
				return iconButton(gtx, rm, "close", 36, 16, p.colors().fg2, p.a.th.C.BgHover, 8)
			})
			if clicked(rm) {
				for j := i; j <= len(items); j++ {
					delete(p.eds, "list."+key+"."+strconv.Itoa(j))
				}
				set(append(append([]string{}, items[:i]...), items[i+1:]...))
			}
			return layout.Dimensions{Size: image.Pt(w, s)}
		})
		f.gap(8)
	}
	f.put(0, func(gtx layout.Context) layout.Dimensions {
		btns := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
			d, c := p.button(gtx, "add."+key, "Add", popups.BtnOutline)
			if c {
				set(append(append([]string{}, items...), ""))
			}
			return d
		}}
		if o.Set {
			btns = append(btns, func(gtx layout.Context) layout.Dimensions {
				d, c := p.button(gtx, "listreset."+key, "Reset to default", popups.BtnOutline)
				if c {
					p.run("opt", func(ctx context.Context, t *taut.Taut) error { return t.ResetOption(ctx, pl.ID, o.Key) }, nil)
				}
				return d
			})
		}
		return inRow(gtx, 8, btns...)
	})
	return layout.Dimensions{Size: image.Pt(w, f.y)}
}

// codeControl is a JSON option's code box with Save.
func (p *tautPage) codeControl(gtx layout.Context, w int, key string, o taut.OptionState, set func(any)) layout.Dimensions {
	e := p.ed("code."+key, false)
	if e.Len() == 0 && !gtx.Focused(e) {
		e.SetText(prettyJSON(o.Current))
	}
	f := &flow{gtx: gtx, w: w}
	f.put(0, func(gtx layout.Context) layout.Dimensions { return p.input(gtx, e, w, gtx.Dp(140), "", true) })
	f.gap(8)
	f.put(0, func(gtx layout.Context) layout.Dimensions {
		d, c := p.button(gtx, "codesave."+key, "Save", popups.BtnOutline)
		if c {
			var v any
			if err := json.Unmarshal([]byte(e.Text()), &v); err != nil {
				p.errText, p.errFor = "Not saved: "+err.Error(), "opt"
			} else {
				set(v)
			}
		}
		return d
	})
	return layout.Dimensions{Size: image.Pt(w, f.y)}
}

// jsonEditor edits every option of a plugin as one JSON object.
func (p *tautPage) jsonEditor(gtx layout.Context, w int, pl taut.PluginInfo) layout.Dimensions {
	e := p.eds["json."+pl.ID]
	if e == nil {
		e = &widget.Editor{}
		obj := map[string]json.RawMessage{}
		for _, o := range pl.Options {
			if o.Kind.Type != "secret" {
				obj[o.Key] = o.Current
			}
		}
		b, _ := json.MarshalIndent(obj, "", "  ")
		e.SetText(string(b))
		p.eds["json."+pl.ID] = e
	}
	save := func() {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(e.Text()), &obj); err != nil {
			p.errText, p.errFor = "Not saved: "+err.Error(), "opt"
			return
		}
		cur := map[string]json.RawMessage{}
		for _, o := range pl.Options {
			if o.Kind.Type != "secret" {
				cur[o.Key] = o.Current
			}
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			if _, ok := cur[k]; !ok {
				p.errText, p.errFor = "Not saved: "+pl.Name+" has no setting “"+k+"”", "opt"
				return
			}
			keys = append(keys, k)
		}
		sort.Strings(keys)
		p.run("opt", func(ctx context.Context, t *taut.Taut) error {
			for _, k := range keys {
				var v, was any
				if err := json.Unmarshal(obj[k], &v); err != nil {
					return err
				}
				if _ = json.Unmarshal(cur[k], &was); reflect.DeepEqual(v, was) {
					continue
				}
				if err := t.SetOption(ctx, pl.ID, k, v); err != nil {
					return err
				}
			}
			return nil
		}, func() { p.jsonEdit = false })
	}
	f := &flow{gtx: gtx, w: w}
	f.put(0, func(gtx layout.Context) layout.Dimensions { return p.input(gtx, e, w, gtx.Dp(220), "", true) })
	f.gap(8)
	f.put(0, func(gtx layout.Context) layout.Dimensions {
		return inRow(gtx, 8, func(gtx layout.Context) layout.Dimensions {
			d, c := p.button(gtx, "jsonsave."+pl.ID, "Save", popups.BtnOutline)
			if c {
				save()
			}
			return d
		}, func(gtx layout.Context) layout.Dimensions {
			d, c := p.button(gtx, "jsonback", "Back to form", popups.BtnOutline)
			if c {
				p.jsonEdit, p.errText = false, ""
			}
			return d
		})
	})
	return layout.Dimensions{Size: image.Pt(w, f.y)}
}

// editorSub mounts an option's React editor (Bridge.RenderEditor).
func (p *tautPage) editorSub(gtx layout.Context, w int, t *taut.Taut, pl taut.PluginInfo, o taut.OptionState) layout.Dimensions {
	k := "editor." + pl.ID + "/" + o.Key
	s := p.subs[k]
	if s == nil {
		s = slackc.NewSub()
		p.subs[k] = s
		id, key := pl.ID, o.Key
		p.handles[k] = t.Bridge().RenderEditor(s.Root(), id, key, o.Current, func(v json.RawMessage) {
			var x any
			if json.Unmarshal(v, &x) == nil {
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					if err := t.SetOption(ctx, id, key, x); err != nil {
						p.a.Post(func() { p.errText, p.errFor = err.Error(), "opt" })
					}
				}()
			}
		})
	}
	return p.subLayout(gtx, w, s, "Loading editor…")
}

// subLayout lays out a JS-rendered subtree, or a placeholder until it arrives.
func (p *tautPage) subLayout(gtx layout.Context, w int, s *slackc.Sub, waiting string) layout.Dimensions {
	if !s.Ready() {
		return p.para(gtx, 13, 18, p.colors().fg3, waiting)
	}
	gtx.Constraints.Max.X = w
	return s.Layout(gtx)
}

// dataCard is what a plugin has stored: its own data panel, and buttons to
// clear it. A plugin with neither has no card.
func (p *tautPage) dataCard(f *flow, sp *slickPage, t *taut.Taut, pl taut.PluginInfo) {
	var rows []cardRowFn
	if pl.HasDataPanel {
		rows = append(rows, func(gtx layout.Context, w int) layout.Dimensions {
			return cardPad(gtx, w, func(gtx layout.Context, w int) layout.Dimensions {
				if !pl.Running {
					return p.para(gtx, 13, 18, p.colors().fg2, "Turn it on to see its data.")
				}
				k := "panel." + pl.ID + "." + strconv.Itoa(pl.RunID) // remount on restart
				s := p.subs[k]
				if s == nil {
					for kk, old := range p.subs {
						if strings.HasPrefix(kk, "panel."+pl.ID+".") {
							old.Close()
							delete(p.subs, kk)
						}
					}
					s = slackc.NewSub()
					p.subs[k] = s
					t.Bridge().RenderDataPanel(s.Root(), pl.ID)
				}
				return p.subLayout(gtx, w, s, "Loading…")
			})
		})
	}
	if pl.HasStorage || pl.HasCache {
		desc := pl.Name + " only has a cache, which it can rebuild."
		if pl.HasStorage {
			desc = pl.Name + " has saved data on this device."
		}
		rows = append(rows, func(gtx layout.Context, w int) layout.Dimensions {
			return sp.field(gtx, w, "Saved data", desc, "", false, func(gtx layout.Context, _ int) layout.Dimensions {
				var btns []layout.Widget
				add := func(k, label string, do func()) {
					btns = append(btns, func(gtx layout.Context) layout.Dimensions {
						d, c := p.button(gtx, k, label, popups.BtnOutline)
						if c {
							do()
						}
						return d
					})
				}
				if pl.HasCache {
					add("clearcache", p.busyLabel("cache", "Clear cache", "Clearing…"), func() {
						p.confirm("Clear "+pl.Name+" cache?", pl.Name+" will rebuild it as needed.", "Clear cache", false, func() {
							p.run("cache", func(ctx context.Context, t *taut.Taut) error { return t.ClearData(ctx, pl.ID, "cache") }, nil)
						})
					})
				}
				if pl.HasStorage {
					add("cleardata", p.busyLabel("storage", "Clear data", "Clearing…"), func() {
						p.confirm("Clear "+pl.Name+" data?", "Everything "+pl.Name+" saved on this device will be deleted.", "Clear data", true, func() {
							p.run("storage", func(ctx context.Context, t *taut.Taut) error { return t.ClearData(ctx, pl.ID, "storage") }, nil)
						})
					})
				}
				return inRow(gtx, 8, btns...)
			})
		})
	}
	if len(rows) > 0 {
		sp.card(f, "Data", "", nil, rows)
	}
}

func (p *tautPage) busyLabel(kind, idle, busy string) string {
	if p.busy == kind {
		return busy
	}
	return idle
}

func (p *tautPage) confirm(title, body, action string, danger bool, ok func()) {
	popups.Confirm(p.a, title, body, action, danger, nil, ok)
}

// importControls: Choose file… | URL field | Import URL, the button flush
// with the right edge.
func (p *tautPage) importControls(f *flow, replacing string) {
	done := func(string) {
		p.urlEd.SetText("")
		p.replace = false
	}
	for {
		ev, ok := p.urlEd.Update(p.gtxNow)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok && strings.TrimSpace(p.urlEd.Text()) != "" {
			p.importURL(replacing, done)
		}
	}
	f.put(0, func(gtx layout.Context) layout.Dimensions {
		h := gtx.Dp(28)
		d, c := p.button(gtx, "choose", "Choose file…", popups.BtnOutline)
		if c {
			p.importFile(replacing, done)
		}
		label := p.busyLabel("import", "Import URL", "Importing…")
		if replacing == "" && p.install != nil && p.install.busy {
			label = "Importing…"
		}
		call, bd := measured(gtx, func(gtx layout.Context) layout.Dimensions {
			d, c := p.button(gtx, "importurl", label, popups.BtnOutline)
			if c && strings.TrimSpace(p.urlEd.Text()) != "" {
				p.importURL(replacing, done)
			}
			return d
		})
		place(gtx, call, image.Pt(f.w-bd.Size.X, 0))
		x := d.Size.X + gtx.Dp(8)
		w := f.w - x - bd.Size.X - gtx.Dp(8)
		at(gtx, image.Pt(x, 0), image.Pt(w, h), func(gtx layout.Context) layout.Dimensions {
			return p.input(gtx, &p.urlEd, w, h, "or paste a URL to a .js file", false)
		})
		return layout.Dimensions{Size: image.Pt(f.w, h)}
	})
}

// importError is why the last import failed, under its controls.
func (p *tautPage) importError(f *flow) {
	if p.errFor == "import" && p.errText != "" {
		f.gap(8)
		f.put(0, func(gtx layout.Context) layout.Dimensions { return p.alert(gtx, p.errText) })
	}
}

// installed is a new install's end (Advanced > Install a plugin, either
// system): its page, or why it failed under the controls.
func (p *tautPage) installed(system, id string, err error) {
	p.a.Invalidate()
	if err != nil {
		p.errText, p.errFor = installErr(err), "import"
		return
	}
	p.urlEd.SetText("")
	p.errText, p.errFor = "", ""
	if id != "" && p.open != nil {
		p.open(system, id)
	}
}

func (p *tautPage) importURL(replacing string, done func(string)) {
	u := strings.TrimSpace(p.urlEd.Text())
	if replacing == "" && p.install != nil {
		p.errText, p.errFor = "", "import"
		p.install.installURL(u, p.installed)
		return
	}
	var id string
	p.run("import", func(ctx context.Context, t *taut.Taut) error {
		var err error
		if replacing == "" {
			id, err = t.InstallURL(ctx, u)
			return err
		}
		code, err := t.FetchPlugin(ctx, u)
		if err != nil {
			return err
		}
		id, err = t.Import(ctx, code, replacing)
		return err
	}, func() { done(id) })
}

func (p *tautPage) importFile(replacing string, done func(string)) {
	if replacing == "" && p.install != nil {
		p.errText, p.errFor = "", "import"
		p.install.installFile(p.installed)
		return
	}
	a := p.a
	go func() {
		files, err := a.pickFiles(".js,.mjs", false)
		if err != nil || len(files) == 0 {
			if err != nil {
				a.Post(func() { p.errText, p.errFor = err.Error(), "import" })
			}
			return
		}
		code := files[0].Data
		a.Post(func() {
			var id string
			p.run("import", func(ctx context.Context, t *taut.Taut) error {
				var err error
				id, err = t.Import(ctx, code, replacing)
				return err
			}, func() { done(id) })
		})
	}()
}

// ---- Advanced, About ----

// editorBar is Taut's DocumentEditor bar: an outline small save button
// (off until there are changes), Discard while there are,
// and "Unsaved changes" / "Saved" at the right.
func (p *tautPage) editorBar(f *flow, k, saveLabel string, dirty bool, save, discard func()) {
	cl := p.colors()
	f.put(0, func(gtx layout.Context) layout.Dimensions {
		x := 0
		add := func(k, label string, enabled bool, do func()) {
			d := at(gtx, image.Pt(x, 0), image.Pt(1<<20, gtx.Dp(28)), func(gtx layout.Context) layout.Dimensions {
				b := p.btn(k)
				kind := popups.BtnOutline
				if !enabled || p.busy != "" {
					kind = popups.BtnDisabled
				}
				hit := b.Clicked(gtx)
				d := popups.Button(gtx, p.a.th, b, kind, popups.BtnSmall, label, "", 0)
				if hit && kind != popups.BtnDisabled {
					do()
				}
				return d
			})
			x += d.Size.X + gtx.Dp(8)
		}
		label := saveLabel
		if p.busy == k {
			label = "Saving..."
		}
		add("save."+k, label, dirty, save)
		if dirty {
			add("discard."+k, "Discard", true, discard)
		}
		st := "Saved"
		if dirty {
			st = "Unsaved changes"
		}
		sw := p.a.th.Measure(gtx, 13, theme.Regular, st)
		at(gtx, image.Pt(f.w-sw, 0), image.Pt(sw+2, gtx.Dp(28)), func(gtx layout.Context) layout.Dimensions {
			return vcenter(gtx, gtx.Dp(28), func(gtx layout.Context) layout.Dimensions {
				return p.label(gtx, 13, theme.Regular, cl.fg3, st)
			})
		})
		return layout.Dimensions{Size: image.Pt(f.w, gtx.Dp(28))}
	})
}

// navRow is one of Taut's .taut-settings__nav rows: a 16px icon in the
// 17px lead column (content-sec), the name (700, 20px line) with its
// description on the same baseline after an 8px gap (13px/18,
// content-sec, clipped), and a caret at the right (content-ter); the row
// button pads 6px 4px, gap 8, radius 6, surf-ter on hover.
func (p *tautPage) navRow(gtx layout.Context, k, icon, label, desc string) (layout.Dimensions, bool) {
	cl := p.colors()
	b := p.btn(k)
	w := gtx.Constraints.Max.X
	h := gtx.Dp(6 + 20 + 6)
	d := clickArea(gtx, b, func(gtx layout.Context, s image.Point, hov bool) {
		if hov {
			theme.RRect(gtx, image.Rectangle{Max: s}, gtx.Dp(6), cl.hover)
		}
	}, func(gtx layout.Context) layout.Dimensions {
		i16 := gtx.Dp(16)
		x := gtx.Dp(4)
		at(gtx, image.Pt(x, (h-i16)/2), image.Pt(i16, i16), func(gtx layout.Context) layout.Dimensions {
			return icons.Get(icon)(gtx, 16, cl.fg2)
		})
		x += gtx.Dp(17 + 8)
		right := w - gtx.Dp(4) - i16
		nw := min(p.a.th.Measure(gtx, 15, theme.Bold, label), right-gtx.Dp(8)-x)
		at(gtx, image.Pt(x, gtx.Dp(6)), image.Pt(nw+2, gtx.Dp(20)), func(gtx layout.Context) layout.Dimensions {
			return p.label(gtx, 15, theme.Bold, cl.fg, label)
		})
		// a 13/18 line on the 15/20 name's baseline sits 2px lower
		if dx := x + nw + gtx.Dp(8); desc != "" && right-gtx.Dp(8) > dx {
			at(gtx, image.Pt(dx, gtx.Dp(6+2)), image.Pt(right-gtx.Dp(8)-dx, gtx.Dp(18)), func(gtx layout.Context) layout.Dimensions {
				return p.a.th.Layout(gtx, theme.TextStyle{Size: 13, LineHeight: 18, Color: cl.fg2, MaxLines: 1}, desc)
			})
		}
		at(gtx, image.Pt(right, (h-i16)/2), image.Pt(i16, i16), func(gtx layout.Context) layout.Dimensions {
			return icons.Get("caret-right")(gtx, 16, cl.fg3)
		})
		return layout.Dimensions{Size: image.Pt(w, h)}
	})
	return d, clicked(b)
}

// revealFile shows a file in the system's file manager (tests swap it).
var revealFile = openurl.Reveal

// advancedScreen installs a plugin from a file or a URL, and edits
// plugins.json, the settings of both systems' plugins.
func (p *tautPage) advancedScreen(f *flow, t *taut.Taut) {
	cl := p.colors()
	a := p.a
	conf := t.Config()
	p.subScreen(f, "Advanced", "Plugins")
	// why nothing runs or saves, when that's the case
	var alerts []string
	if e := t.Settings().RuntimeError; e != "" {
		alerts = append(alerts, "Plugins can't run: "+e)
	}
	if err := conf.Err(); err != nil {
		alerts = append(alerts, "Can't read "+pluginconf.FileName+": "+err.Error()+". Fix it below; until then plugins keep the settings they had.")
	}
	if s := a.Slick(); s != nil {
		if e := s.Settings().ConfigError; e != "" {
			alerts = append(alerts, "Can't read Slick's settings.json (its themes and workspaces): "+e)
		}
	}
	for _, m := range alerts {
		f.put(0, func(gtx layout.Context) layout.Dimensions { return p.alert(gtx, m) })
		f.gap(8)
	}
	if len(alerts) > 0 {
		f.gap(12)
	}

	heading := func(title string, action layout.Widget) {
		f.put(0, func(gtx layout.Context) layout.Dimensions {
			h := gtx.Dp(28)
			at(gtx, image.Point{}, image.Pt(f.w, h), func(gtx layout.Context) layout.Dimensions {
				return vcenter(gtx, h, func(gtx layout.Context) layout.Dimensions { return p.label(gtx, 15, theme.Bold, cl.fg, title) })
			})
			if action != nil {
				call, d := measured(gtx, action)
				place(gtx, call, image.Pt(f.w-d.Size.X, (h-d.Size.Y)/2))
			}
			return layout.Dimensions{Size: image.Pt(f.w, h)}
		})
		f.gap(4)
	}
	heading("Install a plugin", nil)
	f.put(0, func(gtx layout.Context) layout.Dimensions { return p.para(gtx, 13, 18, cl.fg2, pluginTrust) })
	f.gap(10)
	p.importControls(f, "")
	p.importError(f)
	f.gap(22)

	heading("Plugin configuration", func(gtx layout.Context) layout.Dimensions {
		d, c := p.button(gtx, "cfg.show", "Show file", popups.BtnOutline)
		if c {
			go func() {
				err := conf.Ensure()
				if err == nil {
					err = revealFile(conf.Path())
				}
				if err != nil {
					a.Post(func() { popups.FailedToast(a, "plugins: show "+pluginconf.FileName, err) })
				}
			}()
		}
		return d
	})
	f.put(0, func(gtx layout.Context) layout.Dimensions {
		return p.mrkdwn(gtx, "cfg.note", "Saved to `"+conf.Path()+"`", true, cl.fg2)
	})
	f.gap(10)
	c := &p.cfg
	if p.busy != "cfg" { // a save under way isn't a change made elsewhere
		c.follow(conf)
	}
	f.put(0, func(gtx layout.Context) layout.Dimensions { return p.input(gtx, &c.ed, f.w, gtx.Dp(300), "", true) })
	f.gap(8)
	if c.stale {
		f.put(0, func(gtx layout.Context) layout.Dimensions {
			return p.para(gtx, 13, 18, cl.imp, "Changed elsewhere — Discard to reload or Save to overwrite.")
		})
		f.gap(8)
	}
	if p.errFor == "cfg" && p.errText != "" {
		f.put(0, func(gtx layout.Context) layout.Dimensions { return p.alert(gtx, "Not saved: "+p.errText) })
		f.gap(8)
	}
	p.editorBar(f, "cfg", "Save "+pluginconf.FileName, c.dirty(), p.saveConfig, func() {
		c.set(conf.Text())
		p.errText, p.errFor = "", ""
	})
}

// saveConfig saves the plugins.json box and applies it to both systems.
func (p *tautPage) saveConfig() {
	c, a := &p.cfg, p.a
	typed := c.ed.Text()
	p.run("cfg", func(ctx context.Context, t *taut.Taut) error {
		sl := a.Slick()
		err := t.Config().Replace([]byte(typed), func(system, id string) bool {
			if system == pluginconf.Taut {
				return t.Installed(id)
			}
			return sl != nil && sl.Installed(id)
		})
		if err != nil {
			return err
		}
		if err := t.ReloadConfig(ctx); err != nil {
			log.Printf("taut: %s: %v", pluginconf.FileName, err)
		}
		if sl != nil {
			sl.ReloadConfig(ctx)
		}
		return nil
	}, func() {
		if t := a.Taut(); t != nil && c.ed.Text() == typed { // else the edit goes on
			c.set(t.Config().Text())
		}
	})
}

// aboutScreen is Plugins > About: how Clack runs Taut's and Slick's
// plugins, and who made them.
func (p *tautPage) aboutScreen(f *flow) {
	sp := p.cards
	cl := sp.colors()
	p.subScreen(f, "About", "Plugins")
	linkField := func(key, label, desc string, more func(gtx layout.Context, w int) layout.Dimensions) cardRowFn {
		return func(gtx layout.Context, w int) layout.Dimensions {
			return cardPad(gtx, w, func(gtx layout.Context, w int) layout.Dimensions {
				f := &flow{gtx: gtx, w: w}
				f.put(0, func(gtx layout.Context) layout.Dimensions {
					return p.a.th.Layout(gtx, theme.TextStyle{Size: 15, LineHeight: 22, Weight: theme.Bold, Color: cl.pry, Wrap: text.WrapWords}, label)
				})
				f.put(0, func(gtx layout.Context) layout.Dimensions { return p.mrkdwn(gtx, key, desc, true, cl.sec) })
				if more != nil {
					f.put(0, func(gtx layout.Context) layout.Dimensions { return more(gtx, w) })
				}
				return layout.Dimensions{Size: image.Pt(w, f.y)}
			})
		}
	}
	sp.card(f, "How plugins work", "", nil, []cardRowFn{
		func(gtx layout.Context, w int) layout.Dimensions { return cardPad(gtx, w, p.pipeline) },
		linkField("about.how", "No Electron, no patching Slack", aboutHow, nil),
	})
	cr := p.a.credits()
	who := func(name string) string { return cr.mention(creditPerson{Name: name}) }
	sp.card(f, "Credits", "", nil, []cardRowFn{
		linkField("about.built", "Built on Taut & Slick", "Made possible by "+tautLink+" by "+who("Jeremy")+" and "+slickLink+" by "+who("Rowan")+".", nil),
		linkField("about.people", "Plugin contributors", "Thank you to everyone who built Taut, Slick, and their plugins.", func(gtx layout.Context, w int) layout.Dimensions {
			f := &flow{gtx: gtx, w: w}
			f.gap(10)
			f.put(0, func(gtx layout.Context) layout.Dimensions { return p.creditChips(gtx, w, cr, p.contributors(cr)) })
			f.gap(12)
			f.put(0, func(gtx layout.Context) layout.Dimensions { return p.mrkdwn(gtx, "about.all", aboutAll, true, cl.sec) })
			return layout.Dimensions{Size: image.Pt(w, f.y)}
		}),
	})
}

const (
	tautLink  = "<https://github.com/jeremy46231/taut|Taut>"
	slickLink = "<https://github.com/3kh0/slick|Slick>"
	aboutHow  = "Clack runs " + tautLink + " and " + slickLink + " plugins directly in its built-in JavaScript engine and renders patched Slack components and Custom CSS natively."
	aboutAll  = "<https://github.com/jeremy46231/taut/graphs/contributors?all=1|Taut contributors> · <https://github.com/3kh0/slick/graphs/contributors|Slick contributors>"
)

// contributors is everyone About credits: the library's plugins' authors
// and the installed ones'.
func (p *tautPage) contributors(cr creditResolver) []creditPerson {
	var entries []pluginlib.Entry
	if lib := p.a.pluginLib(); lib != nil {
		if ix := lib.Cached(); ix != nil {
			entries = ix.Plugins
		}
	}
	return cr.contributors(entries, p.a.installedPeople())
}

// pipeline is how a plugin gets on screen, in three steps.
func (p *tautPage) pipeline(gtx layout.Context, w int) layout.Dimensions {
	cl := p.cards.colors()
	arrow, gap := gtx.Dp(14), gtx.Dp(8)
	bw := (w - 2*(arrow+2*gap)) / 3
	h := gtx.Dp(11 + 18 + 2 + 16 + 11)
	x := 0
	for i, st := range []struct{ icon, title, note string }{
		{"code", "Taut / Slick .js", "Unmodified plugin"}, {"plug", "Clack JS engine", "Compatibility layer"}, {"clack-logo", "Native Clack UI", "No Electron"},
	} {
		if i > 0 {
			at(gtx, image.Pt(x+gap, (h-arrow)/2), image.Pt(arrow, arrow), func(gtx layout.Context) layout.Dimensions {
				return icons.Get("forward")(gtx, 14, cl.ter)
			})
			x += arrow + 2*gap
		}
		at(gtx, image.Pt(x, 0), image.Pt(bw, h), func(gtx layout.Context) layout.Dimensions {
			r := image.Rect(0, 0, bw, h)
			theme.RRect(gtx, r, gtx.Dp(8), cl.surf)
			theme.Border(gtx, r, gtx.Dp(8), gtx.Dp(1), cl.otlTer)
			pad, s := gtx.Dp(11), gtx.Dp(14)
			at(gtx, image.Pt(pad, pad+(gtx.Dp(18)-s)/2), image.Pt(s, s), func(gtx layout.Context) layout.Dimensions {
				return icons.Get(st.icon)(gtx, 14, cl.hgl)
			})
			tx := pad + s + gtx.Dp(6)
			at(gtx, image.Pt(tx, pad), image.Pt(bw-tx-gtx.Dp(4), gtx.Dp(18)), func(gtx layout.Context) layout.Dimensions {
				return vcenter(gtx, gtx.Dp(18), func(gtx layout.Context) layout.Dimensions { return p.label(gtx, 13, theme.Bold, cl.pry, st.title) })
			})
			at(gtx, image.Pt(pad, pad+gtx.Dp(20)), image.Pt(bw-2*pad, gtx.Dp(16)), func(gtx layout.Context) layout.Dimensions {
				return vcenter(gtx, gtx.Dp(16), func(gtx layout.Context) layout.Dimensions { return p.label(gtx, 12, theme.Regular, cl.sec, st.note) })
			})
			return layout.Dimensions{Size: r.Max}
		})
		x += bw
	}
	return layout.Dimensions{Size: image.Pt(w, h)}
}

// creditChips are the contributors as pills: a Slack member in a mention's
// blue, which opens their profile, anyone else on the plain surface, which
// opens their page.
func (p *tautPage) creditChips(gtx layout.Context, w int, cr creditResolver, people []creditPerson) layout.Dimensions {
	th, cl := p.a.th, p.cards.colors()
	mentionBg := theme.Over(hex8(0x36c5f021), cl.base)
	if th.Dark {
		mentionBg = theme.Over(hex8(0x03669640), cl.base)
	}
	h, gap, padX := gtx.Dp(22), gtx.Dp(6), gtx.Dp(7)
	x, y := 0, 0
	for _, person := range people {
		url, kind := cr.page(person)
		id := cr.id(person)
		label := person.Name
		bg, fg := cl.surf, cl.pry
		hoverBg, hoverFg := cl.popLine, cl.hgl
		if member := kind == creditSlack || id != ""; member {
			label = "@" + label
			bg, fg = mentionBg, cl.hgl
			hoverBg = theme.Over(theme.WithAlpha(cl.hgl, 0x38), cl.base)
		}
		b := p.btn("credit." + label)
		opens := id != "" || url != ""
		if b.Hovered() && opens {
			bg, fg = hoverBg, hoverFg
		}
		tw := min(th.Measure(gtx, 13, theme.Regular, label), w-2*padX)
		cw := tw + 2*padX
		if x > 0 && x+cw > w {
			x, y = 0, y+h+gap
		}
		chip := func(gtx layout.Context) layout.Dimensions {
			theme.RRect(gtx, image.Rect(0, 0, cw, h), gtx.Dp(5), bg)
			at(gtx, image.Pt(padX, 0), image.Pt(tw+2, h), func(gtx layout.Context) layout.Dimensions {
				return vcenter(gtx, h, func(gtx layout.Context) layout.Dimensions { return p.label(gtx, 13, theme.Regular, fg, label) })
			})
			return layout.Dimensions{Size: image.Pt(cw, h)}
		}
		at(gtx, image.Pt(x, y), image.Pt(cw, h), func(gtx layout.Context) layout.Dimensions {
			if !opens {
				return chip(gtx)
			}
			return clickArea(gtx, b, nil, chip)
		})
		if clicked(b) {
			if id != "" {
				p.a.OpenProfile(p.a.PointerPos(), id)
			} else {
				openURL(url)
			}
		}
		x += cw + gap
	}
	return layout.Dimensions{Size: image.Pt(w, y+h)}
}

// ---- helpers ----

func appVersion() string {
	if v := buildVersion; v != "" {
		return v
	}
	return "dev"
}

// buildVersion is set by cmd/clack (SetVersion).
var buildVersion string

// SetVersion records the build version (shown in Preferences > Clack).
func SetVersion(v string) { buildVersion = v }

// plainMrkdwn flattens a mrkdwn description to one plain line.
func plainMrkdwn(s string) string {
	if s == "" {
		return ""
	}
	t := richtext.PlainText(richtext.Doc{Blocks: richtext.FromMrkdwn(plainNames{}, s)})
	return strings.Join(strings.Fields(t), " ")
}

func jsonScalar(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n float64
	if json.Unmarshal(raw, &n) == nil {
		return strconv.FormatFloat(n, 'f', -1, 64)
	}
	return strings.TrimSpace(string(raw))
}

func prettyJSON(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

func rangeText(min, max *float64) string {
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	switch {
	case min != nil && max != nil:
		return f(*min) + " to " + f(*max)
	case min != nil:
		return f(*min) + " or more"
	case max != nil:
		return f(*max) + " or less"
	}
	return ""
}

// parseHexColor reads #rgb / #rrggbb (transparent when invalid).
func parseHexColor(s string) color.NRGBA {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return color.NRGBA{}
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return color.NRGBA{}
	}
	return rgbT(uint32(v))
}
