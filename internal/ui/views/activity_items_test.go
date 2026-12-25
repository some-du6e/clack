package views

import (
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// Every Activity item type through the real view, from the synthetic feed
// in internal/core/testdata (made-up ids and text, a fake Web API, no
// network). ACTIVITY_SHOTS_DIR set (the activity-shots workflow) also
// saves screenshots of the feed.

// actViewsDensity is the layout the fake activity.views answers.
var actViewsDensity = "compact"

// actFeedLen is the number of entries in testdata/activity_feed.json.
const actFeedLen = 38

func actFeedApp(t *testing.T) *core.App { return actFeedAppWith(t, nil) }

// actFeedAppWith is actFeedApp with rec seeing every API call (method and
// form) before it's answered.
func actFeedAppWith(t *testing.T, rec func(method string, form url.Values)) *core.App {
	t.Helper()
	feed, err := os.ReadFile("../../core/testdata/activity_feed.json")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		method := strings.TrimPrefix(r.URL.Path, "/api/")
		if rec != nil {
			if r.ParseMultipartForm(1<<20) != nil {
				_ = r.ParseForm()
			}
			rec(method, r.Form)
		}
		switch method {
		case "activity.feed":
			_, _ = w.Write(feed)
		case "messages.list":
			_, _ = w.Write([]byte(`{"ok":true,"messages":{}}`)) // k-channel-gone stays unhydrated
		case "activity.views": // the saved layout (fetchActivityViews: prefs.density)
			_, _ = w.Write([]byte(`{"ok":true,"views":[{"id":"V1","view_type":"all","density":"` + actViewsDensity +
				`"}],"prefs":{"sort":"newest","density":"` + actViewsDensity + `"}}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	t.Cleanup(srv.Close)
	c := slack.New(slack.Creds{Token: "xoxc-test", Cookie: "xoxd-test", UserID: "USELF", Team: "T1", EnterpriseID: "E1",
		TeamURL: srv.URL + "/", EnterpriseURL: srv.URL + "/"})
	c.EdgeURL = srv.URL + "/edge/"
	s := store.New("")
	s.Lock()
	s.TeamID, s.TeamName = "T1", "Synthetic Club"
	s.Unlock()
	s.PutUsers([]slack.User{
		{ID: "USELF", Name: "self", RealName: "Test Self"},
		{ID: "U1", Name: "alice", RealName: "Alice Example"},
		{ID: "U2", Name: "bob", RealName: "Bob Example"},
		{ID: "U3", Name: "carol", RealName: "Carol Example"},
		{ID: "UB", Name: "synthbot", IsBot: true},
	})
	s.PutConv(slack.Conversation{ID: "C1", Name: "general", IsChannel: true, IsMember: true, NumMembers: 3})
	s.PutConv(slack.Conversation{ID: "C2", Name: "random", IsChannel: true, NumMembers: 3})
	s.PutConv(slack.Conversation{ID: "D1", IsIM: true, User: "U1", IsMember: true})
	s.PutConv(slack.Conversation{ID: "G1", IsMPIM: true, Name: "mpdm-self--alice--bob-1", IsMember: true, Members: []string{"USELF", "U1", "U2"}})
	m := func(ts, user, text string) slack.Message {
		return slack.Message{Type: "message", TS: ts, User: user, Text: text}
	}
	root := m("1700000110.000100", "USELF", "a synthetic thread")
	root.ThreadTS, root.ReplyCount, root.ReplyUsers = root.TS, 2, []string{"U2", "U1"}
	reply := m("1700000111.000100", "U2", "a synthetic reply")
	reply.ThreadTS = root.TS
	// several people reacted to this one (ReactionSender's "& others")
	liked := m("1700000132.000100", "USELF", "a synthetic message people liked")
	liked.Reactions = []slack.Reaction{{Name: "tada", Count: 3, Users: []string{"U2", "U1", "USELF"}}}
	// a thread with three other participants (ThreadSender's "& 2 others")
	root2 := m("1700000134.000100", "USELF", "a busy synthetic thread")
	root2.ThreadTS, root2.ReplyCount, root2.ReplyUsers = root2.TS, 3, []string{"U2", "U1", "U3"}
	reply2 := m("1700000135.000100", "U2", "a busy synthetic reply")
	reply2.ThreadTS = root2.TS
	joined := m("1700000120.000100", "U2", "<@U2> has joined the channel")
	joined.Subtype = "channel_join"
	s.SetLatest("C1", []slack.Message{
		m("1700000101.000100", "U2", "just a synthetic post in general"),
		m("1700000102.000100", "U1", "another synthetic post"),
		m("1700000105.000100", "U1", "<@USELF> a synthetic mention"),
		m("1700000106.000100", "U2", "<!channel> synthetic heads-up"),
		m("1700000107.000100", "U2", "<!everyone> synthetic news"),
		m("1700000108.000100", "U1", "<!subteam^S1> synthetic group ping"),
		m("1700000109.000100", "U2", "a synthetic keyword"),
		root, reply,
		m("1700000117.000100", "U1", "<@USELF> please review this synthetic change"),
		joined,
		m("1700000131.000100", "U2", "something new and synthetic"),
		liked, root2, reply2,
		m("1700000142.000100", "USELF", "<!subteam^S1> my own synthetic ping"),
	}, false)
	s.SetThread("C1", root.TS, []slack.Message{root, reply})
	s.SetThread("C1", root2.TS, []slack.Message{root2, reply2})
	s.SetLatest("G1", []slack.Message{m("1700000137.000100", "U1", "a synthetic group hello")}, false)
	s.SetLatest("C2", []slack.Message{
		m("1700000114.000100", "U1", "<@USELF> join us in random"),
		m("1700000116.000100", "U2", "<@USELF> over here in random"),
	}, false)
	bot := m("1700000113.000100", "UB", "a synthetic app message")
	bot.BotID = "B1"
	s.SetLatest("D1", []slack.Message{m("1700000104.000100", "U1", "synthetic hi"), bot}, false)
	app := core.New(c, s)
	if u, ok := s.User("USELF"); ok {
		app.S.Self = *u
	}
	app.ServeOffline()
	return app
}

func actFrame(ops *op.Ops, sz image.Point) layout.Context {
	ops.Reset()
	return layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(sz), Now: time.Now()}
}

// testActivityEveryItemTypeRenders: no item type draws an empty row (a
// bare avatar square and a time). The "all new posts" channel item was
// one (Karim, 2026-11-08: a plain message in a channel set to every
// message).
func testActivityEveryItemTypeRenders(t *testing.T) {
	app := actFeedApp(t)
	h := &slickHost{app: app, th: theme.New(false)}
	v := NewActivity(h)
	var ops op.Ops
	sz := image.Pt(1200, 800)
	deadline := time.Now().Add(10 * time.Second)
	for len(actPage(v).Items) < actFeedLen {
		if time.Now().After(deadline) {
			t.Fatalf("feed never loaded (%d items)", len(actPage(v).Items))
		}
		v.Layout(actFrame(&ops, sz))
		time.Sleep(10 * time.Millisecond)
	}
	page := actPage(v)
	// Slack's strings for each row (activity_slack.go cites the modules;
	// gantry boot-render's ActivityRowContentMultiLine / SingleLine with the
	// layout revisions on): the sender, the Detailed footer's text and its
	// 16px type icon, the Dense row's 20px type icon, the text drawn
	// instead of a message, and the subtext before the message.
	type want struct{ name, foot, icon, dense, body, sub string }
	cases := map[string]want{
		"k-channel":         {"Bob Example", "#general", "", "channel", "", ""},
		"k-channel-many":    {"Alice Example", "#general", "", "channel", "", ""},
		"k-channel-gone":    {"", "#general", "", "channel", "", ""},
		"k-dm":              {"Alice Example", "Direct message", "", "direct-messages", "", ""},
		"k-at-user":         {"Alice Example", "Mention in #general", "mentions", "mentions", "", ""},
		"k-at-channel":      {"Bob Example", "Mention in #general", "mentions", "mentions", "", ""},
		"k-at-everyone":     {"Bob Example", "Mention in #general", "mentions", "mentions", "", ""},
		"k-at-group":        {"Alice Example", "Mention in #general", "mentions", "mentions", "", ""},
		"k-keyword":         {"Bob Example", "Mention in #general", "mentions", "mentions", "", ""},
		"k-thread":          {"Bob Example +1", "Thread in #general", "threads", "threads", "", ""},
		"k-thread-many":     {"Bob Example +2", "Thread in #general", "threads", "threads", "", ""},
		"k-reaction":        {"Bob Example", "#general", "", "reaction", "", ""},
		"k-reaction-many":   {"Alice Example +1", "#general", "", "reaction", "", ""},
		"k-bot":             {"", "App", "", "apps", "", ""},
		"k-mpdm":            {"Alice Example", "Alice Example, Bob Example", "", "direct-messages", "", ""},
		"k-invite":          {"Alice Example", "Invitation", "paper-plane", "paper-plane", "invited you to #random", ""},
		"k-quiet":           {"Alice Example", "Invitation", "paper-plane", "paper-plane", "invited you to #random", ""},
		"k-unjoined":        {"Bob Example", "Mention in #random", "mentions", "mentions", "", ""},
		"k-ext-channel":     {"eve", "Invitation", "paper-plane", "paper-plane", "invited you to #partners", ""},
		"k-ext-dm":          {"Eve Example", "Invitation", "paper-plane", "paper-plane", "invited you to direct message", ""},
		"k-ext-revoked":     {"eve", "Invitation", "paper-plane", "paper-plane", "You received an invitation that has been ignored, expired, or is no longer available for another reason.", ""},
		"k-joiner":          {"Bob Example", "Workspace invitation", "paper-plane", "paper-plane", "Accepted your invitation to join Slack \u2014\u00a0take a second to say hello.", ""},
		"k-joiner-reminder": {"Bob Example", "Workspace invitation", "paper-plane", "paper-plane", "Joined your workspace. A welcome from you will help them get started.", ""},
		"k-prejoin":         {"Bob Example", "Workspace invitation", "", "notifications", "Was invited to join Synthetic Club \u2014 take a second to say hello.", ""},
		"k-reminder":        {"Reminder", "Reminder from #general", "bookmark", "bookmark", "", "Alice Example: "},
		"k-reminder-plain":  {"Reminder", "", "bookmark", "bookmark", "water the synthetic plants", ""},
		"k-reminder-file":   {"Reminder", "Reminder from ", "file", "file", "You set a reminder about this file", ""},
		"k-alert":           {"Slack", "", "", "notifications", "A synthetic channel was archived.", ""},
		"k-future":          {"Bob Example", "#general", "mentions", "mentions", "", ""},
		"k-mine":            {"", "Mention in #general", "mentions", "mentions", "", "You: "},
		// list items before their list loads (Hi+d ListItemName: "Untitled
		// item"; the footer's lists icon and an empty title)
		"k-list-assigned": {"Alice Example", "Mention in ", "mentions", "mentions", "Assigned to you: Untitled item", ""},
		"k-list-edited":   {"Bob Example", "Mention in ", "mentions", "mentions", "Edited Untitled item: ", ""},
		"k-list-mention":  {"Alice Example", "Mention in ", "mentions", "mentions", "@mention \u2022  \u2022 Untitled item", ""},
		"k-list-todo":     {"", "Mention in ", "mentions", "mentions", "List update: Untitled item", ""},
		"k-list-approval": {"", "", "mentions", "mentions", "", ""},
	}
	for i := range page.Items {
		it := &page.Items[i]
		key := actKey(it)
		d := v.describe(it, page.Convs)
		if w, ok := cases[key]; ok {
			if w.name != "" && d.name != w.name {
				t.Errorf("%s: name %q, want %q", key, d.name, w.name)
			}
			if d.foot != w.foot {
				t.Errorf("%s: footer %q, want %q", key, d.foot, w.foot)
			}
			if d.footIcon != w.icon {
				t.Errorf("%s: footer icon %q, want %q", key, d.footIcon, w.icon)
			}
			if d.typeIcon != w.dense {
				t.Errorf("%s: dense type icon %q, want %q", key, d.typeIcon, w.dense)
			}
			if d.body != w.body {
				t.Errorf("%s: body %q, want %q", key, d.body, w.body)
			}
			if d.subtext != w.sub {
				t.Errorf("%s: subtext %q, want %q", key, d.subtext, w.sub)
			}
		}
		if it.Msg == nil && !d.invite && it.Channel != "" && key != "k-channel-gone" && key != "k-future-bare" {
			t.Errorf("%s (%s): no message and no text in its place", key, it.Type)
		}
		if strings.HasPrefix(key, "k-list-") {
			if !d.pill {
				t.Errorf("%s: no context pill", key)
			}
			if key != "k-list-approval" && d.ft.nameIcon != "lists" {
				t.Errorf("%s: footer without the lists icon (%q)", key, d.ft.nameIcon)
			}
			// the to-do and approval entries name no one (hliv EM: the
			// message author): Slack's loading shimmer
			if (key == "k-list-todo" || key == "k-list-approval") && d.name != "" {
				t.Errorf("%s: sender %q, want none", key, d.name)
			}
		}
		if (key == "k-reaction" || key == "k-reaction-many") && !d.subReact {
			t.Errorf("%s: no Reacted subtext", key)
		}
		if (key == "k-ext-channel" || key == "k-reminder-plain") && d.locOn != (key == "k-ext-channel") {
			t.Errorf("%s: dense location shown %v", key, d.locOn)
		}
		if key == "k-dm" && (d.loc != "Direct message" || !d.locOn) {
			t.Errorf("%s: dense location %q", key, d.loc)
		}
		if (key == "k-channel" || key == "k-channel-many") && it.Msg == nil {
			t.Errorf("%s: the channel post wasn't hydrated", key)
		}
		gtx := actFrame(&ops, image.Pt(800, 400))
		gtx.Constraints = layout.Constraints{Min: image.Pt(800, 0), Max: image.Pt(800, 400)}
		if hgt := v.row(gtx, it, 1).Size.Y; hgt <= 0 {
			t.Errorf("%s (%s): row has no height", key, it.Type)
		}
	}
	if got := actUnreadCount(&core.ActivityItem{Type: "dm", Count: 2}); got != 2 {
		t.Errorf("dm unread count %d, want 2", got)
	}
	if got := actUnreadCount(&core.ActivityItem{Type: "at_user", Count: 4}); got != 1 {
		t.Errorf("mention unread count %d, want 1 (only bundles count messages)", got)
	}
	actShots(t, app)
}

// actShots saves the whole feed (Detailed and Dense, light and dark) when
// ACTIVITY_SHOTS_DIR is set.
func actShots(t *testing.T, app *core.App) {
	dir := os.Getenv("ACTIVITY_SHOTS_DIR")
	if dir == "" {
		return
	}
	for _, sh := range []struct {
		name        string
		dark, dense bool
		h           int
	}{
		{"activity-detailed-light", false, false, 4200},
		{"activity-detailed-dark", true, false, 4200},
		{"activity-dense-light", false, true, 1500},
		{"activity-dense-dark", true, true, 1500},
	} {
		sz := image.Pt(1100, sh.h)
		win, err := pixeltest.NewWindow(sz.X, sz.Y)
		if err != nil {
			t.Fatalf("headless window: %v", err)
		}
		v := NewActivity(&slickHost{app: app, th: theme.New(sh.dark)})
		v.dense = sh.dense
		var ops op.Ops
		deadline := time.Now().Add(10 * time.Second)
		for len(actPage(v).Items) < actFeedLen && time.Now().Before(deadline) {
			v.Layout(actFrame(&ops, sz))
			time.Sleep(10 * time.Millisecond)
		}
		for range 3 { // rows and images settle
			v.Layout(actFrame(&ops, sz))
		}
		if err := win.Frame(&ops); err != nil {
			t.Fatalf("frame: %v", err)
		}
		img := image.NewRGBA(image.Rectangle{Max: sz})
		if err := win.Screenshot(img); err != nil {
			t.Fatalf("screenshot: %v", err)
		}
		win.Release()
		f, err := os.Create(filepath.Join(dir, sh.name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		t.Logf("saved %s", f.Name())
	}
}

// A reaction whose emoji has no image in the store (a custom one Clack
// doesn't know): Slack still shows the emoji. QTZf ReactionContent and
// ActivityDecoupledTypeIcon hand vbPY's Emoji ":name:" with
// renderEmojiFallback, which draws an <img> with no src and that alt
// text, clipped to the emoji box ("Reacted :ta").
func testActivityReactionWithoutEmojiImage(t *testing.T) {
	app := actFeedApp(t)
	v := NewActivity(&slickHost{app: app, th: theme.New(false)})
	var ops op.Ops
	sz := image.Pt(1200, 800)
	deadline := time.Now().Add(10 * time.Second)
	for len(actPage(v).Items) < actFeedLen {
		if time.Now().After(deadline) {
			t.Fatalf("feed never loaded (%d items)", len(actPage(v).Items))
		}
		v.Layout(actFrame(&ops, sz))
		time.Sleep(10 * time.Millisecond)
	}
	page := actPage(v)
	known := actItem(t, v, "k-reaction")
	if known.Reaction == nil || known.Reaction.URL == "" {
		t.Fatalf("k-reaction's :tada: has no image: %+v", known.Reaction)
	}
	unknown := *known
	unknown.Reaction = &core.ActivityReaction{User: known.Reaction.User, Name: "tada_custom"}
	dk, du := v.describe(known, page.Convs), v.describe(&unknown, page.Convs)
	if !du.subReact || du.typeIcon != "reaction" || du.footEmoji != "" || du.footAlt != ":tada_custom:" {
		t.Fatalf("subReact %v type %q image %q alt %q, want the :tada_custom: alt text", du.subReact, du.typeIcon, du.footEmoji, du.footAlt)
	}
	icon := func(d *actDesc) image.Point {
		gtx := actFrame(&ops, sz)
		gtx.Constraints.Min = image.Point{}
		return v.actTypeIcon(gtx, d).Size
	}
	// the alt text takes the image's place and size, nothing wider
	if a, b := icon(&du), icon(&dk); a != b {
		t.Errorf("type icon with the alt text %v, with the image %v", a, b)
	}
	gtx := actFrame(&ops, sz)
	gtx.Constraints.Min = image.Point{}
	if d := v.emojiAlt(gtx, ":a_much_longer_custom_emoji_name:", 16); d.Size != image.Pt(16, 16) {
		t.Errorf("alt text box %v, want 16x16 (clipped)", d.Size)
	}
	if got := actEmojiText(":already_wrapped:"); got != ":already_wrapped:" {
		t.Errorf("actEmojiText(:already_wrapped:) = %q", got)
	}
}

// A reaction row whose custom emoji reaches the store after the feed was
// built draws the image, not the alt text: ReactionContent and
// ActivityEntryTypeIcon read the reaction's emoji at render (karim-1113c,
// Karim's Dense row drew a clipped ":na" where the emoji goes). The
// Detailed "Reacted {emoji} to:" is span.reaction_prefix, weight 700.
func testActivityReactionEmojiAtRender(t *testing.T) {
	app := actFeedApp(t)
	v := NewActivity(&slickHost{app: app, th: theme.New(false)})
	var ops op.Ops
	sz := image.Pt(1200, 800)
	deadline := time.Now().Add(10 * time.Second)
	for len(actPage(v).Items) < actFeedLen {
		if time.Now().After(deadline) {
			t.Fatalf("feed never loaded (%d items)", len(actPage(v).Items))
		}
		v.Layout(actFrame(&ops, sz))
		time.Sleep(10 * time.Millisecond)
	}
	page := actPage(v)
	known := actItem(t, v, "k-reaction")
	late := *known
	late.Reaction = &core.ActivityReaction{User: known.Reaction.User, Name: "late_custom"}
	d := v.describe(&late, page.Convs)
	if d.footEmoji != "" || v.reactionURL(&d) != "" {
		t.Fatalf("late_custom resolved before it was added: %q / %q", d.footEmoji, v.reactionURL(&d))
	}
	const emojiURL = "https://emoji.slack-edge.com/T0FAKE/late_custom/0123.png"
	app.S.CustomEmoji.Put("late_custom", emojiURL)
	if got := v.reactionURL(&d); got != emojiURL {
		t.Errorf("after the emoji arrived the row resolves %q, want %q", got, emojiURL)
	}
	// aliases resolve to their target's image, like the store does
	app.S.CustomEmoji.Put("late_alias", "alias:late_custom")
	al := late
	al.Reaction = &core.ActivityReaction{User: known.Reaction.User, Name: ":late_alias:"}
	if da := v.describe(&al, page.Convs); v.reactionURL(&da) != emojiURL {
		t.Errorf("alias resolves %q, want %q", v.reactionURL(&da), emojiURL)
	}

	// the Detailed prefix: bold "Reacted ", the 16px emoji, bold " to:",
	// then the 4px margin
	gtx := actFrame(&ops, sz)
	gtx.Constraints.Min = image.Point{}
	before, after := around(nsActivity, "Reacted {emoji} to:", "emoji")
	want := v.th.Measure(gtx, 15, wBold, before) + gtx.Dp(16) + v.th.Measure(gtx, 15, wBold, after) + gtx.Dp(4)
	if got := v.reactPrefix(gtx, &d, v.p.Text).Size.X; got != want {
		reg := v.th.Measure(gtx, 15, wReg, before) + gtx.Dp(16) + v.th.Measure(gtx, 15, wReg, after) + gtx.Dp(4)
		t.Errorf("Reacted {emoji} to: is %dpx wide, want %d (bold; regular would be %d)", got, want, reg)
	}
}

// The reaction row's text as Slack lays it out (Karim, 2026-11-13: "Not
// really the reaction but the text of the reaction"): ActivityMessage's
// span takes the row's colour (content-pry unread, content-sec read; the
// message list's dark palette Text is #b9babd, content-sec, which drew an
// unread row's message dimmer than its "Reacted to:"), and the Detailed
// prefix reports its baseline so the message shares its line.
func testActivityReactionTextLikeSlack(t *testing.T) {
	for _, dark := range []bool{false, true} {
		for _, dense := range []bool{false, true} {
			v, _, e, _ := vaActivity(t, dark)
			v.dense = dense
			e.frame()
			it := actItem(t, v, "k-reaction")
			var ops op.Ops
			gtx := actFrame(&ops, image.Pt(1100, 800))
			v.row(gtx, it, 3)
			r := v.rowFor(actKey(it))
			want := v.p.Sec
			if r.unread {
				want = v.p.Text
			}
			m := r.msg()
			if m == nil {
				t.Fatalf("dark %v dense %v: the reaction row has no message", dark, dense)
			}
			// a message with no preview blocks is a plain paragraph in
			// that colour (msgBodySub); one with blocks is a rich view
			sub := "" // Dense runs "Reacted to:" inline in the message's doc
			if dense {
				sub = nsActivity.T("Reacted to:") + " "
			}
			if e2 := v.rich[actSubKey(sub, m.Channel, m.TS, r.inertPreview())]; e2 != nil && e2.v.Options().Color != want {
				got := e2.v.Options().Color
				t.Errorf("dark %v dense %v unread %v: preview colour %v, want the row's %v", dark, dense, r.unread, got, want)
			}
			if dense {
				continue
			}
			d := v.reactPrefix(gtx, r.cur, want)
			lab := v.label(gtx, 15, wBold, want, "to:")
			if d.Baseline <= 0 || d.Size.Y-d.Baseline < lab.Size.Y-lab.Baseline {
				t.Errorf("dark %v: prefix %+v reports no baseline at or below its labels' (%+v)", dark, d, lab)
			}
		}
	}
}

func TestActivityItemRendering(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"EveryItemTypeRenders", testActivityEveryItemTypeRenders},
		{"ReactionEmojiAtRender", testActivityReactionEmojiAtRender},
		{"ReactionTextLikeSlack", testActivityReactionTextLikeSlack},
		{"ReactionWithoutEmojiImage", testActivityReactionWithoutEmojiImage},
		{"ReactionRowReactionsLikeSlack", testActivityReactionRowReactionsLikeSlack},
		{"SubtextInlineLikeSlack", testActivitySubtextInlineLikeSlack},
		{"TypingStatusLikeSlack", testActivityTypingStatusLikeSlack},
		{"PreviewAgentMessages", testActivityPreviewAgentMessages},
		{"ItemOpensAtItsMessage", testActivityItemOpensAtItsMessage},
	} {
		t.Run(c.name, c.run)
	}
}

// An Activity row's body is Slack's SimpleMessagePreview (ActivityMessage
// /ad9 → cjey): an agent's footer message (a context line and feedback
// buttons) previews as its text, where Clack drew the context line (Karim,
// 2026-11-12: "done in under a", cut off); its edited answer as the
// answer, without "(edited)".
func testActivityPreviewAgentMessages(t *testing.T) {
	app, fs := vaFake(t)
	h := &vaHost{slickHost: &slickHost{app: app, th: theme.New(false)}}
	b := newBase(h)
	ft := fs.AgentDMFooter2()
	footer := app.MessageFromSlack(fakeslack.AgentDMID, &ft)
	if got := richtext.PlainText(b.actPreviewDoc(&footer)); got != "done in under a second" {
		t.Errorf("the footer previews %q, want its text", got)
	}
	ans := fs.AgentDMAnswer(time.Now())
	answer := app.MessageFromSlack(fakeslack.AgentDMID, &ans)
	if got := richtext.PlainText(b.actPreviewDoc(&answer)); got != "pong" {
		t.Errorf("the answer previews %q, want pong", got)
	}
	if answer.DisplaysEdited() {
		t.Error("the app's edited answer would show (edited)")
	}
}

// Opening an Activity item lands on its message, as GMkG
// handleOnClickActivityItem does (Karim, α.89: "the thing to hop to the
// desired message when clicking a notif doesn't work"): with
// activity_inbox_remove_persistent_detail_panel beside the inbox at the
// message (toMessage: startTs and highlightTs) or in its thread at the
// reply (toThread's replyTs), the conversation itself for a channel item;
// without it the view's own pane jumps there (jumpToMessage in the
// Primary). Synthetic feed (core/testdata/activity_feed.json).

// jumpHost is slickHost with the ui root's secondary column, recording
// what each item opened.
type jumpHost struct {
	*slickHost
	got              string
	secCh, secThread string
}

func (h *jumpHost) OpenChannelSecondary(ch string) {
	h.got, h.secCh, h.secThread = "channel "+ch, ch, ""
}
func (h *jumpHost) SecondaryShows(ch, ts string) bool {
	return ch != "" && ch == h.secCh && ts == h.secThread
}
func (h *jumpHost) OpenDetailSecondary(key string, _ layout.Widget) { h.got = "detail " + key }
func (h *jumpHost) SecondaryShowsDetail(string) bool                { return false }
func (h *jumpHost) OpenMessageSecondary(ch, ts string) {
	h.got, h.secCh, h.secThread = "message "+ch+" "+ts, ch, ""
}
func (h *jumpHost) OpenThreadAt(ch, thread, ts string) {
	h.got, h.secCh, h.secThread = "thread "+ch+" "+thread+" "+ts, ch, thread
}
func (h *jumpHost) OpenThread(ch, thread string) {
	h.got, h.secCh, h.secThread = "thread "+ch+" "+thread, ch, thread
}
func (h *jumpHost) SecondaryAt() (string, string) { return "", "" }
func (h *jumpHost) JumpPane(ch, thread, ts string) {
	h.got = "pane " + ch + " " + thread + " " + ts
}

func testActivityItemOpensAtItsMessage(t *testing.T) {
	app := actFeedApp(t)
	for _, exp := range []string{"activity_inbox", "nested_secondary_view", "activity_inbox_remove_persistent_detail_panel"} {
		app.SetExperimentGroup(exp, "on")
	}
	h := &jumpHost{slickHost: &slickHost{app: app, th: theme.New(false)}}
	v := NewActivity(h)
	var ops op.Ops
	sz := image.Pt(1200, 800)
	deadline := time.Now().Add(10 * time.Second)
	for len(actPage(v).Items) < actFeedLen {
		if time.Now().After(deadline) {
			t.Fatalf("feed never loaded (%d items)", len(actPage(v).Items))
		}
		v.Layout(actFrame(&ops, sz))
		time.Sleep(10 * time.Millisecond)
	}
	open := func(key string) string {
		t.Helper()
		h.got = ""
		v.selOK = false
		v.choose(actItem(t, v, key), key, v.rowFor(key))
		v.Layout(actFrame(&ops, sz))
		return h.got
	}

	// beside the inbox
	for _, c := range []struct{ key, want string }{
		{"k-at-user", "message C1 1700000105.000100"},                      // a mention: R9 at the message
		{"k-keyword", "message C1 1700000109.000100"},                      // a keyword match
		{"k-dm", "message D1 1700000104.000100"},                           // an unread DM: its latest message
		{"k-mine", "message C1 1700000142.000100"},                         // your own, read: still at it (not a DM)
		{"k-thread", "thread C1 1700000110.000100 1700000111.000100"},      // unread thread_v2: no min_unread_ts, its reply
		{"k-thread-many", "thread C1 1700000134.000100 1700000136.000100"}, // read thread_v2 under the inbox: feedTs
		{"k-channel", "channel C1"},                                        // a channel item: toChannel
	} {
		if got := open(c.key); got != c.want {
			t.Errorf("%s beside the inbox opened %q, want %q", c.key, got, c.want)
		}
	}

	// the persistent detail panel: the view's own pane, jumped
	app.SetExperimentGroup("activity_inbox_remove_persistent_detail_panel", "off")
	v.Layout(actFrame(&ops, sz))
	for _, c := range []struct{ key, want string }{
		{"k-at-user", "pane C1  1700000105.000100"},
		{"k-thread", "pane C1 1700000110.000100 1700000111.000100"},
		{"k-channel", ""}, // the conversation as it is
	} {
		if got := open(c.key); got != c.want {
			t.Errorf("%s in the detail panel: %q, want %q", c.key, got, c.want)
		}
		if !v.paneInView() {
			t.Errorf("%s: the item isn't in the view's own pane", c.key)
		}
	}
}

// Karim's Activity breakage, 2026-11-13: the All tab failed with "json:
// cannot unmarshal string into Go struct field .items.item.invite of
// type core.actInvite" with the Unreads filter on and off (Slack's feed
// sends item.invite as an id string), and a ping didn't show up live.
// Synthetic content only.

func actStringInviteView(t *testing.T) (*Activity, *vaEnv) {
	t.Helper()
	app, fs := vaFake(t)
	fs.SetActivityInviteIDs(true)
	h := &vaHost{slickHost: &slickHost{app: app, th: theme.New(true)}}
	v := NewActivity(h)
	e := &vaEnv{size: image.Pt(1200, 1400)}
	e.draw = func(gtx layout.Context) { v.Layout(gtx) }
	return v, e
}

// The All tab loads with string invites, Unreads off and on, and the
// external invites' rows have their invite (connectInvites.list).
func testActivityStringInviteLoads(t *testing.T) {
	v, e := actStringInviteView(t)
	for _, unread := range []bool{false, true} {
		if unread {
			v.unread.Value = true
			v.load(actFresh)
		}
		e.until(t, "the feed", func() bool {
			_, loaded, err := v.data.get()
			return loaded && !v.data.busy() || err != nil
		})
		p, _, err := v.data.get()
		if err != nil {
			t.Fatalf("unread %v: the page failed: %v", unread, err)
		}
		if len(p.Items) < 5 {
			t.Fatalf("unread %v: %d items", unread, len(p.Items))
		}
		found := 0
		for _, it := range p.Items {
			if it.Type == "external_channel_invite" || it.Type == "external_dm_invite" {
				found++
				if it.Invite == nil || it.Invite.Sig == "" {
					t.Errorf("unread %v: %s has no invite", unread, it.Key)
				}
			}
			if unread && !it.Unread {
				t.Errorf("%s read under Unreads", it.Key)
			}
		}
		if found != 2 {
			t.Errorf("unread %v: %d external invites, want 2", unread, found)
		}
		e.frame()
	}
}

// A realtime at_user ping shows in Activity at once, at the top, also
// when the entry carries a field of an odd shape (a string invite).
func testActivityRealtimeMentionAppearsAtOnce(t *testing.T) {
	v, _, e, _ := vaFakeActivity(t, false)
	app := v.h.Core()
	n := len(actPage(v).Items)
	for _, odd := range []bool{false, true} {
		key, ts := "fa-ping", "1762702300.000100"
		item := map[string]any{"type": "at_user", "message": map[string]any{"ts": "1762700100.000100", "channel": fakeslack.ViewsChannel, "author_user_id": "U0FAKE00001"}}
		if odd {
			key, ts = "fa-ping-odd", "1762702400.000100"
			item["invite"] = "I0ODD"
		}
		raw, _ := json.Marshal(map[string]any{"type": "activity", "subtype": "activity_updated", "key": key,
			"entry": map[string]any{"key": key, "feed_ts": ts, "is_unread": true, "item": item}})
		app.Inject(slack.Event{Type: "activity", Subtype: "activity_updated", Raw: raw})
		n++
		want := n
		e.until(t, key+" in the list", func() bool { return len(actPage(v).Items) == want })
		if k := actPage(v).Items[0].Key; k != key {
			t.Errorf("first row %s, want %s", k, key)
		}
	}
}

// ~30 unread mentions over pages of 20, with string invites in the feed:
// the list keeps paging as it scrolls (infinite scroll, Slack's limit
// 20) until every entry is in, with Unreads off and on.
func TestActivityPagedListShowsEveryEntry(t *testing.T) {
	app, fs := vaFake(t)
	fs.SetActivityInviteIDs(true)
	fs.SetActivityBulk(30)
	h := &vaHost{slickHost: &slickHost{app: app, th: theme.New(false)}}
	v := NewActivity(h)
	e := &vaEnv{size: image.Pt(1200, 900)}
	e.draw = func(gtx layout.Context) { v.Layout(gtx) }
	for _, unread := range []bool{false, true} {
		if unread {
			v.unread.Value = true
			v.load(actFresh)
		}
		bulk := func() int {
			n := 0
			for _, it := range actPage(v).Items {
				if len(it.Key) > 8 && it.Key[:8] == "fa-bulk-" {
					n++
				}
			}
			return n
		}
		e.until(t, "every page", func() bool {
			// scroll to the end: the list asks for the next page there
			v.list.Position.First = len(v.vis)
			return bulk() == 30 && actPage(v).Next == ""
		})
		if _, _, err := v.data.get(); err != nil || v.failedCursor != "" {
			t.Errorf("unread %v: paging failed (%v, cursor %q)", unread, err, v.failedCursor)
		}
	}
}

func TestActivityStringInviteAndLiveEntries(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"StringInviteLoads", testActivityStringInviteLoads},
		{"RealtimeMentionAppearsAtOnce", testActivityRealtimeMentionAppearsAtOnce},
	} {
		t.Run(c.name, c.run)
	}
}

// Activity rows named a channel the store couldn't name by its raw id
// ("Mention in #C0…", Karim's "pruvate channels in notifs … like
// CKJOIRJWEIO", 2026-11-14), wrote "#" before private channels, and kept
// that once the name came in. Slack's rows draw the destination as
// InlineChannelEntity (VeYL, PcpC; internal/ui/chanent): lock-filled and
// the bare name for a private channel, the hash and the name for a public
// one, the loading bar while the store fetches an unknown channel (and
// the name once it's in), the Private channel chip for one the viewer
// can't see. A synthetic feed over a fake Web API, made-up ids and names.

const (
	anPrivKnown = "C0ACTPRIV01" // private, in the store: secret-plans
	anPrivLater = "C0ACTPRIV02" // private, not in the store: conversations.info says later-plans
	anStub      = "C0ACTSTUB01" // private, in the store named by its id: conversations.info says stub-plans
	anGone      = "C0ACTGONE01" // conversations.info: channel_not_found
	anPublic    = "C0ACTPUBL01" // public, in the store: launch-notes
)

// actNamesFeed is the feed: a mention in each channel, an invite to the
// private one, a DM.
func actNamesFeed() []byte {
	mention := func(key, ts, ch string) map[string]any {
		return map[string]any{"key": key, "feed_ts": ts, "is_unread": true,
			"item": map[string]any{"type": "at_user", "message": map[string]any{"ts": ts, "channel": ch, "author_user_id": "U1"}}}
	}
	invite := mention("k-priv-invite", "1700000295.000100", anPrivKnown)
	invite["item"].(map[string]any)["type"] = "internal_channel_invite"
	b, _ := json.Marshal(map[string]any{"ok": true, "items": []any{
		mention("k-priv-known", "1700000300.000100", anPrivKnown),
		mention("k-priv-later", "1700000299.000100", anPrivLater),
		mention("k-stub", "1700000298.000100", anStub),
		mention("k-gone", "1700000297.000100", anGone),
		mention("k-public", "1700000296.000100", anPublic),
		invite,
		map[string]any{"key": "k-dm", "feed_ts": "1700000294.000100", "is_unread": true, "item": map[string]any{"type": "dm",
			"bundle_info": map[string]any{"unread_count": 1, "payload": map[string]any{"dm_entry": map[string]any{
				"latest_message": map[string]any{"ts": "1700000294.000100", "channel": "D1"}}}}}},
	}})
	return b
}

// actNamesApp is a core over the fake API; conversations.info for
// anPrivLater waits until release (a lookup still running), and calls
// counts its calls per channel.
func actNamesApp(t *testing.T) (app *core.App, calls func(ch string) int, release func()) {
	t.Helper()
	feed := actNamesFeed()
	hold := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(hold) }) }
	var mu sync.Mutex
	n := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.ParseMultipartForm(1<<20) != nil {
			_ = r.ParseForm()
		}
		write := func(s string) { _, _ = w.Write([]byte(s)) }
		switch strings.TrimPrefix(r.URL.Path, "/api/") {
		case "activity.feed":
			_, _ = w.Write(feed)
		case "messages.list":
			// every message asked for exists (a mention's row with no
			// message renders null, as Slack's ActivityAtMention does)
			var want []struct {
				Channel    string   `json:"channel"`
				Timestamps []string `json:"timestamps"`
			}
			_ = json.Unmarshal([]byte(r.Form.Get("message_ids")), &want)
			msgs := map[string][]map[string]any{}
			for _, w := range want {
				for _, ts := range w.Timestamps {
					msgs[w.Channel] = append(msgs[w.Channel], map[string]any{"type": "message", "ts": ts, "user": "U1", "text": "a synthetic mention <@USELF>"})
				}
			}
			b, _ := json.Marshal(map[string]any{"ok": true, "messages": msgs})
			_, _ = w.Write(b)
		case "activity.views":
			write(`{"ok":true,"views":[{"id":"V1","view_type":"all","density":"compact"}],"prefs":{"sort":"newest","density":"compact"}}`)
		case "conversations.info":
			ch := r.Form.Get("channel")
			mu.Lock()
			n[ch]++
			mu.Unlock()
			switch ch {
			case anPrivLater:
				<-hold
				write(`{"ok":true,"channel":{"id":"` + anPrivLater + `","name":"later-plans","is_group":true,"is_private":true,"is_member":true}}`)
			case anStub:
				write(`{"ok":true,"channel":{"id":"` + anStub + `","name":"stub-plans","is_group":true,"is_private":true,"is_member":true}}`)
			default:
				write(`{"ok":false,"error":"channel_not_found"}`)
			}
		default:
			write(`{"ok":true}`)
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(release) // before Close: a held call has to answer
	c := slack.New(slack.Creds{Token: "xoxc-test", Cookie: "xoxd-test", UserID: "USELF", Team: "T1", EnterpriseID: "E1",
		TeamURL: srv.URL + "/", EnterpriseURL: srv.URL + "/"})
	c.EdgeURL = srv.URL + "/edge/"
	s := store.New("")
	s.Lock()
	s.TeamID, s.TeamName = "T1", "Synthetic Club"
	s.Unlock()
	s.PutUsers([]slack.User{{ID: "USELF", Name: "self", RealName: "Test Self"}, {ID: "U1", Name: "alice", RealName: "Alice Example"}})
	s.PutConv(slack.Conversation{ID: anPrivKnown, Name: "secret-plans", IsGroup: true, IsPrivate: true, IsMember: true})
	s.PutConv(slack.Conversation{ID: anStub, Name: anStub, IsGroup: true, IsPrivate: true, IsMember: true})
	s.PutConv(slack.Conversation{ID: anPublic, Name: "launch-notes", IsChannel: true, IsMember: true})
	s.PutConv(slack.Conversation{ID: "D1", IsIM: true, User: "U1", IsMember: true})
	app = core.New(c, s)
	if u, ok := s.User("USELF"); ok {
		app.S.Self = *u
	}
	app.ServeOffline()
	return app, func(ch string) int {
		mu.Lock()
		defer mu.Unlock()
		return n[ch]
	}, release
}

// drawActRows draws every row of the page in v's density.
func drawActRows(t *testing.T, v *Activity) {
	t.Helper()
	var ops op.Ops
	gtx := actFrame(&ops, image.Pt(1000, 400))
	page := actPage(v)
	for i := range page.Items {
		g := gtx
		g.Constraints = layout.Constraints{Min: image.Pt(1000, 0), Max: image.Pt(1000, 400)}
		if h := v.row(g, &page.Items[i], i).Size.Y; h <= 0 {
			t.Errorf("%s: an empty row", page.Items[i].Key)
		}
	}
}

func testActivityChannelNamesNeverIDs(t *testing.T) {
	app, calls, release := actNamesApp(t)
	v := NewActivity(&slickHost{app: app, th: theme.New(false)})
	e := &vaEnv{size: image.Pt(1200, 900)}
	e.draw = func(gtx layout.Context) { v.Layout(gtx) }
	e.until(t, "the feed", func() bool { return len(actPage(v).Items) == 7 })
	e.frame()
	row := func(key string) actDesc { return v.rowFor(key).d }

	// a private channel the store has: lock-filled, then its bare name
	if d := row("k-priv-known"); d.title != "secret-plans" || d.foot != "Mention in secret-plans" || !d.ft.ent || d.ft.nameIcon != "lock-filled" ||
		d.loc != "secret-plans" || !d.locEnt || d.locIcon != "lock-filled" {
		t.Errorf("private: title %q, footer %q (%q, entity %v), location %q (%q), Slack: Mention in [lock-filled] secret-plans",
			d.title, d.foot, d.ft.nameIcon, d.ft.ent, d.loc, d.locIcon)
	}
	// its invite: "invited you to <#C|label>", getDisplayNameForChannel's bare name
	if d := row("k-priv-invite"); d.body != "invited you to secret-plans" {
		t.Errorf("invite body %q, Slack \"invited you to secret-plans\"", d.body)
	}
	// a public channel: the hash (as text) and the name, no icon
	if d := row("k-public"); d.title != "#launch-notes" || d.foot != "Mention in #launch-notes" || d.ft.nameIcon != "" || d.loc != "#launch-notes" {
		t.Errorf("public: %q / %q (%q) / %q", d.title, d.foot, d.ft.nameIcon, d.loc)
	}
	// a DM is no channel entity
	if d := row("k-dm"); d.entOn || d.foot != "Direct message" {
		t.Errorf("DM: footer %q, entity %v", d.foot, d.entOn)
	}

	// a channel the store doesn't have: the unknown stub (the hash and
	// the loading bar, no text) while conversations.info runs
	if d := row("k-priv-later"); !d.ent.Loading() || d.title != "" || d.foot != "Mention in " || !d.ft.ent || !d.locEnt {
		t.Errorf("while the lookup runs: title %q, footer %q, entity %+v; want the loading bar", d.title, d.foot, d.ent)
	}
	drawActRows(t, v)
	v.dense, v.dirty = true, true
	e.frame()
	drawActRows(t, v)
	v.dense, v.dirty = false, true
	release()
	// the row is described again once the name is in ("names")
	e.until(t, "the looked-up channel's name", func() bool { return row("k-priv-later").title == "later-plans" })
	if d := row("k-priv-later"); d.foot != "Mention in later-plans" || d.ft.nameIcon != "lock-filled" || d.locIcon != "lock-filled" || d.ent.Loading() {
		t.Errorf("after the lookup: footer %q (%q), location icon %q", d.foot, d.ft.nameIcon, d.locIcon)
	}
	// a stub named by its id is looked up the same way
	e.until(t, "the stub's name", func() bool { return row("k-stub").title == "stub-plans" })
	if d := row("k-stub"); d.ft.nameIcon != "lock-filled" {
		t.Errorf("stub: icon %q", d.ft.nameIcon)
	}
	// conversations.info doesn't know it: the Private channel chip
	e.until(t, "the Private channel chip", func() bool { return row("k-gone").ent.Chip })
	if d := row("k-gone"); d.title != "Private channel" || d.foot != "Mention in Private channel" || d.ft.nameIcon != "lock" || d.loc != "Private channel" {
		t.Errorf("gone: title %q, footer %q (%q), location %q", d.title, d.foot, d.ft.nameIcon, d.loc)
	}
	drawActRows(t, v)

	// no row shows an id, nor a "#" before a private channel
	page := actPage(v)
	for i := range page.Items {
		it := &page.Items[i]
		d := row(actKey(it))
		for _, s := range []string{d.title, d.foot, d.loc, d.body, d.prev} {
			if it.Channel != "" && strings.Contains(s, it.Channel) {
				t.Errorf("%s shows its channel's id: %q", it.Key, s)
			}
			if strings.Contains(s, "#secret-plans") || strings.Contains(s, "#later-plans") || strings.Contains(s, "#stub-plans") {
				t.Errorf("%s: %q puts a # before a private channel", it.Key, s)
			}
		}
	}
	// one lookup per channel the store couldn't name, none for the rest
	for ch, want := range map[string]int{anPrivLater: 1, anStub: 1, anGone: 1, anPrivKnown: 0, anPublic: 0} {
		if got := calls(ch); got != want {
			t.Errorf("%d conversations.info calls for %s, want %d", got, ch, want)
		}
	}
}

// convTitle, which other views name conversations with, is
// getDisplayNameForChannel's text: never the id, no "#" before a private
// channel, formatChannelName's "unknown-channel" while a channel loads.
func testConvTitleNeverID(t *testing.T) {
	app, _, release := actNamesApp(t)
	b := NewActivity(&slickHost{app: app, th: theme.New(false)})
	if got := b.convTitle(anPrivKnown, nil); got != "secret-plans" {
		t.Errorf("private: %q, want secret-plans", got)
	}
	if got := b.convTitle(anPublic, nil); got != "#launch-notes" {
		t.Errorf("public: %q, want #launch-notes", got)
	}
	if got := b.convTitle(anPrivLater, nil); got != "unknown-channel" {
		t.Errorf("loading: %q, want unknown-channel", got)
	}
	release()
	deadline := time.Now().Add(10 * time.Second)
	for b.convTitle(anPrivLater, nil) != "later-plans" {
		if time.Now().After(deadline) {
			t.Fatalf("convTitle stayed %q after the lookup", b.convTitle(anPrivLater, nil))
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := b.convTitle("D1", nil); got != "Alice Example" && got != "alice" {
		t.Errorf("DM: %q", got)
	}
}

func TestActivityNames(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"ChannelNamesNeverIDs", testActivityChannelNamesNeverIDs},
		{"ConvTitleNeverID", testConvTitleNeverID},
	} {
		t.Run(c.name, c.run)
	}
}
