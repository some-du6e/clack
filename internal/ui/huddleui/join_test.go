package huddleui

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/system"
	"gioui.org/op"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/huddle"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

func TestHuddleJoinFlows(t *testing.T) {
	t.Run("LiveRooms", testLiveRooms)
	t.Run("CopyHuddleLink", testCopyHuddleLink)
	t.Run("StartHuddleFromCard", testStartHuddleFromCard)
	t.Run("StartPaths", testStartPaths)
}

type nopHost struct{ inval int }

func (h *nopHost) Core() *core.App           { return nil }
func (h *nopHost) Theme() *theme.Theme       { return nil }
func (h *nopHost) Images() *imgcache.Cache   { return nil }
func (h *nopHost) Invalidate()               { h.inval++ }
func (h *nopHost) Navigate(string)           {}
func (h *nopHost) OpenThread(string, string) {}
func (h *nopHost) Toast(string)              {}

func testLiveRooms(t *testing.T) {
	h := &nopHost{}
	c := New(h)
	ev := func(name, raw string) { c.Handle(core.Event{Type: "huddle", Name: name, Raw: json.RawMessage(raw)}) }
	ev("sh_room_join", `{"user":"U1","room":{"id":"R1","channels":["C1"],"participants":["U1"]}}`)
	if n := c.LiveCount("C1"); n != 1 || !c.HeaderLive("C1") {
		t.Fatalf("after join: %d", n)
	}
	ev("sh_room_join", `{"user":"U2","huddle":{"id":"R1","channel_id":"C1"}}`) // no participant list
	if n := c.LiveCount("C1"); n != 2 {
		t.Fatalf("second join: %d", n)
	}
	ev("sh_room_leave", `{"user":"U2","huddle":{"id":"R1","channel_id":"C1"}}`)
	if n := c.LiveCount("C1"); n != 1 {
		t.Fatalf("leave: %d", n)
	}
	ev("sh_room_update", `{"room":{"id":"R1","channels":["C1"],"participants":["U1"],"has_ended":true}}`)
	if c.LiveCount("C1") != 0 || c.HeaderLive("C1") {
		t.Fatal("ended huddle still live")
	}
	if c.Active() || c.In("C1") || h.inval == 0 {
		t.Fatal("state")
	}
	if got := elapsed(3723e9); got != "1:02:03" {
		t.Fatalf("elapsed %q", got)
	}
	if got := elapsed(65e9); got != "1:05" {
		t.Fatalf("elapsed %q", got)
	}
}

// The Huddles link's unread invites (Slack's clientHuddles.unreadInvites,
// YCI0) against fakeslack and the fake Chime: you're in a DM huddle (a
// real session on the fake Chime) when someone rings you in #huddle-test.
// The link names the inviting channel and, under huddles_link_v2, counts
// the invite; the Huddles page marks what it sees 600 ms on, once per
// call while it stays up; starting the huddle, Decline and
// huddle_invite_cancel drop the channel's invites.
func TestHuddleLinkUnreadInvites(t *testing.T) {
	e := newInviteEnv(t, nil)
	c := e.c
	e.app.S.Lock()
	e.app.S.TeamID = fakeslack.TeamID
	e.app.S.Unlock()
	e.app.SetExperimentGroup(ExpHuddlesLinkV2, "on")
	invite := func(ch, call string) {
		raw, _ := json.Marshal(map[string]any{"type": "huddle_invite", "channel_id": ch, "call_id": call,
			"sender_user_id": huddle.FakeRemoteUser, "team_id": fakeslack.TeamID})
		c.Handle(core.Event{Type: "huddle", Name: "huddle_invite", Raw: raw})
	}
	link := func(want HuddleLink, what string) {
		t.Helper()
		if got := c.Link(); got != want {
			t.Fatalf("%s: link %+v, want %+v", what, got, want)
		}
	}
	link(HuddleLink{}, "no huddle, no invite")

	// rung in the DM and starting that huddle (the orchestrator's start)
	// clears its invite; the session (the fake Chime's) is the test's only
	// join: you're in the DM huddle from here on, and the link's facepile
	// is yours (eS has it, and getChannelIdWithActiveHuddle picks your own)
	invite(dmChannel, "R0INVITE00")
	e.shown("the DM invite")
	if n := c.UnreadInvites(); n != 1 {
		t.Fatalf("%d unread invites after the DM's huddle_invite", n)
	}
	link(HuddleLink{Unread: true, Channel: dmChannel, Badge: 1}, "rung in the DM")
	c.Start(dmChannel)
	if n := c.UnreadInvites(); n != 0 {
		t.Fatalf("starting the huddle left %d unread invites", n)
	}
	if _, ok := c.Incoming(); ok {
		t.Fatal("starting the huddle left the invite up")
	}
	waitFor(t, "the DM huddle", func() bool { s := c.Session(); return s != nil && s.State().Phase == huddle.Connected })
	t.Cleanup(c.Leave)
	link(HuddleLink{Channel: dmChannel}, "in the DM huddle")
	rings := len(e.h.ringed())

	// rung in #huddle-test while in it: no sound (you're in a huddle), one
	// unread invite, the link bold with the inviting channel and the badge
	invite(hcChannel, inviteCall)
	e.shown("the invite")
	if n := c.UnreadInvites(); n != 1 {
		t.Fatalf("%d unread invites after one huddle_invite", n)
	}
	if len(e.h.ringed()) != rings {
		t.Fatalf("an invite rang while you're in a huddle: %q", e.h.ringed())
	}
	link(HuddleLink{Unread: true, Channel: hcChannel, Badge: 1}, "invited, huddles_link_v2 on")
	e.app.SetExperimentGroup(ExpHuddlesLinkV2, "")
	link(HuddleLink{Unread: true, Channel: hcChannel}, "invited, huddles_link_v2 unassigned")
	// the page marks nothing with the experiment off
	c.HuddlesPage(true)
	time.Sleep(3 * markInvitesDelay / 2)
	c.HuddlesPage(true)
	if n := c.UnreadInvites(); n != 1 {
		t.Fatalf("huddles_link_v2 off: the page marked invites seen (%d left)", n)
	}
	c.HuddlesPage(false)
	e.app.SetExperimentGroup(ExpHuddlesLinkV2, "on")

	// the same invite again is ignored: still one
	invite(hcChannel, inviteCall)
	time.Sleep(50 * time.Millisecond)
	if n := c.UnreadInvites(); n != 1 {
		t.Fatalf("a repeated invite counted again: %d", n)
	}

	// the Huddles page: 600 ms on, what came in before is seen
	at := time.Now()
	c.HuddlesPage(true)
	if n := c.UnreadInvites(); n != 1 {
		t.Fatalf("marked at once: %d left", n)
	}
	waitFor(t, "the page's mark", func() bool { c.HuddlesPage(true); return c.UnreadInvites() == 0 })
	if d := time.Since(at); d < markInvitesDelay {
		t.Fatalf("marked after %v, before Slack's %v", d, markInvitesDelay)
	}
	link(HuddleLink{Unread: true, Channel: hcChannel}, "seen: the faces again")

	// a new call while the page is up is seen too
	invite(hcChannel, "R0INVITE02")
	waitFor(t, "the second invite", func() bool { return c.UnreadInvites() == 1 })
	waitFor(t, "the second mark", func() bool { c.HuddlesPage(true); return c.UnreadInvites() == 0 })

	// huddle_invite_cancel drops it; the same call ringing again while the
	// page stays up isn't new to it (useMarkHuddlesNotifications' ref), so
	// it stays unread until the page mounts again
	raw, _ := json.Marshal(map[string]any{"type": "huddle_invite_cancel", "channel_id": hcChannel})
	c.Handle(core.Event{Type: "huddle", Name: "huddle_invite_cancel", Raw: raw})
	if _, ok := c.Incoming(); ok {
		t.Fatal("huddle_invite_cancel left the invite")
	}
	link(HuddleLink{Channel: dmChannel}, "cancelled")
	invite(hcChannel, "R0INVITE02")
	e.shown("the invite again")
	for range 8 {
		c.HuddlesPage(true)
		time.Sleep(markInvitesDelay / 4)
	}
	if n := c.UnreadInvites(); n != 1 {
		t.Fatalf("a call the page had seen was marked again: %d left", n)
	}
	c.HuddlesPage(false)
	c.HuddlesPage(true)
	waitFor(t, "the remount's mark", func() bool { return c.UnreadInvites() == 0 })
	c.HuddlesPage(false)

	// off the page, invites pile up; Decline drops the channel's
	invite(hcChannel, "R0INVITE03")
	waitFor(t, "a third invite", func() bool { return c.UnreadInvites() == 1 })
	link(HuddleLink{Unread: true, Channel: hcChannel, Badge: 1}, "off the page")
	c.DeclineInvite()
	waitFor(t, "declined", func() bool { _, ok := c.Incoming(); return !ok && c.UnreadInvites() == 0 })
	link(HuddleLink{Channel: dmChannel}, "declined")
}

// getChannelIdForHuddleLinkFacepile without an invite: the huddle with
// people in it that started first, among the conversations you can be
// rung for; nothing for a live room with nobody in it.
func TestHuddleLinkFacepileChannel(t *testing.T) {
	e := newInviteEnv(t, nil)
	c := e.c
	room := func(ch, id string, start int64, people ...string) {
		raw, _ := json.Marshal(map[string]any{"user": huddle.FakeRemoteUser, "room": map[string]any{"id": id, "channels": []string{ch},
			"participants": people, "date_start": start, "name": ""}})
		c.Handle(core.Event{Type: "huddle", Name: "sh_room_join", Channel: ch, Raw: raw})
	}
	room(hcChannel, "R0LATE", 2000, huddle.FakeRemoteUser)
	room(dmChannel, "R0EARLY", 1000, huddle.FakeRemoteUser)
	if got := c.Link().Channel; got != dmChannel {
		t.Fatalf("facepile channel %q, want the earlier huddle's %s", got, dmChannel)
	}
	room(dmChannel, "R0EARLY", 1000)
	if got := c.Link().Channel; got != hcChannel {
		t.Fatalf("facepile channel %q once the DM huddle emptied, want %s", got, hcChannel)
	}
}

// The huddle menus against the fake Chime and fakeslack: Slack's
// HuddleButtonMenu per state, Copy huddle link through rooms.getLink, and
// a huddle started from the profile card's menu.

// recHost records what the menus do with the ui root (clipboard, toasts,
// the schedule modal) and is a popups.Host so menus can be drawn.
type recHost struct {
	hcHost
	mu       sync.Mutex
	copied   []string
	toasts   []string
	schedule []string
}

func (h *recHost) CopyText(s string) { h.mu.Lock(); h.copied = append(h.copied, s); h.mu.Unlock() }
func (h *recHost) ScheduleHuddle(c string) {
	h.mu.Lock()
	h.schedule = append(h.schedule, c)
	h.mu.Unlock()
}
func (h *recHost) Toast(s string)  { h.mu.Lock(); h.toasts = append(h.toasts, s); h.mu.Unlock() }
func (h *recHost) CloseSecondary() {}
func (h *recHost) ShowOverlay(popups.Overlay) {
}
func (h *recHost) OpenEmojiPicker(image.Point, func(string)) {}
func (h *recHost) OpenProfile(image.Point, string)           {}
func (h *recHost) OpenMessageMenu(image.Point, core.Message) {}
func (h *recHost) OpenLightbox(richtext.Image, core.Message) {}

func (h *recHost) snapshot() (copied, toasts []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.copied...), append([]string(nil), h.toasts...)
}

var _ popups.Host = (*recHost)(nil)

const dmChannel = "D0TESTDM01"

type menuEnv struct {
	*shotEnv
	mh *recHost
}

// newMenuEnv is newShotEnv with the recording host, a DM with the remote
// person, and Slack's scheduled_huddles experiment set to sched.
func newMenuEnv(t *testing.T, dark, sched bool) menuEnv {
	t.Helper()
	e := newShotEnv(t, dark)
	e.h.app.S.PutConv(slack.Conversation{ID: dmChannel, IsIM: true, User: huddle.FakeRemoteUser})
	if sched {
		e.h.app.SetExperimentGroup("scheduled_huddles", "on")
	} else {
		e.h.app.SetExperimentGroup("scheduled_huddles", "off")
	}
	mh := &recHost{hcHost: *e.h}
	e.c.h = mh
	e.c.NoWindow = true
	return menuEnv{e, mh}
}

// testClip is the fake's H.264 test pattern.
func testClip(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "huddle", "testdata", "testsrc-320x180.h264"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// labels flattens a menu: "# heading", "---", or the label.
func labels(items []popups.MenuItem) string {
	var out []string
	for _, it := range items {
		switch {
		case it.Separator:
			out = append(out, "---")
		case it.Header != "":
			out = append(out, "# "+it.Header)
		default:
			out = append(out, it.Label)
		}
	}
	return strings.Join(out, " | ")
}

func (e menuEnv) setLive(ch string, people ...string) {
	e.c.mu.Lock()
	e.c.live[ch] = liveRoom{ID: "R1", Channel: ch, Participants: people}
	e.c.mu.Unlock()
}

// Slack's HuddleButtonMenu (uw9r) in each state.
func TestHeaderMenuStates(t *testing.T) {
	const sched = "# Huddle | %s | Copy huddle link | --- | # Schedule for later | Schedule Huddle"
	flat := newMenuEnv(t, false, false)
	if got := labels(flat.c.MenuItems(hcChannel)); got != "Start Huddle | Copy huddle link" {
		t.Errorf("no scheduled_huddles, idle: %q", got)
	}

	e := newMenuEnv(t, false, true)
	if got, want := labels(e.c.MenuItems(hcChannel)), strings.ReplaceAll(sched, "%s", "Start Huddle"); got != want {
		t.Errorf("idle: %q, want %q", got, want)
	}
	// a DM: the same menu (Schedule Huddle invites everyone in it)
	if got, want := labels(e.c.MenuItems(dmChannel)), strings.ReplaceAll(sched, "%s", "Start Huddle"); got != want {
		t.Errorf("DM: %q, want %q", got, want)
	}
	// live, you're not in it
	e.setLive(hcChannel, huddle.FakeRemoteUser)
	if got, want := labels(e.c.MenuItems(hcChannel)), strings.ReplaceAll(sched, "%s", "Join Huddle"); got != want {
		t.Errorf("live: %q, want %q", got, want)
	}
	// you're in it on another device: still Join Huddle
	e.setLive(hcChannel, huddle.FakeRemoteUser, huddle.FakeSelfUser)
	if got, want := labels(e.c.MenuItems(hcChannel)), strings.ReplaceAll(sched, "%s", "Join Huddle"); got != want {
		t.Errorf("other device: %q, want %q", got, want)
	}
	// shared with another organization: no Schedule for later
	e.h.app.S.PutConv(slack.Conversation{ID: "C0SHARED", Name: "shared", IsChannel: true, IsMember: true, IsExtShared: true})
	if got := labels(e.c.MenuItems("C0SHARED")); got != "# Huddle | Start Huddle | Copy huddle link" {
		t.Errorf("Slack Connect channel: %q", got)
	}

	// in it on this device: no huddle item (the button itself leaves)
	e.join(nil, nil)
	if got, want := labels(e.c.MenuItems(hcChannel)), "# Huddle | Copy huddle link | --- | # Schedule for later | Schedule Huddle"; got != want {
		t.Errorf("in it: %q, want %q", got, want)
	}

	// Schedule Huddle opens the schedule modal for the channel
	for _, it := range e.c.MenuItems(hcChannel) {
		if it.Label == "Schedule Huddle" {
			it.Do()
		}
	}
	if e.mh.schedule == nil || e.mh.schedule[0] != hcChannel {
		t.Errorf("Schedule Huddle opened %v", e.mh.schedule)
	}

	// the profile card's call menu
	if got := labels(e.c.MemberMenuItems(huddle.FakeRemoteUser)); got != "Start Huddle | Copy huddle link" {
		t.Errorf("card, DM exists: %q", got)
	}
	if got := labels(e.c.MemberMenuItems("U0NODM0001")); got != "Start Huddle" {
		t.Errorf("card, no DM: %q", got)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type failCaller struct{}

func (failCaller) Call(context.Context, string, url.Values, any) error {
	return &slack.Error{Code: "channel_not_found"}
}

// Copy huddle link: rooms.getLink's link on the clipboard and Slack's
// "Huddle link copied"; a failed fetch copies nothing and says so.
func testCopyHuddleLink(t *testing.T) {
	e := newMenuEnv(t, false, true)
	fk := huddle.NewFake(testClip(t), t.Errorf)
	t.Cleanup(fk.Close)
	e.c.Client = fk.Caller()
	var copy popups.MenuItem
	for _, it := range e.c.MenuItems(hcChannel) {
		if it.Label == "Copy huddle link" {
			copy = it
		}
	}
	if copy.Do == nil || copy.Icon != "link" {
		t.Fatalf("no Copy huddle link item: %+v", copy)
	}
	copy.Do()
	waitFor(t, "the copy toast", func() bool { _, ts := e.mh.snapshot(); return len(ts) > 0 })
	copied, toasts := e.mh.snapshot()
	if want := huddle.FakeLinkBase + hcChannel; len(copied) != 1 || copied[0] != want {
		t.Errorf("copied %q, want %q", copied, want)
	}
	if toasts[0] != "Huddle link copied" {
		t.Errorf("toast %q", toasts[0])
	}

	e.c.Client = failCaller{}
	e.c.CopyLink(hcChannel)
	waitFor(t, "the failure toast", func() bool { _, ts := e.mh.snapshot(); return len(ts) > 1 })
	copied, toasts = e.mh.snapshot()
	if len(copied) != 1 || toasts[1] != "Couldn’t copy huddle link. Try again." {
		t.Errorf("after a failed fetch: copied %q, toasts %q", copied, toasts)
	}
}

// The profile card's Huddle → Start Huddle with someone you have no DM
// with: conversations.open on fakeslack, then rooms.join on the fake
// Chime in the new DM.
func testStartHuddleFromCard(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	st := store.New("")
	st.PutUsers([]slack.User{
		{ID: huddle.FakeSelfUser, Name: "me", RealName: "Test Self"},
		{ID: huddle.FakeRemoteUser, Name: "remote", RealName: "Remote Example"},
	})
	app := core.New(slack.New(fs.Creds()), st)
	if u, ok := st.User(huddle.FakeSelfUser); ok {
		app.S.Self = *u
	}
	mh := &recHost{hcHost: hcHost{app: app, th: theme.New(false)}}
	c := New(mh)
	c.SelfID = huddle.FakeSelfUser
	c.NoWindow = true
	fk := huddle.NewFake(testClip(t), t.Errorf)
	t.Cleanup(fk.Close)
	c.Client = fk.Caller()
	c.Tweak = func(o *huddle.Options) { o.Device = huddle.NewToneDevice(440) }

	items := c.MemberMenuItems(huddle.FakeRemoteUser)
	if got := labels(items); got != "Start Huddle" {
		t.Fatalf("card menu %q", got)
	}
	items[0].Do()
	waitFor(t, "the huddle in the new DM", func() bool { return c.Session() != nil })
	s := c.Session()
	t.Cleanup(s.Leave)
	dm := c.dmWith(huddle.FakeRemoteUser)
	if dm == "" || s.Channel() != dm {
		t.Fatalf("huddle in %q, DM %q", s.Channel(), dm)
	}
	if got := fs.OpenedDMs(); len(got) != 1 || got[0] != huddle.FakeRemoteUser {
		t.Errorf("conversations.open users %q", got)
	}
	waitState(t, s, "connected", func(st huddle.State) bool { return st.Phase == huddle.Connected })
	// now the card's menu leaves, and the DM has a link to copy
	if got := labels(c.MemberMenuItems(huddle.FakeRemoteUser)); got != "Leave Huddle | Copy huddle link" {
		t.Errorf("card menu in the huddle: %q", got)
	}
	// a second start with the same person reuses the DM
	c.StartWith(huddle.FakeRemoteUser)
	time.Sleep(200 * time.Millisecond)
	if got := fs.OpenedDMs(); len(got) != 1 {
		t.Errorf("conversations.open again: %q", got)
	}
}

// Pictures of the menus (CLACK_SHOTS): the caret menu idle (grouped and
// flat), live and in the huddle, in light and dark, and the card's menu.
func TestHeaderMenuShots(t *testing.T) {
	type shot struct {
		name  string
		sched bool
		state string // idle | live | in | card
	}
	shots := []shot{{"idle", true, "idle"}, {"idle-flat", false, "idle"}, {"live", true, "live"}, {"in", true, "in"}, {"card", true, "card"}}
	for _, dark := range []bool{false, true} {
		suffix := "light"
		page := color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
		if dark {
			suffix, page = "dark", color.NRGBA{R: 0x1a, G: 0x1d, B: 0x21, A: 0xff}
		}
		for _, sh := range shots {
			e := newMenuEnv(t, dark, sh.sched)
			switch sh.state {
			case "live":
				e.setLive(hcChannel, huddle.FakeRemoteUser, "U0THIRD")
			case "in":
				e.join(nil, nil)
			}
			var items []popups.MenuItem
			if sh.state == "card" {
				items = e.c.MemberMenuItems(huddle.FakeRemoteUser)
			} else {
				items = e.c.MenuItems(hcChannel)
			}
			const W, H = 360, 300
			var m *popups.Menu
			img := render(t, "header-menu-"+sh.name+"-"+suffix, W, H, func(gtx C) {
				theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, page)
				bx, by := gtx.Dp(150), gtx.Dp(12)
				btn := gtx.Dp(28)
				var caret image.Rectangle
				if sh.state == "live" || sh.state == "in" {
					off := op.Offset(image.Pt(bx, by)).Push(gtx.Ops)
					e.c.HeaderPill(gtx, e.h.th, hcChannel, btn)
					off.Pop()
					cx := bx + e.c.HeaderCaretX(gtx, e.h.th, hcChannel)
					caret = image.Rect(cx, by, cx+gtx.Dp(hdrCaret), by+btn)
				} else {
					caret = image.Rect(bx+gtx.Dp(74), by, bx+gtx.Dp(94), by+btn)
				}
				if m == nil {
					w := MenuWidth(gtx, e.h.th, items)
					a := MenuAnchor(gtx, caret, w)
					if sh.state == "card" { // CallMenu: 305 wide, 10px under the button
						w = 305
						x := caret.Min.X + (caret.Dx()-gtx.Dp(305))/2
						a = image.Rect(x, caret.Min.Y, x+gtx.Dp(305), caret.Max.Y+gtx.Dp(10))
					}
					m = popups.NewMenuOpts(e.mh, items, popups.MenuOpts{Width: w, Anchor: a, Side: popups.Below})
				}
				m.Layout(gtx)
			})
			bg := popups.ColorsOf(e.h.th).Bg
			if n := pixeltest.Count(img, img.Bounds(), bg, 4); n < 150*28*shotScale*shotScale {
				t.Errorf("%s-%s: no menu card (%d px of %v)", sh.name, suffix, n, bg)
			}
		}
	}
}

// computeShouldShowJoinPreview: with huddles_show_join_preview on, a start
// or join opens the preview first, except from the invite window or for
// the huddle you're already in; Join starts the huddle with the
// preview's mic and camera.
func TestJoinPreviewFlow(t *testing.T) {
	e := newShotEnv(t, false)
	c := e.c
	if c.shouldPreview(hcChannel, EntryHeaderButton) {
		t.Fatal("preview with the pref unset (Slack: off)")
	}
	setPrefs(e.h.app, map[string]any{"huddles_show_join_preview": true})
	c.NoWindow = false
	if !c.shouldPreview(hcChannel, EntryHeaderButton) {
		t.Fatal("no preview with huddles_show_join_preview on")
	}
	if c.shouldPreview(hcChannel, EntryInviteWindow) {
		t.Fatal("preview from the invite window")
	}

	clip, err := os.ReadFile(filepath.Join("..", "..", "huddle", "testdata", "testsrc-320x180.h264"))
	if err != nil {
		t.Fatal(err)
	}
	fk := huddle.NewFake(clip, t.Errorf)
	t.Cleanup(fk.Close)
	c.Client = fk.Caller()
	c.NoWindow = true // the huddle window; the preview is driven by hand
	c.Tweak = func(o *huddle.Options) {
		o.Device = huddle.NewToneDevice(440)
		o.OpenCamera = func(func(string, ...any)) (huddle.Camera, error) { return huddle.NewTestCamera(320, 180, 15), nil }
	}
	w := &previewWindow{c: c, channel: hcChannel, entry: EntryHeaderButton, micOn: false, camOn: true}
	c.mu.Lock()
	c.pwin = w
	c.mu.Unlock()
	w.join(false)
	w.join(false) // a double click joins once
	var s *huddle.Session
	for end := time.Now().Add(15 * time.Second); s == nil && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		s = c.Session()
	}
	if s == nil {
		t.Fatal("Join didn't start the huddle")
	}
	t.Cleanup(s.Leave)
	if !s.State().Muted {
		t.Fatal("the preview's mic was off but the huddle started unmuted")
	}
	waitState(t, s, "the preview's camera on", func(st huddle.State) bool {
		return st.Camera.State == huddle.CameraOn || st.Camera.State == huddle.CameraStarting
	})
	if c.shouldPreview(hcChannel, EntryHeaderButton) {
		t.Fatal("preview for the huddle you're in")
	}
}

// Pictures of the join preview (CLACK_SHOTS: join-preview-*.png): start in
// a channel with the camera off, the camera on while you talk (the white
// talking border and pill), the microphone menu, and joining a huddle
// someone's in.
func TestHuddleShotsJoinPreview(t *testing.T) {
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		e := newShotEnv(t, dark)
		c := e.c
		th := theme.New(dark)
		var cl previewClicks
		var vid videoOps
		shot := func(name string, v previewView) *image.RGBA {
			return render(t, "join-preview-"+name+"-"+mode, previewW, previewH, func(gtx C) {
				layoutPreview(gtx, th, c, v, &cl, &vid)
			})
		}
		base := func() previewView {
			v := previewView{Self: huddle.FakeSelfUser, MicOn: true, Labels: [3]string{"MacBook Pro Microphone", "MacBook Pro Speakers", "FaceTime HD Camera"}}
			v.Title, v.Avatars, v.JoinLabel = c.previewTitle(hcChannel)
			return v
		}
		img := shot("start", base())
		k := previewInkFor(th)
		if n := pixeltest.Count(img, image.Rect(0, (previewH-90)*shotScale, previewW*shotScale, previewH*shotScale), k.join, 10); n < 400 {
			t.Fatalf("%s: no Start Huddle button (%d px)", mode, n)
		}

		// a real preview: the tone mic talking, the test camera on
		p := huddle.StartPreview(huddle.Options{Device: huddle.NewToneDevice(440), OpenCamera: func(func(string, ...any)) (huddle.Camera, error) {
			return huddle.NewTestCamera(320, 180, 15), nil
		}}, true)
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && !(p.Talking() && p.Frame().Img != nil); time.Sleep(20 * time.Millisecond) {
		}
		v := base()
		v.CamOn, v.Talking = true, p.Talking()
		f := p.Frame()
		v.Frame, v.FrameSeq = f.Img, f.Seq
		p.Close()
		if v.Frame == nil || !v.Talking {
			t.Fatalf("%s: preview frame %v talking %v", mode, v.Frame != nil, v.Talking)
		}
		img = shot("camera-talking", v)
		white := image.Rect(16*shotScale, 100*shotScale, 40*shotScale, 600*shotScale)
		if n := pixeltest.Count(img, white, hudWhite, 4); n < 200 {
			t.Fatalf("%s: no talking border (%d white px at the video's left edge)", mode, n)
		}

		v = base()
		v.Menu = "mic"
		v.MenuItems = []previewItem{{Label: "System default"}, {Key: "a", Label: "MacBook Pro Microphone", Checked: true}, {Key: "b", Label: "AirPods Pro"}}
		shot("mic-menu", v)

		v = base()
		v.MicOn, v.MicBad, v.CamBad = false, true, true
		v.Labels[2] = "No cameras found"
		shot("no-devices", v)

		c.mu.Lock()
		c.live[hcChannel] = liveRoom{ID: "R1", Channel: hcChannel, Participants: []string{huddle.FakeRemoteUser}}
		c.mu.Unlock()
		v = base()
		if v.JoinLabel != "Join" {
			t.Fatalf("join label %q with someone there", v.JoinLabel)
		}
		shot("join", v)
		e.h.app.S.PutConv(slack.Conversation{ID: dmChannel, IsIM: true, User: huddle.FakeRemoteUser})
		v = base()
		v.Title, v.Avatars, v.JoinLabel = c.previewTitle(dmChannel)
		shot("dm", v)
	}
}

// The suggestion's test seam (recommend.go). The red commit replaces this
// file with a stub: the test then runs on the code before it.

func isRecommend(n Notification) bool { return n.Recommend }

// A huddle_recommend, the server's suggestion to join the huddle going on
// in a conversation, shows as Slack's showHuddleRecommendNotification
// shows it (recommend.go): no title, the conversation as the subtitle,
// "{A and B} are talking in {conversation}."; nothing under Do Not
// Disturb (13) or in a muted conversation (12), each logged with its
// reason. Clack showed nothing. Synthetic people only.
func TestHuddleRecommendLikeSlack(t *testing.T) {
	recommend := func(e *inviteEnv, users ...string) {
		raw, _ := json.Marshal(map[string]any{"type": "huddle_recommend", "channel_id": hcChannel, "talking_users": users})
		e.c.Handle(core.Event{Type: "huddle", Name: "huddle_recommend", Raw: raw})
	}
	e := newInviteEnv(t, nil)
	// Do Not Disturb first: core asks dnd.info once
	e.fs.SetDND(map[string]any{"snooze_enabled": true, "snooze_endtime": time.Now().Add(time.Hour).Unix()})
	recommend(e, huddle.FakeRemoteUser)
	time.Sleep(500 * time.Millisecond)
	if n := e.h.notifications(); len(n) != 0 {
		t.Errorf("a suggestion under Do Not Disturb showed: %+v", n)
	}
	e.app.SetDNDStatus(core.DNDStatus{})

	recommend(e, huddle.FakeRemoteUser, huddle.FakeSelfUser)
	waitFor(t, "the suggestion", func() bool { return len(e.h.notifications()) == 1 })
	n := e.h.notifications()[0]
	who, other := e.c.displayName(huddle.FakeRemoteUser), e.c.displayName(huddle.FakeSelfUser)
	want := who + " and " + other + " are talking in #huddle-test."
	if n.Body != want || n.PlainBody != want || n.Title != "" || n.Subtitle != "#huddle-test" || !isRecommend(n) || n.Channel != hcChannel || len(n.Buttons) != 0 {
		t.Errorf("the suggestion: title %q, subtitle %q, body %q (plain %q), recommend %v, channel %q, %d buttons; want no title, #huddle-test and %q",
			n.Title, n.Subtitle, n.Body, n.PlainBody, isRecommend(n), n.Channel, len(n.Buttons), want)
	}

	e.app.S.Lock()
	e.app.S.Muted = map[string]bool{hcChannel: true}
	e.app.S.Unlock()
	recommend(e, huddle.FakeRemoteUser)
	time.Sleep(500 * time.Millisecond)
	if n := e.h.notifications(); len(n) != 1 {
		t.Errorf("a suggestion in a muted conversation showed: %d notifications", len(n))
	}
}

// TestShareButtonStates: HuddleToolbarScreenshareButton's icon, tooltip
// and states (useScreenShareProps, Q9Yv), and the limit
// (getRemotePeersWithScreenshareEnabledCount > 1).
func TestShareButtonStates(t *testing.T) {
	e := newShotEnv(t, false)
	self := huddle.Participant{UserID: huddle.FakeSelfUser, Self: true}
	st := huddle.State{Participants: []huddle.Participant{self, {UserID: "U1", Sharing: true}}}
	if k := e.c.shareCtl(st); k.icon != "screen" || k.tip != "Share your screen" || k.on || k.dim {
		t.Errorf("idle with one other sharing: %+v", k)
	}
	st.Participants = append(st.Participants, huddle.Participant{UserID: "U2", Sharing: true})
	if k := e.c.shareCtl(st); !k.dim || k.tip != "Screen sharing limit reached" {
		t.Errorf("two others sharing: %+v", k)
	}
	st.Share.State = huddle.ShareOn
	if k := e.c.shareCtl(st); k.icon != "screen-off" || k.tip != "Stop sharing screen" || !k.on || k.dim {
		t.Errorf("sharing: %+v", k)
	}
	// the window's toolbar has it after the camera, the dock too
	ids := func(cs []ctl) string {
		var out []string
		for _, c := range cs {
			out = append(out, c.id)
		}
		return strings.Join(out, " ")
	}
	if got := ids(e.c.dockCtls(huddle.State{})); !strings.Contains(got, "camera videomenu share hand") {
		t.Errorf("dock buttons %q: share should follow the camera and its Video settings caret", got)
	}
}

// TestShareFlow runs Slack's flow against the fake Chime with the test
// screen: the click opens ScreenPickerModal in the window, the screens
// and windows load with thumbnails, Share starts the share (the button
// turns into Stop sharing screen, your share takes the stage), the mini
// panel draws, and Stop Sharing ends it. Shots: share-picker-*,
// share-window-sharing, share-mini-panel, share-alert-*.
func TestShareFlow(t *testing.T) {
	t.Setenv("CLACK_HUDDLE_TESTSCREEN", "1280x720")
	e := newShotEnv(t, false)
	e.c.NoWindow = true // no native mini panel window in tests
	s := e.join(nil, nil)
	waitState(t, s, "connected", func(st huddle.State) bool { return st.Phase == huddle.Connected && len(st.Participants) > 1 })
	e.c.mu.Lock()
	e.c.win = e.w
	e.c.mu.Unlock()
	h := winHost{e.w}
	e.c.shareClick(s, s.State(), h, h.post)
	e.w.runPosts()
	e.c.share.mu.Lock()
	p := e.c.share.picker
	e.c.share.mu.Unlock()
	if p == nil {
		t.Fatal("no picker after the click")
	}
	if k := e.c.shareCtl(s.State()); !k.on {
		t.Error("the button isn't lit while the picker is open")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		p.mu.Lock()
		done := p.loaded
		p.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the picker's sources didn't load")
		}
		time.Sleep(20 * time.Millisecond)
	}
	p.mu.Lock()
	if len(p.screens) != 1 || p.screens[0].src.Name != "Entire Screen" || p.screens[0].src.Thumb == nil || len(p.windows) != 2 {
		t.Fatalf("sources: %d screens, %d windows", len(p.screens), len(p.windows))
	}
	p.mu.Unlock()
	img := shareShot(t, "share-picker-screens", 900, 640, func(gtx C) { e.w.layout(gtx) })
	// the tabs (base-sec) and the empty Share button state: nothing picked
	if p.selected() != nil {
		t.Fatal("a tile is selected before any click")
	}
	ink := pickerInks(true)
	if img != nil {
		if n := pixeltest.Count(img, image.Rect(0, 0, 900*shotScale, 640*shotScale), ink.baseSec, 4); n < 2000 {
			t.Errorf("no picker card (%d px)", n)
		}
	}
	// pick the screen: its tile is selected (otl-hgl-1 border)
	p.mu.Lock()
	p.sel = p.screens[0].src.ID
	p.mu.Unlock()
	img = shareShot(t, "share-picker-selected", 900, 640, func(gtx C) { e.w.layout(gtx) })
	if img != nil {
		if n := pixeltest.Count(img, img.Bounds(), ink.otlHgl, 8); n < 200 {
			t.Errorf("no selected tile border (%d px)", n)
		}
	}
	// the Window tab: the pick clears (onSourceTypeSelected)
	p.mu.Lock()
	p.kind, p.sel = huddle.ShareWindow, ""
	p.mu.Unlock()
	shareShot(t, "share-picker-windows", 900, 640, func(gtx C) { e.w.layout(gtx) })
	// "Share system audio" with huddles_screenshare_share_audio, where
	// the OS can (macOS here)
	old := shareGOOS
	shareGOOS = "darwin"
	defer func() { shareGOOS = old }()
	e.h.app.SetExperimentGroup(ExpShareAudio, "on")
	if !e.c.shareAudioOffered() {
		t.Error("Share system audio not offered on macOS with the experiment on")
	}
	e.h.app.SetExperimentGroup(ExpShareAudio, "off")
	if e.c.shareAudioOffered() {
		t.Error("Share system audio offered with the experiment off")
	}
	e.h.app.SetExperimentGroup(ExpShareAudio, "on")
	p.m.Dismiss()
	shareShot(t, "share-window-idle", 620, 400, func(gtx C) { e.w.layout(gtx) })
	e.c.shareClick(s, s.State(), h, h.post)
	e.w.runPosts()
	e.c.share.mu.Lock()
	p = e.c.share.picker
	e.c.share.mu.Unlock()
	if p == nil {
		t.Fatal("no picker after the second click")
	}
	for deadline := time.Now().Add(10 * time.Second); ; {
		p.mu.Lock()
		done := p.loaded
		p.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the second picker's sources didn't load")
		}
		time.Sleep(20 * time.Millisecond)
	}
	p.mu.Lock()
	p.sel, p.audio = p.screens[0].src.ID, true
	p.mu.Unlock()
	shareShot(t, "share-picker-audio", 900, 640, func(gtx C) { e.w.layout(gtx) })

	// Share: toggleScreenShare with the source and the checkbox
	if !p.share() {
		t.Fatal("Share did nothing")
	}
	p.m.Dismiss()
	st := waitState(t, s, "sharing", func(st huddle.State) bool {
		return st.Share.State == huddle.ShareOn && e.fk.ContentShare().Frames >= 3
	})
	if st.Share.Source.ID != "screen:1:0" || !st.Share.Audio {
		t.Errorf("shared %+v (audio %v)", st.Share.Source, st.Share.Audio)
	}
	if k := e.c.shareCtl(st); k.icon != "screen-off" || k.tip != "Stop sharing screen" || !k.on {
		t.Errorf("sharing button: %+v", k)
	}
	waitState(t, s, "your share on the stage", func(st huddle.State) bool {
		for _, v := range st.Videos {
			if v.Key == huddle.SelfShareKey {
				return true
			}
		}
		return false
	})
	shareShot(t, "share-window-sharing", 620, 400, func(gtx C) { e.w.layout(gtx) })

	// the presenter's mini panel
	mp := &miniPanel{c: e.c, src: st.Share.Source}
	th := theme.Bare(true)
	sh := theme.NewShaper()
	th.SetShapers(sh, sh)
	panel := shareShot(t, "share-mini-panel", panelW, panelH, func(gtx C) { mp.layout(gtx, th) })
	if panel != nil {
		if n := pixeltest.Count(panel, panel.Bounds(), panelBg, 4); n < panelW*panelH*shotScale*shotScale/3 {
			t.Errorf("mini panel background %d px", n)
		}
		if n := pixeltest.Count(panel, image.Rect((panelW-200)*shotScale, 0, panelW*shotScale, panelH*shotScale), panelStop, 8); n < 1500 {
			t.Errorf("no Stop Sharing button at the panel's right (%d px)", n)
		}
	}
	// .p-huddle_mini_panel is -webkit-app-region: drag and its buttons
	// no-drag: the background moves the window, the buttons don't
	// (the buttons from the right: 12dp in, Stop Sharing, then the video
	// and mic buttons, 44dp wide, 12dp apart)
	var pops op.Ops
	pgtx := shotCtx(&pops, panelW, panelH)
	mp.layout(pgtx, th)
	var rt input.Router
	rt.Frame(&pops)
	stopW := 12 + 20 + 12 + 12 + labelSize(pgtx, th, 15, theme.Bold, nsHuddles.T("Stop Sharing")).X/shotScale
	stopX := panelW - 12 - stopW
	moves := func(x, y int) bool {
		a, ok := rt.ActionAt(f32.Pt(float32(x*shotScale), float32(y*shotScale)))
		return ok && a == system.ActionMove
	}
	for _, pt := range []image.Point{{16, 8}, {200, panelH / 2}, {panelW / 2, panelH - 4}, {stopX - 6, panelH / 2}, {stopX - 12 - 44 - 6, panelH / 2}} {
		if !moves(pt.X, pt.Y) { // the edges, the activity, the gaps between buttons
			t.Errorf("the panel at %v isn't its drag region", pt)
		}
	}
	for _, x := range []int{stopX + stopW/2, stopX - 12 - 22, stopX - 12 - 44 - 12 - 22} { // Stop Sharing, video, mic
		if moves(x, panelH/2) {
			t.Errorf("the button at x=%d moves the window", x)
		}
	}
	line, sub := e.c.activityText(st, nil)
	if line == "" || sub != "2 people in the huddle" {
		t.Errorf("activity %q / %q", line, sub)
	}
	// HuddleActivity's joiningMembers: who joins while the panel is up
	// shows for 2s after the last of them; who was there when it opened
	// doesn't
	jp := &miniPanel{c: e.c}
	t0 := time.Now()
	you := huddle.Participant{UserID: huddle.FakeSelfUser, Self: true}
	alone := huddle.State{Channel: st.Channel, Participants: []huddle.Participant{you}}
	if j := jp.joins(alone, t0); len(j) != 0 {
		t.Errorf("joined at open: %v", j)
	}
	two := alone
	two.Participants = []huddle.Participant{you, {UserID: huddle.FakeRemoteUser}}
	j := jp.joins(two, t0.Add(time.Second))
	want := e.c.userName(huddle.FakeRemoteUser) + " joined"
	if line, _ := e.c.activityText(two, j); len(j) != 1 || line != want {
		t.Errorf("one joined: %v, %q (want %q)", j, line, want)
	}
	three := two
	three.Participants = append(append([]huddle.Participant(nil), two.Participants...), huddle.Participant{UserID: "U0THIRD"})
	j = jp.joins(three, t0.Add(1500*time.Millisecond))
	if line, _ := e.c.activityText(three, j); line != "Several people joined" {
		t.Errorf("two joined: %v, %q", j, line)
	}
	if j = jp.joins(three, t0.Add(3400*time.Millisecond)); len(j) != 2 {
		t.Errorf("cleared before 2s after the last join: %v", j)
	}
	if j = jp.joins(three, t0.Add(3600*time.Millisecond)); len(j) != 0 {
		t.Errorf("still joining 2.1s after the last join: %v", j)
	}
	if _, sub := e.c.activityText(alone, nil); sub != "Just you in the huddle" {
		t.Errorf("alone: %q", sub)
	}
	if r := panelPlace(image.Rect(0, 0, 1920, 1080), 1); r != image.Rect(650, 920, 1270, 980) {
		t.Errorf("panel placed at %v on a 1920×1080 screen", r)
	}

	// Stop Sharing
	e.c.stopShare(s)
	waitState(t, s, "share off", func(st huddle.State) bool { return st.Share.State == huddle.ShareOff })
	deadline = time.Now().Add(10 * time.Second)
	for e.fk.ContentShare().Leaves < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the content attendee didn't leave")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if k := e.c.shareCtl(s.State()); k.icon != "screen" || k.on {
		t.Errorf("after stopping: %+v", k)
	}

	// the alerts: noSystemScreenShare (macOS's text with its link) and
	// ScreenShareNotReadableError, in the window and above the dock
	e.c.setShareAlert(alertNoScreenShare)
	parts, link := alertParts(alertNoScreenShare)
	var text strings.Builder
	for _, p := range parts {
		text.WriteString(p.Text)
	}
	if got := text.String(); got != "Allow screen recording access in system preferences. If you’ve already granted permissions, quit and reopen "+AppName+"." || link == "" {
		t.Errorf("permission alert %q (link %q)", got, link)
	}
	img = shareShot(t, "share-alert-permission", 620, 400, func(gtx C) { e.w.layout(gtx) })
	if img != nil {
		if n := pixeltest.Count(img, image.Rect(0, 30*shotScale, 620*shotScale, 140*shotScale), hudWarnBg, 6); n < 2000 {
			t.Errorf("no alert banner (%d px)", n)
		}
	}
	e.c.mu.Lock()
	e.c.win = nil
	e.c.mu.Unlock()
	shareShot(t, "share-alert-dock", 1000, 140, func(gtx C) {
		theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
		e.c.LayoutDock(gtx, e.h.th)
	})
	e.c.setShareAlert(alertShareBusy)
	parts, _ = alertParts(alertShareBusy)
	if len(parts) == 0 || !strings.HasPrefix(parts[0].Text, "You may be screensharing in another app.") {
		t.Errorf("busy alert %+v", parts)
	}
	e.c.mu.Lock()
	e.c.win = e.w
	e.c.mu.Unlock()
	shareShot(t, "share-alert-busy", 620, 400, func(gtx C) { e.w.layout(gtx) })
	e.c.setShareAlert("")
}

// shareShot is render where there's a GPU (CLACK_PIXEL_TESTS), saved under
// CLACK_SHOTS; elsewhere it lays the frame out twice and returns nil, so
// the flow above runs in plain go test too.
func shareShot(t *testing.T, name string, w, h int, f func(gtx C)) *image.RGBA {
	t.Helper()
	if os.Getenv("CLACK_PIXEL_TESTS") != "" {
		return render(t, name, w, h, f)
	}
	var ops op.Ops
	for i := 0; i < 2; i++ {
		ops.Reset()
		f(shotCtx(&ops, w, h))
	}
	return nil
}

// Every way into a 1:1 huddle, against the fake Chime: the DM header's
// button, Cmd/Ctrl+Shift+H (and again to leave), /huddle and the Start a
// Huddle picker (all Begin). Each start is one rooms.join in the DM with
// Slack's joinRoom shape, and nothing that rings: Slack's server rings
// the other member on rooms.join (the profile card's path, with
// conversations.open first, is TestStartHuddleFromCard).
func testStartPaths(t *testing.T) {
	e := newMenuEnv(t, false, false)
	e.c.Tweak = func(o *huddle.Options) { o.Device = huddle.NewToneDevice(440) }
	start := func(name string, do func()) {
		t.Helper()
		fk := huddle.NewFake(testClip(t), t.Errorf)
		defer fk.Close()
		e.c.Client = fk.Caller()
		do()
		waitFor(t, name+": the huddle", func() bool { return e.c.Session() != nil })
		s := e.c.Session()
		if s.Channel() != dmChannel {
			t.Fatalf("%s: huddle in %q", name, s.Channel())
		}
		calls := fk.Calls()
		if len(calls) != 1 || calls[0].Method != "rooms.join" || calls[0].Params.Get("channel_id") != dmChannel ||
			calls[0].Params.Get("multidevice") != "false" || calls[0].Params.Get("regions") == "" {
			t.Fatalf("%s: Slack calls %+v", name, calls)
		}
		if name == "shortcut" {
			e.c.ShortcutToggle("") // Cmd/Ctrl+Shift+H again: leave
		} else {
			e.c.Leave()
		}
		waitFor(t, name+": left", func() bool { return !e.c.Active() })
	}
	start("header button", func() { e.c.Begin(dmChannel, EntryHeaderButton) })
	start("live header pill", func() { e.c.Toggle(dmChannel) })
	start("shortcut", func() { e.c.ShortcutToggle(dmChannel) })
	start("/huddle", func() { e.c.Begin(dmChannel, "") })
	start("Start a Huddle picker", func() { e.c.Begin(dmChannel, EntryHuddlesPage) })

	// the shortcut without a conversation on screen does nothing
	e.c.ShortcutToggle("")
	time.Sleep(50 * time.Millisecond)
	if e.c.Active() {
		t.Fatal("shortcut with no conversation started a huddle")
	}
}

// tileEnv is a joined fake huddle (for its video) and a window to draw.
func tileEnv(t *testing.T) (*shotEnv, *huddle.Session, string) {
	t.Helper()
	e := newShotEnv(t, false)
	e.h.app.S.PutUsers([]slack.User{{ID: "U0CAMERA01", Name: "camera", RealName: "Camera Person"},
		{ID: "U0CALLEE01", Name: "callee", RealName: "Callee Person"}})
	s := e.join(nil, nil)
	st := waitState(t, s, "video", func(st huddle.State) bool {
		return st.Phase == huddle.Connected && len(st.Videos) > 0 && s.Frame(st.Videos[0].Key).Img != nil
	})
	return e, s, st.Videos[0].Key
}

// The participant tiles in each state, as Slack's HuddlePeerTile draws
// them (pictures under CLACK_SHOTS: tiles-*.png).
func TestHuddleShotsTiles(t *testing.T) {
	e, s, vid := tileEnv(t)
	now := time.Now()
	self := huddle.Participant{UserID: huddle.FakeSelfUser, AttendeeID: "att-self", InMedia: true, Self: true}
	remote := huddle.Participant{UserID: huddle.FakeRemoteUser, AttendeeID: "att-remote", InMedia: true}
	base := huddle.State{Phase: huddle.Connected, RoomID: huddle.FakeRoomID, Channel: hcChannel}
	stage := func(name string, st huddle.State) *image.RGBA {
		return render(t, name, 620, 320, func(gtx C) {
			theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
			e.w.stage(gtx, s, st, image.Rectangle{Max: gtx.Constraints.Max}, now)
		})
	}
	// two tiles side by side: the left one's box, for the checks
	twoTiles := func(gtx C) (image.Rectangle, image.Rectangle) {
		g := compactTiles(gtx, image.Rectangle{Max: gtx.Constraints.Max}, 2)
		return g.tiles[0], g.tiles[1]
	}
	var ops = shotCtx(nil, 620, 320)
	left, right := twoTiles(ops)

	// speaking: you sort first, so the remote person is the right tile
	speaking := remote
	speaking.SpokeAt = now
	st := base
	st.Participants = []huddle.Participant{self, speaking}
	img := stage("tiles-speaking", st)
	// Slack's active speaker: a white outline just outside the tile, not green
	ring := image.Rect(right.Min.X-3*shotScale, right.Min.Y+40*shotScale, right.Min.X, right.Max.Y-40*shotScale)
	if n := pixeltest.Count(img, ring, hudWhite, 10); n < ring.Dx()*ring.Dy()/2 {
		t.Fatalf("no white outline on the speaker (%d px of %d)", n, ring.Dx()*ring.Dy())
	}
	old := color.NRGBA{R: 0x2b, G: 0xac, B: 0x76, A: 0xff} // Clack's old green border
	if n := pixeltest.Count(img, right.Inset(-4*shotScale), old, 8); n > 20 {
		t.Fatalf("a green speaking border (%d px)", n)
	}
	// the mic pill: white, with the green bars
	pill := image.Rect(right.Min.X+8*shotScale, right.Max.Y-36*shotScale, right.Min.X+44*shotScale, right.Max.Y-8*shotScale)
	if n := pixeltest.Count(img, pill, speakerGreen, 40); n < 20 {
		t.Fatalf("no speaking bars (%d px)", n)
	}
	if n := pixeltest.Count(img, pill, hudWhite, 8); n < pill.Dx()*pill.Dy()/3 {
		t.Fatalf("speaking pill isn't white (%d px)", n)
	}
	darkSq := color.NRGBA{R: 0x1a, G: 0x3d, B: 0x2e, A: 0xff} // Clack's old dark chip
	if n := pixeltest.Count(img, pill.Inset(-4*shotScale), darkSq, 10); n > 20 {
		t.Fatalf("the old dark speaking chip (%d px)", n)
	}
	// nobody speaking on your tile: no outline there
	if n := pixeltest.Count(img, image.Rect(left.Min.X-3*shotScale, left.Min.Y+40*shotScale, left.Min.X, left.Max.Y-40*shotScale), hudWhite, 10); n > 10 {
		t.Fatalf("an outline on a quiet tile (%d px)", n)
	}

	// muted: the dark translucent pill with the struck-through mic
	muted := remote
	muted.Muted = true
	st.Participants = []huddle.Participant{self, muted}
	img = stage("tiles-muted", st)
	if n := pixeltest.Count(img, pill, hudWhite, 30); n < 15 {
		t.Fatalf("no mic-off glyph (%d px)", n)
	}
	if n := pixeltest.Count(img, pill, speakerGreen, 40); n > 5 {
		t.Fatalf("speaking bars while muted (%d px)", n)
	}

	// camera: the video fills the tile
	cam := huddle.Participant{UserID: "U0CAMERA01", AttendeeID: "att-cam", InMedia: true, Camera: true}
	st.Participants = []huddle.Participant{self, cam}
	st.Videos = []huddle.Video{{Key: vid, AttendeeID: "att-cam", UserID: "U0CAMERA01"}}
	img = stage("tiles-camera", st)
	avatarGreen := color.NRGBA{R: 0x00, G: 0x7a, B: 0x5a, A: 0xff}
	if n := pixeltest.Count(img, right.Inset(20*shotScale), avatarGreen, 6); n > right.Dx()*right.Dy()/4 {
		t.Fatalf("camera tile shows the avatar (%d px)", n)
	}

	// a screen share takes the stage; no "<name>'s screen" chip
	st.Participants = []huddle.Participant{self, remote}
	st.Videos = []huddle.Video{{Key: vid, AttendeeID: "att-remote", UserID: huddle.FakeRemoteUser, Content: true}}
	stage("tiles-share", st)

	// a reaction: the white pill at the top left
	react := remote
	react.Reaction, react.ReactedAt = "tada", now.Add(-time.Second)
	st.Videos = nil
	st.Participants = []huddle.Participant{self, react}
	img = stage("tiles-reaction", st)
	rp := image.Rect(right.Min.X+10*shotScale, right.Min.Y+10*shotScale, right.Min.X+46*shotScale, right.Min.Y+38*shotScale)
	if n := pixeltest.Count(img, rp, hudWhite, 8); n < rp.Dx()*rp.Dy()/3 {
		t.Fatalf("no reaction pill (%d px)", n)
	}

	// rung (a DM huddle the other person hasn't picked up): faded avatar
	// and the white invite pill
	st.Participants = []huddle.Participant{self}
	for _, inv := range []huddle.Invite{{UserID: "U0CALLEE01", Status: "pending"}, {UserID: "U0CALLEE01", Status: "declined"}} {
		st.Invites = []huddle.Invite{inv}
		img = stage("tiles-invite-"+inv.Status, st)
		ip := image.Rect(right.Min.X+9*shotScale, right.Min.Y+9*shotScale, right.Min.X+41*shotScale, right.Min.Y+33*shotScale)
		if n := pixeltest.Count(img, ip, hudWhite, 8); n < ip.Dx()*ip.Dy()/3 {
			t.Fatalf("%s: no invite pill (%d px)", inv.Status, n)
		}
		if n := pixeltest.Count(img, right.Inset(40*shotScale), avatarGreen, 4); n > 50 {
			t.Fatalf("%s: the invitee's avatar isn't faded (%d px)", inv.Status, n)
		}
	}

	// hover: the name pill (drawn directly; the shots can't hover)
	img = render(t, "tiles-name-hover", 240, 240, func(gtx C) {
		theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
		r := image.Rect(gtx.Dp(10), gtx.Dp(10), gtx.Dp(230), gtx.Dp(230))
		e.w.tile(gtx, s, speaking, "", r, now)
		at(gtx, r.Min, r.Size(), func(gtx C) D {
			e.w.namePill(gtx, r.Size(), "remote", false, true, e.w.ink(), now)
			return D{}
		})
	})
	np := image.Rect(18*shotScale, 194*shotScale, 100*shotScale, 222*shotScale)
	if n := pixeltest.Count(img, np, speakerInk, 40); n < 20 {
		t.Fatalf("no name on the speaking name pill (%d px)", n)
	}
}
