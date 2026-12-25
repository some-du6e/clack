package messages

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// Slick plugins that add to or rename the sender line.
func TestSlickViewSenderLine(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"LocalTimeKeepsTimestampGap", testSlickViewLocalTimeKeepsTimestampGap},
		{"NicknamesRenamesSender", testSlickViewNicknamesRenamesSender},
		{"UserPronouns", testSlickViewUserPronouns},
		{"UserPronounsStyle", testSlickViewUserPronounsStyle},
		{"CopyReacted", testSlickViewCopyReacted},
		{"HcaStatus", testSlickViewHcaStatus},
	} {
		t.Run(c.name, c.run)
	}
}

// LocalTime (like UserPronouns) patches BaseBroadcastPreamble; its children
// then flow inline through slackc, and the name-to-time gap nameLine adds
// natively must come with the Timestamp slot (live it read "clod3:55 PM").
func testSlickViewLocalTimeKeepsTimestampGap(t *testing.T) {
	e := newSlickEnv(t, nil)
	e.install(t, "LocalTime", nil)
	patched(t, "BaseBroadcastPreamble")
	v := NewChannelView(e.h, tGen)
	v.Preview = true
	var r *row
	e.waitFor(t, "a channel row", frameFn(v), func() bool {
		for _, x := range v.s.rows {
			if x != nil && x.m.User != "" && x.rc != nil {
				r = x
				return true
			}
		}
		return false
	})
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2}, Constraints: layout.Constraints{Max: image.Pt(800, 60)}}
	plain := r.layoutTimestamp(gtx, r.timestampProps())
	slot := r.layoutPreambleTimestamp(gtx, r.timestampProps())
	if want := plain.Size.X + dp(gtx, mt.tsGap); slot.Size.X != want || plain.Size.X == 0 {
		t.Errorf("Timestamp slot width %d, want %d (timestamp %d + gap %d)", slot.Size.X, want, plain.Size.X, dp(gtx, mt.tsGap))
	}
	kids, _ := r.preambleProps()["children"].([]any)
	if len(kids) != 2 {
		t.Fatalf("preamble children = %v", kids)
	}
	if s, ok := kids[1].(slackc.Slot); !ok || s.Name != "Timestamp" {
		t.Errorf("preamble children = %v", kids)
	}
}

// Nicknames renames people through patchSlice('members'); Slack's message
// sender reads the member from the store, so the row's name follows it.
// (Slick's names setting keeps only ids like /^[UWA][A-Z0-9]{6,}$/.)
func testSlickViewNicknamesRenamesSender(t *testing.T) {
	const ch, uid, ts = "C0NICKS01", "U0NICKAL1", "1700000401.000100"
	e := newSlickEnv(t, func(s *store.Store) {
		s.PutUsers([]slack.User{{ID: uid, Name: "nickal", RealName: "Nick Al", Profile: slack.Profile{DisplayName: "nickal", RealName: "Nick Al"}}})
		s.PutConv(slack.Conversation{ID: ch, Name: "nicks", IsChannel: true, IsMember: true, NumMembers: 2})
		s.SetLatest(ch, []slack.Message{{Type: "message", TS: ts, User: uid, Text: "synthetic hello"}}, false)
	})
	e.install(t, "Nicknames", map[string]any{"names": map[string]any{uid: "Ally Nick"}})
	v := NewChannelView(e.h, ch)
	v.Preview = true
	f := frameFn(v)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		f()
		if r := v.s.rows[ts]; r != nil && r.name == "Ally Nick" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	tt := tautOf()
	mf, ok := tt.MemberView(uid)
	name := ""
	if r := v.s.rows[ts]; r != nil {
		name = r.name
	}
	t.Fatalf("row named %q, want the nickname; members patched %v, MemberView %+v %v", name, tt.SlicePatched("members"), mf, ok)
}

// UserPronouns: a person's pronouns follow the timestamp in a channel
// row's header (BaseBroadcastPreamble's children, after the Timestamp slot,
// bulleted), and grouped follow-ups get none.
func testSlickViewUserPronouns(t *testing.T) {
	const ch, uid = "C0PRONOUN1", "U0PRONOUN1"
	e := newSlickEnv(t, func(s *store.Store) {
		s.PutUsers([]slack.User{{ID: uid, Name: "pat", RealName: "Pat Example", Profile: slack.Profile{DisplayName: "pat", RealName: "Pat Example", Pronouns: "xe/xem"}}})
		s.PutConv(slack.Conversation{ID: ch, Name: "pronouns", IsChannel: true, IsMember: true, NumMembers: 2})
		s.SetLatest(ch, []slack.Message{
			{Type: "message", TS: "1700000501.000100", User: uid, Text: "synthetic first"},
			{Type: "message", TS: "1700000502.000100", User: uid, Text: "synthetic follow-up"},
		}, false)
	})
	e.install(t, "UserPronouns", nil)
	patched(t, "BaseBroadcastPreamble")
	v := NewChannelView(e.h, ch)
	v.Preview = true
	e.waitFor(t, "the pronouns in the row's header", frameFn(v), func() bool {
		return e.ui.anyTree("slick-pronouns--bulleted") && e.ui.anyTree("xe/xem")
	})
	n := 0
	e.ui.mu.Lock()
	for _, tr := range e.ui.trees {
		n += strings.Count(string(tr), `"xe/xem"`)
	}
	e.ui.mu.Unlock()
	if n != 1 {
		t.Errorf("the pronouns are drawn %d times, want once (the grouped follow-up has no header)", n)
	}
}

// UserPronouns' style, against Slack's: the plugin's .slick-pronouns is
// 12px, font-weight 400, rgba(var(--sk_foreground_max_solid)), a "•"
// with 4px each side before it, exactly the native timestamp's text
// (.c-timestamp: 12px, sk_foreground_max_solid) and nothing like the
// sender's 15px Black primary foreground. In the channel row
// (BaseBroadcastPreamble) and the thread pane's header
// (ThreadSenderAndTimestampGeneric), in both modes, and inked like the
// timestamp: slackc painted the light pronouns at full alpha where the
// timestamp's label fades, so in dark mode they read heavier than it.
func testSlickViewUserPronounsStyle(t *testing.T) {
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		t.Run(mode, func(t *testing.T) { pronounsStyle(t, dark) })
	}
}

func pronounsStyle(t *testing.T, dark bool) {
	const ch, uid, tsRoot, tsReply = "C0PRONOUN2", "U0PRONOUN2", "1700000601.000100", "1700000602.000100"
	e := newSlickEnv(t, func(s *store.Store) {
		s.PutUsers([]slack.User{{ID: uid, Name: "pat", RealName: "Pat Example", Profile: slack.Profile{DisplayName: "pat", RealName: "Pat Example", Pronouns: "xe/xem"}}})
		s.PutConv(slack.Conversation{ID: ch, Name: "pronouns-style", IsChannel: true, IsMember: true, NumMembers: 2})
		s.SetLatest(ch, []slack.Message{
			{Type: "message", TS: tsRoot, User: uid, Text: "synthetic root", ThreadTS: tsRoot, ReplyCount: 1},
		}, false)
		s.SetThread(ch, tsRoot, []slack.Message{
			{Type: "message", TS: tsRoot, User: uid, Text: "synthetic root", ThreadTS: tsRoot, ReplyCount: 1},
			{Type: "message", TS: tsReply, User: "UALICE", Text: "synthetic reply", ThreadTS: tsRoot},
		})
	})
	e.h.th = theme.New(dark)
	slackc.Init(slackc.Env{Theme: e.h.th, Core: e.app, Invalidate: func() {}})
	t.Cleanup(func() { slackc.Init(slackc.Env{}) })
	e.install(t, "UserPronouns", nil)
	patched(t, "BaseBroadcastPreamble", "ThreadSenderAndTimestampGeneric")
	v := NewChannelView(e.h, ch)
	v.Preview = true
	tv := NewThreadView(e.h, ch, tsRoot)
	fc, ft := frameFn(v), frameFn(tv)
	both := func() { fc(); ft() }
	styles := func(comp string) []slackc.ClassStyle {
		var out []slackc.ClassStyle
		for _, cs := range slackc.ClassStyles("slick-pronouns") {
			if cs.Component == comp {
				out = append(out, cs)
			}
		}
		return out
	}
	e.waitFor(t, "the pronouns in the channel row and the thread header", both, func() bool {
		return len(styles("BaseBroadcastPreamble")) > 0 && len(styles("ThreadSenderAndTimestampGeneric")) > 0
	})

	c := lightColors
	want := color.NRGBA{R: 97, G: 96, B: 97, A: 0xff} // rgba(var(--sk_foreground_max_solid)), light
	if dark {
		c = darkColors
		want = color.NRGBA{R: 171, G: 171, B: 173, A: 0xff}
	}
	if c.Text2 != want {
		t.Fatalf("the timestamp's colour %v, want sk_foreground_max_solid %v", c.Text2, want)
	}
	for _, comp := range []string{"BaseBroadcastPreamble", "ThreadSenderAndTimestampGeneric"} {
		for _, cs := range styles(comp) {
			t.Logf("%s: %+v", comp, cs)
			if cs.Color != want {
				t.Errorf("%s: pronouns' colour %v, want Slack's sk_foreground_max_solid %v (the timestamp's)", comp, cs.Color, want)
			}
			if cs.Color == c.Text {
				t.Errorf("%s: pronouns in the sender's colour %v", comp, cs.Color)
			}
			if cs.FontSize != 12 {
				t.Errorf("%s: pronouns at %vpx, want 12px (the timestamp's, not the name's 15px)", comp, cs.FontSize)
			}
			if cs.FontWeight != 400 {
				t.Errorf("%s: pronouns at weight %d, want 400 (the name is 900)", comp, cs.FontWeight)
			}
			if cs.Opacity != 1 {
				t.Errorf("%s: pronouns at opacity %v, want 1", comp, cs.Opacity)
			}
			// inked as the timestamp's label is, at 1x and on a Retina 2x
			for _, dp := range []float32{1, 2} {
				if got, ts := slackc.TextInk(cs.Color, cs.FontWeight, dp, false), theme.LabelInk(c.Text2, dp, theme.Regular, false); got != ts {
					t.Errorf("%s at %vx: pronouns inked %v, the timestamp %v", comp, dp, got, ts)
				}
			}
		}
	}
}

// CopyReacted: its copy button follows the add-reaction button
// (ReactionAddButton, a child of ReactionBar's tree, so the bar's
// reactions reach it through context).
func testSlickViewCopyReacted(t *testing.T) {
	e := newSlickEnv(t, nil)
	e.install(t, "CopyReacted", nil)
	patched(t, "ReactionBar", "ReactionAddButton")
	v := NewChannelView(e.h, tGen)
	v.Preview = true
	e.waitFor(t, "the copy button by the add-reaction button", frameFn(v), func() bool {
		return e.ui.anyTree("slick_copy_reacted")
	})
}

// HcaStatus: its main half asks auth.hackclub.com (answered here) and its
// BaseMessageSender patch puts slick-hca-unverified / slick-hca-over-18 on
// the sender, whose rule (text-decoration: underline wavy <color>
// !important on the class and its .c-message__sender_button) Clack's
// native sender name draws: the setting's colour under an unverified
// person's name, its over-18 colour under an over-18 one's, nothing under
// a verified person's. Pixels from the GPU renderer; a screenshot goes to
// SLICK_SHOTS_DIR.
func testSlickViewHcaStatus(t *testing.T) {
	const ch = "C0HCASTAT1"
	e := newSlickEnv(t, func(s *store.Store) {
		s.PutConv(slack.Conversation{ID: ch, Name: "hca", IsChannel: true, IsMember: true, NumMembers: 3})
		s.SetLatest(ch, []slack.Message{
			{Type: "message", TS: "1700000401.000100", User: "UALICE", Text: "a synthetic hello from someone unverified"},
			{Type: "message", TS: "1700000501.000100", User: "UBOB", Text: "a synthetic reply from someone over 18"},
			{Type: "message", TS: "1700000601.000100", User: "UCAROL001", Text: "and one from someone verified"},
		}, false)
		s.PutUsers([]slack.User{{ID: "UCAROL001", Name: "carol", RealName: "Carol Example", Profile: slack.Profile{DisplayName: "carol"}}})
	})
	base := "https://auth.hackclub.com/api/external/check?slack_id="
	e.fetches[base+"UALICE"] = `{"result":"not_verified"}`
	e.fetches[base+"UBOB"] = `{"result":"verified_but_over_18"}`
	e.fetches[base+"UCAROL001"] = `{"result":"verified_eligible"}`
	v := NewChannelView(e.h, ch)
	v.Preview = true
	size := image.Pt(900, 700)
	ops := new(op.Ops)
	frame := func() {
		ops.Reset()
		paint.FillShape(ops, e.h.th.C.Bg, clip.Rect{Max: size}.Op())
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(size), Now: time.Now()}
		v.Layout(gtx)
	}
	red := color.NRGBA{R: 0xe0, G: 0x1e, B: 0x5a, A: 0xff}   // unverifiedColor's default
	amber := color.NRGBA{R: 0xd9, G: 0x77, B: 0x06, A: 0xff} // over18Color's default
	count := func() (int, int, *image.RGBA) {
		for i := 0; i < 5; i++ {
			frame()
		}
		img := pixeltest.Render(t, size.X, size.Y, ops)
		// a 1px wavy line is antialiased: count the pixels at least half
		// its colour over the list's background
		bg := e.h.th.C.Bg
		return pixeltest.Ink(img, img.Bounds(), red, bg), pixeltest.Ink(img, img.Bounds(), amber, bg), img
	}
	red0, amber0, _ := count() // the list before the plugin: its own reds (if any)

	e.install(t, "HcaStatus", nil)
	patched(t, "BaseMessageSender")
	e.waitFor(t, "both markers on the senders", frame, func() bool {
		return e.ui.anyTree("slick-hca-unverified") && e.ui.anyTree("slick-hca-over-18")
	})
	nRed, nAmber, img := count()
	if dir := os.Getenv("SLICK_SHOTS_DIR"); dir != "" {
		if f, err := os.Create(filepath.Join(dir, "hca-status.png")); err == nil {
			_ = png.Encode(f, img)
			f.Close()
		}
	}
	if nRed-red0 < 12 {
		t.Errorf("%d new pixels of the unverified underline (#e01e5a; %d before), want the wavy line under alice's name", nRed-red0, red0)
	}
	if nAmber-amber0 < 12 {
		t.Errorf("%d new pixels of the over-18 underline (#d97706; %d before), want the wavy line under bob's name", nAmber-amber0, amber0)
	}
	t.Logf("underline pixels: unverified %d (was %d), over 18 %d (was %d)", nRed, red0, nAmber, amber0)
}

// Slick's MentionProfiles in every message row path (Karim, α.37: a pill
// with no picture): its MemberSlug patch wraps the native slug, and its
// CSS draws the member's image_48 in the slug's ::before (content '', a
// 1em circle, background: var(--slick-mention-profile) center / cover).
// The picture is checked in the pixels, from a real-shaped
// avatars.slack-edge.com URL, in a history row, a row that arrives over
// realtime and a thread reply; and its one setting, showAtSymbol, keeps
// or drops the @. Synthetic data; ui-slick runs it with Slick's plugins
// and the GPU renderer.

func TestSlickViewMentionProfilesRows(t *testing.T) {
	const (
		ch, verity = "C0MENTPIX", "U0VERITY01"
		tsHist     = "1700000901.000100"
		tsRoot     = "1700000902.000100"
		tsReply    = "1700000902.000200"
		tsLive     = "1700000903.000100"
		avatar     = "https://avatars.slack-edge.com/2025-06-01/9001234567890_0a1b2c3d4e5f60718293_"
	)
	mention := func(rest string) json.RawMessage {
		return richBlocks(map[string]any{"type": "user", "user_id": verity}, textEl(rest))
	}
	e := newSlickEnv(t, func(s *store.Store) {
		s.PutUsers([]slack.User{{ID: verity, Name: "verity", RealName: "Verity Example", Profile: slack.Profile{DisplayName: "verity",
			Image24: avatar + "24.png", Image32: avatar + "32.png", Image48: avatar + "48.png"}}})
		s.PutConv(slack.Conversation{ID: ch, Name: "mention-pictures", IsChannel: true, IsMember: true, NumMembers: 3})
		s.SetLatest(ch, []slack.Message{
			{Type: "message", TS: tsHist, User: "UBOB", Text: "<@" + verity + "> the synthetic notes", Blocks: mention(" the synthetic notes")},
			{Type: "message", TS: tsRoot, User: "UBOB", Text: "a synthetic thread", ThreadTS: tsRoot, ReplyCount: 1, LatestReply: tsReply, ReplyUsers: []string{"UALICE"}},
		}, false)
		s.SetThread(ch, tsRoot, []slack.Message{
			{Type: "message", TS: tsRoot, User: "UBOB", Text: "a synthetic thread", ThreadTS: tsRoot, ReplyCount: 1},
			{Type: "message", TS: tsReply, User: "UALICE", Text: "<@" + verity + "> a synthetic reply", ThreadTS: tsRoot, Blocks: mention(" a synthetic reply")},
		})
	})
	// the pills' pictures come from the image cache, as in the app
	green := color.NRGBA{G: 0xff, A: 0xff}
	im := image.NewNRGBA(image.Rect(0, 0, 48, 48))
	for i := 0; i < 48*48; i++ {
		im.SetNRGBA(i%48, i/48, green)
	}
	var pngB bytes.Buffer
	_ = png.Encode(&pngB, im)
	imgs := imgcache.New(func(ctx context.Context, url string) ([]byte, error) {
		if strings.HasPrefix(url, "https://avatars.slack-edge.com/") {
			return pngB.Bytes(), nil
		}
		return nil, errors.New("offline")
	}, "", nil)
	slackc.Init(slackc.Env{Theme: e.h.th, Core: e.app, Images: imgs, Invalidate: func() {}})
	t.Cleanup(func() { slackc.Init(slackc.Env{}) })

	e.install(t, "MentionProfiles", nil) // showAtSymbol: its default, on
	patched(t, "MemberSlug")

	size := image.Pt(720, 560)
	ops := new(op.Ops)
	draw := func(w interface {
		Layout(gtx layout.Context) layout.Dimensions
	}) {
		ops.Reset()
		paint.FillShape(ops, e.h.th.C.Bg, clip.Rect{Max: size}.Op())
		gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(size), Now: time.Now()}
		w.Layout(gtx)
	}
	pixels := func(w interface {
		Layout(gtx layout.Context) layout.Dimensions
	}) int {
		for i := 0; i < 3; i++ {
			draw(w)
		}
		img := pixeltest.Render(t, size.X, size.Y, ops)
		n := 0
		for y := 0; y < size.Y; y++ {
			for x := 0; x < size.X; x++ {
				if c := img.RGBAAt(x, y); c.G > 0xc0 && c.R < 0x60 && c.B < 0x60 {
					n++
				}
			}
		}
		return n
	}
	waitPixels := func(what string, w interface {
		Layout(gtx layout.Context) layout.Dimensions
	}, atLeast int) int {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for {
			n := pixels(w)
			if n >= atLeast {
				t.Logf("%s: %d avatar pixels", what, n)
				return n
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: %d avatar pixels, want at least %d (the picture isn't drawn in the pill)", what, n, atLeast)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	// a history row, with its @ (showAtSymbol is on)
	v := NewChannelView(e.h, ch)
	v.Preview = true
	one := waitPixels("the history row", v, 40)
	if txt := rowText(v.s.rows[tsHist]); !strings.Contains(txt, "@verity") {
		t.Errorf("history row %q: the @ went with showAtSymbol on", txt)
	}
	// a row that arrives over realtime
	raw, _ := json.Marshal(map[string]any{"type": "message", "channel": ch, "user": "UALICE", "ts": tsLive,
		"text": "<@" + verity + "> a synthetic live note", "blocks": mention(" a synthetic live note")})
	e.app.Inject(slack.Event{Type: "message", Channel: json.RawMessage(`"` + ch + `"`), Raw: raw})
	waitPixels("the history and the live rows", v, one+one*3/4)
	// a thread reply
	waitPixels("the thread reply", NewThreadView(e.h, ch, tsRoot), 40)

	// showAtSymbol off: the name without the @
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := e.s.SetOption(ctx, "MentionProfiles", "showAtSymbol", false); err != nil {
		t.Fatal(err)
	}
	e.waitFor(t, "the pill without the @", func() { draw(v) }, func() bool {
		txt := rowText(v.s.rows[tsHist])
		return strings.Contains(txt, "verity") && !strings.Contains(txt, "@verity")
	})
}
