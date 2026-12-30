package messages

import (
	"context"
	"encoding/json"
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/blockkit"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// Channel mentions against internal/fakeslack (Karim: "I couldn't click
// these thingies to go to the channel"): #channel-links mentions a
// channel the viewer is in, a private one they're in, a public one they
// aren't in, an archived one, a private one they can't see, one on
// another workspace of the org, and one inside inline code. Slack's
// BaseMrkdwnChannel makes every channel the viewer can see a link that
// navigates to it (the not-member preview and the archived bar are the
// channel view's business: ui/channel_preview_test.go); the hidden one is
// BaseMissingChannel's "Private channel" chip, not a link.

func linksEnv(t *testing.T) (*ctxEnv, *fakeslack.Server) {
	t.Helper()
	sz := fakeslack.Small
	sz.ChannelLinks = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	c := slack.New(fs.Creds())
	c.EdgeURL = fs.URL + "edge/"
	app := core.New(c, store.New(""))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- app.Boot(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("boot: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("boot timed out")
	}
	e := &ctxEnv{t: t, h: &ctxHost{coreHost: coreHost{app: app, th: theme.New(false)}}, now: time.Now()}
	e.v = NewChannelView(e.h, fakeslack.ChannelLinksID)
	e.v.Preview = true
	until(t, 10*time.Second, "the links message laid out", e.frame, func() bool { return e.row(fakeslack.ChannelLinksTS) != nil })
	prev := openURL
	t.Cleanup(func() { openURL = prev })
	return e, fs
}

// linkHit is the first point of ts's body over a channel link to id.
func (e *ctxEnv) linkHit(ts, id string) (f32.Point, bool) {
	s := e.v.s
	r := e.row(ts)
	top := s.pos[s.sel.keyIdx[ts]]
	for y := 1; y < r.bodyRect.Dy(); y += 2 {
		for x := 1; x < r.bodyRect.Dx(); x += 2 {
			p := f32.Pt(float32(x)+.5, float32(y)+.5)
			if h := r.rv.HitAt(p); h.Kind == richview.HitChannel && h.ID == id {
				return p.Add(f32.Pt(float32(r.bodyRect.Min.X)+2, float32(top+r.bodyRect.Min.Y))), true
			}
		}
	}
	return f32.Point{}, false
}

func TestChannelLinks(t *testing.T) {
	e, fs := linksEnv(t)
	cases := fs.ChannelLinkCases()
	app := e.h.app
	name := func(id string) string {
		if c, ok := app.S.Conv(id); ok {
			return c.Name
		}
		return app.S.ChannelName(id)
	}
	var want []string
	for _, c := range cases {
		switch c.Name {
		case "private member":
			want = append(want, name(c.ID))
		case "hidden private":
			want = append(want, richtext.PrivateChannelLabel)
		case "public non-member":
			want = append(want, "#lounge-preview")
		case "archived":
			want = append(want, "#old-hackathon")
		case "other workspace":
			want = append(want, "#partner-workspace-lobby")
		default:
			want = append(want, "#"+name(c.ID))
		}
	}
	wantPlain := strings.Join(want, " · ")
	var got string
	defer func() { t.Logf("plain %q\nwant  %q", got, wantPlain) }()
	until(t, 15*time.Second, "the mentioned channels names", e.frame, func() bool {
		r := e.row(fakeslack.ChannelLinksTS)
		got = r.rv.TextRange(0, r.rv.PlainLen())
		return got == wantPlain
	})
	for k := 0; k < 3; k++ {
		e.frame()
	}
	for _, c := range cases {
		p, ok := e.linkHit(fakeslack.ChannelLinksTS, c.ID)
		if c.Name == "hidden private" {
			if ok {
				t.Errorf("%s: the Private channel chip is a link", c.Name)
			}
			continue
		}
		if !ok {
			t.Errorf("%s (%s): not a link in %q", c.Name, c.ID, got)
			continue
		}
		n := len(e.h.navs)
		e.press(p, pointer.ButtonPrimary, 0)
		if navs := e.h.navs[n:]; len(navs) != 1 || navs[0] != "c/"+c.ID {
			t.Errorf("%s: clicking %s navigated %q", c.Name, c.ID, navs)
		}
	}
	// the hidden chip: a click on it opens nothing
	i := int32(strings.Index(got, richtext.PrivateChannelLabel))
	n := len(e.h.navs)
	e.press(e.at(fakeslack.ChannelLinksTS, i+2), pointer.ButtonPrimary, 0)
	if navs := e.h.navs[n:]; len(navs) != 0 {
		t.Errorf("clicking the Private channel chip navigated %q", navs)
	}
}

// TestLinkClickHandsOffAtOnce times a link's click in a message, the first
// part of the 3 s Karim waited on Windows (alpha.157, a news bot's
// https link) before the browser came up: from the frame that delivers
// the release to the hand-off (openURL, which then runs the shell on
// its own goroutine: openurl.Open). Nothing on the way waits: the
// richview click, MaybeWarnLink's check (a link whose text isn't a URL),
// the workflow, canvas, tab and list openers and FollowLink are all
// synchronous, so the link goes out in the release's own frame. No
// plugin listens for clicks here; with one (Slick's Quick Join), the
// click goes through the plugin's JS first (slackc.ClickLink, timed in
// internal/ui's TestPluginGapQuickJoinDoubleClick).
func TestLinkClickHandsOffAtOnce(t *testing.T) {
	e := newCtxEnv(t)
	var at []time.Time
	openURL = func(u string) { at = append(at, time.Now()) }
	p := e.find(tsCtxLink, "a link", onLink)
	var worst time.Duration
	for i := 0; i < 5; i++ {
		e.clock += time.Second
		e.r.Queue(
			pointer.Event{Kind: pointer.Move, Position: p, Source: pointer.Mouse, Time: e.clock},
			pointer.Event{Kind: pointer.Press, Position: p, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Time: e.clock + 10*time.Millisecond},
		)
		e.frame()
		e.r.Queue(pointer.Event{Kind: pointer.Release, Position: p, Source: pointer.Mouse, Time: e.clock + 60*time.Millisecond})
		t0 := time.Now()
		e.frame() // the release's frame
		if len(at) != i+1 {
			e.frame()
			t.Fatalf("click %d: the link wasn't handed off in its release's frame (%d hand-offs after one more)", i+1, len(at))
		}
		d := at[i].Sub(t0)
		worst = max(worst, d)
		t.Logf("click %d: release frame start → hand-off %v", i+1, d)
		for k := 0; k < 3; k++ {
			e.frame()
		}
	}
	if len(at) != 5 {
		t.Fatalf("%d hand-offs for 5 clicks", len(at))
	}
	// one frame's work, nowhere near the seconds Karim saw
	if worst > 100*time.Millisecond {
		t.Errorf("the slowest click took %v from its release's frame to the hand-off, want under 100ms", worst)
	}
}

// woHost records what the card's clicks ask the ui root for.
type woHost struct {
	nilHost
	opened []WorkObjectOpen
}

func (h *woHost) OpenWorkObject(o WorkObjectOpen) { h.opened = append(h.opened, o) }
func (h *woHost) ShareWorkObject(WorkObjectOpen) bool {
	return false
}

func woAttachment(t *testing.T, appUnfurl string) *richtext.Attachment {
	t.Helper()
	ent := map[string]any{"work_object_type": "external", "entity_id": "W:A0TEST:T1", "app_id": "A0TEST",
		"external_url": "https://tracker.example.com/T1", "layouts": map[string]any{"compact": map[string]any{"title": map[string]any{"text": "T1"}}}}
	raw, _ := json.Marshal(ent)
	m := slack.Message{Type: "message", TS: "1.000", Attachments: []slack.Attachment{{ID: 1, FromURL: "https://tracker.example.com/T1",
		AppUnfurlURL: appUnfurl, WorkObjectEntity: raw}}}
	for _, b := range richtext.FromMessage(nilRes{}, &m).Blocks {
		if b.Att != nil && b.Att.WorkObject != nil {
			return b.Att
		}
	}
	t.Fatal("no work object attachment")
	return nil
}

// nilRes resolves nothing.
type nilRes struct{}

func (nilRes) UserName(string) string                   { return "" }
func (nilRes) ChannelName(string) string                { return "" }
func (nilRes) UsergroupName(string) string              { return "" }
func (nilRes) Emoji(string) (url, text string, ok bool) { return "", "", false }
func (nilRes) SelfID() string                           { return "U0SELF" }

// ExternalWorkObjectEntity's clicks: the card and Preview open the
// flexpane on Details, Comments and View conversations on their tabs;
// Open opens app_unfurl_url when the attachment has one (pFiZ B), else
// external_url.
func TestWorkObjectClickRouting(t *testing.T) {
	var urls []string
	prev := openURL
	openURL = func(u string) { urls = append(urls, u) }
	t.Cleanup(func() { openURL = prev })
	h := &woHost{}
	r := &richHandler{h: h, m: &core.Message{Channel: "C1", TS: "1.000"}}
	att := woAttachment(t, "https://tracker.example.com/T1?via=slack")
	for _, c := range []struct {
		a   richview.WorkObjectAction
		tab string
	}{{richview.WOClick, "details"}, {richview.WOPreview, "details"}, {richview.WOComments, "comments"}, {richview.WOConversations, "threads"}} {
		r.WorkObject(richview.WorkObjectEvent{Att: att, Action: c.a})
		if n := len(h.opened); n == 0 || h.opened[n-1].Tab != c.tab || h.opened[n-1].Channel != "C1" || h.opened[n-1].TS != "1.000" ||
			h.opened[n-1].Entity.EntityID != "W:A0TEST:T1" {
			t.Fatalf("action %d: opened %+v, want the %s tab", c.a, h.opened, c.tab)
		}
	}
	r.WorkObject(richview.WorkObjectEvent{Att: att, Action: richview.WOOpen})
	r.WorkObject(richview.WorkObjectEvent{Att: woAttachment(t, ""), Action: richview.WOOpen})
	if len(urls) != 2 || urls[0] != "https://tracker.example.com/T1?via=slack" || urls[1] != "https://tracker.example.com/T1" {
		t.Errorf("Open opened %q", urls)
	}
	// Share without a share dialog does nothing
	r.WorkObject(richview.WorkObjectEvent{Att: att, Action: richview.WOShare})
	if len(h.opened) != 4 || len(urls) != 2 {
		t.Errorf("Share did something: %+v %q", h.opened, urls)
	}
}

// A share_shortcut card's actions through a message row's richHandler (the
// richview.WorkflowCardHandler the row gives its View), as ShareShortcut
// (boot-shared KrN7) wires WorkflowEntity:
//
//   - "open" (the card) calls popups.OpenWorkflowDetails for the trigger
//     in the message's channel;
//   - "more" (the ⋮) calls popups.WorkflowCardMenu with the button's
//     rectangle in window coordinates and the message's channel and ts;
//   - "start" (Start Workflow) trips the link from the message
//     (workflowsTriggersTrip: location message, its channel and ts), and
//     while that trip is in flight a second click sends nothing
//     (BaseWorkflowStartButton is disabled while isTriggerRunning).

func TestWorkflowCardHandler(t *testing.T) {
	sz := fakeslack.Small
	sz.Workflows = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	app := core.New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(app.Shutdown)
	h := coreHost{app: app, th: theme.New(false)}
	ch, ts := fakeslack.WorkflowsChannelID, fakeslack.WorkflowsTS(0)

	var opened, menus []string
	var anchors []image.Rectangle
	oldOpen, oldMenu := popups.OpenWorkflowDetails, popups.WorkflowCardMenu
	t.Cleanup(func() { popups.OpenWorkflowDetails, popups.WorkflowCardMenu = oldOpen, oldMenu })
	popups.OpenWorkflowDetails = func(trigger, ch string) { opened = append(opened, trigger+" "+ch) }
	popups.WorkflowCardMenu = func(_ popups.Host, anchor image.Rectangle, c *richtext.ShortcutCard, ch, ts string) {
		menus = append(menus, c.TriggerID+" "+ch+" "+ts)
		anchors = append(anchors, anchor)
	}
	r := &richHandler{h: h, m: &core.Message{Channel: ch, TS: ts},
		anchor: func(p image.Point) image.Point { return p.Add(image.Pt(1000, 2000)) }}
	card := &richtext.ShortcutCard{TriggerID: fakeslack.TriggerDeploy, TriggerType: "shortcut",
		URL: fakeslack.WorkflowLink(fakeslack.TriggerDeploy), State: "enabled"}

	r.WorkflowCard("open", card, image.Rectangle{})
	if len(opened) != 1 || opened[0] != fakeslack.TriggerDeploy+" "+ch {
		t.Errorf("open: details for %q, want %s in %s", opened, fakeslack.TriggerDeploy, ch)
	}
	r.WorkflowCard("more", card, image.Rect(10, 20, 42, 52))
	if len(menus) != 1 || menus[0] != fakeslack.TriggerDeploy+" "+ch+" "+ts || anchors[0] != image.Rect(1010, 2020, 1042, 2052) {
		t.Errorf("more: %q at %v, want the trigger in %s/%s at the ⋮ in window coordinates (1010,2020)-(1042,2052)", menus, anchors, ch, ts)
	}

	r.WorkflowCard("start", card, image.Rectangle{})
	if !blockkit.TripRunning(card.TriggerID) {
		t.Fatal("Start Workflow's trip isn't in flight")
	}
	r.WorkflowCard("start", card, image.Rectangle{}) // while it runs: nothing
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !ok(); {
			if time.Now().After(end) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	until("the trip", func() bool { return len(fs.TripCalls()) >= 1 })
	until("its answer", func() bool { blockkit.Pump(); return !blockkit.TripRunning(card.TriggerID) })
	if n := len(fs.TripCalls()); n != 1 {
		t.Fatalf("%d trips for two clicks while the first was in flight, want 1", n)
	}
	c := fs.TripCalls()[0]
	if c.URL != card.URL || c.Context["location"] != "message" || c.Context["channel_id"] != ch || c.Context["message_ts"] != ts {
		t.Errorf("trip %+v, want the link from message %s/%s", c, ch, ts)
	}
	// answered: Start works again
	r.WorkflowCard("start", card, image.Rectangle{})
	until("the second trip", func() bool { return len(fs.TripCalls()) == 2 })
	until("its answer", func() bool { blockkit.Pump(); return !blockkit.TripRunning(card.TriggerID) })
}
