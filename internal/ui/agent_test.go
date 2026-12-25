package ui

import (
	"encoding/json"
	"image"
	"math"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/blockkit"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/popups"
)

// Agent session requests in a channel (fakeslack Size.AgentSessionRequests,
// the shapes of the message Karim saw drawn wrong, 2026-11-20): an
// agent_channel_unfurl draws the code channel's card (CodeChannelEntityCard,
// surface MessageUnfurl), never a legacy attachment of its fallback text,
// and a private code channel the viewer isn't in draws the joinable card,
// whose Join joins it from the message's channel and opens it.
// BK_AGENT_SHOTS_DIR keeps the window (bk-agent-shots). Synthetic only.

// agentSessEnv boots fakeslack with the requests (and the code channels),
// session_channels on, and #agent-requests open at its newest message.
func agentSessEnv(t *testing.T) (*fakeslack.Server, *perfEnv) {
	t.Helper()
	sz := fakeslack.Small
	sz.CodeChannels, sz.AgentSessionRequests = true, true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	e.a.data.core.SetExperimentGroup("session_channels", "on")
	ch := fakeslack.AgentSessChannelID
	e.openChannel(ch)
	e.until("#agent-requests' history", 20*time.Second, func() bool { return e.loadedMessages(ch) > 0 })
	e.settle(800 * time.Millisecond)
	e.toLatest()
	return fs, e
}

// agentSessRow is message ts's row in ch as drawn: the row once it is on
// screen, then (2 s at most) its element slot, which the frame after
// measures. A row without one is what the caller judges.
func (e *perfEnv) agentSessRow(ch, ts string) messages.SenderView {
	e.tb.Helper()
	v := e.ownSendList(ch)
	var row messages.SenderView
	find := func() bool {
		for _, sv := range v.Senders() {
			if sv.TS == ts {
				row = sv
				return true
			}
		}
		return false
	}
	e.until("the row of "+ts, 10*time.Second, find)
	for dl := time.Now().Add(2 * time.Second); len(row.Slots) == 0 && time.Now().Before(dl); {
		e.settle(50 * time.Millisecond)
		find()
	}
	return row
}

// agentSlot is message ts's element slot in ch on screen (window
// coordinates).
func (e *perfEnv) agentSlot(ch, ts string) image.Rectangle {
	e.tb.Helper()
	for _, s := range e.ownSendList(ch).ElementSlotRects() {
		if s.TS == ts {
			return s.R
		}
	}
	e.tb.Fatalf("no element slot of %s on screen", ts)
	return image.Rectangle{}
}

// joinPoint is a point inside the joinable card's Join, from its slot
// (the card and its 8px margin-bottom): the 28px button at the footer's
// right, inside the 1px border and the footer's padding 8px 12px, 8px in
// from its right edge.
func joinPoint(slot image.Rectangle, s float32) image.Point {
	dp := func(v float32) int { return int(math.Round(float64(v * s))) }
	b := max(1, int(s)) // border1
	bottom := slot.Max.Y - dp(8)
	return image.Pt(slot.Max.X-b-dp(12)-dp(8), bottom-b-dp(8)-dp(28)/2)
}

func TestAgentSessionRequestCard(t *testing.T) {
	_, e := agentSessEnv(t)
	req := e.agentSessRow(fakeslack.AgentSessChannelID, fakeslack.AgentSessRootTS)
	t.Logf("request: body %v slots %v text %q", req.Body, req.Slots, req.Text)
	if len(req.Slots) != 1 || req.Slots[0].Dy() < 60 {
		t.Errorf("the request's agent_channel_unfurl: slots %v, want the code channel's card", req.Slots)
	}
	if strings.Contains(req.Text, "Code channel") {
		t.Errorf("the request drew its attachment's fallback text: %q", req.Text)
	}
	e.appPlanShot(t, "agent-session-request")
}

// The private request's card is the joinable one (kR8w's eE branch): the
// lock tile, the channel's name, "Code channel", the agent's avatar and
// Join. A refused join toasts and leaves the viewer where they were; Join
// again (sent again, past the failure backoff) loads, joins the channel
// from #agent-requests (client.codeChannels.join) and opens it.
func TestAgentSessionJoinableCard(t *testing.T) {
	fs, e := agentSessEnv(t)
	ch, priv := fakeslack.AgentSessChannelID, fakeslack.AgentSessPrivateID
	if cv, ok := e.a.data.core.Conv(priv); ok && cv.Member {
		t.Fatal("the viewer is in the private code channel before any join")
	}
	req := e.agentSessRow(ch, fakeslack.AgentSessPrivTS)
	t.Logf("private request: body %v slots %v text %q", req.Body, req.Slots, req.Text)
	s := e.pxPerDp()
	// the header (8 + 41 + 8) over the footer (1 + 8 + 28 + 8) in the 1px
	// border, and the 8px margin
	if len(req.Slots) != 1 || req.Slots[0].Dy() < int(100*s) {
		t.Fatalf("the private request's agent_channel_unfurl: slots %v, want the joinable card", req.Slots)
	}
	if strings.Contains(req.Text, "Code channel") {
		t.Errorf("the private request drew its attachment's fallback text: %q", req.Text)
	}
	drawn := e.drawnFrame()
	for _, want := range []string{fakeslack.AgentSessPrivName, "Code channel", "Join"} {
		if !slices.Contains(drawn, want) {
			t.Errorf("the joinable card didn't draw %q (labels %q)", want, drawn)
		}
	}
	e.appPlanShot(t, "agent-session-joinable")
	jp := joinPoint(e.agentSlot(ch, fakeslack.AgentSessPrivTS), s)

	// a refused join: Slack's toast, and the viewer stays
	fs.SetFault("client.codeChannels.join", fakeslack.Fault{Error: "not_allowed", Times: 1})
	e.click(jp)
	const failed = "Couldn’t join the channel. Please try again."
	e.until("the refused join's toast", 10*time.Second, func() bool { return e.a.toast.text == failed })
	if got := e.a.router.Current().Channel(); got != ch {
		t.Errorf("after a refused join the view is %q, want #agent-requests (%s)", got, ch)
	}
	if cv, ok := e.a.data.core.Conv(priv); ok && cv.Member {
		t.Error("a refused join left the viewer in the channel")
	}
	e.settle(300 * time.Millisecond)
	if !slices.Contains(e.drawnFrame(), "Join") {
		t.Error("after the refusal Join isn't back")
	}
	e.appPlanShot(t, "agent-session-join-refused")

	// Join again, the answer held: the button loads, then the channel opens
	fs.SetFault("client.codeChannels.join", fakeslack.Fault{Delay: 2 * time.Second, Times: 1})
	e.click(jp)
	e.settle(200 * time.Millisecond)
	if slices.Contains(e.drawnFrame(), "Join") {
		t.Error("Join drew its label while the join ran, want LoadingButton's spinner alone")
	}
	e.appPlanShot(t, "agent-session-joining")
	e.until("the joined channel open", 15*time.Second, func() bool { return e.a.router.Current().Channel() == priv })
	if cv, ok := e.a.data.core.Conv(priv); !ok || !cv.Member {
		t.Errorf("after the join the store has %+v (ok %v), want the viewer in it", cv, ok)
	}
	var joins []fakeslack.CodeCall
	for _, c := range fs.CodeCalls() {
		if c.Method == "client.codeChannels.join" {
			joins = append(joins, c)
		}
	}
	if len(joins) != 1 || joins[0].Args.Get("channel_id") != priv || joins[0].Args.Get("origin_channel_id") != ch {
		t.Errorf("client.codeChannels.join calls that took effect: %+v, want one {channel_id %s, origin_channel_id %s}", joins, priv, ch)
	}
	if n := fs.CallCount("client.codeChannels.join"); n != 2 {
		t.Errorf("client.codeChannels.join sent %d times, want 2 (the refused one, then Join again)", n)
	}
}

// The thread footer's app nugget (agent_nugget.go) over an offline core:
// nothing without an app status or without app_thread_nugget_fe; the chip
// (app_nugget_refinement: 6px + 4px + a 22px line + 4px + 6px) or the
// shimmering row (8px + 22px + 8px); the label takes the loading
// messages in turn, else Slack's working text.
func TestAppThreadNugget(t *testing.T) {
	e, _ := codeShell(t)
	a, ca := e.a, e.ca
	ca.S.PutUsers([]slack.User{{ID: "UAPP", Name: "kyto", IsBot: true, RealName: "Kyto Agent"}})
	ca.SetExperimentGroup("app_thread_nugget_fe", "on")
	ca.SetExperimentGroup("app_nugget_refinement", "on")
	nug := func() int {
		ops := new(op.Ops)
		gtx := ttContext(ops, image.Pt(600, 200))
		gtx.Constraints = layout.Constraints{Max: image.Pt(600, 200)}
		return a.layoutAppThreadNugget(gtx, "D1", "1.0").Size.Y
	}
	if h := nug(); h != 0 {
		t.Errorf("no status: a %dpx nugget", h)
	}
	ca.Inject(slack.Event{Type: "ai_assistant_status", Raw: json.RawMessage(`{"type":"ai_assistant_status","channel_id":"D1",` +
		`"thread_ts":"1.0","bot_user_id":"UAPP","username":"Kyto","status":"is thinking…","loading_messages":["Reading…","Writing…"]}`)})
	if h := nug(); h != 42 {
		t.Errorf("chip nugget %dpx, want 42", h)
	}
	if bot, ok := ca.SuppressBotTyping("D1", "1.0"); !ok || bot != "UAPP" {
		t.Errorf("the composer keeps the app in its typing line (%q %v)", bot, ok)
	}
	ca.SetExperimentGroup("app_nugget_refinement", "off")
	if h := nug(); h != 38 {
		t.Errorf("row nugget %dpx, want 38", h)
	}
	for _, g := range []string{"off", ""} {
		ca.SetExperimentGroup("app_thread_nugget_fe", g)
		if h := nug(); h != 0 {
			t.Errorf("app_thread_nugget_fe %q: a %dpx nugget", g, h)
		}
	}

	n := core.AppNugget{Name: "Kyto", LoadingMessages: []string{"Reading…", "Writing…"}, Chip: true}
	t0 := time.Now()
	for _, c := range []struct {
		after time.Duration
		want  string
	}{{0, "Reading…"}, {2500 * time.Millisecond, "Writing…"}, {5 * time.Second, "Reading…"}} {
		if l := appNuggetLabel(n, t0, t0.Add(c.after)); l != c.want {
			t.Errorf("after %v: %q, want %q", c.after, l, c.want)
		}
	}
	n.LoadingMessages = nil
	if l := appNuggetLabel(n, t0, t0); l != "Kyto is working" {
		t.Errorf("chip label %q", l)
	}
	n.Chip = false
	if l := appNuggetLabel(n, t0, t0); l != "Kyto is working…" {
		t.Errorf("row label %q", l)
	}
}

// Review fixes on the Tasks tab, through the real tab against
// internal/fakeslack (Atlas). Synthetic only.

func TestAgentTasksTabCases(t *testing.T) {
	t.Run("DeleteStalePage", testAgentTasksTabDeleteStalePage)
	t.Run("PauseHold", testAgentTasksTabPauseHold)
	t.Run("RowButtons", testAgentTasksTabRowButtons)
	t.Run("CardFailureQuiet", testAgentTasksTabCardFailureQuiet)
	t.Run("AfterAppEvent", testAgentTasksTabAfterAppEvent)
}

// testAgentTasksTabDeleteStalePage: a list read that went out before a
// delete committed answers after it with the task still in it; the task
// stays gone (Slack removes the item on the delete's success, and a list
// answer older than that doesn't bring it back).
func testAgentTasksTabDeleteStalePage(t *testing.T) {
	e, fs := agentTasksEnv(t, nil)
	dm := e.agentDM(t, "messages,about,tasks")
	v := e.openTasks(t, dm, "list")
	st := fs.AgentTasks()
	var standup core.AgentTask
	for _, tk := range v.Tasks() {
		if tk.WorkflowID == fakeslack.TaskStandup {
			standup = tk
		}
	}
	if standup.WorkflowID == "" {
		t.Fatal("no Standup notes task")
	}
	// hold the next list read; when it goes on, answer as of before the
	// delete (the task still listed)
	gate := make(chan struct{})
	var held, answered atomic.Bool
	fs.SetHook(func(m string, _ url.Values) (any, bool) {
		if m == "functions.workflows.list" && held.CompareAndSwap(false, true) {
			<-gate
			st.Set(func(s *fakeslack.AgentTasksState) {
				for _, tk := range s.Tasks {
					if tk.ID == fakeslack.TaskStandup {
						tk.Deleted = false // read before the delete committed
					}
				}
			})
			answered.Store(true)
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetHook(nil) })
	v.Refresh()
	e.until("the list read held", 10*time.Second, func() bool { return held.Load() })
	v.ConfirmDelete(standup)
	e.frame()
	m, ok := topModal(e.a)
	if !ok || !m.Press("Confirm") {
		t.Fatal("no delete confirm")
	}
	e.until("the delete done", 10*time.Second, func() bool { return v.Removed(fakeslack.TaskStandup) })
	close(gate)
	e.until("the held list answered", 10*time.Second, func() bool { return answered.Load() })
	e.settle(800 * time.Millisecond)
	if slices.Contains(v.TaskIDs(), fakeslack.TaskStandup) {
		t.Errorf("the deleted task came back with a list answer older than its delete")
	}
}

// testAgentTasksTabPauseHold: a Pause that succeeded holds over a list
// that hasn't caught up yet (vRD3 holdPublishedState: until a copy agrees
// or 30 s pass), instead of flipping the row back to active.
func testAgentTasksTabPauseHold(t *testing.T) {
	e, fs := agentTasksEnv(t, nil)
	dm := e.agentDM(t, "messages,about,tasks")
	v := e.openTasks(t, dm, "list")
	st := fs.AgentTasks()
	published := func() (bool, bool) {
		for _, tk := range v.Tasks() {
			if tk.WorkflowID == fakeslack.TaskBriefing {
				return tk.Published, true
			}
		}
		return false, false
	}
	var brief core.AgentTask
	for _, tk := range v.Tasks() {
		if tk.WorkflowID == fakeslack.TaskBriefing {
			brief = tk
		}
	}
	v.SetPublished(brief, false)
	e.until("the pause sent", 10*time.Second, func() bool {
		for _, c := range st.AgentTaskCalls() {
			if c.Method == "functions.workflows.unpublish" {
				return true
			}
		}
		return false
	})
	e.settle(500 * time.Millisecond) // its success applied
	// the next list answers as if the pause hadn't landed yet
	var stale atomic.Bool
	fs.SetHook(func(m string, _ url.Values) (any, bool) {
		if m == "functions.workflows.list" && stale.CompareAndSwap(false, true) {
			st.Set(func(s *fakeslack.AgentTasksState) {
				for _, tk := range s.Tasks {
					if tk.ID == fakeslack.TaskBriefing {
						tk.Published = true
					}
				}
			})
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetHook(nil) })
	v.Refresh()
	e.until("the list read again", 10*time.Second, func() bool { return stale.Load() })
	e.settle(800 * time.Millisecond)
	if p, ok := published(); !ok || p {
		t.Errorf("a list that hasn't caught up undid the pause: published %v (listed %v)", p, ok)
	}
}

// testAgentTasksTabRowButtons: the row's hover actions and its More menu,
// clicked through Gio's router as a person would. Pause task sends the
// unpublish; More actions, Delete task asks first: nothing is deleted
// before Confirm, Cancel deletes nothing, and Confirm sends both deletes.
func testAgentTasksTabRowButtons(t *testing.T) {
	e, fs := agentTasksEnv(t, nil)
	dm := e.agentDM(t, "messages,about,tasks")
	v := e.openTasks(t, dm, "list")
	calls := func(m string) int {
		n := 0
		for _, c := range fs.AgentTasks().AgentTaskCalls() {
			if c.Method == m {
				n++
			}
		}
		return n
	}
	// a row's button: hover down the tab's right side to the row, then
	// along it to the button
	find := func(id, action string) image.Point {
		t.Helper()
		for y := 40; y < e.size.Y; y += 6 {
			e.movePtr(image.Pt(e.size.X-60, y))
			if !v.RowHoveredForTest(id) {
				continue
			}
			for _, dy := range []int{0, 6, 12, 18, 24, -6, -12} {
				for x := e.size.X - 16; x > e.size.X/2; x -= 3 {
					e.movePtr(image.Pt(x, y+dy))
					if v.ActionHoveredForTest(id, action) {
						return image.Pt(x, y+dy)
					}
				}
			}
		}
		t.Fatalf("no %s button on task %s", action, id)
		return image.Point{}
	}
	e.click(find(fakeslack.TaskBriefing, "pause"))
	e.until("Pause task sent", 10*time.Second, func() bool { return calls("functions.workflows.unpublish") == 1 })

	deleteMenu := func() *popups.Modal {
		t.Helper()
		e.click(find(fakeslack.TaskStandup, "more"))
		e.frame()
		e.frame()
		var menu *popups.Menu
		if n := len(e.a.overlays); n > 0 {
			menu, _ = e.a.overlays[n-1].(*popups.Menu)
		}
		if menu == nil {
			t.Fatal("More actions opened no menu")
		}
		i := slices.Index(menu.Labels(), "Delete task")
		rows := menu.RowRects()
		if i < 0 || i >= len(rows) {
			t.Fatalf("no Delete task in More actions: %q", menu.Labels())
		}
		r := rows[i]
		e.click(image.Pt((r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2))
		e.frame()
		e.frame()
		m, ok := topModal(e.a)
		if !ok || m.Title() != "Permanently delete this task?" {
			t.Fatalf("Delete task opened no confirm (%v)", ok)
		}
		return m
	}
	m := deleteMenu()
	if calls("workflows.triggers.delete")+calls("functions.workflows.delete") != 0 {
		t.Fatal("a delete went out before Confirm")
	}
	if !m.Press("Cancel") {
		t.Fatal("no Cancel button")
	}
	e.settle(800 * time.Millisecond)
	if calls("workflows.triggers.delete")+calls("functions.workflows.delete") != 0 {
		t.Error("a delete went out after Cancel")
	}
	if !slices.Contains(v.TaskIDs(), fakeslack.TaskStandup) {
		t.Error("Cancel took the task out of the list")
	}
	m = deleteMenu()
	if !m.Press("Confirm") {
		t.Fatal("no Confirm button")
	}
	e.until("both deletes", 10*time.Second, func() bool {
		return calls("workflows.triggers.delete") == 1 && calls("functions.workflows.delete") == 1
	})
}

// testAgentTasksTabCardFailureQuiet: with the agent DM open and its app
// card's fetch failing, the tab bar asks for the card once and then
// waits (Slack keeps the app non-existent until a reconnect or an app
// event), instead of fetching and redrawing on every frame. The client's
// failure backoff is 1 ms here, so a fetch on every frame would reach the
// fake.
func testAgentTasksTabCardFailureQuiet(t *testing.T) {
	prevBase := slack.BackoffBase
	slack.BackoffBase = time.Millisecond
	t.Cleanup(func() { slack.BackoffBase = prevBase })
	e, fs := agentTasksEnv(t, nil)
	var fetches atomic.Int32
	fs.SetHook(func(m string, _ url.Values) (any, bool) {
		if m == "apps.profile.get" {
			fetches.Add(1)
			return map[string]any{"ok": false, "error": "internal_error"}, true
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetHook(nil) })
	e.a.Navigate("c/" + fakeslack.AgentTasksDMID)
	e.until("the agent DM's tabs", 20*time.Second, func() bool { return blockkit.AppDMFor(e.a, fakeslack.AgentTasksDMID) != nil })
	e.settle(1500 * time.Millisecond)
	var asked atomic.Int32
	prev := invalidateHook
	invalidateHook = func(*App) { asked.Add(1) }
	t.Cleanup(func() { invalidateHook = prev })
	before := fetches.Load()
	e.settle(2 * time.Second)
	if n := asked.Load(); n > 3 {
		t.Errorf("the open DM asked for %d frames in 2 s while its app card failed (and %d fetches): want it quiet", n, fetches.Load()-before)
	}
	if n := fetches.Load() - before; n > 1 {
		t.Errorf("the app card was fetched %d more times in 2 s: want the failure remembered", n)
	}
}

// testAgentTasksTabAfterAppEvent: a card fetch that failed as the DM
// opened leaves the app non-existent and the Tasks tab hidden until
// something marks the app stale; apps_installed for Atlas does
// (sharedUpsertAppFromImsg), and Tasks comes back at once, without a
// reconnect or a timer.
func testAgentTasksTabAfterAppEvent(t *testing.T) {
	e, fs := agentTasksEnv(t, nil)
	var fetches atomic.Int32
	refuse := atomic.Bool{}
	refuse.Store(true)
	fs.SetHook(func(m string, _ url.Values) (any, bool) {
		if m == "apps.profile.get" {
			fetches.Add(1)
			if refuse.Load() {
				return map[string]any{"ok": false, "error": "internal_error"}, true
			}
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetHook(nil) })
	e.agentDM(t, "messages,about")
	e.until("the card's refused fetch", 10*time.Second, func() bool { return fetches.Load() >= 1 })
	e.settle(500 * time.Millisecond)
	dm := blockkit.AppDMFor(e.a, fakeslack.AgentTasksDMID)
	if dm == nil {
		t.Fatal("no agent DM")
	}
	if slices.Contains(dm.Tabs(), "tasks") {
		t.Fatalf("with the card refused the tabs are %v, want no Tasks", dm.Tabs())
	}
	before := fetches.Load()
	refuse.Store(false)
	b, _ := json.Marshal(map[string]any{"type": "apps_installed", "app": map[string]any{"id": fakeslack.AgentTasksAppID}})
	e.a.data.core.Inject(slack.Event{Type: "apps_installed", Raw: b})
	e.until("Tasks after apps_installed", 5*time.Second, func() bool {
		dm := blockkit.AppDMFor(e.a, fakeslack.AgentTasksDMID)
		return dm != nil && slices.Contains(dm.Tabs(), "tasks")
	})
	if n := fetches.Load() - before; n != 1 {
		t.Errorf("apps_installed brought %d card fetches, want 1", n)
	}
}

// App details for another bot (review of thread-header-hover-3): with
// App details open for a user-less bot, a click on another user-less bot
// opens that one's; with a bot user's open, its member's message posted
// with another bot opens that bot's. OpenAppDetails returned early when
// the open pane's user matched (both "" for user-less bots).

func TestAppDetailsOtherBotOpensItsOwn(t *testing.T) {
	a := New(Options{ConfigDir: t.TempDir(), NoRealtime: true}, nil)
	for _, c := range []struct {
		name   string
		user   string
		b1, b2 string
	}{
		{"user-less bots", "", "B0FIRST001", "B0SECOND01"},
		{"a bot user's own and its message's bot", "U0BOTUSER1", "B0PROFILE1", "B0MESSAGE1"},
	} {
		a.OpenAppDetails(c.user, c.b1)
		first := a.secondary.view
		a.OpenAppDetails(c.user, c.b1)
		if a.secondary.view != first {
			t.Errorf("%s: the same app's App details again made a new view", c.name)
		}
		a.OpenAppDetails(c.user, c.b2)
		if a.secondary.view == first {
			t.Errorf("%s: App details for %s kept %s's view", c.name, c.b2, c.b1)
		}
		a.CloseSecondary()
	}
}
