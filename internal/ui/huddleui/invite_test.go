package huddleui

import (
	"context"
	"encoding/json"
	"image"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/op"
	"gioui.org/widget"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/huddle"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/taut"
	"github.com/some-du6e/clack/internal/ui/chanent"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

func TestHuddleInvites(t *testing.T) {
	t.Run("InvitePrivateChannelTitle", testInvitePrivateChannelTitle)
	t.Run("InviteNotificationButtons", testInviteNotificationButtons)
	t.Run("InviteRingRunsTheHooks", testInviteRingRunsTheHooks)
}

// withEnt is v with the channel's entity e in the window's line and the
// card (the states a lookup goes through, drawn without one).
func withEnt(v inviteView, e chanent.Ent) inviteView {
	swap := func(ss []span) []span {
		out := append([]span(nil), ss...)
		for i := range out {
			if out[i].Ent != nil {
				ent := e
				out[i].Ent, out[i].Text = &ent, e.Text
			}
		}
		return out
	}
	v.Line, v.CardText = swap(v.Line), swap(v.CardText)
	if len(v.Line) == 3 {
		v.Text = v.Line[0].Text + e.Title() + v.Line[2].Text
	}
	return v
}

// TestHuddleShotsInvitePrivate (CLACK_SHOTS, the huddles-audit-shots
// workflow): the invite window and the sidebar card for a private channel
// (lock-filled, the bare name), one still loading (the hash and the
// MissingText bar) and one the viewer can't see (the Private channel
// chip), light and dark: invite-{window,card}-{private,loading,gone}-{light,dark}.png.
func TestHuddleShotsInvitePrivate(t *testing.T) {
	const priv, gone = "C0SHOTPRIV1", "C0SHOTGONE1"
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		e := newShotEnv(t, dark)
		e.h.app.S.PutConv(slack.Conversation{ID: priv, Name: "secret-plans", IsGroup: true, IsPrivate: true, IsMember: true})
		e.h.app.S.SetChannelAccess(gone, richtext.ChannelHidden)
		c := e.c
		th := theme.New(dark)
		var dec, soon, join widget.Clickable
		var st cardState
		for _, cs := range []struct {
			name, ch string
			ent      *chanent.Ent
		}{
			{"private", priv, nil},
			{"loading", priv, &chanent.Ent{Text: "#", Bar: chanent.BarWidth(priv), Disp: chanent.UnknownName()}},
			{"gone", gone, nil},
		} {
			inv := &incoming{Channel: cs.ch, Call: "R1", Sender: huddle.FakeRemoteUser, status: "pending", card: true}
			v := c.view(inv)
			if cs.ent != nil {
				v = withEnt(v, *cs.ent)
			}
			if _, ent := lineText(v.Line); ent == nil {
				t.Fatalf("%s: the window's line has no channel entity (%q)", cs.name, v.Text)
			}
			render(t, "invite-window-"+cs.name+"-"+mode, 380, 280, func(gtx C) {
				layoutInviteWindow(gtx, th, c, v, &dec, &soon, &join)
			})
			render(t, "invite-card-"+cs.name+"-"+mode, 260, 240, func(gtx C) {
				theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
				layoutCard(gtx, th, c, v, &st, gtx.Constraints.Max.X, false)
			})
		}
	}
}

// A huddle invite to a private channel named it by its raw id and with a
// "#" ("Remote Example in #C0THPRIVAT1"), as Karim saw in notifications.
// Slack's invite window (HuddleInviteWindowText), sidebar card
// (useHuddleInviteProps) and preview title (useGetTitlebarText) draw the
// channel as InlineChannelEntity: lock-filled, then the bare name; the
// notification (sharedHuddleNotificationOptions) names a channel with
// getDisplayNameForChannel, only one that exists. A channel core can't
// name yet is looked up, and the surfaces name it once it's in
// (channel_entity.go). Synthetic channels only: fakeslack's
// conversations.info serves the private th-secret-plans.

// privInviteEnv is an invite env over fakeslack's thread-header
// conversations; conversations.info for the private channel waits until
// release is called (a lookup still running).
func privInviteEnv(t *testing.T) (e *inviteEnv, release func()) {
	t.Helper()
	sz := fakeslack.Small
	sz.ThreadHeader = true
	e = newInviteEnvSize(t, sz, nil)
	hold := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(hold) }) }
	t.Cleanup(release)
	e.fs.SetHook(func(method string, form url.Values) (any, bool) {
		if method == "conversations.info" && form.Get("channel") == fakeslack.ThreadPrivateID {
			<-hold
		}
		return nil, false
	})
	return e, release
}

// inviteView is the active invite as the window and the card draw it.
func (e *inviteEnv) inviteView() inviteView {
	e.t.Helper()
	e.c.mu.Lock()
	inv := e.c.inv
	e.c.mu.Unlock()
	if inv == nil {
		e.t.Fatal("no invite")
	}
	return e.c.view(inv)
}

// lineText is spans as text, and the channel's entity among them.
func lineText(ss []span) (string, *span) {
	var b strings.Builder
	var ent *span
	for i := range ss {
		b.WriteString(ss[i].Text)
		if ss[i].Ent != nil {
			ent = &ss[i]
		}
	}
	return b.String(), ent
}

// checkPrivate fails unless v names the private channel th-secret-plans
// the way Slack's InlineChannelEntity does: the lock, the bare name.
func checkPrivate(t *testing.T, v inviteView, who string) {
	t.Helper()
	const id, name = fakeslack.ThreadPrivateID, "th-secret-plans"
	if want := who + " in " + name; v.Text != want {
		t.Errorf("window text %q, Slack %q (lock-filled before the name)", v.Text, want)
	}
	if txt, ent := lineText(v.Line); txt != v.Text || ent == nil || ent.Ent.Icon != "lock-filled" || ent.Ent.Text != name || !ent.Bold {
		t.Errorf("window line %q (entity %+v), want the bold lock-filled %s", txt, ent, name)
	}
	txt, ent := lineText(v.CardText)
	if want := who + " is inviting you to a huddle in " + name; txt != want {
		t.Errorf("card %q, Slack %q", txt, want)
	}
	if ent == nil || ent.Ent.Icon != "lock-filled" || !ent.Bold {
		t.Errorf("card's channel %+v, want the bold lock-filled entity", ent)
	}
	for _, s := range []string{v.Text, txt} {
		if strings.Contains(s, id) || strings.Contains(s, "#"+name) {
			t.Errorf("%q shows the id or a # before a private channel", s)
		}
	}
}

// drawInvite lays out the invite window and the card with v (the entity's
// states draw).
func drawInvite(t *testing.T, c *Controller, v inviteView) {
	t.Helper()
	th := theme.New(false)
	var dec, soon, join widget.Clickable
	var card cardState
	var ops op.Ops
	for range 2 {
		ops.Reset()
		layoutInviteWindow(shotCtx(&ops, 380, 280), th, c, v, &dec, &soon, &join)
		ops.Reset()
		gtx := shotCtx(&ops, 260, 240)
		layoutCard(gtx, th, c, v, &card, gtx.Constraints.Max.X, false)
	}
}

func testInvitePrivateChannelTitle(t *testing.T) {
	const priv = fakeslack.ThreadPrivateID
	t.Run("known to core", func(t *testing.T) {
		e, release := privInviteEnv(t)
		release()
		e.app.S.PutConv(slack.Conversation{ID: priv, Name: "th-secret-plans", IsGroup: true, IsPrivate: true, IsMember: true})
		e.invite(priv)
		e.shown("the invite")
		who := e.c.displayName(huddle.FakeRemoteUser)
		checkPrivate(t, e.inviteView(), who)
		drawInvite(t, e.c, e.inviteView())
		waitFor(t, "the notification", func() bool { return len(e.h.notifications()) == 1 })
		if n := e.h.notifications()[0]; n.Body != who+" is inviting you to a huddle in th-secret-plans" || n.Subtitle != "th-secret-plans" {
			t.Errorf("notification %q, subtitle %q; Slack's getDisplayNameForChannel: the bare name", n.Body, n.Subtitle)
		}
		// the preview's title and the huddle button's tip
		title, _, _ := e.c.previewTitle(priv)
		if txt, ent := lineText(title); txt != "Start huddle in th-secret-plans" || ent == nil || ent.Ent.Icon != "lock-filled" {
			t.Errorf("preview %q (%+v), Slack: Start huddle in [lock] th-secret-plans", txt, ent)
		}
		if tip := e.c.headerTip(priv, false, []string{"U1", "U2"}); tip != "Join huddle in th-secret-plans\n2 in the huddle" {
			t.Errorf("tip %q", tip)
		}
	})
	// a stub named by its id (a payload without the name): the
	// notification leaves the place out (Slack's stub doesn't exist yet),
	// the window and the card show the loading bar, then the name once
	// conversations.info answers
	t.Run("a stub named by its id", func(t *testing.T) {
		e, release := privInviteEnv(t)
		e.app.S.PutConv(slack.Conversation{ID: priv, Name: priv, IsGroup: true, IsPrivate: true, IsMember: true})
		e.invite(priv)
		e.shown("the invite")
		who := e.c.displayName(huddle.FakeRemoteUser)
		waitFor(t, "the notification", func() bool { return len(e.h.notifications()) == 1 })
		if n := e.h.notifications()[0]; n.Body != who+" is inviting you to a huddle" || strings.Contains(n.Body, priv) || n.Subtitle != "" {
			t.Errorf("notification %q, subtitle %q; Slack %q and none (no channel until it exists)", n.Body, n.Subtitle, who+" is inviting you to a huddle")
		}
		v := e.inviteView()
		if _, ent := lineText(v.Line); ent == nil || !ent.Ent.Loading() || strings.Contains(v.Text, priv) {
			t.Fatalf("while the lookup runs: %q %+v, want the loading bar, never the id", v.Text, ent)
		}
		drawInvite(t, e.c, v)
		release()
		waitFor(t, "the channel's name", func() bool { return e.inviteView().Text == who+" in th-secret-plans" })
		checkPrivate(t, e.inviteView(), who)
	})
	t.Run("not in the store", func(t *testing.T) {
		e, release := privInviteEnv(t)
		e.invite(priv)
		e.shown("the invite")
		who := e.c.displayName(huddle.FakeRemoteUser)
		if v := e.inviteView(); strings.Contains(v.Text, priv) || strings.Contains(v.Text, "#") {
			t.Errorf("before the lookup: %q", v.Text)
		}
		release()
		waitFor(t, "the channel's name", func() bool { return e.inviteView().Text == who+" in th-secret-plans" })
		checkPrivate(t, e.inviteView(), who)
	})
	// a channel conversations.info doesn't know: BaseMissingChannel's
	// Private channel chip
	t.Run("a channel the viewer can't see", func(t *testing.T) {
		e, _ := privInviteEnv(t)
		const gone = "C0NOPE00001"
		e.invite(gone)
		e.shown("the invite")
		who := e.c.displayName(huddle.FakeRemoteUser)
		waitFor(t, "the lookup", func() bool { return e.inviteView().Text == who+" in Private channel" })
		v := e.inviteView()
		if _, ent := lineText(v.Line); ent == nil || !ent.Ent.Chip || ent.Ent.Icon != "lock" {
			t.Errorf("window %+v, want the Private channel chip", ent)
		}
		if txt, _ := lineText(v.CardText); txt != who+" is inviting you to a huddle in Private channel" {
			t.Errorf("card %q", txt)
		}
		drawInvite(t, e.c, v)
	})
}

// A huddle invite in a conversation set to Nothing notifies, as Slack's
// shouldShowNotificationForHuddle does: getCalculatedDesktopNotifySetting
// reads "nothing" as mentions_dms, so its level check (14) never holds
// one (docs/NOTIFY-RULES.md §6). Clack held it. The prefs are installed
// as core installs users.prefs.get's (ParsePrefs), so the levels read
// Nothing.
func TestIncomingInviteNotifiesAtNothing(t *testing.T) {
	e := newInviteEnv(t, map[string]any{"huddle_invite_sound_v2": ring,
		"all_notifications_prefs": `{"channels":{"` + hcChannel + `":{"desktop":"nothing"}},"global":{"global_desktop":"nothing"}}`})
	e.app.S.RLock()
	raw := e.app.S.RawPrefs
	e.app.S.RUnlock()
	p, muted := store.ParsePrefs(raw)
	e.app.S.SetPrefs(p, muted)
	if got := e.app.Prefs(); got.GlobalDesktop != "nothing" || got.ChannelNotify[hcChannel].Desktop != "nothing" {
		t.Fatalf("setup: global_desktop %q, the channel's desktop %q; want both nothing", got.GlobalDesktop, got.ChannelNotify[hcChannel].Desktop)
	}
	e.invite(hcChannel)
	e.shown("the invite")
	waitFor(t, "the invite's notification", func() bool { return len(e.h.notifications()) == 1 })
}

// The invite's notification as Slack's desktopHuddleNotificationOptions
// hands it to the shell: the conversation, whose picture, the call, and
// actionButtons (Dismiss and Join; Decline too under
// desktop_notification_actions, with no URI: on Windows only a dismiss).
// The missed one's: your own picture, Dismiss and View.
func testInviteNotificationButtons(t *testing.T) {
	e := newInviteEnv(t, nil)
	team := e.c.teamID()
	e.invite(dmChannel)
	e.shown("the invite")
	waitFor(t, "the notification", func() bool { return len(e.h.notifications()) == 1 })
	n := e.h.notifications()[0]
	if n.Channel != dmChannel || n.User != huddle.FakeRemoteUser || n.Call != inviteCall || n.Missed {
		t.Errorf("the invite's payload: %+v", n)
	}
	keys := func(bs []NotifyAction) string {
		var out []string
		for _, b := range bs {
			out = append(out, b.Key+"="+b.Label+"|"+b.URI)
		}
		return strings.Join(out, ", ")
	}
	want := "Dismiss=Dismiss|, Join=Join|slack://huddle?id=" + dmChannel + "&team=" + team
	if got := keys(n.Buttons); got != want {
		t.Errorf("buttons %s, want %s", got, want)
	}
	if n.Buttons[1].Do == nil || n.Buttons[0].Do != nil {
		t.Errorf("Join acts and Dismiss doesn't: %+v", n.Buttons)
	}
	if len(n.Actions) != 2 || n.Actions[0].Key != "join" || n.Actions[1].Key != "decline" {
		t.Errorf("the Linux buttons changed: %+v", n.Actions)
	}
	// sharedHuddleNotificationOptions' subtitle (macOS shows it): a DM's
	// partner, by the name Slack shows (core's display name)
	if who := e.c.displayName(huddle.FakeRemoteUser); n.Subtitle != who {
		t.Errorf("the DM invite's subtitle %q, want the partner's name %q", n.Subtitle, who)
	}

	e.app.SetExperimentGroup(expNotificationActions, "on")
	e.app.SetExperimentGroup(ExpMissedNotification, "on")
	e.c.clearInvite(dmChannel)
	e.c.MissedAfter = 150 * time.Millisecond
	e.invite(hcChannel)
	e.shown("the second invite")
	waitFor(t, "its notification", func() bool { return len(e.h.notifications()) == 2 })
	n = e.h.notifications()[1]
	want = "Dismiss=Dismiss|, Join=Join|slack://huddle?id=" + hcChannel + "&team=" + team + ", Decline=Decline|"
	if got := keys(n.Buttons); got != want {
		t.Errorf("under desktop_notification_actions: %s, want %s", got, want)
	}
	// a press of Decline (macOS: handleNotificationAction) declines
	if n.Buttons[2].Do == nil || n.Subtitle != "#huddle-test" {
		t.Errorf("Decline acts: %t; the channel invite's subtitle %q, want #huddle-test", n.Buttons[2].Do != nil, n.Subtitle)
	}
	waitFor(t, "the missed notice", func() bool { return len(e.h.notifications()) == 3 })
	m := e.h.notifications()[2]
	want = "Dismiss=Dismiss|, View=View|slack://channel?team=" + team + "&id=" + hcChannel
	if got := keys(m.Buttons); got != want || !m.Missed || m.User != huddle.FakeSelfUser || m.Channel != hcChannel || m.Subtitle != "" {
		t.Errorf("missed: %+v buttons %s, want %s and no subtitle", m, got, want)
	}
}

// Pictures of the incoming invite (CLACK_SHOTS: invite-*.png): the invite
// window (a DM, a channel, after Be there soon), the sidebar card, and the
// stickers on tiles and in the toolbar.
func TestHuddleShotsInvite(t *testing.T) {
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		e := newShotEnv(t, dark)
		e.h.app.S.PutConv(slack.Conversation{ID: dmChannel, IsIM: true, User: huddle.FakeRemoteUser})
		c := e.c
		th := theme.New(dark)
		k := invInkFor(th)
		var dec, soon, join widget.Clickable

		win := func(name string, inv *incoming) *image.RGBA {
			c.mu.Lock()
			c.inv = inv
			c.mu.Unlock()
			return render(t, name+"-"+mode, 380, 280, func(gtx C) {
				layoutInviteWindow(gtx, th, c, c.view(inv), &dec, &soon, &join)
			})
		}
		img := win("invite-window-dm", &incoming{Channel: dmChannel, Call: "R1", Sender: huddle.FakeRemoteUser, status: "pending"})
		// the window's base-inv-pry background, and the Join circle in base-pry
		if n := pixeltest.Count(img, image.Rect(4, 70*shotScale, 40*shotScale, 100*shotScale), k.bg, 6); n < 30*30*shotScale*shotScale/2 {
			t.Fatalf("%s: window background (%d px)", mode, n)
		}
		if n := pixeltest.Count(img, image.Rect(0, 180*shotScale, 380*shotScale, 260*shotScale), k.join, 10); n < 600 {
			t.Fatalf("%s: no Join button (%d px)", mode, n)
		}
		win("invite-window-channel", &incoming{Channel: hcChannel, Call: "R1", Sender: huddle.FakeRemoteUser, status: "pending"})
		win("invite-window-soon", &incoming{Channel: dmChannel, Call: "R1", Sender: huddle.FakeRemoteUser, status: "joining_soon",
			note: "Join when you’re ready!", noteAt: time.Now()})

		// the sidebar card, on the sidebar's aubergine
		var st cardState
		for _, cs := range []struct {
			name string
			inv  *incoming
		}{
			{"invite-card-dm", &incoming{Channel: dmChannel, Call: "R1", Sender: huddle.FakeRemoteUser, status: "pending", card: true}},
			{"invite-card-channel", &incoming{Channel: hcChannel, Call: "R1", Sender: huddle.FakeRemoteUser, status: "pending", card: true}},
			{"invite-card-soon", &incoming{Channel: dmChannel, Call: "R1", Sender: huddle.FakeRemoteUser, status: "joining_soon", card: true,
				note: "Join when you’re ready!", noteAt: time.Now()}},
		} {
			inv := cs.inv
			img := render(t, cs.name+"-"+mode, 260, 240, func(gtx C) {
				theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
				layoutCard(gtx, th, c, c.view(inv), &st, gtx.Constraints.Max.X, false)
			})
			if n := pixeltest.Count(img, image.Rect(14*shotScale, 14*shotScale, 246*shotScale, 200*shotScale), k.bg, 6); n < 2000 {
				t.Fatalf("%s %s: no card (%d px)", cs.name, mode, n)
			}
			if n := pixeltest.Count(img, image.Rect(14*shotScale, 40*shotScale, 246*shotScale, 200*shotScale), k.join, 10); n < 400 {
				t.Fatalf("%s %s: no Join button (%d px)", cs.name, mode, n)
			}
		}
		c.mu.Lock()
		c.inv = nil
		c.mu.Unlock()
	}

	// stickers on the tiles: their raised hand, your Be right back, and the
	// small-tile and Audio-only forms
	e, s, _ := tileEnv(t)
	now := time.Now()
	self := huddle.Participant{UserID: huddle.FakeSelfUser, AttendeeID: "att-self", InMedia: true, Self: true, Sticker: "coffee"}
	remote := huddle.Participant{UserID: huddle.FakeRemoteUser, AttendeeID: "att-remote", InMedia: true, Sticker: "raised_hand", StickerAt: now}
	st := huddle.State{Phase: huddle.Connected, RoomID: huddle.FakeRoomID, Channel: hcChannel, Participants: []huddle.Participant{self, remote}}
	img := render(t, "invite-tiles-stickers", 620, 320, func(gtx C) {
		theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
		e.w.stage(gtx, s, st, image.Rectangle{Max: gtx.Constraints.Max}, now)
	})
	// the right tile's pill at its top left: white, wider than an emoji
	g := shotCtx(nil, 620, 320)
	rt := compactTiles(g, image.Rectangle{Max: g.Constraints.Max}, 2).tiles[1]
	x0, y0 := rt.Min.X, rt.Min.Y
	pill := image.Rect(x0+10*shotScale, y0+10*shotScale, x0+90*shotScale, y0+38*shotScale)
	if n := pixeltest.Count(img, pill, hudWhite, 8); n < pill.Dx()*pill.Dy()/3 {
		t.Fatalf("no sticker pill with its label (%d px)", n)
	}
	audio := remote
	audio.Sticker = "speaker"
	st.Participants = []huddle.Participant{self, audio}
	render(t, "invite-tiles-audio-only", 620, 320, func(gtx C) {
		theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
		e.w.stage(gtx, s, st, image.Rectangle{Max: gtx.Constraints.Max}, now)
	})
	render(t, "invite-tiles-small", 240, 120, func(gtx C) {
		theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
		e.w.tile(gtx, s, remote, "", image.Rect(gtx.Dp(10), gtx.Dp(10), gtx.Dp(100), gtx.Dp(100)), now)
	})

	// the toolbar with your hand up (the sticker button lit), and the
	// sticker picker open
	if err := s.SetSticker("raised_hand"); err != nil {
		t.Fatal(err)
	}
	st = s.State()
	withPictures(e) // the raised hand is Slack's emoji image
	toolbar := func(gtx C) {
		theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
		e.w.toolbar(gtx, st, image.Rectangle{Max: gtx.Constraints.Max})
	}
	loadPictures(t, e, 620, 60, toolbar)
	render(t, "invite-toolbar-hand", 620, 60, toolbar)
	// the sticker caret's HuddleStickerGrid, above a caret at the bottom
	sg := newStickerGrid(e.c, winHost{e.w}, image.Rect(300*shotScale, 300*shotScale, 328*shotScale, 340*shotScale))
	render(t, "invite-sticker-picker", 620, 360, func(gtx C) {
		theme.Fill(gtx, image.Rectangle{Max: gtx.Constraints.Max}, hudFrame)
		e.w.stage(gtx, s, st, image.Rectangle{Max: gtx.Constraints.Max}, now)
		sg.Layout(gtx)
	})
}

// Incoming huddle invites against fakeslack (dnd.info,
// rooms.inviteResponse) and the fake Chime (rooms.join on Join). Nothing
// here talks to Slack: the invite is a synthetic huddle_invite event.

// notifyRec records the notifications and rings.
type notifyRec struct {
	recHost
	nmu   sync.Mutex
	notes []Notification
	rings []string
}

func (h *notifyRec) NotifyActions(n Notification) {
	h.nmu.Lock()
	h.notes = append(h.notes, n)
	h.nmu.Unlock()
}

func (h *notifyRec) Post(f func()) { go f() } // the ui root's Post: off the caller

func (h *notifyRec) notifications() []Notification {
	h.nmu.Lock()
	defer h.nmu.Unlock()
	return append([]Notification(nil), h.notes...)
}

func (h *notifyRec) ringed() []string {
	h.nmu.Lock()
	defer h.nmu.Unlock()
	return append([]string(nil), h.rings...)
}

// splitCaller sends rooms.join to the fake Chime and the rest to fakeslack.
type splitCaller struct{ chime, slack huddle.Caller }

func (s splitCaller) Call(ctx context.Context, method string, p url.Values, out any) error {
	if method == "rooms.join" {
		return s.chime.Call(ctx, method, p, out)
	}
	return s.slack.Call(ctx, method, p, out)
}

type inviteEnv struct {
	t   *testing.T
	fs  *fakeslack.Server
	app *core.App
	c   *Controller
	h   *notifyRec
	fk  *huddle.Fake
}

const inviteCall = "R0INVITE01"

func newInviteEnv(t *testing.T, prefs map[string]any) *inviteEnv {
	t.Helper()
	return newInviteEnvSize(t, fakeslack.Small, prefs)
}

// newInviteEnvSize is newInviteEnv over a fakeslack of size sz.
func newInviteEnvSize(t *testing.T, sz fakeslack.Size, prefs map[string]any) *inviteEnv {
	t.Helper()
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	st := store.New("")
	st.PutUsers([]slack.User{
		{ID: huddle.FakeSelfUser, Name: "me", RealName: "Test Self"},
		{ID: huddle.FakeRemoteUser, Name: "remote", RealName: "Remote Example"},
	})
	st.PutConv(slack.Conversation{ID: dmChannel, IsIM: true, User: huddle.FakeRemoteUser})
	st.PutConv(slack.Conversation{ID: hcChannel, Name: "huddle-test", IsChannel: true, IsMember: true, NumMembers: 2})
	raw := map[string]json.RawMessage{}
	for k, v := range prefs {
		b, _ := json.Marshal(v)
		raw[k] = b
	}
	st.SetRawPrefs(raw)
	app := core.New(slack.New(fs.Creds()), st)
	if u, ok := st.User(huddle.FakeSelfUser); ok {
		app.S.Self = *u
	}
	h := &notifyRec{recHost: recHost{hcHost: hcHost{app: app, th: theme.New(false)}}}
	c := New(h)
	c.SelfID = huddle.FakeSelfUser
	c.NoWindow = true
	c.Ring = func(f string) { h.nmu.Lock(); h.rings = append(h.rings, f); h.nmu.Unlock() }
	fk := huddle.NewFake(testClip(t), t.Errorf)
	t.Cleanup(fk.Close)
	c.Client = splitCaller{chime: fk.Caller(), slack: app.C}
	c.Tweak = func(o *huddle.Options) { o.Device = huddle.NewToneDevice(440) }
	return &inviteEnv{t: t, fs: fs, app: app, c: c, h: h, fk: fk}
}

// invite sends the huddle_invite Slack's server sends a callee.
func (e *inviteEnv) invite(ch string) {
	raw, _ := json.Marshal(map[string]any{"type": "huddle_invite", "channel_id": ch, "call_id": inviteCall,
		"sender_user_id": huddle.FakeRemoteUser, "team_id": "T0FAKE"})
	e.c.Handle(core.Event{Type: "huddle", Name: "huddle_invite", Raw: raw})
}

func (e *inviteEnv) shown(what string) IncomingInvite {
	e.t.Helper()
	var inv IncomingInvite
	waitFor(e.t, what, func() bool {
		var ok bool
		inv, ok = e.c.Incoming()
		return ok && (inv.Window || inv.Card)
	})
	return inv
}

const ring = "boop_remix.mp3"

// An invite to a DM huddle: the window (not the card), one ring of the
// pref's sound, the silent notification with Join and Decline; Join is
// startHuddle (Begin) and a rooms.join in the DM.
func TestIncomingInviteJoin(t *testing.T) {
	e := newInviteEnv(t, map[string]any{"huddle_invite_sound_v2": ring})
	e.invite(dmChannel)
	inv := e.shown("the invite")
	if !inv.Window || inv.Card || inv.Channel != dmChannel || inv.Sender != huddle.FakeRemoteUser || inv.Call != inviteCall {
		t.Fatalf("invite %+v", inv)
	}
	waitFor(t, "the notification", func() bool { return len(e.h.notifications()) == 1 })
	if got := e.h.ringed(); len(got) != 1 || got[0] != ring {
		t.Fatalf("rings %q", got)
	}
	n := e.h.notifications()[0]
	who := e.c.displayName(huddle.FakeRemoteUser)
	if n.Body != who+" is inviting you to a huddle" || len(n.Actions) != 2 || n.Actions[0].Label != "Join" || n.Actions[1].Label != "Decline" {
		t.Fatalf("notification %+v", n)
	}
	// the same invite again is ignored
	e.invite(dmChannel)
	time.Sleep(50 * time.Millisecond)
	if len(e.h.ringed()) != 1 || len(e.h.notifications()) != 1 {
		t.Fatal("a repeated invite rang again")
	}

	e.c.JoinInvite(EntryInviteWindow)
	waitFor(t, "the huddle", func() bool { return e.c.Session() != nil })
	s := e.c.Session()
	t.Cleanup(s.Leave)
	if _, ok := e.c.Incoming(); ok {
		t.Fatal("the invite is still up after Join")
	}
	calls := e.fk.Calls()
	if len(calls) != 1 || calls[0].Method != "rooms.join" || calls[0].Params.Get("channel_id") != dmChannel {
		t.Fatalf("Slack calls on Join: %+v", calls)
	}
	if len(e.fs.InviteResponses()) != 0 {
		t.Fatalf("Join sent rooms.inviteResponse: %v", e.fs.InviteResponses())
	}
	// an invite to the huddle you're in is ignored
	raw, _ := json.Marshal(map[string]any{"channel_id": dmChannel, "call_id": s.RoomID(), "sender_user_id": huddle.FakeRemoteUser})
	e.c.Handle(core.Event{Type: "huddle", Name: "huddle_invite", Raw: raw})
	time.Sleep(50 * time.Millisecond)
	if _, ok := e.c.Incoming(); ok {
		t.Fatal("an invite to your own huddle showed")
	}
}

// Decline: rooms.inviteResponse decline, and the invite goes. Be there
// soon: joining_soon, the invite stays without that button.
func TestIncomingInviteDecline(t *testing.T) {
	e := newInviteEnv(t, nil)
	e.invite(hcChannel)
	e.shown("the invite")
	n := e.h.notifications()
	who := e.c.displayName(huddle.FakeRemoteUser)
	waitFor(t, "the notification", func() bool { n = e.h.notifications(); return len(n) == 1 })
	if n[0].Body != who+" is inviting you to a huddle in #huddle-test" || n[0].PlainBody != who+" is inviting you to a huddle" {
		t.Fatalf("channel invite: %+v", n[0])
	}
	if len(e.h.ringed()) != 0 {
		t.Fatalf("rang without a sound pref: %q", e.h.ringed())
	}

	e.c.JoiningSoon()
	waitFor(t, "Be there soon", func() bool { inv, _ := e.c.Incoming(); return inv.JoiningSoon })
	inv, _ := e.c.Incoming()
	if inv.Note != "Join when you’re ready!" {
		t.Fatalf("after Be there soon: %+v", inv)
	}
	e.c.DeclineInvite()
	waitFor(t, "declined", func() bool { _, ok := e.c.Incoming(); return !ok })
	got := e.fs.InviteResponses()
	if len(got) != 2 {
		t.Fatalf("rooms.inviteResponse calls %v", got)
	}
	for i, want := range []string{"joining_soon", "decline"} {
		if got[i].Get("response") != want || got[i].Get("channel_id") != hcChannel || got[i].Get("room_id") != inviteCall {
			t.Fatalf("call %d: %v (want response=%s channel_id=%s room_id=%s)", i, got[i], want, hcChannel, inviteCall)
		}
	}
	if e.c.Session() != nil || len(e.fk.Calls()) != 0 {
		t.Fatal("Decline joined")
	}
}

// Nobody answers: 30 s on (shortened here) the "Huddle missed" notice;
// then Slack stops ringing (pending_invitees without you) and the invite
// goes. huddle_invite_cancel takes one down too.
func TestIncomingInviteMissed(t *testing.T) {
	e := newInviteEnv(t, nil)
	e.c.MissedAfter = 150 * time.Millisecond
	e.invite(dmChannel)
	e.shown("the invite")
	waitFor(t, "the missed notice", func() bool { return len(e.h.notifications()) == 2 })
	m := e.h.notifications()[1]
	if m.Title != "Huddle missed" || m.Body != e.c.displayName(huddle.FakeRemoteUser)+" invited you to a huddle" ||
		len(m.Actions) != 1 || m.Actions[0].Label != "View" {
		t.Fatalf("missed notice %+v", m)
	}
	if _, ok := e.c.Incoming(); !ok {
		t.Fatal("the invite went before Slack stopped ringing")
	}
	upd := func(pending any) {
		raw, _ := json.Marshal(map[string]any{"type": "sh_room_update", "huddle": map[string]any{"channel_id": dmChannel},
			"room": map[string]any{"id": inviteCall, "channels": []string{dmChannel}, "participants": []string{huddle.FakeRemoteUser},
				"pending_invitees": pending}})
		e.c.Handle(core.Event{Type: "huddle", Name: "sh_room_update", Raw: raw})
	}
	upd(map[string]any{huddle.FakeSelfUser: "pending"})
	if _, ok := e.c.Incoming(); !ok {
		t.Fatal("still rung, but the invite went")
	}
	upd(map[string]any{})
	if _, ok := e.c.Incoming(); ok {
		t.Fatal("Slack stopped ringing, the invite stayed")
	}

	// huddle_invite_cancel (the caller hung up); no missed notice for it
	e.c.MissedAfter = time.Hour
	e.invite(dmChannel)
	e.shown("the second invite")
	raw, _ := json.Marshal(map[string]any{"type": "huddle_invite_cancel", "channel_id": dmChannel})
	e.c.Handle(core.Event{Type: "huddle", Name: "huddle_invite_cancel", Raw: raw})
	if _, ok := e.c.Incoming(); ok {
		t.Fatal("huddle_invite_cancel left the invite")
	}
}

// Do Not Disturb (dnd.info on fakeslack): no window, no ring, no
// notification; the sidebar card instead.
func TestIncomingInviteDND(t *testing.T) {
	e := newInviteEnv(t, map[string]any{"huddle_invite_sound_v2": ring})
	e.fs.SetDND(map[string]any{"snooze_enabled": true, "snooze_endtime": time.Now().Add(time.Hour).Unix()})
	e.invite(dmChannel)
	inv := e.shown("the invite")
	if inv.Window || !inv.Card {
		t.Fatalf("under DND: %+v", inv)
	}
	time.Sleep(100 * time.Millisecond)
	if len(e.h.ringed()) != 0 || len(e.h.notifications()) != 0 {
		t.Fatalf("under DND: rings %q, notifications %+v", e.h.ringed(), e.h.notifications())
	}
	// the snooze ends (core applies dnd_updated: TestDNDUpdated): the next
	// invite rings
	e.app.SetDNDStatus(core.DNDStatus{})
	e.c.clearInvite("")
	e.invite(dmChannel)
	inv = e.shown("the invite after DND")
	if !inv.Window || len(e.h.ringed()) != 1 {
		t.Fatalf("after DND: %+v, rings %q", inv, e.h.ringed())
	}
	// closing the window without answering leaves the card
	e.c.inviteWindowClosed(&inviteWindow{inv: e.c.inv})
	if inv, _ := e.c.Incoming(); inv.Window || !inv.Card {
		t.Fatalf("after closing the window: %+v", inv)
	}
}

// mute_huddle_sounds and "none" are silent; in a huddle there's no ring.
func TestIncomingInviteSoundPrefs(t *testing.T) {
	for _, prefs := range []map[string]any{
		{"huddle_invite_sound_v2": ring, "mute_huddle_sounds": true},
		{"huddle_invite_sound_v2": "none"},
	} {
		e := newInviteEnv(t, prefs)
		e.invite(dmChannel)
		e.shown("the invite")
		time.Sleep(50 * time.Millisecond)
		if got := e.h.ringed(); len(got) != 0 {
			t.Fatalf("%v: rang %q", prefs, got)
		}
	}
	e := newInviteEnv(t, map[string]any{"huddle_invite_sound_v2": ring})
	e.c.Start(hcChannel)
	waitFor(t, "in a huddle", func() bool { return e.c.Session() != nil })
	t.Cleanup(e.c.Session().Leave)
	e.invite(dmChannel)
	inv := e.shown("the invite in a huddle")
	if !inv.Window {
		t.Fatalf("in a huddle: %+v", inv)
	}
	if got := e.h.ringed(); len(got) != 0 {
		t.Fatalf("rang while in a huddle: %q", got)
	}
}

// Raise hand from the controller: raised_hand in your skin tone, sent as
// Slack's stickyEmoji awareness; the button again lowers it. Under the
// raised-hand queue the tile says "Raised hand".
func TestRaiseHand(t *testing.T) {
	e := newInviteEnv(t, map[string]any{"preferred_skin_tone": "3"})
	e.c.Start(hcChannel)
	waitFor(t, "in a huddle", func() bool { return e.c.Session() != nil })
	s := e.c.Session()
	t.Cleanup(s.Leave)
	waitState(t, s, "connected", func(st huddle.State) bool { return st.Phase == huddle.Connected })
	sent := func() string {
		if a := e.fk.Awareness().Last; a != nil {
			for _, f := range a.State {
				if f.FieldName == huddle.AwarenessSticky {
					return f.FieldValue
				}
			}
		}
		return ""
	}
	if tip := handTip(s.Sticker()); tip != "Raise hand" {
		t.Fatalf("tip %q", tip)
	}
	if err := e.c.ToggleHand(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the raised hand on the wire", func() bool { return sent() == "raised_hand::skin-tone-3" })
	if tip := handTip(s.Sticker()); tip != "Lower hand" {
		t.Fatalf("tip %q", tip)
	}
	if got := e.c.stickerLabel(s.Sticker()); got != "Raise hand" {
		t.Fatalf("label %q", got)
	}
	e.app.SetExperimentGroup("huddles_raised_hand_queue", "on")
	if got := e.c.stickerLabel(s.Sticker()); got != "Raised hand" {
		t.Fatalf("queue label %q", got)
	}
	if err := e.c.ToggleHand(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the hand lowered on the wire", func() bool { return e.fk.Awareness().Last != nil && sent() == "" && s.Sticker() == "" })

	// a sticker from the picker; the main button takes it off
	if err := e.c.PickSticker("coffee"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "Be right back", func() bool { return sent() == "coffee" })
	if tip := handTip(s.Sticker()); tip != "Remove sticker" || e.c.stickerLabel("coffee") != "Be right back" {
		t.Fatalf("tip %q", tip)
	}
	if err := e.c.ToggleHand(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "sticker off", func() bool { return sent() == "" && s.Sticker() == "" })

	// the other person's raised hand reaches the state the tiles draw
	if err := e.fk.RemoteSticker("raised_hand"); err != nil {
		t.Fatal(err)
	}
	waitState(t, s, "their hand", func(st huddle.State) bool {
		for _, p := range st.Participants {
			if p.UserID == huddle.FakeRemoteUser {
				return p.Sticker == "raised_hand"
			}
		}
		return false
	})
}

func TestPendingStatus(t *testing.T) {
	for raw, want := range map[string]string{
		`{"U1":"joining_soon"}`: "joining_soon", `{"U1":true}`: "pending", `{"U2":"pending"}`: "",
		`["U1"]`: "pending", `["U2"]`: "", `{}`: "",
	} {
		if got := pendingStatus(json.RawMessage(raw), "U1"); got != want {
			t.Errorf("%s: %q, want %q", raw, got, want)
		}
	}
	if got := joinNames([]string{"A", "B", "C"}); got != "A, B, and C" {
		t.Errorf("joinNames %q", got)
	}
	if !strings.HasPrefix(slackSoundCDN, "https://a.slack-edge.com/") || slackSounds[ring] == "" {
		t.Error("sound table")
	}
}

// The invite ring goes through playHuddleInviteSound: a plugin that drops
// it, or marks it silent, keeps it from ringing. Synthetic invites only.
func testInviteRingRunsTheHooks(t *testing.T) {
	for _, tc := range []struct {
		name, patch string
		rings       int
	}{
		{"dropped", `(orig) => () => () => Promise.resolve()`, 0},
		{"silent", `(orig) => (args) => orig({ ...args, silent: true })`, 0},
		{"passed on", `(orig) => (args) => orig(args)`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newInviteEnv(t, map[string]any{"huddle_invite_sound_v2": "boop.mp3"})
			dir := t.TempDir()
			tt, err := taut.New(taut.Options{App: e.app, Dir: dir, CredsPath: filepath.Join(dir, "creds.json")})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tt.Close() })
			rt, err := tt.JS()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := rt.Eval("ring.js", `globalThis.TautAPI.redux.patchThunk('playHuddleInviteSound', `+tc.patch+`)`); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the patch", func() bool { return tt.ThunkPatched("playHuddleInviteSound") })
			e.h.tt = tt
			e.invite(dmChannel)
			// the notification goes out after the ring was decided
			waitFor(t, "the notification", func() bool { return len(e.h.notifications()) == 1 })
			if got := e.h.ringed(); len(got) != tc.rings {
				t.Errorf("rang %q, want %d times", got, tc.rings)
			}
		})
	}
}
