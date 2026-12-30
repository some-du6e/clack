package blockkit

import (
	"context"
	"image"
	"sort"
	"sync"
	"time"

	"gioui.org/layout"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// AppDM is an app's DM: Slack shows its tabs (Home when the app has an
// App Home, Messages, About, and Tasks for an agent app that turns its
// Tasks tab on) instead of the channel tab bar.
//
// Slack opens it with conversations.info {return_app_home: true} (tab
// flags + the published home view), tells the app which tab is open
// with apps.home.dispatchOpenEvent (the app usually answers with a fresh
// views.publish, which arrives on RTM as view_opened type home), and
// fills About from apps.profile.get.
type AppDM struct {
	h       Host
	ch      string
	user    core.User
	home    core.AppHome
	known   bool // app_home loaded
	tab     string
	tabs    [4]tap
	surf    *Surface
	list    layout.List
	about   *core.AppProfile
	aboutV  *textView
	asking  bool              // About's profile is being fetched
	retryAt time.Time         // when a failed load may run again
	page    *popups.AboutPage // the About page (agent_about_page)
	loading bool
	opened  map[string]bool
	// cardWait: the app profile the Tasks tab's rule reads is being
	// fetched (AppCardOf)
	cardWait bool
}

// dmKey is an app DM per session: the core it reads (a new session, or
// a test's next App in the same process, gets its own) and the DM.
type dmKey struct {
	c  *core.App
	ch string
}

var (
	dmsMu sync.Mutex
	dms   = map[dmKey]*AppDM{}
	notDM = map[dmKey]bool{} // conversations known not to be app DMs
)

// AppDMFor returns the app DM state for conversation ch, or nil when ch
// isn't a DM with an app (or isn't known to be one yet).
func AppDMFor(h Host, ch string) *AppDM {
	c := h.Core()
	if c == nil {
		return nil
	}
	k := dmKey{c, ch}
	dmsMu.Lock()
	d, no := dms[k], notDM[k]
	dmsMu.Unlock()
	if d != nil {
		if !d.known && !d.retryAt.IsZero() && time.Now().After(d.retryAt) {
			d.load() // the first read failed (a boot offline): Home and About would stay missing
		}
		return d.ready()
	}
	if no {
		return nil
	}
	cv, ok := c.Conv(ch)
	if !ok {
		return nil
	}
	if cv.Kind != "im" || cv.User == "" || cv.User == "USLACKBOT" {
		dmsMu.Lock()
		notDM[k] = true
		dmsMu.Unlock()
		return nil
	}
	u, ok := c.User(cv.User)
	if !ok {
		return nil
	}
	if !u.IsBot {
		dmsMu.Lock()
		notDM[k] = true
		dmsMu.Unlock()
		return nil
	}
	d = &AppDM{h: h, ch: ch, user: u, tab: "messages", opened: map[string]bool{}}
	d.list.Axis = layout.Vertical
	dmsMu.Lock()
	dms[k] = d
	dmsMu.Unlock()
	d.load()
	return d.ready()
}

func (d *AppDM) ready() *AppDM {
	if !d.known {
		return nil
	}
	return d
}

// appHomeRetry is the wait after a failed App Home read.
const appHomeRetry = 30 * time.Second

func (d *AppDM) load() {
	if d.loading {
		return
	}
	d.loading = true
	ch := d.ch
	run(d.h, 15*time.Second, func(ctx context.Context) (struct {
		h core.AppHome
		v *core.View
	}, error) {
		var r struct {
			h core.AppHome
			v *core.View
		}
		var err error
		r.h, r.v, err = d.h.Core().Interactive().AppHome(ctx, ch)
		return r, err
	}, func(r struct {
		h core.AppHome
		v *core.View
	}, err error) {
		d.loading, d.retryAt = false, time.Time{}
		if err != nil {
			d.retryAt = time.Now().Add(appHomeRetry)
		}
		if err != nil || r.h.AppID == "" {
			return
		}
		d.home, d.known = r.h, true
		if r.v != nil {
			d.surf = newSurface(d.h, r.v)
		}
		// the tab Slack opens from the sidebar (no tab asked for)
		d.tab = initialTab("", d.home.MessagesTab, d.home.HomeTab)
		d.dispatchOpen(d.tab)
		d.h.Invalidate()
	})
}

// homeUpdated applies a realtime home view to the session c's DM ch.
func homeUpdated(c *core.App, ch string, v *core.View) {
	dmsMu.Lock()
	d := dms[dmKey{c, ch}]
	dmsMu.Unlock()
	if d == nil || v == nil {
		return
	}
	if d.surf != nil && d.surf.view.ID == v.ID {
		d.surf.set(v, true)
	} else {
		d.surf = newSurface(d.h, v)
	}
	d.home.HomeTab = true
	d.h.Invalidate()
}

// initialTab is Slack's app tab resolver (module HKzj): the tab asked
// for ("home", "about", "" / "messages"), falling back to Home or About
// when the Messages tab is off, and to Messages or About when Home is.
// A sidebar click asks for none; deep links from an app id ask for Home.
func initialTab(want string, messages, home bool) string {
	n := ""
	switch want {
	case "home", "app":
		n = "home"
	case "about":
		n = "about"
	}
	if !messages && n == "" {
		if home {
			return "home"
		}
		return "about"
	}
	if !home && n == "home" {
		if messages {
			return "messages"
		}
		return "about"
	}
	if n == "" {
		return "messages"
	}
	return n
}

// OpenTab opens the tab a deep link asks for (Slack's
// deepLinkFromAppIdToApp: "home" unless the link names one).
func (d *AppDM) OpenTab(want string) { d.SetTab(initialTab(want, d.home.MessagesTab, d.home.HomeTab)) }

// Tabs lists the DM's tabs in Slack's order (getSortedStaticTabs over
// 3HCD's s3: AppHome, Channel, AppSessions, AppAbout, App3pAgentTasks):
// Home and Messages when the app enables them, About, then Tasks when
// L1V2's rule shows it (core.AgentTasksTab). The agent DM's Sessions tab
// (agentic_ia_agent_dm_sessions_tab) isn't in Clack.
func (d *AppDM) Tabs() []string {
	var out []string
	if d.home.HomeTab {
		out = append(out, "home")
	}
	if d.home.MessagesTab {
		out = append(out, "messages")
	}
	out = append(out, "about")
	if d.tasksTab() {
		out = append(out, "tasks")
	}
	return out
}

// tasksTab is L1V2's App3pAgentTasks entry for this DM. Until the app's
// profile is in (is_agent_app, is_shown_as_agent) it reads as off and
// the profile is fetched.
func (d *AppDM) tasksTab() bool {
	c := d.h.Core()
	if c == nil {
		return false
	}
	shown, pending := c.AgentTasksTab(d.ch, d.home)
	if pending && !d.cardWait {
		d.cardWait = true
		user := d.user.ID
		run(d.h, 15*time.Second, func(ctx context.Context) (core.AppCard, error) {
			return c.AppCardOf(ctx, user, "")
		}, func(core.AppCard, error) {
			d.cardWait = false
			d.h.Invalidate()
		})
	}
	return shown
}

// Tab is the open tab: "home", "messages", "about" or "tasks" (the
// agent's Tasks tab, which the ui root draws: views.AgentTasks). A Tasks
// tab that went away (its rule no longer holds) falls back to the tab
// Slack opens.
func (d *AppDM) Tab() string {
	if d.tab == "tasks" && !d.tasksTab() {
		d.tab = initialTab("", d.home.MessagesTab, d.home.HomeTab)
		d.dispatchOpen(d.tab)
	}
	return d.tab
}

// ReadOnly reports whether the Messages tab is read-only (Slack replaces
// the composer with "Sending messages to this app has been turned off.").
func (d *AppDM) ReadOnly() bool { return d.home.MessagesTab && d.home.MessagesRO }

// SetTab opens a tab (and tells the app, like Slack).
func (d *AppDM) SetTab(t string) {
	if d.tab == t {
		return
	}
	d.tab = t
	d.dispatchOpen(t)
	d.h.Invalidate()
}

// dispatchOpen tells the app a tab opened (apps.home.dispatchOpenEvent:
// the app gets app_home_opened) or loads About.
func (d *AppDM) dispatchOpen(t string) {
	switch t {
	case "home", "messages":
		ch, tab, team := d.ch, t, d.home.AppInstalledTeamID
		ix := d.h.Core().Interactive()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = ix.HomeOpened(ctx, ch, tab, team)
		}()
	case "about":
		if !d.aboutPage() {
			d.loadAbout()
		}
	}
}

// aboutPage is BaseAppSpace's choice (2Fle): with agent_about_page on and
// the app's id, the About tab is Slack's About page
// (popups.AboutPage); otherwise the older layout (layoutAbout).
func (d *AppDM) aboutPage() bool {
	c := d.h.Core()
	return c != nil && c.AgentAboutPage() && d.home.AppID != ""
}

// AboutPage is the About tab's About page, nil when the tab draws the
// older layout.
func (d *AppDM) AboutPage() *popups.AboutPage {
	if !d.aboutPage() {
		return nil
	}
	if d.page == nil || d.page.AppID() != d.home.AppID {
		d.page = popups.NewAboutPage(d.h, d.home.AppID, d.user.ID)
	}
	return d.page
}

var tabLabel = map[string]string{"home": "Home", "messages": "Messages", "about": "About", "tasks": "Tasks"}

// tabIcon is useTabIconProps' icon per tab (X2Ko: App3pAgentTasks is
// ai-workflow, Clack's "workflow"); the open tab's is the -filled one
// (useFilledIcon), as the channel tab bar draws it (tabContent).
var tabIcon = map[string]string{"home": "home", "messages": "threads", "about": "info", "tasks": "workflow"}

// tabIconFor is the tab's icon, filled while it is open, as the channel
// tab bar's tabContent does: Messages' bubble is messages-filled, the
// others their -filled twin (home-filled, info-filled, workflow-filled).
func tabIconFor(t string, open bool) string {
	name := tabIcon[t]
	switch {
	case !open:
		return name
	case t == "messages":
		return "messages-filled"
	case icons.Has(name + "-filled"):
		return name + "-filled"
	}
	return name
}

// LayoutTabs draws the tab bar (Slack's channel tabs look: 13/700,
// 16px icon, 2px aubergine underline on the open tab).
func (d *AppDM) LayoutTabs(gtx C) D {
	drain()
	th := d.h.Theme()
	cl := colorsOf(th)
	sz := gtx.Constraints.Max
	x := dp(gtx, 16)
	for i, t := range d.Tabs() {
		if i >= len(d.tabs) {
			break
		}
		tp := &d.tabs[i]
		if tp.clicked(gtx, d.h) {
			d.SetTab(t)
		}
		lbl := tabLabel[t]
		lw := measure(gtx, th, 13, theme.Bold, lbl)
		w := dp(gtx, 8) + dp(gtx, 16) + dp(gtx, 4) + lw + dp(gtx, 8)
		cur := t == d.tab
		at(gtx, image.Pt(x, 0), func(gtx C) D {
			if tp.g.Hovered() && !cur {
				rrect(gtx, image.Rect(0, dp(gtx, 5), w, sz.Y-dp(gtx, 5)), dp(gtx, 6), th.C.BgHover)
			}
			if cur {
				rrect(gtx, image.Rect(0, sz.Y-dp(gtx, 2), w, sz.Y), 0, th.C.Accent)
			}
			col := th.C.FgMuted
			if cur {
				col = th.C.Fg
			}
			at(gtx, image.Pt(dp(gtx, 8), (sz.Y-dp(gtx, 16))/2), func(gtx C) D { return icon(gtx, tabIconFor(t, cur), 16, col) })
			at(gtx, image.Pt(dp(gtx, 28), 0), func(gtx C) D {
				return vcenter(gtx, sz.Y, func(gtx C) D { return label(gtx, th, 13, theme.Bold, col, lbl) })
			})
			tp.add(gtx, image.Pt(w, sz.Y))
			return D{}
		})
		x += w + dp(gtx, 4)
	}
	_ = cl
	return D{Size: sz}
}

// LayoutBody draws the Home or About tab (Messages is the ui root's
// conversation view).
func (d *AppDM) LayoutBody(gtx C) D {
	drain()
	sz := gtx.Constraints.Max
	th := d.h.Theme()
	rrect(gtx, image.Rectangle{Max: sz}, 0, th.C.Bg)
	gtx.Constraints = layout.Exact(sz)
	switch d.tab {
	case "home":
		if d.surf == nil {
			return d.empty(gtx, "This app hasn't set up its Home tab yet.")
		}
		return d.list.Layout(gtx, 1, func(gtx C, _ int) D {
			w := min(sz.X-dp(gtx, 40), dp(gtx, 1000))
			// Slack: blocks at (24, 31) under the tabs, 969 wide at 1440 (45
			// right), the fidelity audit's header-first Home (2026-11-08).
			// The blocks' box (.p-app_home__blockkit, flow-root, padding-top
			// 0 in a channel tab) starts 24 down: the first block's own top
			// margin is inside it (Surface.Layout), so that Home's header
			// stays where Clack drew it, 31 + 4 + 4 (the old first gap and
			// the header's first margin), now 24 + its 1em.
			return layout.Inset{Left: unit.Dp(24), Right: unit.Dp(45), Top: unit.Dp(24), Bottom: unit.Dp(24)}.Layout(gtx, func(gtx C) D {
				gtx.Constraints = layout.Constraints{Max: image.Pt(w, 1<<20)}
				return d.surf.Layout(gtx)
			})
		})
	case "about":
		if p := d.AboutPage(); p != nil {
			return p.Layout(gtx)
		}
		if d.about == nil {
			d.loadAbout() // the experiment turned off while About was open
		}
		return d.list.Layout(gtx, 1, func(gtx C, _ int) D { return d.layoutAbout(gtx, sz.X) })
	}
	return D{Size: sz}
}

func (d *AppDM) empty(gtx C, msg string) D {
	th := d.h.Theme()
	cl := colorsOf(th)
	sz := gtx.Constraints.Max
	w := measure(gtx, th, 15, theme.Regular, msg)
	at(gtx, image.Pt((sz.X-w)/2, sz.Y/3), func(gtx C) D { return label(gtx, th, 15, theme.Regular, cl.Text2, msg) })
	return D{Size: sz}
}

func (d *AppDM) loadAbout() {
	if d.about != nil || d.asking { // the About tab asks on every frame until it's here
		return
	}
	d.asking = true
	bot, app := "", d.home.AppID
	if c := d.h.Core(); c != nil {
		if u, ok := c.User(d.user.ID); ok {
			d.user = u
		}
	}
	ix := d.h.Core().Interactive()
	run(d.h, 15*time.Second, func(ctx context.Context) (core.AppProfile, error) {
		return ix.AppProfileOf(ctx, bot, app)
	}, func(p core.AppProfile, err error) {
		d.asking = false
		if err != nil {
			p = core.AppProfile{Name: firstNonEmpty(d.user.RealName, d.user.Name)}
		}
		sort.Slice(p.Commands, func(i, j int) bool { return p.Commands[i].Name < p.Commands[j].Name })
		d.about = &p
		if p.LongDesc != "" {
			d.aboutV = newTextView(d.h, Text{Type: "mrkdwn", Text: p.LongDesc})
		}
		d.h.Invalidate()
	})
}

// layoutAbout: the app's icon, name with the APP tag, description,
// long description, slash commands and links.
func (d *AppDM) layoutAbout(gtx C, w int) D {
	th := d.h.Theme()
	cl := colorsOf(th)
	p := d.about
	x := dp(gtx, 20)
	cw := min(w-2*x, dp(gtx, 720))
	y := dp(gtx, 24)
	name := firstNonEmpty(d.user.RealName, d.user.Name)
	desc, icon := "", d.user.Avatar192
	if p != nil {
		name = firstNonEmpty(p.Name, name)
		desc = p.Desc
		icon = firstNonEmpty(p.Icon, icon)
	}
	is := dp(gtx, 72)
	if img, ok := d.h.Images().Get(icon, is); ok {
		at(gtx, image.Pt(x, y), func(gtx C) D { return theme.Image(gtx, img, image.Pt(is, is), dp(gtx, 12)) })
	} else {
		at(gtx, image.Pt(x, y), func(gtx C) D { return th.Placeholder(gtx, image.Pt(is, is), dp(gtx, 12)) })
	}
	tx := x + is + dp(gtx, 16)
	at(gtx, image.Pt(tx, y+dp(gtx, 8)), func(gtx C) D {
		dd := label(gtx, th, 22, theme.Black, cl.Text, name)
		at(gtx, image.Pt(dd.Size.X+dp(gtx, 8), dp(gtx, 6)), func(gtx C) D { return popups.Tag(gtx, th, "APP", false, false) })
		return dd
	})
	headH := is
	if desc != "" {
		dd := at(gtx, image.Pt(tx, y+dp(gtx, 42)), func(gtx C) D {
			gtx.Constraints = layout.Constraints{Max: image.Pt(cw-is-dp(gtx, 16), 1<<20)}
			return para(gtx, th, 15, 22, theme.Regular, cl.Text2, desc)
		})
		headH = max(headH, dp(gtx, 42)+dd.Size.Y)
	}
	y += headH + dp(gtx, 24)
	if p == nil {
		s := dp(gtx, 24)
		at(gtx, image.Pt(x, y), func(gtx C) D { spinner(gtx, s, cl.Text2); return D{} })
		return D{Size: image.Pt(w, y+s+dp(gtx, 24))}
	}
	section := func(title string) {
		at(gtx, image.Pt(x, y), func(gtx C) D { return label(gtx, th, 15, theme.Bold, cl.Text, title) })
		y += dp(gtx, 28)
	}
	if d.aboutV != nil {
		section("Description")
		dd := at(gtx, image.Pt(x, y), func(gtx C) D {
			return D{Size: image.Pt(cw, d.aboutV.layout(gtx, cw, cl.Text))}
		})
		y += dd.Size.Y + dp(gtx, 20)
	}
	if len(p.Commands) > 0 {
		section("Slash commands")
		for _, c := range p.Commands {
			at(gtx, image.Pt(x, y), func(gtx C) D {
				dd := label(gtx, th, 15, theme.Bold, cl.Text, c.Name+" "+c.Usage)
				if c.Desc != "" {
					at(gtx, image.Pt(0, dp(gtx, 22)), func(gtx C) D { return label(gtx, th, 13, theme.Regular, cl.Text2, c.Desc) })
				}
				return dd
			})
			y += dp(gtx, 44)
		}
		y += dp(gtx, 8)
	}
	links := [][2]string{{"Website", p.URL}, {"Support", p.SupportURL}, {"Privacy policy", p.PrivacyURL}}
	for _, l := range links {
		if l[1] == "" {
			continue
		}
		l := l
		at(gtx, image.Pt(x, y), func(gtx C) D {
			t := linkTaps[l[1]]
			if t == nil {
				t = &tap{}
				linkTaps[l[1]] = t
			}
			if t.clicked(gtx, d.h) {
				openURL(l[1])
			}
			dd := label(gtx, th, 15, theme.Regular, cl.Link, l[0])
			t.add(gtx, dd.Size)
			return dd
		})
		y += dp(gtx, 26)
	}
	return D{Size: image.Pt(w, y+dp(gtx, 24))}
}

var linkTaps = map[string]*tap{}
