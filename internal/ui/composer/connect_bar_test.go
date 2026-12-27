package composer

import (
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
)

const (
	tConnect  = "C0SHARED1"
	tPartner  = "T0PARTNER1"
	tPartner2 = "T0PARTNER2"
	tPartner3 = "T0PARTNER3"
	tPartner4 = "T0PARTNER4"
)

// Slack's sentences (8e62) by kind, people and organizations.
func TestConnectBarText(t *testing.T) {
	names := map[string]string{tPartner: "Partner Co", tPartner2: "Example Org"}
	one, two := []string{tPartner}, []string{tPartner, tPartner2}
	three := []string{tPartner, tPartner2, tPartner3}
	for _, c := range []struct {
		b          core.ConnectBar
		want, link string
		bold       []string
	}{
		{core.ConnectBar{Kind: "channel", Teams: one, Counted: true}, "Partner Co can view this channel", "", []string{"Partner Co"}},
		{core.ConnectBar{Kind: "channel", Teams: two, Counted: true}, "Partner Co and Example Org can view this channel", "", []string{"Partner Co", "Example Org"}},
		{core.ConnectBar{Kind: "channel", Teams: three, Counted: true}, "3 external organizations can view this channel", "", nil},
		{core.ConnectBar{Kind: "channel", Teams: one, Counted: true, External: 1}, "1 external person is from Partner Co", "1 external person", nil},
		{core.ConnectBar{Kind: "mpim", Teams: two, Counted: true, External: 7}, "7 external people are from Partner Co and Example Org", "7 external people", nil},
		{core.ConnectBar{Kind: "channel", Teams: three, Counted: true, External: 123}, "100+ external people are from 3 organizations", "100+ external people", nil},
		{core.ConnectBar{Kind: "im", Teams: one, Name: "sam"}, "sam is from Partner Co", "", []string{"Partner Co"}},
	} {
		var text strings.Builder
		link := ""
		var bold []string
		for _, p := range connectPieces(c.b, func(id string) string { return names[id] }) {
			text.WriteString(p.text)
			if p.link {
				link += p.text
			}
			if p.bold && names[tPartner] == p.text || p.bold && names[tPartner2] == p.text {
				bold = append(bold, p.text)
			}
		}
		if text.String() != c.want || link != c.link || !slices.Equal(bold, c.bold) {
			t.Errorf("%+v:\n got %q link %q bold %q\nwant %q link %q bold %q", c.b, text.String(), link, bold, c.want, c.link, c.bold)
		}
	}
	// loading: the count, then a team's name
	if ps := connectPieces(core.ConnectBar{Kind: "channel", Teams: one}, func(string) string { return "" }); len(ps) != 1 || ps[0].bar != 160 {
		t.Errorf("before the count: %+v, want one 160px bar", ps)
	}
	ps := connectPieces(core.ConnectBar{Kind: "channel", Teams: one, Counted: true}, func(string) string { return "" })
	if len(ps) == 0 || ps[0].bar == 0 {
		t.Errorf("before the team's name: %+v, want its bar first", ps)
	}
}

func TestConnectCount(t *testing.T) {
	for n, want := range map[int]string{1: "1", 50: "50", 51: "50+", 149: "100+", 1000: "1,000+", 1499: "1,000+", 1700: "1,500+", 12345: "12k+"} {
		if got := connectCount(n); got != want {
			t.Errorf("connectCount(%d) = %q, want %q", n, got, want)
		}
	}
}

// connectRig lays a composer out in a shared channel (or its thread).
type connectRig struct {
	c   *Composer
	r   input.Router
	ops op.Ops
	now time.Time
	evT time.Duration
}

func newConnectRig(t *testing.T, ts string, byTeam map[string]int, teams ...string) *connectRig {
	t.Helper()
	app, fs := syntheticApp(t, func(s *store.Store) {
		s.PutConv(slack.Conversation{ID: tConnect, Name: "partners", IsChannel: true, IsMember: true, IsExtShared: true,
			ConnectedTeamIDs: append([]string{tEnt}, teams...)})
	})
	fs.mu.Lock()
	fs.reply = map[string]any{
		"edge/users/counts": map[string]any{"ok": true, "counts": map[string]any{"people": 5, "by_team": byTeam}},
		"team.info":         map[string]any{"ok": true, "team": map[string]any{"name": "Partner Co", "icon": map[string]any{"image_default": true}}},
	}
	fs.mu.Unlock()
	stubTyping(t)
	clearDraft(tConnect, ts)
	th := theme.New(false)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	g := &connectRig{now: time.Now(), c: New(&ovHost{slickHost: &slickHost{app: app, th: th}}, tConnect, ts)}
	t.Cleanup(func() { g.c.Close(); clearDraft(tConnect, ts) })
	return g
}

func (g *connectRig) frame() {
	g.ops.Reset()
	g.now = g.now.Add(20 * time.Millisecond)
	g.c.Layout(layout.Context{Ops: &g.ops, Now: g.now, Source: g.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(700, 400)}})
	g.r.Frame(&g.ops)
}

func (g *connectRig) untilText(t *testing.T, want string) {
	t.Helper()
	waitUntil(t, "the bar to say "+want, func() bool { g.frame(); text, _, _ := g.c.ConnectBar(); return text == want })
}

// The bar over the box of a shared channel and of its threads, up to three
// icons, and its count's click: Members under the organizations' filter.
func TestConnectBarOverComposer(t *testing.T) {
	var opened [][2]string
	prev := popups.OpenChannelMembers
	popups.OpenChannelMembers = func(ch, filter string) { opened = append(opened, [2]string{ch, filter}) }
	t.Cleanup(func() { popups.OpenChannelMembers = prev })
	for _, c := range []struct {
		name, ts, want, filter string
		byTeam                 map[string]int
		teams                  []string
		icons                  int
	}{
		{"channel", "", "2 external people are from Partner Co", tPartner, map[string]int{tEnt: 3, tPartner: 2}, []string{tPartner}, 1},
		{"thread", "1700000000.000100", "2 external people are from Partner Co", tPartner, map[string]int{tEnt: 3, tPartner: 2}, []string{tPartner}, 1},
		{"four organizations", "", "4 external people are from 4 organizations", "external_teams",
			map[string]int{tPartner: 1, tPartner2: 1, tPartner3: 1, tPartner4: 1}, []string{tPartner, tPartner2, tPartner3, tPartner4}, 3},
		{"nobody there yet", "", "Partner Co can view this channel", "", map[string]int{tEnt: 5}, []string{tPartner}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			opened = nil
			g := newConnectRig(t, c.ts, c.byTeam, c.teams...)
			g.untilText(t, c.want)
			_, teams, link := g.c.ConnectBar()
			if !g.c.ContextBarShown() || g.c.xbar.h != 18+2*12 {
				t.Errorf("shown %v, %dpx high; want 42", g.c.ContextBarShown(), g.c.xbar.h)
			}
			if len(teams) != c.icons {
				t.Errorf("icons of %v, want %d", teams, c.icons)
			}
			if c.filter == "" {
				if !link.Empty() {
					t.Errorf("a link at %v with nobody external", link)
				}
				return
			}
			g.evT += time.Second
			p := f32.Pt(float32(link.Min.X+link.Dx()/2), float32(link.Min.Y+link.Dy()/2))
			g.r.Queue(pointer.Event{Kind: pointer.Move, Position: p, Source: pointer.Mouse, Time: g.evT},
				pointer.Event{Kind: pointer.Press, Position: p, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Time: g.evT},
				pointer.Event{Kind: pointer.Release, Position: p, Source: pointer.Mouse, Time: g.evT})
			g.frame()
			g.frame()
			if len(opened) != 1 || opened[0] != [2]string{tConnect, c.filter} {
				t.Errorf("the click opened %v, want %s's Members under %s", opened, tConnect, c.filter)
			}
		})
	}
}

// No bar where the viewer can't post (the roadblock is alone) or edits.
func TestConnectBarHidden(t *testing.T) {
	g := newConnectRig(t, "", map[string]int{tPartner: 2}, tPartner)
	g.untilText(t, "2 external people are from Partner Co")
	g.c.SetRoadblock("Only some people can post here.")
	g.frame()
	if g.c.ContextBarShown() {
		t.Error("the bar is over a roadblock")
	}
	g.c.SetRoadblock("")
	g.frame()
	if !g.c.ContextBarShown() {
		t.Error("no bar once the roadblock is gone")
	}
}

// A plugin that passes BaseContextBarV2 through keeps the native bar; one
// that draws its own (OwlMode) replaces it.
func TestConnectBarUnderPlugins(t *testing.T) {
	for _, c := range []struct {
		name, code string
		native     bool
	}{{"pass through", owlShaped, true}, {"own bar", ownBar, false}} {
		t.Run(c.name, func(t *testing.T) {
			g := newTBRig(t, tbCase{name: c.name, thread: true, plugins: []string{c.code}, patched: []string{"BaseContextBarV2"}}, 700)
			g.e.slack.mu.Lock()
			if g.e.slack.reply == nil {
				g.e.slack.reply = map[string]any{}
			}
			g.e.slack.reply["edge/users/counts"] = map[string]any{"ok": true, "counts": map[string]any{"people": 5, "by_team": map[string]int{tPartner: 2}}}
			g.e.slack.reply["team.info"] = map[string]any{"ok": true, "team": map[string]any{"name": "Partner Co"}}
			g.e.slack.mu.Unlock()
			g.e.app.S.PutConv(slack.Conversation{ID: tChGen, Name: "general", IsChannel: true, IsMember: true, IsExtShared: true,
				ConnectedTeamIDs: []string{tEnt, tPartner}})
			waitUntil(t, "a context bar", func() bool {
				g.frame()
				text, _, _ := g.c.ConnectBar()
				return g.c.ContextBarShown() && (text != "") == c.native
			})
			g.settle()
			if text, _, _ := g.c.ConnectBar(); (text == "2 external people are from Partner Co") != c.native {
				t.Errorf("the native bar says %q", text)
			}
		})
	}
}
