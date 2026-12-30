package messages

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/taut"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// Plugins that credit a bot's post to the person behind it (Taut and
// Slick's ShowRealUser) hand MessageWrapper a msg whose user is that
// person and whose bot fields are gone (messages.modifyMessageObject
// with sentBy). Slack's sender is then that member's: their name and
// picture, never the relay's username or icons. Slack Extra's spoilers
// are such posts: bot B09QQ24JRL1 posts with the poster's name and a copy
// of their picture as username and icons, and names them in
// metadata.event_payload.poster (live shape, 2026-11-14). Synthetic ids,
// text and URLs.

const (
	relayBotID = "B09QQ24JRL1" // Slack Extra's bot, in ShowRealUser's relay list
	relayGhost = "U0POSTER0001"
	relayCh    = "C0RELAYED1"
	tsRelayed  = "1700000600.000100"
	tsGhostly  = "1700001200.000100" // ten minutes on: its own group
	ghostPic   = "https://avatars.invalid/ghosty-72.png"
)

// realUserPlugin is ShowRealUser's MessageWrapper patch for Slack
// Extra's bot alone (its other parts and bots don't matter here).
const realUserPlugin = `
class RealUserTest extends TautPlugin {
  static id = 'RealUserTest'
  static pluginName = 'Real user (test)'
  static description = 'test: credits relay posts to the person their metadata names, as ShowRealUser does'
  static authors = ['clack']
  static category = 'messages'
  static defaultConfig = { enabled: true }
  start() {
    const fixed = (msg) => {
      const poster = msg?.bot_id === '` + relayBotID + `' ? msg.metadata?.event_payload?.poster : undefined
      return typeof poster === 'string' ? this.api.messages.modifyMessageObject(msg, { sentBy: poster }) : msg
    }
    this.api.patchComponent('MessageWrapper', (Original) => (props) => {
      const msg = React.useMemo(() => fixed(props.msg), [props.msg])
      return React.createElement(Original, { ...props, msg })
    })
  }
}
return RealUserTest`

// relayedPost is a Slack Extra spoiler as history returns it.
func relayedPost(ts, poster, username, icon string) slack.Message {
	meta, _ := json.Marshal(map[string]any{"event_type": "spoiler", "event_payload": map[string]any{"text": "synthetic", "poster": poster}})
	return slack.Message{Type: "message", TS: ts, Subtype: "bot_message", BotID: relayBotID, Username: username,
		Icons: &slack.Icons{Image48: icon}, Metadata: meta, Text: "a relayed synthetic post"}
}

// Plugins that change a sender's user or avatar.
func TestPluginSenderAvatar(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"real user avatar", testPluginRealUserAvatar},
		{"ShowRealUser", testPluginShowRealUser},
		{"avatar background", testPluginAvatarBackgroundHasNoPhoneCase},
	} {
		t.Run(c.name, c.run)
	}
}

// The inline patch (ci): the known poster's picture at once, the
// no-image square for one core hasn't loaded, then their picture.
func testPluginRealUserAvatar(t *testing.T) {
	app, _, tt, _, h := pluginEnv(t)
	checkRealUserAvatar(t, app, tt, h, pluginJS(realUserPlugin))
}

// testPluginShowRealUser is the same with Taut's own ShowRealUser (the
// messages-taut workflow builds it): its relay list, its isHackClub
// gate (the test core is Hack Club's team) and its messages slice patch
// on top of the component's.
func testPluginShowRealUser(t *testing.T) {
	code := pluginFile(t, "ShowRealUser")
	app, _, tt, _, h := pluginEnv(t)
	checkRealUserAvatar(t, app, tt, h, code)
}

func checkRealUserAvatar(t *testing.T, app *core.App, tt *taut.Taut, h coreHost, code []byte) {
	t.Helper()
	app.S.PutConv(slack.Conversation{ID: relayCh, Name: "relayed", IsChannel: true, IsMember: true, NumMembers: 3})
	app.S.SetLatest(relayCh, []slack.Message{
		relayedPost(tsRelayed, "UALICE", "alice", "https://bot-icons.invalid/alice-48.png"),
		relayedPost(tsGhostly, relayGhost, "ghosty", "https://bot-icons.invalid/ghosty-48.png"),
	}, false)
	install(t, tt, code)
	until(t, 5*time.Second, "MessageWrapper patched", func() {}, func() bool { return slackc.Patched("MessageWrapper") })
	v := NewChannelView(h, relayCh)
	v.Preview = true
	f := frameFn(v)
	until(t, 10*time.Second, "both posts credited to their posters", f, func() bool {
		a, g := v.s.rows[tsRelayed], v.s.rows[tsGhostly]
		return a != nil && g != nil && a.m.User == "UALICE" && g.m.User == relayGhost
	})
	for i := 0; i < 5; i++ {
		f()
	}
	alice, _ := app.User("UALICE")
	a := v.s.rows[tsRelayed]
	if a.avDrawn != alice.Avatar || a.nameShown != "alice" || a.badge != "" {
		t.Errorf("known poster: avatar %q, name %q, badge %q; want alice's picture %q, her name and no APP badge",
			a.avDrawn, a.nameShown, a.badge, alice.Avatar)
	}
	g := v.s.rows[tsGhostly]
	if g.avDrawn != "" || g.senderMiss() != core.MemberUnknown {
		t.Errorf("poster not loaded yet: avatar %q, sender %v; want no picture (Slack's no-image square, not the relay's icon) and the loading bar",
			g.avDrawn, g.senderMiss())
	}
	if c := colorsFor(h.th); avatarFill(g.avDrawn, c) != c.NoImage {
		t.Errorf("poster not loaded yet: the avatar is filled %v, want .c-avatar--no_image's %v", avatarFill(g.avDrawn, c), c.NoImage)
	}
	// users/info answers: the row resolves again on "names"
	app.S.PutUsers([]slack.User{{ID: relayGhost, Name: "ghosty", RealName: "Ghost Example",
		Profile: slack.Profile{DisplayName: "ghosty", Image72: ghostPic}}})
	ApplyEvent(app, core.Event{Type: "names", Users: []string{relayGhost}})
	until(t, 5*time.Second, "the poster's picture after names", f, func() bool {
		g := v.s.rows[tsGhostly]
		return g.avDrawn == ghostPic && g.nameShown == "ghosty" && g.senderMiss() == core.MemberKnown
	})
}

// A picture that is still loading shows the loading tile; no picture at
// all is Slack's .c-avatar--no_image, rgba(var(--sk_foreground_low_solid)).
func TestAvatarNoImageFill(t *testing.T) {
	for _, dark := range []bool{false, true} {
		c := colorsFor(theme.New(dark))
		want := map[bool]uint32{false: 0xdddddd, true: 0x35373b}[dark]
		if got := avatarFill("", c); got != rgb(want) {
			t.Errorf("dark=%v: no picture filled %v, want sk_foreground_low_solid %06x", dark, got, want)
		}
		if got := avatarFill("https://avatars.invalid/x-72.png", c); got != c.Skeleton {
			t.Errorf("dark=%v: a loading picture filled %v, want the loading tile %v", dark, got, c.Skeleton)
		}
	}
}

// Karim's "no pfp on a message sent by Slack Extra" (2026-11-14) was
// Slack Extra's anchor: it re-posts a pinned message with its author's
// own token about half a second after every new message in the channel,
// so the post has the person's user plus the app's bot_id, bot_profile
// and metadata event_type "anchor" (live shape). Slack's sender is the
// member (getMsgSenderEntity: the user wins), and isAdjacentMessage
// (boot-shared Ag38) compares only the user when there is one, so right
// after that person's own message the anchor is grouped under it: no
// avatar and no name, "Pinned by you" over its text. ShowRealUser leaves
// it alone (its relay list has Slack Extra's bot-token bot, not this
// one, and the post already credits the person). After someone else's
// message it starts a group with the member's picture, not the app's
// icon, and no APP badge.
func TestAppAsUserAnchorGroupsLikeSlack(t *testing.T) {
	const ch = "C0ANCHORS1"
	const tsOwn, tsAnchor1, tsOther, tsAnchor2 = "1700000500.000100", "1700000500.700100", "1700001100.000100", "1700001100.600100"
	anchor := func(ts string) slack.Message {
		meta, _ := json.Marshal(map[string]any{"event_type": "anchor", "event_payload": map[string]any{"channel": ch}})
		return slack.Message{Type: "message", TS: ts, User: tSelf, BotID: "B0EXTRA0001", Text: "anchored synthetic text",
			BotProfile: &slack.BotProfile{ID: "B0EXTRA0001", Name: "Slack Extra", AppID: "A0EXTRA0001",
				Icons: slack.Icons{Image48: "https://avatars.invalid/extra-48.png"}},
			Metadata: meta, PinnedTo: []string{ch}, PinnedInfo: &slack.PinnedInfo{Channel: ch, PinnedBy: tSelf, PinnedTS: 1700000000}}
	}
	e := newCtxEnvSetup(t, ch, []slack.Message{
		{Type: "message", TS: tsOwn, User: tSelf, Text: "my own synthetic message"},
		anchor(tsAnchor1),
		{Type: "message", TS: tsOther, User: "UBOB", Text: "someone else's synthetic message"},
		anchor(tsAnchor2),
	}, nil)
	header := map[string]bool{}
	for _, it := range e.v.s.items {
		if it.kind == itMsg {
			header[it.key] = it.header
		}
	}
	if header[tsAnchor1] {
		t.Error("the anchor right after its author's own message starts a group; Slack groups it under that message")
	}
	if !header[tsAnchor2] {
		t.Error("the anchor after someone else's message is grouped; Slack starts a group")
	}
	self, _ := e.h.app.User(tSelf)
	r := e.row(tsAnchor2)
	if r == nil {
		t.Fatal("no row for the second anchor")
	}
	if r.avDrawn != self.Avatar || r.badge != "" || r.nameShown != "self" {
		t.Errorf("anchor after someone else: avatar %q, badge %q, name %q; want the member's picture %q, no badge, their name",
			r.avDrawn, r.badge, r.nameShown, self.Avatar)
	}
	if g := e.row(tsAnchor1); g == nil || !g.m.Pinned || g.m.User != tSelf {
		t.Error("the grouped anchor isn't drawn as its author's pinned message")
	}
}

// A plugin that gives an avatar a CSS background-image (Custom Slackbot's
// rule for custom responses) replaces its picture. The picture was painted
// twice: rounded as the avatar, and again square behind it by the box the
// rule matched, which showed round the four corners like a phone case.
// Synthetic data: the plugin's picture is solid red, its rule's colour
// blue, and neither may show in an avatar's corners.

const avBgCSS = `.c-message_kit__avatar { background-image: url(https://avatars.invalid/red.png); background-color: rgb(0, 0, 255) }`

func testPluginAvatarBackgroundHasNoPhoneCase(t *testing.T) {
	for name, patch := range map[string]string{
		"css":     "",
		"patched": "    this.api.patchComponent('ConnectedBaseAvatar', (O) => (p) => React.createElement(O, p))\n",
	} {
		t.Run(name, func(t *testing.T) { avBgCorners(t, patch) })
	}
}

func avBgCorners(t *testing.T, patch string) {
	pixeltest.Need(t)
	tt, _, h := rpEnv(t, false)
	red := image.NewNRGBA(image.Rect(0, 0, 192, 192))
	for i := 0; i < len(red.Pix); i += 4 {
		red.Pix[i], red.Pix[i+3] = 0xff, 0xff
	}
	var b bytes.Buffer
	if err := png.Encode(&b, red); err != nil {
		t.Fatal(err)
	}
	h.imgs = imgcache.New(func(context.Context, string) ([]byte, error) { return b.Bytes(), nil }, "", nil)
	slackc.Init(slackc.Env{Theme: h.th, Core: h.app, Images: h.imgs, Invalidate: func() {}})
	const ch = "C0AVATARBG"
	h.app.S.PutConv(slack.Conversation{ID: ch, Name: "avatars", IsChannel: true, IsMember: true, NumMembers: 3})
	h.app.S.SetLatest(ch, []slack.Message{
		{Type: "message", TS: "1700001200.000100", User: "UALICE", Text: "a synthetic note"},
		{Type: "message", TS: "1700008400.000100", User: tBot, Subtype: core.SubtypeSlackbotResponse, Text: "a synthetic automated answer"},
	}, false)
	install(t, tt, pluginJS(`
class AvatarPicture extends TautPlugin {
  static id = 'AvatarPicture'
  static pluginName = 'Avatar picture (test)'
  static description = 'test: a background-image on message avatars'
  static authors = ['clack']
  static category = 'messages'
  static defaultConfig = { enabled: true }
  start() {
    this.api.setStyle(`+strconv.Quote(avBgCSS)+`)
`+patch+`  }
}
return AvatarPicture`))
	if patch != "" {
		patched(t, "ConnectedBaseAvatar")
	}
	v := NewChannelView(h, ch)
	v.Preview = true
	ops := new(op.Ops)
	frame := func() { rpFrame(v, h.th, ops) }
	var img *image.RGBA
	var avs []image.Rectangle
	until(t, 20*time.Second, "both avatars with the plugin's picture", frame, func() bool {
		for i := 0; i < 3; i++ {
			frame()
		}
		img = pixeltest.Render(t, rpW, rpH, ops)
		avs = avBgSquares(img)
		return len(avs) == 2
	})
	for _, r := range avs {
		if r.Dx() != 36 || r.Dy() != 36 {
			t.Errorf("avatar picture %v, want 36x36", r)
		}
		for _, p := range []image.Point{r.Min, {r.Max.X - 1, r.Min.Y}, {r.Min.X, r.Max.Y - 1}, r.Max.Sub(image.Pt(1, 1))} {
			c := img.RGBAAt(p.X, p.Y)
			if avBgRed(c) || (c.B > 0xc0 && c.R < 0x40 && c.G < 0x40) {
				t.Errorf("avatar %v: corner %v is %v, want the row behind the rounded corner", r, p, c)
			}
		}
	}
}

func avBgRed(c color.RGBA) bool { return c.R > 0xc0 && c.G < 0x40 && c.B < 0x40 }

// avBgSquares is the bounds of each picture-sized run of red rows.
func avBgSquares(img *image.RGBA) []image.Rectangle {
	var out []image.Rectangle
	var cur image.Rectangle
	for y := 0; y <= img.Bounds().Max.Y; y++ {
		var row image.Rectangle
		for x := 0; y < img.Bounds().Max.Y && x < img.Bounds().Max.X; x++ {
			if avBgRed(img.RGBAAt(x, y)) {
				row = row.Union(image.Rect(x, y, x+1, y+1))
			}
		}
		if !row.Empty() {
			cur = cur.Union(row)
		} else if !cur.Empty() {
			out, cur = append(out, cur), image.Rectangle{}
		}
	}
	return out
}

// Karim, 2026-11-22 (α.143 on Windows): "two different pfps?". One
// sender, the same name and status emoji, drawn with two pictures in one
// public channel: a thread broadcast from the night before with the
// picture they had then, a plain message from that afternoon with the one
// they uploaded that day. Slack's sender reads the member from the store
// on every render (getMemberById), so every row draws the member as they
// are now. Clack's rows keep what they resolved until the hub's usersRev
// moves, and a profile change that came while no list drew the member
// moved nothing: the rows drawn before kept the old picture, rows drawn
// first afterwards the new one. Synthetic ids, names and URLs.

const (
	avCh      = "C0AVATARS1"
	avOther   = "C0AVOTHER1"
	avRoot    = "1700100000.000100" // UBOB's thread
	avBcast   = "1700100100.000100" // UALICE's reply, sent to the channel too
	avPlain   = "1700140000.000100" // UALICE, eleven hours later
	avBobOnly = "1700100300.000100"
	avMarker  = "1700150100.000100" // UBOB, after the change
	avNewPic  = "https://avatars.invalid/alice-new-48.png"
	avNewName = "alice.renamed"
	avNewStat = ":palm_tree:"
)

// avatarEnv is the channel with UALICE's broadcast and plain message, and
// another channel only UBOB posts in.
func avatarEnv(t *testing.T) (*ChannelView, func(), *ChannelView, func(), coreHost) {
	app, _ := newTestApp(t)
	s := app.S
	s.PutConv(slack.Conversation{ID: avCh, Name: "avatars", IsChannel: true, IsMember: true, NumMembers: 3})
	s.PutConv(slack.Conversation{ID: avOther, Name: "elsewhere", IsChannel: true, IsMember: true, NumMembers: 2})
	root := slack.Message{Type: "message", TS: avRoot, User: "UBOB", Text: "a synthetic thread", ThreadTS: avRoot, ReplyCount: 1,
		LatestReply: avBcast, ReplyUsers: []string{"UALICE"}}
	rootCopy := root
	s.SetLatest(avCh, []slack.Message{
		root,
		{Type: "message", TS: avBcast, User: "UALICE", Subtype: "thread_broadcast", ThreadTS: avRoot, Root: &rootCopy, Text: "a synthetic reply, also sent to the channel"},
		{Type: "message", TS: avPlain, User: "UALICE", Text: "a synthetic message hours later"},
	}, false)
	s.SetLatest(avOther, []slack.Message{{Type: "message", TS: avBobOnly, User: "UBOB", Text: "nobody else here"}}, false)
	h := coreHost{app: app, th: theme.New(false)}
	v := NewChannelView(h, avCh)
	v.Preview = true
	o := NewChannelView(h, avOther)
	o.Preview = true
	return v, frameFn(v), o, frameFn(o), h
}

// alicesRows is what the last frame drew of UALICE's two rows: their
// picture and name by ts (both are their group's first: each draws its
// sender).
func alicesRows(v *ChannelView) map[string][2]string {
	out := map[string][2]string{}
	for _, sv := range v.Senders() {
		if sv.User == "UALICE" {
			out[sv.TS] = [2]string{sv.Avatar, sv.Name}
		}
	}
	return out
}

func statusOf(v *ChannelView, ts string) string {
	if r := v.s.rows[ts]; r != nil {
		return r.statusURL
	}
	return ""
}

// aliceChanges is the socket's user_change: a new picture, display name
// and status emoji.
func aliceChanges(t *testing.T, h coreHost) {
	t.Helper()
	u, ok := h.app.S.RawUser("UALICE")
	if !ok {
		t.Fatal("no UALICE in the store")
	}
	nu := *u
	nu.Profile.Image24, nu.Profile.Image32, nu.Profile.Image48, nu.Profile.Image72 = avNewPic, avNewPic, avNewPic, avNewPic
	nu.Profile.DisplayName = avNewName
	nu.Profile.StatusEmoji = avNewStat
	nu.Updated = time.Now().Unix()
	raw, _ := json.Marshal(map[string]any{"type": "user_change", "user": nu, "event_ts": "1700150000.000100"})
	h.app.Inject(slack.Event{Type: "user_change", Raw: raw})
}

// A member's new picture, name and status, through user_change while
// their rows are on screen and while no list draws them: both rows, the
// broadcast and the plain message, draw the member as they are now, the
// same picture on both.
func TestSenderFollowsMemberLikeSlack(t *testing.T) {
	for _, offScreen := range []bool{false, true} {
		name := map[bool]string{false: "on screen", true: "while another list is drawn"}[offScreen]
		t.Run(name, func(t *testing.T) {
			v, f, otherList, other, h := avatarEnv(t)
			old, _ := h.app.User("UALICE")
			until(t, 5*time.Second, "UALICE's two rows", f, func() bool {
				rs := alicesRows(v)
				return len(rs) == 2 && rs[avBcast][0] != "" && rs[avPlain][0] != ""
			})
			rs := alicesRows(v)
			if rs[avBcast] != rs[avPlain] || rs[avBcast][0] != old.Avatar {
				t.Fatalf("before the change the rows draw %v; Slack's draws the member's %q on both", rs, old.Avatar)
			}
			if offScreen {
				// the window shows another conversation for a while: no
				// list draws UALICE when the change comes
				for i := 0; i < 6; i++ {
					other()
					time.Sleep(20 * time.Millisecond)
				}
				// the case's precondition: the hub counts UALICE as drawn
				// by no list now
				if v.s.hb.drawsMember(core.Event{Type: "user", UserID: "UALICE"}) {
					t.Fatal("UALICE still counts as drawn: the case tests nothing")
				}
			}
			aliceChanges(t, h)
			if !offScreen {
				// a message in this conversation after the change, drawn:
				// the hub (core's events in order, off this goroutine) has
				// taken the change by the time it shows
				injectEvent(h.app, avCh, "message", "", map[string]any{"user": "UBOB", "ts": avMarker, "text": "after the change"})
				until(t, 5*time.Second, "the marker in the list", f, func() bool { return v.s.rows[avMarker] != nil })
			}
			if offScreen {
				// a message in the other conversation after the change,
				// and only that list drawn until it shows: the hub (which
				// takes core's events in order, off this goroutine) took
				// the change while no list drew UALICE
				injectEvent(h.app, avOther, "message", "", map[string]any{"user": "UBOB", "ts": avMarker, "text": "after the change"})
				until(t, 5*time.Second, "the marker in the other list", other, func() bool { return otherList.s.rows[avMarker] != nil })
				if v.s.hb.drawsMember(core.Event{Type: "user", UserID: "UALICE"}) {
					t.Fatal("UALICE counted as drawn when the change came: the case tests nothing")
				}
			}
			now, _ := h.app.User("UALICE")
			if now.Avatar == old.Avatar || now.Avatar == "" {
				t.Fatalf("core's member has %q after user_change, the picture before it (%q)", now.Avatar, old.Avatar)
			}
			if offScreen {
				for i := 0; i < 3; i++ {
					other()
				}
			}
			for i := 0; i < 10; i++ {
				f()
				time.Sleep(10 * time.Millisecond)
			}
			rs = alicesRows(v)
			for _, ts := range []string{avBcast, avPlain} {
				what := map[string]string{avBcast: "the thread broadcast", avPlain: "the plain message"}[ts]
				if rs[ts][0] != now.Avatar {
					t.Errorf("%s draws %q; Slack's draws the member's picture now, %q", what, rs[ts][0], now.Avatar)
				}
				if rs[ts][1] != now.Name {
					t.Errorf("%s is named %q; the member is %q now", what, rs[ts][1], now.Name)
				}
				if got := statusOf(v, ts); got != now.StatusEmojiURL {
					t.Errorf("%s's status emoji %q, want the member's %q", what, got, now.StatusEmojiURL)
				}
			}
			if rs[avBcast] != rs[avPlain] {
				t.Errorf("one sender, two pictures: %v", rs)
			}
		})
	}
}

// Karim, 2026-11-23 (α.146 on Windows), Hack Club's help bots in a thread
// pane: "theres a gap there on help bots", and "the pfps are blurry".
//
// The gap: Heidi the Helper's replies are a section, two buttons and a
// context block, the section's mrkdwn opening with "\n" (read 2026-11-23,
// shapes only). Slack's thread pane (Izie's screenshot) draws the text's
// first line right under the sender's line, as for anyone's message:
// Clack drew an 8px empty line first.
//
// The blur: an avatar's picture follows the device pixels it fills
// (Slack's getMemberProfileImage: the image_* for the box, its 2x for
// the screen), so a 36px avatar on a 4x capture (the inspect tool's,
// "1918x1080 dp at 1x" drawn 4 px a dp) draws the 192px picture, not the
// 72px one scaled up. A bot's own icons stop at 72: that one, never a
// smaller one. Synthetic ids, names, text and URLs.

const (
	helpCh    = "C0HELPDSK1"
	helpRoot  = "1700200000.000100"
	helpHeidi = "1700200010.000100"
	helpBob   = "1700200020.000100"
	helpRelay = "1700200030.000100" // a user-less bot's, with icons
	heidiID   = "U0HEIDI001"
	heidiBot  = "B0HEIDI001"
)

func heidiPic(px int) string {
	return "https://avatars.invalid/heidi-" + strconv.Itoa(px) + ".png"
}

// helpThread is a help channel's thread: a person's question, Heidi's
// reply, a person's reply and a relay bot's.
func helpThread(t *testing.T) coreHost {
	app, _ := newTestApp(t)
	s := app.S
	s.PutUsers([]slack.User{{ID: heidiID, Name: "heidi", RealName: "Heidi the Helper", IsBot: true,
		Profile: slack.Profile{DisplayName: "Heidi the Helper", BotID: heidiBot,
			Image24: heidiPic(24), Image32: heidiPic(32), Image48: heidiPic(48), Image72: heidiPic(72), Image192: heidiPic(192), Image512: heidiPic(512)}}})
	blocks, _ := json.Marshal([]any{
		map[string]any{"type": "section", "block_id": "s1", "text": map[string]any{"type": "mrkdwn",
			"text": "\nhi alice! seems like it's your first time here, welcome to the help channel! someone will be along soon"}},
		map[string]any{"type": "actions", "block_id": "a1", "elements": []any{
			map[string]any{"type": "button", "action_id": "b1", "text": map[string]any{"type": "plain_text", "text": "Resolved"}},
			map[string]any{"type": "button", "action_id": "b2", "text": map[string]any{"type": "plain_text", "text": "Not yet"}}}},
		map[string]any{"type": "context", "block_id": "c1", "elements": []any{map[string]any{"type": "mrkdwn", "text": "a synthetic footnote"}}},
	})
	s.PutConv(slack.Conversation{ID: helpCh, Name: "help", IsChannel: true, IsMember: true, NumMembers: 3})
	root := slack.Message{Type: "message", TS: helpRoot, User: "UALICE", Text: "a synthetic question", ThreadTS: helpRoot, ReplyCount: 3}
	s.SetLatest(helpCh, []slack.Message{root}, false)
	s.SetThread(helpCh, helpRoot, []slack.Message{
		root,
		{Type: "message", TS: helpHeidi, User: heidiID, BotID: heidiBot, Username: "heidi the helper", ThreadTS: helpRoot,
			Text: " hi alice! seems like it's your first time here", Blocks: blocks},
		{Type: "message", TS: helpBob, User: "UBOB", Text: "a synthetic answer", ThreadTS: helpRoot},
		{Type: "message", TS: helpRelay, Subtype: "bot_message", BotID: "B0RELAY001", Username: "relay", ThreadTS: helpRoot,
			Text: "a relayed synthetic line", Icons: &slack.Icons{Image36: "https://avatars.invalid/relay-36.png",
				Image48: "https://avatars.invalid/relay-48.png", Image72: "https://avatars.invalid/relay-72.png"}},
	})
	return coreHost{app: app, th: theme.New(true)}
}

// threadFrameAt lays tv out at scale px per dp.
func threadFrameAt(tv *ThreadView, scale float32) func() {
	ops := new(op.Ops)
	return func() {
		ops.Reset()
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
			Constraints: layout.Exact(image.Pt(int(420*scale), int(900*scale))), Now: time.Now()}
		tv.Layout(gtx)
	}
}

// A bot's thread reply lays out as anyone's: its body right under the
// sender's 22px line, its section text's first line at the body's top.
func TestBotThreadRowLikeSlack(t *testing.T) {
	h := helpThread(t)
	tv := NewThreadView(h, helpCh, helpRoot)
	f := threadFrameAt(tv, 1)
	until(t, 5*time.Second, "the replies", f, func() bool {
		hr, br := tv.s.rows[helpHeidi], tv.s.rows[helpBob]
		return hr != nil && br != nil && hr.rv != nil && br.rv != nil && hr.rv.FirstTextTop() >= 0 && br.rv.FirstTextTop() >= 0
	})
	for i := 0; i < 5; i++ {
		f()
	}
	hr, br := tv.s.rows[helpHeidi], tv.s.rows[helpBob]
	if hr.badge == "" {
		t.Fatalf("Heidi's row has no APP badge: the case tests nothing")
	}
	if got, want := hr.rv.FirstTextTop(), br.rv.FirstTextTop(); got != want {
		t.Errorf("Heidi's text starts %dpx into the body, a person's %dpx; Slack draws both first lines right under the sender's line", got, want)
	}
	if hr.bodyRect.Min.Y != br.bodyRect.Min.Y {
		t.Errorf("Heidi's body starts at %d, a person's at %d: the sender's line is 22px for both", hr.bodyRect.Min.Y, br.bodyRect.Min.Y)
	}
}

// The avatar picture for the device pixels: a person's and a bot user's
// 72px one up to 72 px, then 192px; a bot's icons at their largest.
func TestAvatarPictureForScaleLikeSlack(t *testing.T) {
	for _, c := range []struct {
		scale float32
		heidi string
		relay string
	}{
		{1, heidiPic(72), "https://avatars.invalid/relay-72.png"},
		{2, heidiPic(72), "https://avatars.invalid/relay-72.png"},
		{3, heidiPic(192), "https://avatars.invalid/relay-72.png"},
		{4, heidiPic(192), "https://avatars.invalid/relay-72.png"}, // the inspect tool's capture
	} {
		h := helpThread(t)
		tv := NewThreadView(h, helpCh, helpRoot)
		f := threadFrameAt(tv, c.scale)
		until(t, 5*time.Second, "the replies", f, func() bool {
			hr, rr := tv.s.rows[helpHeidi], tv.s.rows[helpRelay]
			return hr != nil && rr != nil && hr.avDrawn != "" && rr.avDrawn != ""
		})
		if got := tv.s.rows[helpHeidi].avDrawn; got != c.heidi {
			t.Errorf("at %vx Heidi's 36px avatar draws %q, want %q", c.scale, got, c.heidi)
		}
		if got := tv.s.rows[helpRelay].avDrawn; got != c.relay {
			t.Errorf("at %vx the relay bot's avatar draws %q, want its largest icon %q", c.scale, got, c.relay)
		}
		// the root's sender has no picture past 48px: that one at every scale
		alice, _ := h.app.User("UALICE")
		if r := tv.s.rows[helpRoot]; r != nil && r.avDrawn != "" && r.avDrawn != alice.Avatar {
			t.Errorf("at %vx the root's sender draws %q, want their only picture %q", c.scale, r.avDrawn, alice.Avatar)
		}
	}
}

// imgHost is coreHost with an image cache.
type imgHost struct {
	coreHost
	im *imgcache.Cache
}

func (h imgHost) Images() *imgcache.Cache { return h.im }

// The larger picture fails to load: the avatar draws the one asked for,
// the 72px picture, never an empty box for good. Clack kept asking for
// the larger one (the 72px one was never loaded, so never drawn).
func TestAvatarLargerPictureFailsLikeSlack(t *testing.T) {
	ch := helpThread(t)
	im := imgcache.New(func(ctx context.Context, url string) ([]byte, error) {
		if url == heidiPic(192) {
			return nil, errors.New("synthetic: connection reset")
		}
		return idlePNG(72, 72), nil
	}, "", nil)
	h := imgHost{coreHost: ch, im: im}
	const px = 108 // a 36px avatar at 3x
	if got := avatarFor(h, heidiPic(72), px); got != heidiPic(192) {
		t.Fatalf("at %d px Heidi's avatar asks for %q first, want the 192px picture: the case tests nothing", px, got)
	}
	for dl := time.Now().Add(5 * time.Second); !im.Failed(heidiPic(192), px); time.Sleep(10 * time.Millisecond) {
		avatarFor(h, heidiPic(72), px) // a frame
		if time.Now().After(dl) {
			t.Fatal("the 192px picture's load never failed: the case tests nothing")
		}
	}
	if got := avatarFor(h, heidiPic(72), px); got != heidiPic(72) {
		t.Errorf("with the 192px picture failed the avatar draws %q, want the 72px one %q", got, heidiPic(72))
	}
}
