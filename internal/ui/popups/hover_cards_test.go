package popups

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/hovercard"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// Karim (2026-11-22, α.137/.138 on Windows): "when i over a bot profile
// it becomes tall and then comes back to the thing. it also shows that
// its a bit sloppy".
//
// Slack's hover card over a bot or an app (ProfileHoverTrigger →
// ProfileHoverCard JM3T → AppHoverCard → AppProfileCard 4JWQ) opens 350ms
// after the pointer rests, renders nothing while the member isn't in the
// store (isMemberHuman, Emf2, needs a loaded member; with no bot there's
// no app), a bot found by its id goes straight to its app's card, the
// app's card is the 320 × 380 .p-app_profile_card--loading with the jumbo
// blue InfiniteSpinner until apps.profile.get puts the app in the store,
// and then the card, once: the home team and the installer are what the
// store holds, filled in as their reads land. The popover follows the
// content's size (TxLv's ResizeObserver), so the only change of height is
// the loading card's 380 to the card's own.
//
// Clack drew a bot user it didn't hold yet as the 340-wide member card's
// loading state, then the app card's loading state, then the app; and it
// kept the loading card up until team.info and the installer's users.info
// had answered too. Synthetic: the in-repo fake Slack's app fixtures.

// acEnv is hcEnv holding only the users in ensure (and the viewer), and
// the fake to hook.
func acEnv(t *testing.T, ensure ...string) (*tzHost, *fakeslack.Server) {
	t.Helper()
	return acEnvSize(t, fakeslack.Small, ensure...)
}

// acEnvSize is acEnv on a fake of size sz.
func acEnvSize(t *testing.T, sz fakeslack.Size, ensure ...string) (*tzHost, *fakeslack.Server) {
	t.Helper()
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.SetHook(nil); fs.Close() })
	a := core.New(slack.New(fs.Creds()), store.New(""))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a.EnsureUsers(ctx, append([]string{fakeslack.SelfID}, ensure...))
	// the viewer's own team and org: the store holds them from boot
	a.EnsureTeam(ctx, fakeslack.TeamID)
	a.EnsureTeam(ctx, fakeslack.EnterpriseID)
	if u, ok := a.S.User(fakeslack.SelfID); ok {
		a.S.Self = *u
	}
	noNet := func(context.Context, string) ([]byte, error) { return nil, errors.New("no network in tests") }
	th := theme.New(false)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	return &tzHost{a: a, th: th, im: imgcache.New(noNet, "", nil)}, fs
}

// acFrame lays p out once in a 1000x800 window at wall-clock time into
// ops and returns its rect.
func acFrame(p *ProfileCard, ops *op.Ops) image.Rectangle {
	ops.Reset()
	gtx := layout.Context{Ops: ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1000, 800))}
	p.Layout(gtx)
	return p.Rect()
}

// acFrames runs frames ~10ms apart until done holds (and 300ms more) or
// d passes, and returns every frame's rect.
func acFrames(t *testing.T, p *ProfileCard, d time.Duration, done func() bool) []image.Rectangle {
	t.Helper()
	ops := new(op.Ops)
	var out []image.Rectangle
	var doneAt time.Time
	for dl := time.Now().Add(d); time.Now().Before(dl); time.Sleep(10 * time.Millisecond) {
		out = append(out, acFrame(p, ops))
		if doneAt.IsZero() && done() {
			doneAt = time.Now()
		}
		if !doneAt.IsZero() && time.Since(doneAt) > 300*time.Millisecond {
			return out
		}
	}
	t.Fatalf("not loaded after %v", d)
	return out
}

// wantSlackHeights checks frames against Slack's: nothing, or the 320
// wide card; first the 380 loading card, then one height, kept.
func wantSlackHeights(t *testing.T, what string, rs []image.Rectangle) {
	t.Helper()
	final := -1
	for i, r := range rs {
		if r.Empty() {
			if final >= 0 {
				t.Errorf("%s: frame %d drew no card after the loaded one", what, i)
				return
			}
			continue
		}
		if r.Dx() != 320 {
			t.Errorf("%s: frame %d drew a %dx%d card; Slack's app card is 320 wide from its first frame (the member card's loading state is 340)", what, i, r.Dx(), r.Dy())
			return
		}
		switch {
		case final < 0 && r.Dy() == 380: // .p-app_profile_card--loading
		case final < 0:
			final = r.Dy()
		case r.Dy() != final:
			t.Errorf("%s: frame %d is %d tall after the loaded card's %d; Slack's changes height once, from the loading card's 380", what, i, r.Dy(), final)
			return
		}
	}
	if final < 0 {
		t.Errorf("%s: the card never left its loading state", what)
	}
}

func TestAppHoverCardHoverCards(t *testing.T) {
	t.Run("appHoverCardHeightsLikeSlack", testAppHoverCardHeightsLikeSlack)
	t.Run("appHoverCardShowsWithTheAppProfile", testAppHoverCardShowsWithTheAppProfile)
	t.Run("appHoverCardLoadingSpinner", testAppHoverCardLoadingSpinner)
	t.Run("appHoverCardNewBotsShapes", testAppHoverCardNewBotsShapes)
}

// The heights a bot's or an app's hover card goes through from its first
// frame: a bot user the store holds, one it doesn't yet, and a bot known
// only by its id (a message's bot_id).
func testAppHoverCardHeightsLikeSlack(t *testing.T) {
	anchor := image.Rect(300, 600, 400, 620)
	for _, c := range []struct {
		name     string
		ensure   []string
		user, bt string
	}{
		{"bot user held", []string{fakeslack.AppUserID, fakeslack.AdminID}, fakeslack.AppUserID, ""},
		{"bot user not held yet", []string{fakeslack.AdminID}, fakeslack.AppUserID, ""},
		{"bot by its id", []string{fakeslack.AdminID}, "", fakeslack.AppBotID},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, _ := acEnv(t, c.ensure...)
			p := NewHoverCard(h, anchor, c.user, c.bt)
			rs := acFrames(t, p, 10*time.Second, func() bool { return p.app.card != nil })
			wantSlackHeights(t, c.name, rs)
		})
	}
}

// The card draws once apps.profile.get answers, while the installer's
// users.info is still out (Slack's AppProfileCard renders from the store
// then), and keeps its height when that read lands.
func testAppHoverCardShowsWithTheAppProfile(t *testing.T) {
	h, fs := acEnv(t, fakeslack.AppUserID)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// the viewer's own team and org: the store holds them from boot
	h.a.EnsureTeam(ctx, fakeslack.TeamID)
	h.a.EnsureTeam(ctx, fakeslack.EnterpriseID)
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method == "users.info" || strings.HasSuffix(method, "users/info") { // the edge read EnsureUsers makes
			<-release
		}
		return nil, false
	})
	p := NewHoverCard(h, image.Rect(300, 600, 400, 620), fakeslack.AppUserID, "")
	ops := new(op.Ops)
	var r image.Rectangle
	loaded := false
	for dl := time.Now().Add(5 * time.Second); time.Now().Before(dl) && !loaded; time.Sleep(10 * time.Millisecond) {
		r = acFrame(p, ops)
		loaded = p.app.card != nil && !r.Empty() && r.Dy() != 380
	}
	if !loaded {
		free()
		t.Fatalf("the card was still loading (%v) 5s after the open with only users.info out; Slack's draws once apps.profile.get answers", r)
	}
	free()
	rs := acFrames(t, p, 5*time.Second, func() bool { _, ok := h.a.User(fakeslack.AdminID); return ok })
	for _, q := range rs {
		if q.Dy() != r.Dy() {
			t.Errorf("the card went from %d to %d tall when the installer's read landed", r.Dy(), q.Dy())
			break
		}
	}
}

// The loading card is Slack's: 320 × 380 with the jumbo (52px) blue
// InfiniteSpinner in its middle (content-hgl-1 ink there), held while
// apps.profile.get is out; then the card. CLACK_SHOTS saves both
// (app-card-loading.png, app-card-loaded.png).
func testAppHoverCardLoadingSpinner(t *testing.T) {
	h, fs := acEnv(t, fakeslack.AppUserID, fakeslack.AdminID)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	h.a.EnsureTeam(ctx, fakeslack.TeamID)
	h.a.EnsureTeam(ctx, fakeslack.EnterpriseID)
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		if method == "apps.profile.get" {
			<-release
		}
		return nil, false
	})
	p := NewHoverCard(h, image.Rect(300, 600, 400, 620), fakeslack.AppUserID, "")
	ops := new(op.Ops)
	var r image.Rectangle
	for i := 0; i < 5; i++ {
		r = acFrame(p, ops)
		time.Sleep(10 * time.Millisecond)
	}
	if r.Dx() != 320 || r.Dy() != 380 {
		t.Fatalf("the loading card is %v, want Slack's 320 × 380", r)
	}
	img := pixeltest.Render(t, 1000, 800, ops)
	acShot(t, "app-card-loading", img, r)
	cl := colorsOf(h.th)
	mid := image.Rect(r.Min.X+(320-52)/2, r.Min.Y+(380-52)/2, r.Min.X+(320+52)/2, r.Min.Y+(380+52)/2)
	if n := pixeltest.Ink(img, mid, cl.Link, cl.Bg); n < 40 {
		t.Errorf("%d pixels of content-hgl-1 in the loading card's middle 52px (%v); Slack draws its blue InfiniteSpinner there", n, mid)
	}
	free()
	acFrames(t, p, 10*time.Second, func() bool { return p.app.card != nil })
	r = acFrame(p, ops)
	acShot(t, "app-card-loaded", pixeltest.Render(t, 1000, 800, ops), r)
}

// acShot saves the card's part of img under CLACK_SHOTS, over white.
func acShot(t *testing.T, name string, img *image.RGBA, r image.Rectangle) {
	t.Helper()
	dir := os.Getenv("CLACK_SHOTS")
	if dir == "" {
		return
	}
	r = r.Inset(-16).Intersect(img.Bounds())
	out := image.NewRGBA(image.Rectangle{Max: r.Size()})
	for y := 0; y < r.Dy(); y++ {
		for x := 0; x < r.Dx(); x++ {
			c := img.RGBAAt(r.Min.X+x, r.Min.Y+y) // premultiplied: over white
			w := 0xff - c.A
			out.SetRGBA(x, y, color.RGBA{c.R + w, c.G + w, c.B + w, 0xff})
		}
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, out); err != nil {
		t.Fatal(err)
	}
}

// Hack Club's #new-bots (C0BKP49D58E, Karim: "about every bot in" it),
// read for ids and flags only: every poster and member bot there is an
// app's bot user, in three shapes (fakeslack Size.NewBots): a member
// whose profile.bot_id bots.info no longer finds (most of them), an app
// whose messages carry a newer bot than its member's profile, and a live
// bot. Each card goes from the loading card to the app once, and asks
// for the app as Slack's does: with bot_home_team, the homeWorkspaceId
// useProfileHoverApp works out (the member's workspace, else the
// viewer's), so a stale bot reads as the workspace's install, not the
// org's uninstalled app.
func testAppHoverCardNewBotsShapes(t *testing.T) {
	anchor := image.Rect(300, 600, 400, 620)
	sz := fakeslack.Small
	sz.NewBots = true
	for _, c := range []struct {
		name      string
		user, bt  string
		wantBot   string // the bot apps.profile.get is asked for
		active    bool   // auth or config came back: no "This app is unavailable"
		installed bool
	}{
		{"stale profile bot", fakeslack.NewBotsStaleUserID, "", fakeslack.NewBotsStaleBotID, false, true},
		{"two bots, the member", fakeslack.NewBotsTwoUserID, "", fakeslack.NewBotsTwoOldBotID, false, true},
		// a message row's trigger: the member and the message's bot
		// (messages row.hoverBot, Slack's MessageSender botId), the app's
		// installed, active card, as Slack's useProfileHoverApp asks for
		// the message's bot
		{"two bots, a message row", fakeslack.NewBotsTwoUserID, fakeslack.NewBotsTwoBotID, fakeslack.NewBotsTwoBotID, true, true},
		{"two bots, a message's with no member", "", fakeslack.NewBotsTwoBotID, fakeslack.NewBotsTwoBotID, true, true},
		{"live bot", fakeslack.NewBotsLiveUserID, "", fakeslack.NewBotsLiveBotID, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ensure := []string{fakeslack.AdminID}
			if c.user != "" {
				ensure = append(ensure, c.user)
			}
			h, fs := acEnvSize(t, sz, ensure...)
			var mu sync.Mutex
			var asked []url.Values
			fs.SetHook(func(method string, f url.Values) (any, bool) {
				if method == "apps.profile.get" {
					mu.Lock()
					asked = append(asked, f)
					mu.Unlock()
				}
				return nil, false
			})
			p := NewHoverCard(h, anchor, c.user, c.bt)
			rs := acFrames(t, p, 10*time.Second, func() bool { return p.app.card != nil })
			wantSlackHeights(t, c.name, rs)
			mu.Lock()
			defer mu.Unlock()
			if len(asked) == 0 {
				t.Fatal("no apps.profile.get")
			}
			f := asked[0]
			if f.Get("bot") != c.wantBot || f.Get("bot_home_team") != fakeslack.TeamID {
				t.Errorf("apps.profile.get bot=%q bot_home_team=%q; Slack asks bot=%s bot_home_team=%s (homeWorkspaceId)", f.Get("bot"), f.Get("bot_home_team"), c.wantBot, fakeslack.TeamID)
			}
			card := *p.app.card
			if card.Installed == nil || *card.Installed != c.installed || card.HomeTeamID != fakeslack.TeamID {
				t.Errorf("the card reads the app as installed=%v on %q; Slack's answer is the workspace's install (%v on %s)", card.Installed != nil && *card.Installed, card.HomeTeamID, c.installed, fakeslack.TeamID)
			}
			if card.Active != c.active {
				t.Errorf("active %v, want %v (installation.is_active: auth or config in the answer)", card.Active, c.active)
			}
		})
	}
}

// Slack's ChannelHoverCard (channel_card.go) over core on the in-repo fake
// Slack (synthetic data only), and the composer's app tooltip
// (member_tip.go).

// chcEnv is a popups host over core on the fake with the thread-header
// channels (public, private, Slack Connect, archived, one the viewer
// isn't in), not booted: the card resolves what it shows itself.
func chcEnv(t *testing.T, dark bool) (*tzHost, *fakeslack.Server) {
	t.Helper()
	sz := fakeslack.Small
	sz.ThreadHeader = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	a := core.New(slack.New(fs.Creds()), store.New(""))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a.EnsureUsers(ctx, []string{fakeslack.SelfID, fakeslack.ProfileID, fakeslack.AppUserID, fakeslack.SlackbotID})
	if u, ok := a.S.User(fakeslack.SelfID); ok {
		a.S.Self = *u
	}
	noNet := func(context.Context, string) ([]byte, error) { return nil, errors.New("no network in tests") }
	th := theme.New(dark)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	return &tzHost{a: a, th: th, im: imgcache.New(noNet, "", nil)}, fs
}

// chcFrames lays the card out in a 1000x800 window until done holds (or
// 5s pass) and returns the ops of the last frame.
func chcFrames(t *testing.T, p *ChannelHoverCard, done func() bool) *op.Ops {
	t.Helper()
	ops := new(op.Ops)
	deadline := time.Now().Add(5 * time.Second)
	for {
		ops.Reset()
		gtx := layout.Context{Ops: ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1000, 800))}
		p.Layout(gtx)
		if done() {
			return ops
		}
		if time.Now().After(deadline) {
			t.Fatalf("card for %s: state %v, items %q, button %q", p.id, p.State(), p.Items(), p.Button())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func chcShot(t *testing.T, ops *op.Ops, name string) {
	t.Helper()
	dir := os.Getenv("HOVER_SHOTS_DIR")
	if dir == "" {
		return
	}
	img := pixeltest.Render(t, 1000, 800, ops)
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func TestChannelHoverCardHoverCards(t *testing.T) {
	t.Run("channelHoverCardStates", testChannelHoverCardStates)
	t.Run("channelHoverCardTeamsText", testChannelHoverCardTeamsText)
	t.Run("channelHoverCardCodeChannel", testChannelHoverCardCodeChannel)
	t.Run("channelHoverCardCodeClick", testChannelHoverCardCodeClick)
	t.Run("channelHoverCardRichTopic", testChannelHoverCardRichTopic)
	t.Run("channelHoverCardHuddleBadgeSlot", testChannelHoverCardHuddleBadgeSlot)
}

// Each of Slack's states from the fixtures: the Slack Connect channel
// (count, last message, the partner's row, View Channel), one the viewer
// isn't in (Join Channel), an archived one (no items), a private one the
// viewer is in, and one conversations.info doesn't know (the no-access
// text); the composer's card has no buttons.
func testChannelHoverCardStates(t *testing.T) {
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		h, fs := chcEnv(t, dark)
		anchor := image.Rect(400, 500, 480, 522)
		cases := []struct {
			name, id string
			state    ChannelCardState
			button   string
			items    int
			team     string
		}{
			{"shared", fakeslack.ThreadSharedID, ChannelCardFull, "View Channel", 3, "Partner Co is in this channel"},
			{"not-member", fakeslack.ThreadElsewhereID, ChannelCardFull, "Join Channel", 2, ""},
			{"archived", fakeslack.ThreadArchivedID, ChannelCardFull, "View Channel", 0, ""},
			{"private", fakeslack.ThreadPrivateID, ChannelCardFull, "View Channel", 2, ""},
			{"no-access", "C0NOPE00001", ChannelCardNoAccess, "", 0, ""},
			{"topic", fs.ChannelIDs()[2], ChannelCardFull, "View Channel", 2, ""}, // a generated channel: its topic under the name
		}
		for _, c := range cases {
			p := NewChannelHoverCard(h, anchor, c.id, true, false)
			ops := chcFrames(t, p, func() bool {
				if p.State() != c.state {
					return false
				}
				it := p.Items()
				if len(it) != c.items {
					return false
				}
				for _, s := range it {
					if s == "" || strings.Contains(s, "is in this channel") && strings.HasPrefix(s, " ") {
						return false // still loading (the team's name too)
					}
				}
				return true
			})
			if got := p.Button(); got != c.button {
				t.Errorf("%s: button %q, want %q", c.name, got, c.button)
			}
			it := p.Items()
			if c.items >= 2 {
				if it[0] != "1,100 people in this channel" {
					t.Errorf("%s: count %q", c.name, it[0])
				}
				if !strings.HasPrefix(it[1], "Last message ") {
					t.Errorf("%s: last message %q", c.name, it[1])
				}
			}
			if c.team != "" && (len(it) < 3 || it[2] != c.team) {
				t.Errorf("%s: teams %q, want %q", c.name, it, c.team)
			}
			r := p.Rect()
			if r.Dx() != 340 {
				t.Errorf("%s: width %d, want HoverCard's 340", c.name, r.Dx())
			}
			// position "top": centred over the trigger, 12px above it
			if r.Max.Y != anchor.Min.Y-hovercard.OffsetY || r.Min.X+r.Dx()/2 != anchor.Min.X+anchor.Dx()/2 {
				t.Errorf("%s: card %v, want it centred 12px above %v", c.name, r, anchor)
			}
			chcShot(t, ops, "popups-channel-card-"+c.name+"-"+mode)
		}
		// the composer's (TextyTooltip): no buttons, the same body
		p := NewChannelHoverCard(h, anchor, fakeslack.ThreadSharedID, false, true)
		chcFrames(t, p, func() bool { return p.State() == ChannelCardFull })
		if p.Button() != "" {
			t.Errorf("composer card has %q", p.Button())
		}
	}
}

// getExternalTeamsTextElement for one, two and more teams.
func testChannelHoverCardTeamsText(t *testing.T) {
	h, _ := chcEnv(t, false)
	p := NewChannelHoverCard(h, image.Rectangle{}, "C1", true, false)
	for _, c := range []struct {
		ids  []string
		want string
	}{
		{[]string{"T1"}, " is in this channel"},
		{[]string{"T1", "T2"}, " and  are in this channel"},
		{[]string{"T1", "T2", "T3"}, " and 2 other teams are in this channel"},
		{[]string{"T1", "T2", "T3", "T4"}[:2], " and  are in this channel"},
	} {
		if got := i18n.Plain(p.teamsParts(c.ids)); got != c.want {
			t.Errorf("%v: %q, want %q (unknown team names are blank)", c.ids, got, c.want)
		}
	}
	// the <t1> run is its own part (strong, with the tooltip)
	t1 := false
	for _, pt := range p.teamsParts([]string{"T1", "T2"}) {
		t1 = t1 || pt.Tag == "t1"
	}
	if t1 {
		t.Error("two teams have no <t1> run")
	}
	for _, pt := range p.teamsParts([]string{"T1", "T2", "T3"}) {
		t1 = t1 || pt.Tag == "t1" && pt.Text == "2 other teams"
	}
	if !t1 {
		t.Errorf("three teams: no <t1>2 other teams</t1> in %+v", p.teamsParts([]string{"T1", "T2", "T3"}))
	}
	if got := memberCountText(1); got != "1 person in this channel" {
		t.Errorf("one member: %q", got)
	}
}

// An app's slug in the composer gets SmallMemberEntity in the member tip
// (padding 6 12 6 6: 32px tall for a 20px line); a person's never does.
func TestComposerMemberTip(t *testing.T) {
	for _, dark := range []bool{false, true} {
		h, _ := chcEnv(t, dark)
		app, ok := h.a.User(fakeslack.AppUserID)
		if !ok || !MemberTipApplies(app) {
			t.Fatalf("the app fixture %+v %v isn't an app", app, ok)
		}
		if u, ok := h.a.User(fakeslack.ProfileID); !ok || MemberTipApplies(u) {
			t.Fatalf("a person gets the app tip: %+v", u)
		}
		if memberBadge(app) != "APP" {
			t.Errorf("badge %q", memberBadge(app))
		}
		ops := new(op.Ops)
		gtx := layout.Context{Ops: ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(600, 200))}
		var st TipState
		st.Texty = true
		var d layout.Dimensions
		at(gtx, image.Pt(200, 120), func(gtx layout.Context) layout.Dimensions {
			TooltipBox(gtx, h.th, &st, true, image.Pt(60, 20), Above, func(gtx layout.Context) layout.Dimensions {
				d = MemberTip(gtx, h, fakeslack.AppUserID)
				return d
			})
			return layout.Dimensions{}
		})
		if d.Size.Y != 32 || d.Size.X < 6+20+8+12 {
			t.Errorf("tip %v, want 32 tall (6 + 20 + 6) and the avatar, name and badge across", d.Size)
		}
		if pl := st.Placed(); pl.Box.Empty() {
			t.Errorf("placed %+v: no tip drawn", pl)
		}
		if dir := os.Getenv("HOVER_SHOTS_DIR"); dir != "" {
			img := pixeltest.Render(t, 600, 200, ops)
			f, err := os.Create(filepath.Join(dir, "composer-app-tip-"+map[bool]string{false: "light", true: "dark"}[dark]+".png"))
			if err != nil {
				t.Fatal(err)
			}
			_ = png.Encode(f, img)
			f.Close()
		}
	}
}

// The code channel card (code_card.go) and the channel card's rich topic
// over core on the in-repo fake Slack (synthetic data only).

// codeEnv is chcEnv with the code channel fixtures, and the message rows'
// rich style for the topic.
func codeEnv(t *testing.T, dark bool) (*tzHost, *fakeslack.Server) {
	t.Helper()
	sz := fakeslack.Small
	sz.ThreadHeader, sz.CodeChannels = true, true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	a := core.New(slack.New(fs.Creds()), store.New(""))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a.EnsureUsers(ctx, []string{fakeslack.SelfID, fakeslack.ProfileID, fakeslack.CodeAgentID})
	if u, ok := a.S.User(fakeslack.SelfID); ok {
		a.S.Self = *u
	}
	noNet := func(context.Context, string) ([]byte, error) { return nil, errors.New("no network in tests") }
	th := theme.New(dark)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	prev := RichStyle
	t.Cleanup(func() { RichStyle = prev })
	st := richview.NewStyle(sh, nil, richview.LightPalette())
	if dark {
		st.SetPalette(richview.DarkPalette())
	}
	st.Face = theme.Typeface
	RichStyle = func(Host) *richview.Style { return st }
	return &tzHost{a: a, th: th, im: imgcache.New(noNet, "", nil)}, fs
}

// Slack's classic CodeChannelEntityCard for each agent status: the tile's
// icon (getIconName), the status tag (label and style), "Code channel",
// the summary from the stored summary_message with its attribution, the
// facepile (the agent first, then the channel's first members, which the
// card fetches) and "started … at …"; no Join/View button, no body items.
// A click goes to the channel and closes the card.
func testChannelHoverCardCodeChannel(t *testing.T) {
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		h, _ := codeEnv(t, dark)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if _, err := h.a.History(ctx, fakeslack.CodeDoneID, ""); err != nil { // the summary is read from the store only
			t.Fatal(err)
		}
		cancel()
		anchor := image.Rect(400, 500, 480, 522)
		cases := []struct {
			name, id, icon, tag, style string
			summary                    bool
		}{
			{"done", fakeslack.CodeDoneID, "branch", "Done", "success", true},
			{"working", fakeslack.CodeWorkingID, "pr-open", "Working", "informative", false},
			{"waiting", fakeslack.CodeWaitingID, "code", "Needs attention", "warning", false},
			{"idle", fakeslack.CodeIdleID, "pr-open", "Ready", "neutral", false},
			{"preview", fakeslack.CodePreviewID, "code", "Working", "informative", false}, // public, not joined
		}
		for _, c := range cases {
			p := NewChannelHoverCard(h, anchor, c.id, true, false)
			var st CodeCardState
			ops := chcFrames(t, p, func() bool {
				var ok bool
				st, ok = p.CodeCard(time.Now())
				return p.State() == ChannelCardCode && ok && len(st.Faces) > 1 && (!c.summary || st.Summary != "")
			})
			if st.Icon != c.icon || st.Tag != c.tag || st.TagStyle != c.style {
				t.Errorf("%s: icon %q tag %q (%s), want %q %q (%s)", c.name, st.Icon, st.Tag, st.TagStyle, c.icon, c.tag, c.style)
			}
			if st.Subtitle != "Code channel" {
				t.Errorf("%s: subtitle %q", c.name, st.Subtitle)
			}
			if st.Faces[0] != fakeslack.CodeAgentID {
				t.Errorf("%s: faces %q, want the agent first", c.name, st.Faces)
			}
			if !strings.HasPrefix(st.Started, "started ") || !strings.Contains(st.Started, " at ") {
				t.Errorf("%s: started %q", c.name, st.Started)
			}
			if !strings.Contains(st.Tip, "Codebot") || !strings.HasPrefix(st.Tip, "Codebot") {
				t.Errorf("%s: facepile tip %q, want the agent named first", c.name, st.Tip)
			}
			if c.summary {
				want := "Upgraded every dependency to its latest minor 🎉 and the suite passes."
				if st.Summary != want {
					t.Errorf("%s: summary %q, want %q", c.name, st.Summary, want)
				}
				if !strings.Contains(st.Attribution, " at ") || !strings.HasPrefix(st.Attribution, "Codebot") {
					t.Errorf("%s: attribution %q", c.name, st.Attribution)
				}
			} else if st.Summary != "" {
				t.Errorf("%s: summary %q without summary_message", c.name, st.Summary)
			}
			if b := p.Button(); b != "" || p.Items() != nil {
				t.Errorf("%s: button %q items %q on the code card", c.name, b, p.Items())
			}
			r := p.Rect()
			if r.Dx() != 340 {
				t.Errorf("%s: width %d", c.name, r.Dx())
			}
			// header 8 + 41 + 8, footer 1 + 8 + 24 (or the started time's
			// wrapped lines) + 8; the summary adds its lines, the attribution
			// and their gaps
			min := 57 + 41
			if r.Dy() < min || c.summary && r.Dy() < min+22+4+19+6 {
				t.Errorf("%s: height %d, want at least %d (+ the summary)", c.name, r.Dy(), min)
			}
			chcShot(t, ops, "popups-code-card-"+c.name+"-"+mode)
		}
		// the faces fetch: edge users/list for the first 20 people
		if ms, ok := h.a.ChannelTopMembers(fakeslack.CodeDoneID); !ok || len(ms) == 0 {
			t.Errorf("no membershipOrdered for the done channel: %q %v", ms, ok)
		}
	}
}

// A click anywhere on the code card goes to the channel and closes it.
func testChannelHoverCardCodeClick(t *testing.T) {
	h, _ := codeEnv(t, false)
	anchor := image.Rect(400, 500, 480, 522)
	p := NewChannelHoverCard(h, anchor, fakeslack.CodeIdleID, true, false)
	chcFrames(t, p, func() bool { return p.State() == ChannelCardCode })
	p.codeBtn.Click()
	ops := new(op.Ops)
	gtx := layout.Context{Ops: ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1000, 800))}
	p.Layout(gtx)
	h.mu.Lock()
	nav := append([]string(nil), h.navs...)
	h.mu.Unlock()
	if !p.Dismissed() || len(nav) != 1 || nav[0] != "c/"+fakeslack.CodeIdleID {
		t.Errorf("after the click: dismissed %v, navigated %q", p.Dismissed(), nav)
	}
}

// The topic as mrkdwn: an emoji, a member mention and a link, clamped to
// two lines with an ellipsis; its mentions open no card of their own.
func testChannelHoverCardRichTopic(t *testing.T) {
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		h, fs := codeEnv(t, dark)
		fs.SetTopic(fakeslack.ThreadElsewhereID, "Partner notes :tada: kept by <@"+fakeslack.ProfileID+"> in <https://example.com/notes|the shared doc>, "+
			"with every decision we made this quarter written down so nobody has to ask twice, and then some more words to wrap well past two lines")
		anchor := image.Rect(400, 500, 480, 522)
		p := NewChannelHoverCard(h, anchor, fakeslack.ThreadElsewhereID, true, false)
		ops := chcFrames(t, p, func() bool {
			return p.State() == ChannelCardFull && p.topic != nil && len(p.Items()) == 2 && p.Items()[1] != ""
		})
		var user, link bool
		for _, r := range p.topic.LinkRects() {
			user = user || r.Kind == richview.HitUser && r.ID == fakeslack.ProfileID
			link = link || r.Kind == richview.HitLink && r.URL == "https://example.com/notes"
		}
		if !user || !link {
			t.Errorf("topic links: user %v, link %v (%+v)", user, link, p.topic.LinkRects())
		}
		if bl := p.topic.Baselines(); len(bl) != 2 {
			t.Errorf("topic lines %d (baselines %v), want the clamp's 2", len(bl), bl)
		}
		if o := p.topic.Options(); !o.NoHoverCards || !o.NoEmojiTips || o.MaxLines != 2 {
			t.Errorf("topic options %+v", o)
		}
		chcShot(t, ops, "popups-channel-card-rich-topic-"+mode)
	}
}

// The stale tile (minus, Inactive) needs client.counts' latest, so the
// router test (ui) covers it.

// The name row's right group: the huddle badge (ChannelHuddleBadge) 4px
// before the mention count; without a mention count it ends the row.
func testChannelHoverCardHuddleBadgeSlot(t *testing.T) {
	h, _ := codeEnv(t, false)
	prev := ChannelHuddleBadge
	t.Cleanup(func() { ChannelHuddleBadge = prev })
	var gotRight, gotH int
	ChannelHuddleBadge = func(gtx layout.Context, th *theme.Theme, ch string, right, rowH int) int {
		gotRight, gotH = right, rowH
		return right - 80
	}
	anchor := image.Rect(400, 500, 480, 522)
	p := NewChannelHoverCard(h, anchor, fakeslack.ThreadSharedID, true, false)
	chcFrames(t, p, func() bool { return p.State() == ChannelCardFull && gotRight != 0 && p.HuddleBadge() })
	r := p.Rect()
	if gotRight != r.Dx()-16 || gotH != 23 {
		t.Errorf("the badge ends at %d (row %d), want the content's right edge %d in the 22.5px name row", gotRight, gotH, r.Dx()-16)
	}
}

// The hover card's text column, drawn on the GPU, against Slack's
// MemberProfileBaseEntity (client-boot-shared Se3V / BaseEntity 0gdK,
// build 2c0d02ca130f) and client-boot-styles:
//
//	.c-base_entity__text-contents   flex column: name, title, pronouns
//	                                margin -4px 0, centred beside the avatar
//	title (c-base_entity__subtext)  15px/22px, content-sec, wraps
//	.p-member_profile_base_entity__pronouns
//	                                13px, line-height 1.46668, weight 400,
//	                                rgba(var(--sk_foreground_max), .7),
//	                                its own line below the title
//
// Each pronoun run is compared with a reference run drawn in the same
// frame at Slack's size, weight and colour (the colour computed here from
// the CSS, not from the card's palette): same ink box, same ink, same
// darkest pixel, at the column's x on the line after the title.

// Karim's profile (#clack, 2026-11-15): display name "karim", a real name
// of one zero-width space, pronouns "*", a long title, no status.
const (
	hpKarimID    = "U0PRONOUN1"
	hpShortID    = "U0PRONOUN2"
	hpKarimTitle = "under EN DEE AY 😱😱😱 — msgs expire in 72hrs unless they end with //"
)

// hpInkBox is the bounding box of the pixels in r that are at least half
// fg over bg, and how many there are.
func hpInkBox(img *image.RGBA, r image.Rectangle, fg, bg color.NRGBA) (image.Rectangle, int) {
	var box image.Rectangle
	n := 0
	r = r.Intersect(img.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if pixeltest.Ink(img, image.Rect(x, y, x+1, y+1), fg, bg) == 0 {
				continue
			}
			px := image.Rect(x, y, x+1, y+1)
			if n == 0 {
				box = px
			} else {
				box = box.Union(px)
			}
			n++
		}
	}
	return box, n
}

// hpDarkest is the pixel in r farthest from bg.
func hpDarkest(img *image.RGBA, r image.Rectangle, bg color.NRGBA) color.RGBA {
	var best color.RGBA
	bd := -1
	r = r.Intersect(img.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := img.RGBAAt(x, y)
			d := absInt(int(c.R)-int(bg.R)) + absInt(int(c.G)-int(bg.G)) + absInt(int(c.B)-int(bg.B))
			if d > bd {
				best, bd = c, d
			}
		}
	}
	return best
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func TestHoverCardPronounsLikeSlack(t *testing.T) {
	h := hcEnv(t)
	h.a.S.PutUsers([]slack.User{
		{ID: hpKarimID, TeamID: fakeslack.TeamID, Name: "karim", RealName: "​",
			Profile: slack.Profile{DisplayName: "karim", RealName: "​", Pronouns: "*", Title: hpKarimTitle}},
		{ID: hpShortID, TeamID: fakeslack.TeamID, Name: "sam",
			Profile: slack.Profile{DisplayName: "sam", Pronouns: "they/them"}},
	})
	sh := theme.NewShaper()
	const W, H = 420, 360
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		th := theme.New(dark)
		th.SetShapers(sh, sh)
		h.th = th
		cl := colorsOf(th)
		// Slack's colour, from the CSS: rgba(var(--sk_foreground_max), .7)
		css := color.NRGBA{R: 29, G: 28, B: 29, A: 179}
		if dark {
			css = color.NRGBA{R: 232, G: 232, B: 232, A: 179}
		}
		want := theme.Over(css, cl.Bg)

		for _, c := range []struct {
			id, pronouns string
			title        bool
		}{
			{hpKarimID, "*", true},
			{hpShortID, "they/them", false},
		} {
			var drawn []string
			theme.DrawHook = func(s string) { drawn = append(drawn, s) }
			p := NewHoverProfileCard(h, image.Rect(20, 0, 80, 10), c.id)
			now := time.Date(2026, 11, 8, 15, 42, 0, 0, time.UTC)
			var ops op.Ops
			refAt := image.Pt(20, H-40)
			var titleH int
			for i := 0; i < 3; i++ {
				ops.Reset()
				drawn = drawn[:0]
				gtx := layout.Context{Ops: &ops, Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(W, H))}
				paint.FillShape(&ops, cl.Bg, clip.Rect{Max: image.Pt(W, H)}.Op())
				p.Layout(gtx)
				// the reference run: Slack's 13px, weight 400, line-height 1.46668
				func() {
					defer op.Offset(refAt).Push(gtx.Ops).Pop()
					g := gtx
					g.Constraints = layout.Constraints{Max: image.Pt(300, 40)}
					para(g, th, 13, 13*1.46668, theme.Regular, want, c.pronouns, 1)
				}()
				if c.title {
					m := op.Record(gtx.Ops)
					g := gtx
					g.Constraints = layout.Constraints{Max: image.Pt(340-16-72-12-16, 1<<20)}
					titleH = para(g, th, 15, 22, theme.Regular, cl.Fg2, hpKarimTitle, 0).Size.Y
					m.Stop()
				}
			}
			theme.DrawHook = nil
			r := p.Rect()
			if r.Empty() {
				t.Fatalf("%s %s: no card", mode, c.id)
			}
			for _, s := range drawn {
				if strings.Trim(s, "​") == "" {
					t.Errorf("%s %s: drew a blank run %q (the zero-width real name)", mode, c.id, s)
				}
			}
			img := pixeltest.Render(t, W, H, &ops)

			colX := r.Min.X + 16 + 72 + 12
			colR := r.Max.X - 16
			var pronTop int
			if c.title {
				if titleH < 44 {
					t.Fatalf("%s: the title is %dpx, want it to wrap (≥ 2 lines)", mode, titleH)
				}
				// taller than the avatar: the column starts 4px above it
				pronTop = r.Min.Y + 16 - 4 + 22 + titleH
				// the title's lines sit between the name and the pronouns
				if _, n := hpInkBox(img, image.Rect(colX, r.Min.Y+12+22, colR, pronTop), cl.Fg2, cl.Bg); n < 100 {
					t.Errorf("%s: %d title pixels below the name, want the wrapped title there", mode, n)
				}
			} else {
				// name 22 + pronouns 19.07 - 8 (margins) = 33.07 < 72:
				// centred, (72-33.07)/2 = 19.47 below the avatar's top
				pronTop = r.Min.Y + 16 + 19 - 4 + 22
			}
			pronBand := image.Rect(colX, pronTop, colR, pronTop+19)
			got, gn := hpInkBox(img, pronBand, want, cl.Bg)
			ref, rn := hpInkBox(img, image.Rect(refAt.X, refAt.Y, refAt.X+300, refAt.Y+20), want, cl.Bg)
			if rn == 0 {
				t.Fatalf("%s %q: the reference run drew nothing", mode, c.pronouns)
			}
			if gn == 0 {
				t.Errorf("%s %q: no pronouns on the line after the %s (y %d..%d)", mode, c.pronouns,
					map[bool]string{true: "title", false: "name"}[c.title], pronBand.Min.Y, pronBand.Max.Y)
				continue
			}
			// size: the same ink box as Slack's 13px run
			if got.Size() != ref.Size() {
				t.Errorf("%s %q: pronoun ink %v, want Slack's 13px run %v", mode, c.pronouns, got.Size(), ref.Size())
			}
			// placement: at the column's left, on its own 19px line
			off, roff := got.Min.Sub(image.Pt(colX, pronTop)), ref.Min.Sub(refAt)
			if absInt(off.X-roff.X) > 1 || absInt(off.Y-roff.Y) > 1 {
				t.Errorf("%s %q: pronoun ink at %v from the line's corner, want %v", mode, c.pronouns, off, roff)
			}
			// weight: the same ink as the 400 run
			if d := absInt(gn - rn); d*10 > rn {
				t.Errorf("%s %q: %d ink pixels, Slack's weight-400 run has %d", mode, c.pronouns, gn, rn)
			}
			// colour: the darkest pixel matches the reference's
			if g, w := hpDarkest(img, got, cl.Bg), hpDarkest(img, ref, cl.Bg); !within(g, color.NRGBA{R: w.R, G: w.G, B: w.B, A: 0xff}, 4) {
				t.Errorf("%s %q: darkest pronoun pixel %v, want %v (rgba(var(--sk_foreground_max),.7) = %v)", mode, c.pronouns, g, w, want)
			}
		}
	}
}

// hrDND is whether core marked u's notifications paused.
func hrDND(u core.User) bool { return u.DND }

// hrPresenceIcon is the SvgIcon the card's presence draws for u.
func hrPresenceIcon(u core.User, active bool) string { return pfPresenceIconName(u, active) }

// hvReports sweeps the pointer over size through Gio's router and returns
// every request a trigger reported (by user, or bot when there's no
// user).
func hvReports(t *testing.T, size image.Point, draw func(gtx layout.Context)) map[string]hovercard.Request {
	t.Helper()
	var r input.Router
	var ops op.Ops
	var ctl hovercard.Controller
	ptr := image.Point{}
	ctl.Pointer = func() image.Point { return ptr }
	hovercard.SetDefault(&ctl)
	t.Cleanup(func() { hovercard.SetDefault(nil) })
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(size), Now: time.Now()}
		draw(gtx)
		r.Frame(&ops)
		ctl.Frame(gtx.Now, false, false)
	}
	out := map[string]hovercard.Request{}
	frame()
	for y := 2; y < size.Y; y += 4 {
		for x := 2; x < size.X; x += 8 {
			ptr = image.Pt(x, y)
			r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(float32(x), float32(y))})
			frame()
			if req, ok := ctl.Pending(); ok {
				k := req.UserID
				if k == "" {
					k = "bot:" + req.BotID
				}
				if _, seen := out[k]; !seen {
					out[k] = req
				}
			}
		}
	}
	return out
}

// Search results: the sender's avatar and name are triggers (Slack's
// SearchResult: BaseAvatar showCard at 36px and MessageSender); a bot's
// result with no user opens the bot's card.
func TestHoverTriggerSearchResult(t *testing.T) {
	h := hcEnv(t)
	v := NewSearchView(h, "synthetic")
	v.msgs = []core.Message{
		{Channel: "C0FAKE00001", TS: "1700000001.000100", User: fakeslack.ProfileID, Text: "a synthetic result"},
		{Channel: "C0FAKE00001", TS: "1700000002.000100", BotID: fakeslack.AppBotID, Text: "a synthetic bot result"},
	}
	v.cards = []*srCard{{}, {}}
	th := h.Theme()
	cl := colorsOf(th)
	size := image.Pt(700, 90)
	for i, want := range []string{fakeslack.ProfileID, "bot:" + fakeslack.AppBotID} {
		got := hvReports(t, size, func(gtx layout.Context) {
			v.cardNative(gtx, th, cl, i, size.X, "Sender", "", nil)
		})
		req, ok := got[want]
		if !ok || len(got) != 1 {
			t.Fatalf("result %d reported %v, want %s", i, got, want)
		}
		// the avatar (16px in, 36 wide) and the name (61px in) both report
		av := image.Rect(16, 17, 52, 53)
		if !req.Anchor.Overlaps(av) && req.Anchor.Min.X < 61 {
			t.Errorf("result %d: first trigger %v is neither the avatar nor the name", i, req.Anchor)
		}
	}
	// the avatar alone: sweep only its square
	got := hvReports(t, image.Pt(60, 60), func(gtx layout.Context) {
		v.cardNative(gtx, th, cl, 0, size.X, "Sender", "", nil)
	})
	if req, ok := got[fakeslack.ProfileID]; !ok || req.Anchor.Dx() != 36 {
		t.Errorf("avatar trigger %v", got)
	}
}
