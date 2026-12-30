package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// fetchAgentSessions (p9pF): ai.alpha.agents.sessions.list with reason
// recent_sessions_sidebar; archived sessions are left out; a thread
// session is its root (title, agent, identity override), a channel
// session its channel; getAgentSessionTitle's order.
func TestAgentSessions(t *testing.T) {
	a, f := testApp(t)
	f.reply["ai.alpha.agents.sessions.list"] = `{"ok":true,"sessions":[
	 {"session_type":"thread","is_pinned":true,"thread":{"type":"message","ts":"1700000000.000100","channel":"DAG1","user":"U1","text":"hi","latest_reply":"1700000500.000100","last_read":"1700000400.000100",
	   "agent_session":{"title":"Plan it","agent_bot_user_ids":["UBOT1"],"status":"active","agent_statuses":[{"agent_bot_user_id":"UBOT1","icon_emoji":":robot_face:"}]}}},
	 {"session_type":"channel","channel_id":"CAG1","last_activity_ts":"1700000600.000100","channel":{"id":"CAG1","name":"agent-work","is_channel":true,"properties":{"agent_session":{"encoded_agent_bot_user_ids":["UBOT2"]}}}},
	 {"session_type":"thread","thread":{"type":"message","ts":"1700000001.000100","channel":"DAG1","text":"x","assistant_app_thread":{"title":"From the assistant"},"agent_session":{"agent_bot_user_ids":["UBOT1"]}}},
	 {"session_type":"thread","thread":{"type":"message","ts":"1700000002.000100","channel":"DAG1","subtype":"huddle_thread","text":"","agent_session":{"agent_statuses":{"weird":"shape"}}}},
	 {"session_type":"thread","thread":{"type":"message","ts":"1700000003.000100","channel":"DAG1","text":""}},
	 {"session_type":"thread","is_archived":true,"thread":{"type":"message","ts":"1700000004.000100","channel":"DAG1","text":"gone"}},
	 {"session_type":"channel","channel_id":""}
	]}`
	ss, err := a.AgentSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v := f.last("ai.alpha.agents.sessions.list"); v.Get("reason") != "recent_sessions_sidebar" {
		t.Errorf("reason %q", v.Get("reason"))
	}
	if len(ss) != 5 {
		t.Fatalf("%d sessions, want 5 (no archived, no channel without an id)", len(ss))
	}
	plain := func(m *Message) string { return m.Text }
	names := map[string]string{"DAG1": "kite", "CAG1": "agent-work"}
	name := func(ch string) string { return names[ch] }
	s := ss[0]
	if s.Kind != "thread" || !s.Pinned || s.BotUserID != "UBOT1" || s.IconEmoji != ":robot_face:" || s.RootLastRead != "1700000400.000100" {
		t.Errorf("thread session %+v", s)
	}
	if s.Title(plain, name) != "Plan it" || s.ActivityTS() != "1700000500.000100" {
		t.Errorf("title %q activity %q", s.Title(plain, name), s.ActivityTS())
	}
	c := ss[1]
	if c.Kind != "channel" || c.Channel != "CAG1" || c.BotUserID != "UBOT2" || c.Title(plain, name) != "agent-work" || c.ActivityTS() != "1700000600.000100" {
		t.Errorf("channel session %+v title %q", c, c.Title(plain, name))
	}
	if got := ss[2].Title(plain, name); got != "From the assistant" {
		t.Errorf("assistant title %q", got)
	}
	// an agent_statuses shape Clack doesn't know doesn't break the message
	if got := ss[3].Title(plain, name); got != "Huddle in #kite" {
		t.Errorf("huddle title %q", got)
	}
	if got := ss[4].Title(plain, name); got != "Untitled session" {
		t.Errorf("empty title %q", got)
	}
}

// fetchAndUpsertRecentlyRunTriggers (h9ME): listRecentlyRunForUser's
// recently_run_triggers in order, known to Trigger afterwards.
func TestRecentlyRunTriggers(t *testing.T) {
	a, f := testApp(t)
	f.reply["workflows.triggers.listRecentlyRunForUser"] = `{"ok":true,"recently_run_triggers":[
	 {"id":"Ft2","type":"shortcut","name":"Second","workflow":{"workflow_id":"Wf2","title":"W2","app":{"icons":{"image_36":"https://x/36.png"}}}},
	 {"id":"Ft1","type":"scheduled","name":"","workflow":{"workflow_id":"Wf1","title":"Weekly","description":"Every Monday"}}],
	 "recently_run_triggers_with_timestamps":[{"timestamp":1700000000,"trigger":{"id":"Ft2"}}]}`
	ts, err := a.RecentlyRunTriggers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v := f.last("workflows.triggers.listRecentlyRunForUser"); v.Get("reason") != "fetch_and_upsert_recently_run_triggers" {
		t.Errorf("reason %q", v.Get("reason"))
	}
	if len(ts) != 2 || ts[0].ID != "Ft2" || ts[1].ID != "Ft1" || ts[0].Icon != "https://x/36.png" || ts[1].Title() != "Weekly" || ts[1].Desc() != "Every Monday" {
		t.Fatalf("triggers %+v", ts)
	}
	if _, ok := a.Interactive().Trigger("Ft1"); !ok {
		t.Error("the trigger store doesn't know Ft1")
	}
}

// getMessageLabelValues (vshb): an agent reply is stopped when its
// ai_context.result_status is "stopped_by_user", stopped by
// ai_context.stopped_by_user_id; any other status, or none, isn't.

// stoppedOf is the message's StoppedLabel values (Stopped, StoppedBy).
// The red-evidence commit replaces this file with a stub that reports
// none.
func stoppedOf(m Message) (bool, string) { return m.Stopped, m.StoppedBy }

// Karim's agent thread (2026-11-12): in a DM with an agent app, its
// replies (a "working..." placeholder that a chat.update turns into the
// answer, and a footer message per turn: a context line and feedback
// buttons) showed in Activity as @ rows, the rows' previews were the
// context line, and the open thread pane kept "working..." after the
// answer came. fakeslack's AgentThread fixture plays that thread.

func agentThreadApp(t *testing.T) (*App, *fakeslack.Server, *eventLog) {
	t.Helper()
	sz := fakeslack.Small
	sz.AgentThread = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	evs, stop := a.Subscribe()
	t.Cleanup(stop)
	if err := a.Boot(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.SetRealtime(true)
	waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "connection" && ev.Connected })
	l := &eventLog{}
	go func() {
		for ev := range evs {
			l.add(ev)
		}
	}()
	return a, fs, l
}

func replyText(msgs []Message, ts string) (string, bool) {
	for i := range msgs {
		if msgs[i].TS == ts {
			return msgs[i].Text, true
		}
	}
	return "", false
}

// The agent's replies mention no one: the server's thread_reply entries
// (one per reply) never reach Activity, only the thread's thread_v2
// bundle does, and none counts as a mention. The bundle's message (the
// footer) previews as its text, not its context line.
func TestAgentThreadActivityNoMentions(t *testing.T) {
	a, fs, log := agentThreadApp(t)
	if _, err := a.Replies(context.Background(), fakeslack.AgentDMID, fakeslack.AgentDMRootTS); err != nil {
		t.Fatal(err)
	}
	before := a.Count(fakeslack.AgentDMID).Mentions
	for _, ts := range []string{fakeslack.AgentDMReply1TS, fakeslack.AgentDMFooter1TS, fakeslack.AgentDMAnswerTS} {
		for _, ev := range fakeslack.AgentDMActivity(ts) {
			fs.Push(ev)
		}
	}
	fs.PlayAgentEdit(0)
	for _, ev := range fakeslack.AgentDMActivity(fakeslack.AgentDMFooter2TS) {
		fs.Push(ev)
	}
	log.wait(t, "the thread item for the second footer", func(evs []Event) bool {
		for _, ev := range evs {
			if ev.Type == "activity" && ev.Activity != nil && ev.Activity.Type == "thread_v2" && ev.Activity.Msg != nil &&
				ev.Activity.Msg.TS == fakeslack.AgentDMFooter2TS {
				return true
			}
		}
		return false
	})
	flush(t, a, fs, log)
	var last *ActivityItem
	for _, ev := range log.all() {
		switch {
		case ev.Type == "activity" && ev.Activity != nil:
			if ev.Activity.Type != "thread_v2" {
				t.Errorf("a realtime %q item reached Activity (an @ row)", ev.Activity.Type)
			}
			last = ev.Activity
		case ev.Type == "message" && ev.Channel == fakeslack.AgentDMID:
			if ev.Mention || (ev.Msg != nil && a.MentionsViewerInReply(ev.Msg)) {
				t.Errorf("the agent's reply %s counts as a mention", ev.TS)
			}
		}
	}
	if got := a.Count(fakeslack.AgentDMID).Mentions; got != before {
		t.Errorf("mentions %d → %d for replies without a mention", before, got)
	}
	if last == nil || last.Msg == nil {
		t.Fatal("no thread item with its message")
	}
	doc, ok := a.PreviewDoc(last.Msg)
	if !ok {
		t.Fatal("the footer has no preview")
	}
	if got := richtext.PlainText(doc); got != "done in under a second" {
		t.Errorf("the thread row previews %q, want the message's text", got)
	}
}

// The answer's chat.update lands while the thread's first replies fetch
// is out (its answer read the thread before): the cached thread, and what
// Replies returns, keep the edited answer and the footer posted
// meanwhile, not the answer's "working...".
func TestAgentThreadFetchKeepsLiveEdit(t *testing.T) {
	a, fs, log := agentThreadApp(t)
	fs.SetFault("conversations.replies", fakeslack.Fault{ReplyDelay: 1500 * time.Millisecond, Times: 1})
	type res struct {
		msgs []Message
		err  error
	}
	done := make(chan res, 1)
	go func() {
		msgs, err := a.Replies(context.Background(), fakeslack.AgentDMID, fakeslack.AgentDMRootTS)
		done <- res{msgs, err}
	}()
	dl := time.Now().Add(10 * time.Second)
	for fs.AgentDMRepliesRead() == 0 {
		if time.Now().After(dl) {
			t.Fatal("conversations.replies never read the thread")
		}
		time.Sleep(5 * time.Millisecond)
	}
	fs.PlayAgentEdit(0)
	log.wait(t, "the footer's message", func(evs []Event) bool {
		for _, ev := range evs {
			if ev.Type == "message" && ev.TS == fakeslack.AgentDMFooter2TS {
				return true
			}
		}
		return false
	})
	var r res
	select {
	case r = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("Replies never answered")
	}
	if r.err != nil {
		t.Fatal(r.err)
	}
	if txt, _ := replyText(r.msgs, fakeslack.AgentDMAnswerTS); txt != "pong" {
		t.Errorf("Replies has the answer as %q, want the edit (pong)", txt)
	}
	if _, ok := replyText(r.msgs, fakeslack.AgentDMFooter2TS); !ok {
		t.Error("Replies lost the footer posted while it was out")
	}
	cached, _ := a.S.Thread(fakeslack.AgentDMID, fakeslack.AgentDMRootTS)
	for _, m := range cached {
		if m.TS == fakeslack.AgentDMAnswerTS && (m.Text != "pong" || m.ThreadTS != fakeslack.AgentDMRootTS) {
			t.Errorf("the cached answer is %q in thread %q", m.Text, m.ThreadTS)
		}
	}
	// a later fetch (the server has the edit by then) changes nothing
	msgs, err := a.RefreshReplies(context.Background(), fakeslack.AgentDMID, fakeslack.AgentDMRootTS)
	if err != nil {
		t.Fatal(err)
	}
	if txt, _ := replyText(msgs, fakeslack.AgentDMAnswerTS); txt != "pong" {
		t.Errorf("after a refetch the answer is %q", txt)
	}
}

// A message_changed whose copy has no thread_ts keeps the reply in its
// thread (Slack keeps a thread's replies apart from the message objects):
// the update names the thread, and the DM's own timeline never gets it.
func TestAgentThreadEditKeepsThread(t *testing.T) {
	a, fs, log := agentThreadApp(t)
	if _, err := a.Replies(context.Background(), fakeslack.AgentDMID, fakeslack.AgentDMRootTS); err != nil {
		t.Fatal(err)
	}
	if _, err := a.History(context.Background(), fakeslack.AgentDMID, ""); err != nil {
		t.Fatal(err)
	}
	ans := fs.AgentDMAnswer(time.Now())
	ans.ThreadTS, ans.ParentUser = "", ""
	fs.Push(map[string]any{"type": "message", "subtype": "message_changed", "channel": fakeslack.AgentDMID, "hidden": true,
		"message": ans, "event_ts": ans.TS})
	log.wait(t, "the answer's update", func(evs []Event) bool {
		for _, ev := range evs {
			if ev.Type == "update" && ev.TS == fakeslack.AgentDMAnswerTS {
				return true
			}
		}
		return false
	})
	for _, ev := range log.all() {
		if ev.Type == "update" && ev.TS == fakeslack.AgentDMAnswerTS {
			if ev.ThreadTS != fakeslack.AgentDMRootTS || ev.Msg == nil || ev.Msg.ThreadTS != fakeslack.AgentDMRootTS {
				t.Errorf("the update left the thread: %q / %+v", ev.ThreadTS, ev.Msg)
			}
			if ev.Msg != nil && ev.Msg.Text != "pong" {
				t.Errorf("the update's text %q", ev.Msg.Text)
			}
		}
	}
	if tl := a.S.Timeline(fakeslack.AgentDMID); tl != nil {
		for _, m := range tl.Msgs {
			if m.TS == fakeslack.AgentDMAnswerTS {
				t.Error("the reply joined the DM's timeline")
			}
		}
	}
}

// The edited answer is an app's message its bot edited: Slack shows no
// "(edited)" (shouldDisplayAsEdited), in the thread or anywhere else.
func TestAgentAnswerNoEditedLabel(t *testing.T) {
	a, fs, _ := agentThreadApp(t)
	ans := fs.AgentDMAnswer(time.Now())
	m := a.message(fakeslack.AgentDMID, &ans)
	if !m.Edited || m.DisplaysEdited() {
		t.Errorf("edited %v, shows (edited) %v; want an edited message without the label", m.Edited, m.DisplaysEdited())
	}
	if strings.TrimSpace(richtext.PlainText(m.Doc)) != "pong" {
		t.Errorf("the answer's body %q", richtext.PlainText(m.Doc))
	}
	own := slack.Message{TS: "1.000100", User: fakeslack.SelfID, Text: "typo fixed", Edited: &slack.Edited{User: fakeslack.SelfID, TS: "2.000000"}}
	if mm := a.message("C1", &own); !mm.DisplaysEdited() {
		t.Error("a person's edited message lost its (edited)")
	}
}

func TestAgent(t *testing.T) {
	// A streamed agent reply over the realtime socket (fakeslack's
	// AgentStream: setStatus, startStream, appendStream ×2, stopStream,
	// status cleared, suggested prompts) reaches subscribers as Slack's
	// client sees it: the reply with streaming_state in_progress, updates
	// until "completed", and the assistant status and prompts.
	t.Run("StreamEvents", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
		defer a.Shutdown()
		evs, stop := a.Subscribe()
		defer stop()
		if err := a.Boot(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := a.History(context.Background(), fakeslack.AgentChannelID, ""); err != nil { // the channel's timeline is loaded
			t.Fatal(err)
		}
		a.SetRealtime(true)
		waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "connection" && ev.Connected })
		const ts = "1762520099.000100"
		go fs.PlayAgentStream(ts, 20*time.Millisecond)

		var states []string
		var status []string
		gotPrompts := false
		deadline := time.After(10 * time.Second)
		for !gotPrompts {
			select {
			case ev := <-evs:
				switch ev.Type {
				case "message", "update":
					if ev.TS == ts && ev.Msg != nil {
						states = append(states, ev.Type+":"+ev.Msg.StreamingState)
						if ev.Type == "message" && !ev.Reply {
							t.Error("streamed reply not marked as a thread reply")
						}
					}
				case "assistant_status":
					s, ok := AssistantStatusOf(ev)
					if !ok || s.ThreadTS != fakeslack.AgentThreadTS || s.BotUserID != fakeslack.AgentUserID {
						t.Errorf("status event %+v", s)
					}
					if s.Status != "" {
						if len(s.LoadingMessages) != 2 || s.StatusType != "typing" {
							t.Errorf("status %+v", s)
						}
						if _, ok := a.AssistantStatusFor(fakeslack.AgentChannelID, fakeslack.AgentThreadTS); !ok {
							t.Error("status not kept for the thread")
						}
					}
					status = append(status, s.Status)
				case "suggested_prompts":
					gotPrompts = true
				}
			case <-deadline:
				t.Fatalf("timed out: states %v status %q", states, status)
			}
		}
		want := []string{"message:in_progress", "update:in_progress", "update:in_progress", "update:completed"}
		if len(states) != len(want) {
			t.Fatalf("states %v, want %v", states, want)
		}
		for i := range want {
			if states[i] != want[i] {
				t.Fatalf("states %v, want %v", states, want)
			}
		}
		if len(status) != 2 || status[0] != "is thinking…" || status[1] != "" {
			t.Errorf("status sequence %q", status)
		}
		if _, ok := a.AssistantStatusFor(fakeslack.AgentChannelID, fakeslack.AgentThreadTS); ok {
			t.Error("cleared status still kept")
		}
		p, ok := a.SuggestedPromptsFor(fakeslack.AgentChannelID, fakeslack.AgentThreadTS)
		if !ok || p.Title != "Try these" || len(p.Prompts) != 2 || p.Prompts[1].Message != "What should I do next?" {
			t.Errorf("prompts %+v", p)
		}
		// the stream stayed in the thread: nothing landed in the channel timeline
		tl := a.S.Timeline(fakeslack.AgentChannelID)
		if tl == nil {
			t.Fatal("no timeline")
		}
		for _, m := range tl.Msgs {
			if m.TS == ts {
				t.Error("streamed reply upserted into the channel timeline")
			}
		}
	})

	// agent_member_channel_count: Slack's channel header counts a channel's
	// people (membership counts' member_count, from edge users/counts'
	// people) with the experiment on; off, or not assigned (Slack's null),
	// it counts people and apps (member_count + app_count).
	t.Run("MemberChannelCountFollowsExperiment", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		a, ch := fakeBroadcastApp(t, fs, slack.User{})
		a.loadMemberCount(context.Background(), ch) // fakeslack: 1100 people, 12 apps
		count := func() int {
			c, ok := a.Conv(ch)
			if !ok {
				t.Fatal("channel lost")
			}
			return c.NumMembers
		}
		a.setExperiments(map[string]string{"agent_member_channel_count": "on"})
		if n := count(); n != 1100 {
			t.Errorf("on: %d members, want the 1100 people", n)
		}
		a.SetExperimentGroup("agent_member_channel_count", "off")
		if n := count(); n != 1112 {
			t.Errorf("off: %d members, want 1100 people + 12 apps", n)
		}
		a.SetExperimentGroup("agent_member_channel_count", "") // unassigned
		if n := count(); n != 1112 {
			t.Errorf("unassigned: %d members, want people + apps", n)
		}
		a.ClearExperimentGroup("agent_member_channel_count")
		if n := count(); n != 1100 {
			t.Errorf("server group back: %d", n)
		}
		if apps := a.AppCountCached(ch); apps != 12 {
			t.Errorf("app_count %d", apps)
		}
	})

	t.Run("StoppedLabelValues", func(t *testing.T) {
		a := New(slack.New(slack.Creds{Cookie: "xoxd-test", UserID: fakeslack.SelfID}), store.New(""))
		conv := func(raw map[string]any) Message {
			b, _ := json.Marshal(raw)
			var sm slack.Message
			if err := json.Unmarshal(b, &sm); err != nil {
				t.Fatal(err)
			}
			return a.message(fakeslack.AgentChannelID, &sm)
		}
		stopped := fakeslack.AgentStoppedReply("1762520200.000100")
		if s, by := stoppedOf(conv(stopped)); !s || by != fakeslack.SelfID {
			t.Errorf("stopped reply: stopped %v by %q, want true by %s", s, by, fakeslack.SelfID)
		}
		stopped["ai_context"] = map[string]any{"result_status": "completed"}
		if s, _ := stoppedOf(conv(stopped)); s {
			t.Errorf("result_status completed: stopped")
		}
		delete(stopped, "ai_context")
		if s, _ := stoppedOf(conv(stopped)); s {
			t.Errorf("no ai_context: stopped")
		}
	})

	// Navigation > "Show Agents in direct messages": with agents_in_dm_sidebar
	// an agent's DM is filed under Direct messages (isAgentInDmSidebar);
	// hide_agents_in_dm_list (behind agents_in_dm_sidebar_pref) puts it back
	// under Apps. A plain app stays an app.
	t.Run("InDMSidebar", func(t *testing.T) {
		a := identityApp(t)
		for _, e := range []string{"show_as_agent", "agent_badge", "agents_in_dm_sidebar", "agents_in_dm_sidebar_pref"} {
			a.SetExperimentGroup(e, "on")
		}
		a.S.PutConv(slack.Conversation{ID: "DAGENT", IsIM: true, User: "UAGENT"})
		a.S.PutConv(slack.Conversation{ID: "DAPP", IsIM: true, User: "UAPPU"})
		putCard(a, "B:BAGENT", AppCard{AppID: "AAGENT", ShownAsAgent: true})
		if !a.isAppDM("DAGENT") {
			t.Fatal("the agent's DM isn't an app DM")
		}
		if !a.AgentInDMSidebar("DAGENT") {
			t.Fatal("agent DM not under Direct messages")
		}
		if a.AgentInDMSidebar("DAPP") {
			t.Fatal("a plain app's DM moved under Direct messages")
		}
		a.setRawPref("hide_agents_in_dm_list", true)
		if a.AgentInDMSidebar("DAGENT") || !a.HideAgentsInDMs() {
			t.Fatal("hide_agents_in_dm_list didn't take the agent out of Direct messages")
		}
		a.SetExperimentGroup("agents_in_dm_sidebar_pref", "off")
		if !a.AgentInDMSidebar("DAGENT") {
			t.Fatal("the pref applied without agents_in_dm_sidebar_pref")
		}
		a.SetExperimentGroup("agents_in_dm_sidebar", "off")
		if a.AgentInDMSidebar("DAGENT") {
			t.Fatal("agent DM under Direct messages without agents_in_dm_sidebar")
		}
	})
}

func TestAssistantSurface(t *testing.T) {
	// app_thread_nugget_fe / app_nugget_refinement (boot-shared 352G, G2VO):
	// an app's status in a thread is the footer's nugget, and the composer
	// leaves the app out of its typing line (suppressBotTyping); a message in
	// the thread ends it; Slackbot threads get none; without the experiment
	// (off or not assigned) there is no nugget and no suppression.
	t.Run("AppThreadNugget", func(t *testing.T) {
		a, _ := testApp(t)
		a.S.PutUsers([]slack.User{{ID: "UAPP", Name: "kyto", IsBot: true, RealName: "Kyto Agent",
			Profile: slack.Profile{RealName: "Kyto Agent", DisplayName: "kyto"}}})
		status := func(bot, st, username string) {
			a.handle(slack.Event{Type: "ai_assistant_status", Raw: raw(map[string]any{"channel_id": "D1", "thread_ts": "1.0",
				"bot_user_id": bot, "status": st, "username": username, "loading_messages": []string{"Reading the thread…", "Writing…"}})})
		}
		a.setExperiments(map[string]string{"app_thread_nugget_fe": "on", "app_nugget_refinement": "on"})
		status("UAPP", "is thinking…", "")
		n, ok := a.AppThreadNugget("D1", "1.0")
		if !ok || n.Name != "Kyto Agent" || !n.Chip || len(n.LoadingMessages) != 2 || n.BotUserID != "UAPP" {
			t.Fatalf("nugget %+v %v", n, ok)
		}
		if bot, ok := a.SuppressBotTyping("D1", "1.0"); !ok || bot != "UAPP" {
			t.Errorf("suppressBotTyping %q %v", bot, ok)
		}
		if _, ok := a.AppThreadNugget("D1", "2.0"); ok {
			t.Error("a nugget in a thread without a status")
		}
		a.SetExperimentGroup("app_nugget_refinement", "off")
		if n, _ := a.AppThreadNugget("D1", "1.0"); n.Chip {
			t.Error("app_nugget_refinement off still draws the chip")
		}
		for _, g := range []string{"off", ""} {
			a.SetExperimentGroup("app_thread_nugget_fe", g)
			if _, ok := a.AppThreadNugget("D1", "1.0"); ok {
				t.Errorf("app_thread_nugget_fe %q: nugget shown", g)
			}
			if _, ok := a.SuppressBotTyping("D1", "1.0"); ok {
				t.Errorf("app_thread_nugget_fe %q: typing suppressed", g)
			}
		}
		a.ClearExperimentGroup("app_thread_nugget_fe")
		a.ClearExperimentGroup("app_nugget_refinement")
		status("UAPP", "is thinking…", "Kyto (beta)") // a username wins
		if n, _ := a.AppThreadNugget("D1", "1.0"); n.Name != "Kyto (beta)" {
			t.Errorf("name %q, want the status's username", n.Name)
		}
		// the app's reply (any message in the thread) ends the status
		a.handle(rtm("message", map[string]any{"channel": "D1", "ts": "3.0", "thread_ts": "1.0", "user": "UAPP", "text": "done"}))
		if _, ok := a.AppThreadNugget("D1", "1.0"); ok {
			t.Error("the nugget outlived the app's reply")
		}
		if _, ok := a.AssistantStatusFor("D1", "1.0"); ok {
			t.Error("the status outlived the app's reply")
		}
		// Slackbot's own agent threads have none (isSlackbotAgentThread)
		status("USLACKBOT", "is thinking…", "")
		if _, ok := a.AppThreadNugget("D1", "1.0"); ok {
			t.Error("a nugget for Slackbot")
		}
	})

	// The message_changed that ends a chat stream is marked StreamDone, with
	// what a message event carries for its notification, even when the
	// stream's thread isn't cached (fakeslack's AgentStream replies in a
	// thread Clack never opened); the in-progress updates aren't.
	t.Run("StreamDoneEvent", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		a := New(slack.New(fs.Creds()), store.New(t.TempDir()))
		defer a.Shutdown()
		evs, stop := a.Subscribe()
		defer stop()
		if err := a.Boot(context.Background()); err != nil {
			t.Fatal(err)
		}
		a.SetRealtime(true)
		waitEvent(t, evs, 5*time.Second, func(ev Event) bool { return ev.Type == "connection" && ev.Connected })
		const ts = "1762520099.000200"
		go fs.PlayAgentStream(ts, 20*time.Millisecond)
		var got []string
		deadline := time.After(10 * time.Second)
		for {
			select {
			case ev := <-evs:
				if ev.TS != ts || ev.Msg == nil || (ev.Type != "message" && ev.Type != "update") {
					continue
				}
				s := ev.Type + ":" + ev.Msg.StreamingState
				if ev.StreamDone {
					s += ":done"
					if ev.UserID != fakeslack.AgentUserID || !ev.Reply || ev.ConvKind != a.kindOf(ev.Channel) {
						t.Errorf("done event %+v", ev)
					}
				}
				got = append(got, s)
				if ev.StreamDone {
					want := []string{"message:in_progress", "update:in_progress", "update:in_progress", "update:completed:done"}
					if len(got) != len(want) {
						t.Fatalf("events %v, want %v", got, want)
					}
					for i := range want {
						if got[i] != want[i] {
							t.Fatalf("events %v, want %v", got, want)
						}
					}
					return
				}
			case <-deadline:
				t.Fatalf("timed out: %v", got)
			}
		}
	})

	// openStreams forgets settled streams and stays bounded.
	t.Run("OpenStreams", func(t *testing.T) {
		var o openStreams
		if o.seen("C1", "1", true) {
			t.Error("new stream reported open before")
		}
		if !o.seen("C1", "1", true) || !o.seen("C1", "1", false) || o.seen("C1", "1", false) {
			t.Error("open → settled")
		}
		for i := 0; i < maxOpenStreams+10; i++ {
			o.seen("C2", time.Unix(int64(i), 0).String(), true)
		}
		if len(o.open) != maxOpenStreams || len(o.q) != maxOpenStreams {
			t.Errorf("open %d q %d", len(o.open), len(o.q))
		}
	})

	// file_deleted / file_undeleted reach subscribers as file_trash events
	// with the raw event (the Files view's deleted list follows them).
	t.Run("FileTrashEvents", func(t *testing.T) {
		a := New(slack.New(slack.Creds{}), store.New(""))
		defer a.Shutdown()
		evs, stop := a.Subscribe()
		defer stop()
		a.handle(rtm("file_deleted", map[string]any{"file_id": "F0DEL1", "event_ts": "1.2"}))
		ev := next(t, evs, "file_trash")
		if ev.Name != "file_deleted" || !strings.Contains(string(ev.Raw), "F0DEL1") {
			t.Errorf("deleted: %+v", ev)
		}
		a.handle(rtm("file_undeleted", map[string]any{"file_ids": []string{"F0DEL1", "F0DEL2"}}))
		if ev := next(t, evs, "file_trash"); ev.Name != "file_undeleted" || !strings.Contains(string(ev.Raw), "F0DEL2") {
			t.Errorf("undeleted: %+v", ev)
		}
	})
}
