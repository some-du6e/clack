package popups

import (
	"context"
	"errors"
	"image"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/hovercard"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// The member hover card's role band, name, presence and status against
// Slack's MemberProfileHoverCard (client-boot-shared HIhk) →
// MemberProfileBaseEntity (vCze), build 35b42de8b870:
//
//   - MemberProfileHoverBanner (1onU) draws "Workspace Owner" (isOwner),
//     else "Workspace Admin" (isAdmin), else "Deactivated account". Its
//     isOwner/isAdmin (ltQJ Jm / LF) read the member's is_owner/is_admin
//     off Grid only; on Enterprise Grid they read accountTypes under the
//     org's id, which nothing fills, so a Grid card has no role band. No
//     other role (primary owner, org admin/owner, guests, external people,
//     bots) has a label on the card or in the full profile.
//   - The name is getMemberRealName (hWCs wg), never the display name.
//   - The presence after it is BasePresence (MSOq) with isDnd from
//     dnd.teamInfo: status-member-dnd while the member's DND window is on.
//   - The status emoji is status_emoji through status_emoji_display_info
//     by emoji_name (iz33), and the status text's :codes: are emoji
//     (HOzI FormatTextWithEmoji).
//
// The members are fakeslack's role fixtures (fakeslack/roles.go).

// hrRoleIDs are every role fixture the card tests open.
var hrRoleIDs = []string{
	fakeslack.AdminID, fakeslack.OwnerID, fakeslack.PrimaryOwnerID,
	fakeslack.OrgAdminID, fakeslack.OrgOwnerID, fakeslack.OrgPrimaryOwnerID,
	fakeslack.GuestID, fakeslack.SingleGuestID, fakeslack.ExternalID,
	fakeslack.AppUserID, fakeslack.AppPersonID, fakeslack.MemberID,
	fakeslack.DeactivatedID, fakeslack.RoleCardID,
}

// hrRoleLabels are every role label Slack has anywhere; the card may
// draw only the one its rule picks.
var hrRoleLabels = []string{
	"Workspace Owner", "Workspace Admin", "Workspace Primary Owner", "Primary Owner",
	"Org Owner", "Org Admin", "Org Primary Owner", "Organization Owner", "Organization Admin",
	"Owner", "Admin", "Single-Channel Guest", "Multi-Channel Guest", "Guest", "External",
	"Deactivated account",
}

// hrFetches records the image URLs the card asks for.
type hrFetches struct {
	mu   sync.Mutex
	urls []string
}

func (r *hrFetches) fetch(_ context.Context, url string) ([]byte, error) {
	r.mu.Lock()
	r.urls = append(r.urls, url)
	r.mu.Unlock()
	return nil, context.Canceled
}

func (r *hrFetches) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.urls...)
}

func (r *hrFetches) asked(sub string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range r.urls {
		if strings.Contains(u, sub) {
			return true
		}
	}
	return false
}

// hrEnv is a core on fakeslack with every role fixture loaded; grid false
// makes the viewer's workspace a plain one (no enterprise in its creds).
func hrEnv(t *testing.T, grid bool) (*tzHost, *fakeslack.Server, *hrFetches) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	cr := fs.Creds()
	if !grid {
		cr.EnterpriseID = ""
	}
	a := core.New(slack.New(cr), store.New(""))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a.EnsureUsers(ctx, append([]string{fakeslack.SelfID}, hrRoleIDs...))
	if u, ok := a.S.User(fakeslack.SelfID); ok {
		a.S.Self = *u
	}
	if a.IsEnterprise() != grid {
		t.Fatalf("fixture: IsEnterprise %v, want %v", a.IsEnterprise(), grid)
	}
	for _, id := range hrRoleIDs {
		if _, ok := a.S.User(id); !ok {
			t.Fatalf("fake users/info didn't serve %s", id)
		}
	}
	rec := &hrFetches{}
	th := theme.New(false)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	return &tzHost{a: a, th: th, im: imgcache.New(rec.fetch, "", nil)}, fs, rec
}

// hrDrawn lays id's hover card out and returns every string it drew.
func hrDrawn(t *testing.T, h *tzHost, id string) ([]string, image.Rectangle) {
	t.Helper()
	var mu sync.Mutex
	var drawn []string
	theme.DrawHook = func(s string) { mu.Lock(); drawn = append(drawn, s); mu.Unlock() }
	defer func() { theme.DrawHook = nil }()
	p := NewHoverCard(h, image.Rect(120, 600, 200, 622), id, "")
	r := hcLayout(t, p)
	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), drawn...), r
}

func hrHas(drawn []string, s string) bool {
	for _, d := range drawn {
		if d == s {
			return true
		}
	}
	return false
}

// Slack's role band, per role, on Grid (fakeslack's org: no role band for
// anyone, only "Deactivated account") and on a plain workspace (the
// member's is_owner / is_admin). Org roles, guests, external people, bots
// and app users never get a label.
func TestHoverCardRoleBand(t *testing.T) {
	type want struct{ grid, plain string }
	cases := map[string]want{
		fakeslack.AdminID:           {"", "Workspace Admin"},
		fakeslack.OwnerID:           {"", "Workspace Owner"},
		fakeslack.PrimaryOwnerID:    {"", "Workspace Owner"},
		fakeslack.RoleCardID:        {"", "Workspace Owner"}, // owner + org owner: Karim's eps
		fakeslack.OrgAdminID:        {"", ""},
		fakeslack.OrgOwnerID:        {"", ""}, // Izie's zrl
		fakeslack.OrgPrimaryOwnerID: {"", ""},
		fakeslack.GuestID:           {"", ""},
		fakeslack.SingleGuestID:     {"", ""},
		fakeslack.ExternalID:        {"", ""},
		fakeslack.AppUserID:         {"", ""}, // a bot: the app card
		fakeslack.AppPersonID:       {"", ""},
		fakeslack.MemberID:          {"", ""},
		fakeslack.DeactivatedID:     {"Deactivated account", "Deactivated account"},
	}
	for _, grid := range []bool{true, false} {
		mode := map[bool]string{true: "grid", false: "plain"}[grid]
		h, _, _ := hrEnv(t, grid)
		for _, id := range hrRoleIDs {
			w := cases[id]
			band := w.plain
			if grid {
				band = w.grid
			}
			drawn, _ := hrDrawn(t, h, id)
			for _, l := range hrRoleLabels {
				if l != band && hrHas(drawn, l) {
					t.Errorf("%s %s: the card drew %q, want %s", mode, id, l, map[bool]string{true: "no role label", false: "only " + band}[band == ""])
				}
			}
			if band != "" && !hrHas(drawn, band) {
				t.Errorf("%s %s: no %q band", mode, id, band)
			}
		}
	}
}

// Without the band an owner's card is as tall as a plain member's built
// the same way (Karim: Slack's card is shorter than Clack's).
func TestHoverCardOwnerHeightOnGrid(t *testing.T) {
	h, _, _ := hrEnv(t, true)
	_, owner := hrDrawn(t, h, fakeslack.OwnerID)
	_, member := hrDrawn(t, h, fakeslack.MemberID)
	if owner.Dy() != member.Dy() {
		t.Errorf("owner card %dpx tall, member card %dpx: the owner's carries a band Slack doesn't draw on Grid", owner.Dy(), member.Dy())
	}
}

// The card's name is the real name, not the display name.
func TestHoverCardShowsRealName(t *testing.T) {
	h, _, _ := hrEnv(t, true)
	for id, c := range map[string][2]string{
		fakeslack.RoleCardID: {fakeslack.RoleCardRealName, "ezs"},
		fakeslack.MemberID:   {"Milo Fairweather", "milo.f"},
	} {
		drawn, _ := hrDrawn(t, h, id)
		if !hrHas(drawn, c[0]) {
			t.Errorf("%s: real name %q not drawn: %q", id, c[0], drawn)
		}
		if hrHas(drawn, c[1]) {
			t.Errorf("%s: drew the display name %q", id, c[1])
		}
	}
}

// The status emoji is the display-info entry named by status_emoji (💬),
// not the list's first (the custom :ping-9+:), and the :ping-9+: inside
// the status text is the custom emoji, not the literal code.
func TestHoverCardStatusEmojiByName(t *testing.T) {
	h, fs, rec := hrEnv(t, true)
	var drawn []string
	deadline := time.Now().Add(10 * time.Second)
	for {
		drawn, _ = hrDrawn(t, h, fakeslack.RoleCardID)
		Pump()
		if rec.asked("1f4ac") && rec.asked(fs.RoleCardPingURL()) || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !rec.asked("1f4ac") {
		t.Errorf("the status emoji :speech_balloon: (1f4ac) was never drawn; asked %q", rec.list())
	}
	if !rec.asked(fs.RoleCardPingURL()) {
		t.Errorf("the text's custom :ping-9+: was never drawn")
	}
	for _, s := range drawn {
		if strings.Contains(s, ":ping-9+:") {
			t.Errorf("drew the code as text: %q", s)
		}
	}
	text := false
	for _, s := range drawn {
		text = text || strings.Contains(s, "Absolutely DM me")
	}
	if !text {
		t.Errorf("the status text wasn't drawn: %q", drawn)
	}
}

// The presence after the name is the DND glyph while dnd.teamInfo says the
// member's notifications are paused; a member without a window keeps the
// plain ring.
func TestHoverCardMemberDND(t *testing.T) {
	h, fs, _ := hrEnv(t, true)
	now := time.Now().Unix()
	fs.SetMemberDND(fakeslack.RoleCardID, now-60, now+3600)
	asked := func(id string) bool {
		for _, u := range fs.DNDTeamInfoCalls() {
			if strings.Contains(u, id) {
				return true
			}
		}
		return false
	}
	for _, c := range []struct {
		id, icon string
	}{
		{fakeslack.RoleCardID, "status-member-dnd"},
		{fakeslack.MemberID, "status-member"},
	} {
		deadline := time.Now().Add(10 * time.Second)
		for !asked(c.id) && time.Now().Before(deadline) {
			hrDrawn(t, h, c.id)
			Pump()
			time.Sleep(10 * time.Millisecond)
		}
		if !asked(c.id) {
			t.Errorf("%s: the card never asked dnd.teamInfo (calls %q)", c.id, fs.DNDTeamInfoCalls())
			continue
		}
		var u core.User
		for deadline := time.Now().Add(5 * time.Second); ; {
			Pump()
			u, _ = lookupUser(h, c.id)
			if hrDND(u) == (c.icon == "status-member-dnd") || time.Now().After(deadline) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if got := hrPresenceIcon(u, false); got != c.icon {
			t.Errorf("%s: presence %q, want %q", c.id, got, c.icon)
		}
	}
}

// The full profile has no role label either: Slack's
// RimetoMemberProfileFlexpane (boot-shared N0B4) shows
// MemberProfileRestriction (guests, deactivated) in the avatar slot and
// nothing for admins, owners or org roles.
func TestFullProfileNoRoleLabels(t *testing.T) {
	for _, grid := range []bool{true, false} {
		h, _, _ := hrEnv(t, grid)
		for _, id := range []string{fakeslack.AdminID, fakeslack.OwnerID, fakeslack.PrimaryOwnerID, fakeslack.OrgAdminID,
			fakeslack.OrgOwnerID, fakeslack.OrgPrimaryOwnerID, fakeslack.RoleCardID, fakeslack.MemberID} {
			st := pvFrames(t, NewProfileView(h, id), nil, "")
			for _, l := range hrRoleLabels {
				if has(st.Texts, l) {
					t.Errorf("grid %v %s: the full profile drew %q", grid, id, l)
				}
			}
		}
	}
}

// A member in a huddle with no status emoji and no preset shows
// :headphones: and "In a huddle" (T1ap / fWSH), unless
// huddles_status_ultra is on (Karim's account), when the row is empty.
func TestHoverCardHuddleStatus(t *testing.T) {
	h, _, _ := hrEnv(t, true)
	const id = "U0HUDDLE01"
	h.a.S.PutUsers([]slack.User{{ID: id, TeamID: fakeslack.TeamID, Name: "hal.u", RealName: "Hal Udd",
		Profile: slack.Profile{RealName: "Hal Udd", HuddleState: "in_a_huddle", HuddleExpires: time.Now().Add(time.Hour).Unix()}}})
	for _, ultra := range []string{"off", "on"} {
		h.a.SetExperimentGroup("huddles_status_ultra", ultra)
		drawn, _ := hrDrawn(t, h, id)
		if got, want := hrHas(drawn, "In a huddle"), ultra == "off"; got != want {
			t.Errorf("huddles_status_ultra %s: \"In a huddle\" drawn %v, want %v (%q)", ultra, got, want, drawn)
		}
	}
}

// A blank real name still leaves the presence after a space, and the
// name's link over it (MemberProfileBaseEntity's link holds the name,
// the no-break space and the presence).
func TestHoverCardBlankNameLink(t *testing.T) {
	h, _, _ := hrEnv(t, true)
	const id = "U0BLANKNM1"
	h.a.S.PutUsers([]slack.User{{ID: id, TeamID: fakeslack.TeamID, Name: "zw", Profile: slack.Profile{DisplayName: "zw", RealName: "​"}}})
	p := NewHoverCard(h, image.Rect(120, 600, 200, 622), id, "")
	r := hcLayout(t, p)
	if d := p.PresenceRect(); d.Empty() || d.Min.X <= r.Min.X+16+72+12 {
		t.Errorf("presence %v, want it a space after the empty name (column at x %d)", d, r.Min.X+16+72+12)
	}
}

// hcEnv is a popups host over a core on the in-repo fake Slack, with the
// fixed profile variants fetched (users/info).
func hcEnv(t *testing.T) *tzHost {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	a := core.New(slack.New(fs.Creds()), store.New(""))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a.EnsureUsers(ctx, []string{fakeslack.SelfID, fakeslack.ProfileID, fakeslack.AdminID, fakeslack.DeactivatedID, fakeslack.SlackbotID,
		fakeslack.AppUserID, fakeslack.ExternalID, fakeslack.ExternalAppUserID})
	if u, ok := a.S.User(fakeslack.SelfID); ok {
		a.S.Self = *u
	}
	noNet := func(context.Context, string) ([]byte, error) { return nil, errors.New("no network in tests") }
	th := theme.New(false)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	return &tzHost{a: a, th: th, im: imgcache.New(noNet, "", nil)}
}

// hcLayout lays the card out in a 1000x800 window and returns its rect.
func hcLayout(t *testing.T, p *ProfileCard) image.Rectangle {
	t.Helper()
	ops := new(op.Ops)
	now := time.Date(2026, 11, 8, 15, 42, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		ops.Reset()
		gtx := layout.Context{Ops: ops, Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1000, 800))}
		p.Layout(gtx)
	}
	return p.Rect()
}

// The hover card shows each variant from what core caches: Slack's
// MemberProfileHoverCard order (banner, entity, status, local time,
// buttons), above the trigger, flipped below near the top.
func TestHoverCardVariants(t *testing.T) {
	h := hcEnv(t)
	for _, id := range []string{fakeslack.ProfileID, fakeslack.AdminID, fakeslack.DeactivatedID, fakeslack.SlackbotID} {
		if _, ok := lookupUser(h, id); !ok {
			t.Fatalf("fake users/info didn't serve %s", id)
		}
	}
	anchor := image.Rect(120, 600, 200, 622)
	heights := map[string]int{}
	for _, id := range []string{fakeslack.ProfileID, fakeslack.AdminID, fakeslack.DeactivatedID, fakeslack.SlackbotID, fakeslack.SelfID} {
		p := NewHoverProfileCard(h, anchor, id)
		r := hcLayout(t, p)
		if r.Dx() != 340 {
			t.Errorf("%s: width %d, want Slack's 340", id, r.Dx())
		}
		if r.Max.Y != anchor.Min.Y-hovercard.OffsetY || r.Min.X != anchor.Min.X {
			t.Errorf("%s: card %v, want its bottom-left 12px above the trigger %v", id, r, anchor)
		}
		if p.Dismissed() || p.focus {
			t.Errorf("%s: the hover card took focus or closed itself", id)
		}
		heights[id] = r.Dy()
	}
	// the admin card carries a banner, a local time and buttons; Slackbot's
	// has only "Built by Slack" below its entity
	if heights[fakeslack.AdminID] <= heights[fakeslack.SlackbotID] {
		t.Errorf("admin card (%d) not taller than Slackbot's (%d)", heights[fakeslack.AdminID], heights[fakeslack.SlackbotID])
	}

	// near the window's top it opens below the trigger
	p := NewHoverProfileCard(h, image.Rect(120, 90, 200, 112), fakeslack.ProfileID)
	if r := hcLayout(t, p); r.Min.Y != 112+hovercard.OffsetY {
		t.Errorf("near the top: card %v, want it 12px below the trigger", r)
	}
}

func TestHoverCards(t *testing.T) {
	t.Run("hoverCardDeactivatedButtons", testHoverCardDeactivatedButtons)
	t.Run("hoverCardApp", testHoverCardApp)
	t.Run("hoverCardExternal", testHoverCardExternal)
	t.Run("hoverCardPresenceRule", testHoverCardPresenceRule)
	t.Run("hoverCardHumanPostingThroughApp", testHoverCardHumanPostingThroughApp)
}

func testHoverCardDeactivatedButtons(t *testing.T) {
	h := hcEnv(t)
	u, _ := lookupUser(h, fakeslack.DeactivatedID)
	p := NewHoverProfileCard(h, image.Rect(120, 600, 200, 622), u.ID)
	hcLayout(t, p)
	if !u.Deleted {
		t.Fatal("fixture not deactivated")
	}
	if !p.moreLocal.Empty() {
		t.Error("a deactivated member's card has a ⋮ button")
	}
}

func TestLocalTimeLabel(t *testing.T) {
	h := hcEnv(t)
	h.a.S.Lock()
	h.a.S.Self.TZ = "America/New_York"
	h.a.S.Unlock()
	berlin := core.User{TZ: "Europe/Berlin"}
	tokyo := core.User{TZ: "Asia/Tokyo"}
	hawaii := core.User{TZ: "Pacific/Honolulu"}
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct {
		u    core.User
		now  string
		want string
	}{
		{berlin, "2026-11-08T14:42:00Z", "3:42 PM local time"},
		{tokyo, "2026-11-08T20:00:00Z", "5:00 AM (tomorrow) local time"},
		{hawaii, "2026-11-09T05:30:00Z", "7:30 PM (yesterday) local time"},
	} {
		if got := pfLocalTimeLabel(h, tc.u, at(tc.now)); got != tc.want {
			t.Errorf("%s at %s: %q, want %q", tc.u.TZ, tc.now, got, tc.want)
		}
	}
}

// hcLoad lays p out until cond (its async loads land through Pump).
func hcLoad(t *testing.T, p *ProfileCard, what string, cond func() bool) image.Rectangle {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		r := hcLayout(t, p)
		Pump()
		if cond() {
			return hcLayout(t, p)
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
		_ = r
	}
}

// An app's bot user gets Slack's AppHoverCard (320 wide, above the
// trigger) from apps.profile.get: name, tagline, the menu items that
// apply, Slack's installation summary and Go to App; a message's bot_id
// alone opens the same card.
func testHoverCardApp(t *testing.T) {
	h := hcEnv(t)
	anchor := image.Rect(120, 600, 200, 622)
	p := NewHoverCard(h, anchor, fakeslack.AppUserID, "")
	r := hcLoad(t, p, "the app card", func() bool { return p.app.card != nil && p.app.team != "" })
	if !p.IsApp() {
		t.Fatal("a bot user got the member card")
	}
	if r.Dx() != 320 || r.Max.Y != anchor.Min.Y-hovercard.OffsetY || r.Min.X != anchor.Min.X {
		t.Errorf("app card %v, want 320 wide with its bottom-left 12px above %v", r, anchor)
	}
	c := *p.app.card
	if c.Name != "Deploy Bot" || c.Tagline == "" || c.External {
		t.Errorf("card %+v", c)
	}
	var labels []string
	for _, it := range p.appMenu(c, h.a.Self()) {
		labels = append(labels, it.label)
	}
	if got := strings.Join(labels, "|"); got != "About this app|Configuration|Add this app to a channel…|Add to VIP" {
		t.Errorf("menu %q", got)
	}
	if !p.appShowDM(c) {
		t.Error("no Go to App for the app's bot user")
	}
	sum := p.appSummary(c, h.a.Self())
	if len(sum) != 1 || sum[0].s != "Deploy Bot is installed on Fake Club." {
		t.Errorf("summary %+v", sum)
	}
	// installer wording when the home team isn't known
	p.app.team = ""
	if sum := p.appSummary(c, h.a.Self()); len(sum) != 2 || !sum[0].mention || sum[0].s != "@avery.admin" || sum[1].s != " added Deploy Bot to this workspace." {
		t.Errorf("installer summary %+v", sum)
	}

	b := NewHoverCard(h, anchor, "", fakeslack.AppBotID)
	hcLoad(t, b, "the bot's app card", func() bool { return b.app.card != nil })
	if !b.IsApp() || b.app.card.Name != "Deploy Bot" {
		t.Errorf("bot-only card: app=%v %+v", b.IsApp(), b.app.card)
	}

	// another org's app: the external banner, no Configuration
	x := NewHoverCard(h, anchor, fakeslack.ExternalAppUserID, "")
	xr := hcLoad(t, x, "the external app card", func() bool { return x.app.card != nil && x.app.team != "" })
	if !x.app.card.External || x.app.team != "Partner Co" {
		t.Errorf("external app %+v team %q", x.app.card, x.app.team)
	}
	for _, it := range x.appMenu(*x.app.card, h.a.Self()) {
		if it.label == "Configuration" {
			t.Error("another org's app offers Configuration")
		}
	}
	if xr.Dy() <= r.Dy()-200 {
		t.Errorf("external card %v suspiciously short next to %v", xr, r)
	}
}

// A Slack Connect member's card carries AppExternalTeamBanner with the
// partner team's name; members of the workspace don't.
func testHoverCardExternal(t *testing.T) {
	h := hcEnv(t)
	anchor := image.Rect(120, 600, 200, 622)
	in := NewHoverCard(h, anchor, fakeslack.ProfileID, "")
	inR := hcLayout(t, in)
	p := NewHoverCard(h, anchor, fakeslack.ExternalID, "")
	hcLoad(t, p, "the partner team", func() bool { return p.teamName != "" })
	if p.IsApp() || p.teamName != "Partner Co" {
		t.Fatalf("external member: app=%v team %q", p.IsApp(), p.teamName)
	}
	if in.teamName != "" || in.teamAsked {
		t.Error("a workspace member's card looked up a team")
	}
	u, _ := lookupUser(h, fakeslack.ExternalID)
	if !u.External {
		t.Fatal("fixture not external")
	}
	if !pfShowsPresence(u) {
		t.Error("an external member has no presence")
	}
	_ = inR
}

// Slackbot's card shows its presence (Slack's heart), a deactivated
// member's none, a bot's none (on the click card).
func testHoverCardPresenceRule(t *testing.T) {
	h := hcEnv(t)
	sb, _ := lookupUser(h, fakeslack.SlackbotID)
	gone, _ := lookupUser(h, fakeslack.DeactivatedID)
	bot, _ := lookupUser(h, fakeslack.AppUserID)
	if !sb.IsBot || sb.Presence != "active" {
		t.Fatalf("fixture: Slackbot %+v", sb)
	}
	if !pfShowsPresence(sb) {
		t.Error("Slackbot's card hides its presence")
	}
	if pfShowsPresence(gone) || pfShowsPresence(bot) {
		t.Error("presence on a deactivated member or a bot")
	}
}

// A bot or app user's card has no local time row: Slack's hover card
// (ProfileHoverCard, useProfileHoverApp) and click card
// (ProfileCardTrigger's ProfileCardContainer) both open the app card for
// a member that isn't human (qSRE isAppOrBot: is_app_user, is_bot, the
// USLACK id), and LocalTime (A05L via dD/2) draws nothing for a member
// with neither a tz nor a tz_offset.
func TestBotCardNoLocalTime(t *testing.T) {
	h := hcEnv(t)
	if u, ok := lookupUser(h, fakeslack.AppUserID); !ok || !u.IsBot {
		t.Fatalf("fixture %s: %+v", fakeslack.AppUserID, u)
	}
	click := NewProfileCard(h, image.Pt(300, 300), fakeslack.AppUserID)
	r := hcLoad(t, click, "the click card's app card", func() bool { return click.app.card != nil })
	if !click.IsApp() || r.Dx() != 320 {
		t.Errorf("a bot user's click card: app=%v %v, want Slack's 320-wide app card", click.IsApp(), r)
	}
	b := NewBotProfileCard(h, image.Pt(300, 300), fakeslack.AppBotID)
	hcLoad(t, b, "the bot-only click card", func() bool { return b.app.card != nil })
	if !b.IsApp() {
		t.Error("a bot_id-only click card isn't the app card")
	}
	person := NewProfileCard(h, image.Pt(300, 300), fakeslack.ProfileID)
	if hcLayout(t, person); person.IsApp() {
		t.Error("a person's click card is the app card")
	}

	for _, c := range []struct {
		u     core.User
		human bool
	}{
		{core.User{ID: "U1", IsBot: true}, false},
		{core.User{ID: "U2", AppUser: true}, false}, // is_app_user without is_bot
		{core.User{ID: "USLACK"}, false},
		{core.User{ID: fakeslack.SlackbotID, IsBot: true}, true}, // USLACKBOT (core marks it IsBot): the member card's "Built by Slack"
		{core.User{ID: "U3"}, true},
	} {
		if got := pfHuman(c.u); got != c.human {
			t.Errorf("pfHuman(%+v) = %v, want %v", c.u, got, c.human)
		}
	}
	for _, c := range []struct {
		u     core.User
		clock bool
	}{
		{core.User{TZ: "Europe/Berlin", TZOffset: 3600}, true},
		{core.User{TZOffset: -18000}, true},
		{core.User{TZ: "Europe/London"}, true}, // offset 0, but a tz
		{core.User{}, false},                   // no tz, offset 0: getMemberTimezoneOffset 0 is falsy
		{core.User{TZ: "undefined"}, false},
	} {
		if got := pfHasClock(c.u); got != c.clock {
			t.Errorf("pfHasClock(%+v) = %v, want %v", c.u, got, c.clock)
		}
	}
}

// A person posting through an app (a /giphy post, a user-token post): the
// message carries the app's bot, but the member is human, so the hover
// card is the member's (useProfileHoverApp: no app for a human), never
// the app's.
func testHoverCardHumanPostingThroughApp(t *testing.T) {
	h := hcEnv(t)
	anchor := image.Rect(300, 600, 400, 620)
	p := NewHoverCard(h, anchor, fakeslack.ProfileID, fakeslack.AppBotID)
	r := hcLayout(t, p)
	if p.IsApp() {
		t.Fatal("a person posting through an app got the app card")
	}
	if r.Dx() != 340 {
		t.Errorf("the card is %v, want the member card (340 wide)", r)
	}
}
