package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/some-du6e/clack/internal/emoji"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/slack/tlsfp"
)

func TestDemoWorld(t *testing.T) {
	t.Run("WorldBoot", testWorldBoot)
	t.Run("WorldReplies", testWorldReplies)
	t.Run("WorldPoll", testWorldPoll)
	t.Run("WorldAgent", testWorldAgent)
	t.Run("WorldHuddle", testWorldHuddle)
	t.Run("WorldScenes", testWorldScenes)
	t.Run("WorldAmbient", testWorldAmbient)
	t.Run("WorldBuilt", testWorldBuilt)
	t.Run("Build", testBuild)
	t.Run("BuildDeterministic", testBuildDeterministic)
	t.Run("BuildImages", testBuildImages)
	t.Run("BuildEmoji", testBuildEmoji)
	t.Run("BuildOriginal", testBuildOriginal)
}

// The world against the fake over HTTP and its socket. Speed is high and
// the ambient timers are off (Quiet): replies to the viewer, polls, the
// agent and huddle rings are driven directly, so every test takes well
// under a second.

// testWorkspace is a small hand-built Workspace (Build may not be ready
// while the content is written; the world only needs the shape).
func testWorkspace(base string, now time.Time) *Workspace {
	ts := func(ago time.Duration, n int) string { return microTS(now.Add(-ago).UnixMicro() + int64(n)) }
	cast := []struct{ id, handle, name string }{
		{"U0DEMOGORD", "gordon", "Gordon Tibbs"}, {"U0DEMOPRIY", "priya", "Priya Raman"}, {"U0DEMODALE", "dale", "Dale Hurst"},
		{"U0DEMOMARI", "marisol", "Marisol Ortega"}, {"U0DEMOBEVO", "bev", "Bev Okafor"}, {"U0DEMOTHEO", "theo", "Theo Lindqvist"},
		{"U0DEMOWEND", "wendell", "Wendell Price"}, {"U0DEMORUTH", "ruth", "Ruth Abernathy"}, {"U0DEMOKIPM", "kip", "Kip Marlowe"},
		{"U0DEMONADI", "nadia", "Nadia Brooks"},
	}
	img := func(id string) slack.Profile {
		u := base + "img/demo/avatar/" + id
		return slack.Profile{Image24: u + "/24.png", Image48: u + "/48.png", Image72: u + "/72.png", Image192: u + "/192.png"}
	}
	ws := &Workspace{Now: now, Base: base, Emoji: map[string]string{"rip-lamby": base + "img/demo/emoji/rip-lamby.png"},
		History: map[string][]slack.Message{}, Replies: map[string]map[string][]slack.Message{}, Pins: map[string][]string{},
		Unread: map[string]Unread{}}
	self := slack.User{ID: SelfID, TeamID: TeamID, Name: "jordan", RealName: "Jordan Pike", Profile: img(SelfID)}
	self.Profile.FirstName, self.Profile.RealName, self.Profile.DisplayName = "Jordan", "Jordan Pike", "jordan"
	ws.Self = self
	ws.Users = append(ws.Users, self)
	ws.People = append(ws.People, Person{ID: SelfID, Handle: "jordan", Name: "Jordan Pike", Self: true})
	for _, c := range cast {
		p := img(c.id)
		p.RealName, p.DisplayName = c.name, c.handle
		p.FirstName = strings.Fields(c.name)[0]
		ws.Users = append(ws.Users, slack.User{ID: c.id, TeamID: TeamID, Name: c.handle, RealName: c.name, Profile: p, Presence: "active"})
		ws.People = append(ws.People, Person{ID: c.id, Handle: c.handle, Name: c.name,
			Statuses: []Status{{Emoji: ":coffee:", Text: "Refilling"}, {Emoji: ":printer:", Text: "Negotiating with Prinny"}}})
	}
	for _, b := range []Bot{
		{UserID: InkwellID, BotID: InkwellBotID, AppID: InkwellAppID, Name: "Inkwell", Desc: "AI coding agent", Color: "3b5bdb"},
		{UserID: PulseID, BotID: PulseBotID, AppID: PulseAppID, Name: "Pulse", Desc: "Polls and stand-ups", Color: "e8590c"},
	} {
		ws.Bots = append(ws.Bots, b)
		ws.Users = append(ws.Users, slack.User{ID: b.UserID, TeamID: TeamID, Name: strings.ToLower(b.Name), RealName: b.Name, IsBot: true,
			Profile: slack.Profile{RealName: b.Name, BotID: b.BotID, APIAppID: b.AppID}})
	}
	ch := func(id, name string) slack.Conversation {
		return slack.Conversation{ID: id, Name: name, IsChannel: true, IsMember: true, IsGeneral: id == GeneralID,
			Created: now.Add(-400 * 24 * time.Hour).Unix(), ContextTeamID: TeamID, Topic: &slack.Purpose{}, Purpose: &slack.Purpose{}}
	}
	ws.Convs = []slack.Conversation{ch(GeneralID, "general"), ch(RandomID, "random"), ch(SalesID, "sales-leaderboard"),
		ch(PartyID, "party-planning-crew"), ch(ITHelpID, "it-help"), ch(WareID, "warehouse"), ch(LunchID, "lunch-orders"),
		ch(KudosID, "kudos"), ch(SantaID, "secret-santa-2026"), ch(CodeID, "inkwell-order-portal")}
	ws.Convs[8].IsPrivate, ws.Convs[8].IsChannel, ws.Convs[8].IsGroup = true, false, true
	ws.Convs[9].Properties = json.RawMessage(`{"agent_session":{"status":"active","title":"` + DemoPRTitle + `"},"code_channel":{"repo":"` +
		DemoRepo + `","branch":"` + DemoBranch + `","pr_status":"open","ci_state":"success"}}`)
	for _, d := range []struct{ id, user string }{{"D0DEMOGORD", "U0DEMOGORD"}, {"D0DEMOPRIY", "U0DEMOPRIY"},
		{"D0DEMOMARI", "U0DEMOMARI"}, {"D0DEMOTHEO", "U0DEMOTHEO"}, {"D0DEMOKIPM", "U0DEMOKIPM"}, {"D0DEMOINKW", InkwellID}} {
		ws.Convs = append(ws.Convs, slack.Conversation{ID: d.id, IsIM: true, User: d.user, IsOpen: true, ContextTeamID: TeamID})
	}
	ws.Convs = append(ws.Convs, slack.Conversation{ID: GroupDMID, Name: "mpdm-priya--dale--kip--jordan-1", IsMPIM: true, IsGroup: true,
		IsPrivate: true, IsMember: true, IsOpen: true, Members: []string{SelfID, "U0DEMOPRIY", "U0DEMODALE", "U0DEMOKIPM"}})
	// #general: Gordon's announcement with a thread you replied in, and
	// a mention of you
	parent := slack.Message{Type: "message", TS: ts(3*time.Hour, 1), User: "U0DEMOGORD", Text: "RIP Lamby the laminator :rip-lamby:",
		ThreadTS: ts(3*time.Hour, 1), ReplyCount: 2, ReplyUsers: []string{"U0DEMOMARI", SelfID}, LatestReply: ts(2*time.Hour, 3)}
	ws.History[GeneralID] = []slack.Message{
		{Type: "message", TS: ts(time.Hour, 1), User: "U0DEMOPRIY", Text: "<@" + SelfID + "> you're on my team for the bet"},
		parent,
		{Type: "message", TS: ts(5*time.Hour, 1), User: SelfID, Text: "morning all", Reactions: []slack.Reaction{{Name: "wave", Count: 1, Users: []string{"U0DEMOGORD"}}}},
	}
	ws.Replies[GeneralID] = map[string][]slack.Message{parent.TS: {
		{Type: "message", TS: ts(2*time.Hour, 2), User: "U0DEMOMARI", Text: "it's been a good run", ThreadTS: parent.TS},
		{Type: "message", TS: ts(2*time.Hour, 3), User: SelfID, Text: "gone too soon", ThreadTS: parent.TS},
	}}
	ws.Pins[GeneralID] = []string{parent.TS}
	ws.Unread[GeneralID] = Unread{LastRead: ts(90*time.Minute, 0), Mentions: 1}
	ws.History["D0DEMOGORD"] = []slack.Message{{Type: "message", TS: ts(30*time.Minute, 1), User: "U0DEMOGORD", Text: "how's week 2?"}}
	ws.Unread["D0DEMOGORD"] = Unread{LastRead: ts(40*time.Minute, 0), Mentions: 1}
	ws.Sections = []Section{{ID: "L0DEMOSTAR", Type: "stars", Channels: []string{GeneralID}},
		{ID: "L0DEMOFUN", Name: "Fun", Emoji: "tada", Type: "standard", Channels: []string{RandomID, PartyID}},
		{ID: "L0DEMOCHAN", Type: "channels"}, {ID: "L0DEMODMS0", Type: "direct_messages"}}
	return ws
}

type testWorld struct {
	t  *testing.T
	fs *fakeslack.Server
	ws *Workspace
	w  *World
	c  *slack.Client
}

func newTestWorld(t *testing.T) *testWorld {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Size{Users: 3}) // fewer and generate() indexes past the end
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ws := testWorkspace(fs.URL, now)
	w := newWorld(fs, ws, Options{Speed: 400, Quiet: true, Now: now, Seed: 7, Logf: t.Logf})
	w.Start(context.Background())
	t.Cleanup(func() {
		w.Stop()
		fs.Close()
	})
	return &testWorld{t: t, fs: fs, ws: ws, w: w, c: slack.New(fs.Creds())}
}

func (tw *testWorld) call(method string, kv ...string) map[string]any {
	tw.t.Helper()
	p := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		p.Set(kv[i], kv[i+1])
	}
	var out map[string]any
	if err := tw.c.Call(context.Background(), method, p, &out); err != nil {
		tw.t.Fatalf("%s: %v", method, err)
	}
	return out
}

func (tw *testWorld) idle() {
	tw.t.Helper()
	if !tw.w.WaitIdle(5 * time.Second) {
		tw.t.Fatal("bots never went idle")
	}
}

// socket collects the realtime events the fake pushes.
type socket struct {
	mu  sync.Mutex
	evs []map[string]any
}

func (tw *testWorld) socket() *socket {
	tw.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(tw.fs.URL, "http")+"ws", nil)
	if err != nil {
		tw.t.Fatal(err)
	}
	s := &socket{}
	hello := make(chan struct{})
	go func() {
		defer close(hello)
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			var ev map[string]any
			if json.Unmarshal(b, &ev) == nil {
				if ev["type"] == "hello" {
					hello <- struct{}{}
					continue
				}
				s.mu.Lock()
				s.evs = append(s.evs, ev)
				s.mu.Unlock()
			}
		}
	}()
	<-hello
	tw.t.Cleanup(func() {
		cancel()
		c.CloseNow()
	})
	return s
}

// wait is the first event f matches, waiting up to a second for it.
func (s *socket) wait(f func(map[string]any) bool) map[string]any {
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		s.mu.Lock()
		for _, e := range s.evs {
			if f(e) {
				s.mu.Unlock()
				return e
			}
		}
		s.mu.Unlock()
	}
	return nil
}

func (s *socket) types() map[string]int {
	// let the reader catch up with what was pushed
	for n, i := -1, 0; i < 100; i++ {
		s.mu.Lock()
		m := len(s.evs)
		s.mu.Unlock()
		if m == n {
			break
		}
		n = m
		time.Sleep(20 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]int{}
	for _, e := range s.evs {
		t, _ := e["type"].(string)
		if st, _ := e["subtype"].(string); st != "" && t == "message" {
			t += "/" + st
		}
		out[t]++
	}
	return out
}

func testWorldBoot(t *testing.T) {
	tw := newTestWorld(t)
	if a := tw.call("auth.test"); a["team"] != TeamName || a["user_id"] != SelfID {
		t.Errorf("auth.test: %v", a)
	}
	team := tw.call("team.info")["team"].(map[string]any)
	icon := team["icon"].(map[string]any)
	if team["name"] != TeamName || !strings.HasSuffix(icon["image_88"].(string), "img/demo/team/88.png") {
		t.Errorf("team.info: %v", team)
	}
	chans := tw.call("users.conversations", "types", "public_channel,private_channel,mpim,im")["channels"].([]any)
	if len(chans) != len(tw.ws.Convs) {
		t.Errorf("users.conversations: %d channels, want %d", len(chans), len(tw.ws.Convs))
	}
	var counts slack.Counts
	if err := tw.c.Call(context.Background(), "client.counts", nil, &counts); err != nil {
		t.Fatal(err)
	}
	find := func(es []slack.CountEntry, id string) slack.CountEntry {
		for _, e := range es {
			if e.ID == id {
				return e
			}
		}
		t.Fatalf("client.counts: no %s", id)
		return slack.CountEntry{}
	}
	if g := find(counts.Channels, GeneralID); !g.HasUnreads || g.MentionCount != 1 {
		t.Errorf("general counts: %+v", g)
	}
	if d := find(counts.IMs, "D0DEMOGORD"); !d.HasUnreads || d.MentionCount != 1 {
		t.Errorf("gordon DM counts: %+v", d)
	}
	if r := find(counts.Channels, RandomID); r.HasUnreads {
		t.Errorf("random should be read: %+v", r)
	}
	if len(counts.MPIMs) != 1 {
		t.Errorf("mpims: %+v", counts.MPIMs)
	}
	// conversations.mark reads #general
	tw.call("conversations.mark", "channel", GeneralID, "ts", tw.ws.History[GeneralID][0].TS)
	if err := tw.c.Call(context.Background(), "client.counts", nil, &counts); err != nil {
		t.Fatal(err)
	}
	if g := find(counts.Channels, GeneralID); g.HasUnreads || g.MentionCount != 0 {
		t.Errorf("general after mark: %+v", g)
	}
	secs := tw.call("users.channelSections.list")["channel_sections"].([]any)
	if len(secs) != 4 || secs[0].(map[string]any)["next_channel_section_id"] != "L0DEMOFUN" {
		t.Errorf("sections: %v", secs)
	}
	if e := tw.call("emoji.list")["emoji"].(map[string]any); e["rip-lamby"] == nil {
		t.Errorf("emoji.list: %v", e)
	}
	var users struct {
		Results []slack.User `json:"results"`
	}
	if err := tw.c.Edge(context.Background(), "users/info", map[string]any{"updated_ids": map[string]int{"U0DEMOGORD": 0, SelfID: 0}}, &users); err != nil {
		t.Fatal(err)
	}
	if len(users.Results) != 2 {
		t.Errorf("edge users/info: %+v", users.Results)
	}
	var apps struct {
		Results []slack.User `json:"results"`
	}
	if err := tw.c.Edge(context.Background(), "users/list", map[string]any{"filter": "apps", "channels": []string{CodeID}}, &apps); err != nil {
		t.Fatal(err)
	}
	if len(apps.Results) != 1 || apps.Results[0].ID != InkwellID {
		t.Errorf("apps in the code channel: %+v", apps.Results)
	}
	// history pages newest first; replies have the parent first
	h := tw.call("conversations.history", "channel", GeneralID, "limit", "2")
	if ms := h["messages"].([]any); len(ms) != 2 || h["has_more"] != true {
		t.Errorf("history page: %v", h)
	}
	cur := h["response_metadata"].(map[string]any)["next_cursor"].(string)
	if ms := tw.call("conversations.history", "channel", GeneralID, "limit", "2", "cursor", cur)["messages"].([]any); len(ms) != 1 {
		t.Errorf("history page 2: %v", ms)
	}
	parent := tw.ws.History[GeneralID][1].TS
	rs := tw.call("conversations.replies", "channel", GeneralID, "ts", parent)["messages"].([]any)
	if len(rs) != 3 || rs[0].(map[string]any)["ts"] != parent {
		t.Errorf("replies: %v", rs)
	}
	if ps := tw.call("pins.list", "channel", GeneralID)["items"].([]any); len(ps) != 1 {
		t.Errorf("pins: %v", ps)
	}
	// the seeded Activity: the mention, the thread, the DM, the reaction
	feed := tw.call("activity.feed", "types", "at_user,thread_v2,dm,message_reaction")["items"].([]any)
	got := map[string]bool{}
	for _, it := range feed {
		got[it.(map[string]any)["item"].(map[string]any)["type"].(string)] = true
	}
	for _, typ := range []string{"at_user", "thread_v2", "dm", "message_reaction"} {
		if !got[typ] {
			t.Errorf("seeded activity has no %s: %v", typ, feed)
		}
	}
	if s := tw.call("search.modules.messages", "query", "lamby")["items"].([]any); len(s) != 1 {
		t.Errorf("search lamby: %v", s)
	}
}

func testWorldReplies(t *testing.T) {
	tw := newTestWorld(t)
	sock := tw.socket()
	before := tw.w.ActivityCount()
	out := tw.call("chat.postMessage", "channel", GeneralID, "text", "hi gordon, did anyone fix the laminator?", "client_msg_id", "c-1")
	ts := out["ts"].(string)
	tw.idle()
	th := tw.w.Thread(GeneralID, ts)
	if len(th) == 0 {
		t.Fatal("nobody answered in the thread")
	}
	if th[0].User != "U0DEMOGORD" {
		t.Errorf("first answer from %s, want gordon (named)", th[0].User)
	}
	if strings.Contains(th[0].Text, "{") {
		t.Errorf("unexpanded placeholder: %q", th[0].Text)
	}
	if tw.w.ActivityCount() <= before {
		t.Error("a reply in your thread added no Activity")
	}
	rs := tw.call("conversations.replies", "channel", GeneralID, "ts", ts)["messages"].([]any)
	if len(rs) != len(th)+1 {
		t.Errorf("replies: %d, want %d", len(rs), len(th)+1)
	}
	types := sock.types()
	if types["message"] < 2 || types["user_typing"] == 0 || types["message/message_replied"] == 0 || types["activity"] == 0 {
		t.Errorf("realtime events: %v", types)
	}
	sock.mu.Lock()
	echoed := false
	for _, e := range sock.evs {
		if e["type"] == "message" && e["client_msg_id"] == "c-1" && e["channel"] == GeneralID {
			echoed = true
		}
	}
	sock.mu.Unlock()
	if !echoed {
		t.Error("no echo with the client_msg_id")
	}

	// a DM: answered top level by that person
	tw.w.Post(SelfID, "D0DEMOPRIY", "", "thanks for the help today!")
	tw.idle()
	h := tw.w.History("D0DEMOPRIY")
	if len(h) < 2 || h[0].User != "U0DEMOPRIY" || h[0].ThreadTS != "" {
		t.Errorf("DM answer: %+v", h)
	}
	// #it-help: Theo
	ts = tw.w.Post(SelfID, ITHelpID, "", "my wifi keeps dropping")
	tw.idle()
	if th := tw.w.Thread(ITHelpID, ts); len(th) == 0 || th[0].User != "U0DEMOTHEO" {
		t.Errorf("it-help answer: %+v", th)
	}
	// edits and deletes of your own message
	tw.call("chat.update", "channel", ITHelpID, "ts", ts, "text", "my wifi keeps dropping (fixed it)")
	if m, _ := tw.w.Message(ITHelpID, ts); m.Edited == nil || !strings.Contains(m.Text, "fixed") {
		t.Errorf("chat.update: %+v", m)
	}
	tw.call("reactions.add", "channel", ITHelpID, "timestamp", ts, "name", "tada")
	if m, _ := tw.w.Message(ITHelpID, ts); len(m.Reactions) == 0 {
		t.Error("reactions.add")
	}
}

func testWorldPoll(t *testing.T) {
	tw := newTestWorld(t)
	ts := tw.w.PostPoll(LunchID)
	if ts == "" {
		t.Fatal("no poll")
	}
	opt := tw.w.scripts.Polls[0].Options[0].Value
	action, _ := json.Marshal([]any{map[string]any{"type": "button", "action_id": PollVoteAction, "block_id": PollOptionBlock + opt, "value": opt}})
	cont, _ := json.Marshal(map[string]any{"type": "message", "message_ts": ts, "channel_id": LunchID, "is_ephemeral": false})
	tw.call("blocks.actions", "service_id", PulseBotID, "app_id", PulseAppID, "actions", string(action), "container", string(cont))
	if v := tw.w.PollVotes(LunchID, ts); !hasStr(v[opt], SelfID) {
		t.Errorf("your vote: %v", v)
	}
	m, _ := tw.w.Message(LunchID, ts)
	if !strings.Contains(string(m.Blocks), "Voted") {
		t.Errorf("poll not rewritten: %s", m.Blocks)
	}
	tw.idle()
	n := 0
	for _, vs := range tw.w.PollVotes(LunchID, ts) {
		n += len(vs)
	}
	if n != len(tw.w.scripts.Polls[0].Votes)+1 {
		t.Errorf("%d votes, want the cast's %d and yours", n, len(tw.w.scripts.Polls[0].Votes))
	}
	close, _ := json.Marshal([]any{map[string]any{"type": "button", "action_id": PollCloseAction, "block_id": PollActionsBlock, "value": "close"}})
	tw.call("blocks.actions", "service_id", PulseBotID, "actions", string(close), "container", string(cont))
	m, _ = tw.w.Message(LunchID, ts)
	if !strings.Contains(string(m.Blocks), "Closed by") {
		t.Errorf("poll not closed: %s", m.Blocks)
	}
	tw.idle()
}

func testWorldAgent(t *testing.T) {
	tw := newTestWorld(t)
	sock := tw.socket()
	ts := tw.w.Post(SelfID, CodeID, "", "what's the status of the PR?")
	tw.idle()
	th := tw.w.Thread(CodeID, ts)
	var reply *slack.Message
	for i := range th {
		if th[i].User == InkwellID {
			reply = &th[i]
		}
	}
	if reply == nil {
		t.Fatalf("Inkwell didn't answer: %+v", th)
	}
	if reply.StreamingState != "completed" || reply.BotID != InkwellBotID || !strings.Contains(string(reply.Blocks), "Thinking completed") {
		t.Errorf("final reply: %+v %s", reply, reply.Blocks)
	}
	types := sock.types()
	if types["ai_assistant_status"] < 2 || types["message/message_changed"] < 2 || types["ai_assistant_threads_suggested_prompts"] != 1 {
		t.Errorf("stream events: %v", types)
	}
	// a PR update moves CI and the agent session along
	tw.w.AgentProgress()
	tw.idle()
	if ci := tw.w.codeProp("ci_state"); ci == "" {
		t.Error("no ci_state")
	}
	if sock.types()["channel_updated"] == 0 {
		t.Error("no channel_updated")
	}
	diff := tw.call("client.codeChannels.getDiff", "channel_id", CodeID)["diff"].(map[string]any)
	if fs := diff["files"].([]any); len(fs) != 3 {
		t.Errorf("diff files: %v", fs)
	}
	if pr := tw.call("client.codeChannels.getPullRequest", "pr_url", DemoPRURL, "channel_id", CodeID); pr["pull_request"] == nil {
		t.Errorf("PR: %v", pr)
	}
}

func testWorldHuddle(t *testing.T) {
	tw := newTestWorld(t)
	sock := tw.socket()
	tw.w.RingHuddle("gordon")
	tw.idle() // 30 s at Speed 400: missed
	if h := tw.w.History("D0DEMOGORD"); h[0].User != "U0DEMOGORD" || tsBefore(h[0].TS, tw.w.startTS) {
		t.Errorf("no message after the missed ring: %+v", h[0])
	}
	if ty := sock.types(); ty["huddle_invite"] != 1 || ty["huddle_invite_cancel"] != 1 {
		t.Errorf("ring events: %v", ty)
	}
	n := len(tw.w.History("D0DEMOPRIY"))
	tw.w.RingHuddle("priya")
	inv := sock.wait(func(e map[string]any) bool { return e["type"] == "huddle_invite" && e["channel_id"] == "D0DEMOPRIY" })
	if inv == nil || inv["sender_user_id"] != "U0DEMOPRIY" || inv["call_id"] == "" {
		t.Fatalf("invite: %v", inv)
	}
	tw.call("rooms.inviteResponse", "channel_id", "D0DEMOPRIY", "room_id", inv["call_id"].(string), "response", "decline")
	tw.idle()
	if h := tw.w.History("D0DEMOPRIY"); len(h) != n+1 || h[0].User != "U0DEMOPRIY" {
		t.Errorf("no reply to the decline: %+v", h)
	}
	var out map[string]any
	err := tw.c.Call(context.Background(), "rooms.join", url.Values{"channel_id": {"D0DEMOGORD"}}, &out)
	if err == nil || !strings.Contains(err.Error(), "huddles_unavailable_in_demo") {
		t.Errorf("rooms.join: %v", err)
	}
	tw.idle()
}

func testWorldScenes(t *testing.T) {
	tw := newTestWorld(t)
	if len(tw.w.scripts.Scenes) == 0 || len(tw.w.scripts.Replies.Lines) == 0 {
		t.Fatal("no scripts loaded")
	}
	posted := 0
	for _, sc := range tw.w.scripts.Scenes[:min(3, len(tw.w.scripts.Scenes))] {
		tw.w.PlayScene(sc.ID)
	}
	tw.idle()
	for _, c := range tw.ws.Convs {
		for _, m := range tw.w.History(c.ID) {
			if tsBefore(tw.w.startTS, m.TS) {
				posted++
				if strings.Contains(m.Text, "{") && strings.Contains(m.Text, "}") {
					t.Errorf("unexpanded placeholder in %s: %q", c.ID, m.Text)
				}
			}
		}
	}
	if posted == 0 {
		t.Error("scenes posted nothing")
	}
	tw.w.SetStatus("U0DEMODALE", Status{Emoji: ":honey_pot:", Text: "Honey o'clock"})
	if u := tw.call("users.info", "user", "U0DEMODALE")["user"].(map[string]any); u["profile"].(map[string]any)["status_text"] != "Honey o'clock" {
		t.Errorf("status: %v", u)
	}
}

func testWorldAmbient(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Size{Users: 3})
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	now := time.Now()
	ws := testWorkspace(fs.URL, now)
	// Speed 3000: the first scene within ~7 ms, a huddle ring within
	// ~80 ms, polls and Inkwell's updates within ~50 ms
	w := newWorld(fs, ws, Options{Speed: 3000, Now: now, Seed: 3})
	w.Start(context.Background())
	deadline := time.Now().Add(3 * time.Second)
	live := func() (msgs int, polls int) {
		w.mu.Lock()
		defer w.mu.Unlock()
		for _, h := range w.hist {
			for _, m := range h {
				if tsBefore(w.startTS, m.TS) {
					msgs++
				}
			}
		}
		return msgs, len(w.polls)
	}
	for time.Now().Before(deadline) {
		if m, p := live(); m > 10 && p > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	t0 := time.Now()
	w.Stop()
	w.Stop() // twice is fine
	if d := time.Since(t0); d > time.Second {
		t.Errorf("Stop took %v", d)
	}
	if m, p := live(); m <= 10 || p == 0 {
		t.Errorf("ambient: %d live messages, %d polls", m, p)
	}
}

// testWorldBuilt runs the world on the real content (Build): every
// conversation serves, the cast answers, nothing is Fake Club's.
func testWorldBuilt(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Size{Users: 3})
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	now := time.Now()
	ws, err := Build(fs.URL, now)
	if err != nil || ws == nil {
		t.Skipf("Build: %v", err)
	}
	w := newWorld(fs, ws, Options{Speed: 400, Quiet: true, Now: now, Seed: 11, Logf: t.Logf})
	w.Start(context.Background())
	defer w.Stop()
	tw := &testWorld{t: t, fs: fs, ws: ws, w: w, c: slack.New(fs.Creds())}
	if a := tw.call("auth.test"); a["team"] != TeamName {
		t.Errorf("auth.test: %v", a)
	}
	for _, c := range ws.Convs {
		tw.call("conversations.info", "channel", c.ID)
		tw.call("conversations.history", "channel", c.ID, "limit", "50")
	}
	var counts slack.Counts
	if err := tw.c.Call(context.Background(), "client.counts", nil, &counts); err != nil {
		t.Fatal(err)
	}
	if n := len(counts.Channels) + len(counts.IMs) + len(counts.MPIMs); n != len(ws.Convs) {
		t.Errorf("client.counts: %d entries for %d conversations", n, len(ws.Convs))
	}
	tw.call("users.channelSections.list")
	tw.call("activity.feed", "types", activityAll)
	if len(w.scripts.Scenes) == 0 {
		t.Fatal("no scenes")
	}
	// every scene's speakers and channels resolve
	for _, sc := range w.scripts.Scenes {
		for _, st := range sc.Steps {
			if _, ok := w.person(st.Who); !ok && st.Who != "inkwell" {
				t.Errorf("scene %s: unknown speaker %q", sc.ID, st.Who)
			}
			if k := orStr(st.Channel, sc.Channel); k == "dm" {
				continue
			} else if id := w.bots.channelFor(k, ""); id == "" {
				t.Errorf("scene %s: unknown channel %q", sc.ID, k)
			} else {
				if _, ok := ws.Conv(id); !ok {
					t.Errorf("scene %s: channel %s isn't in the workspace", sc.ID, id)
				}
			}
		}
	}
	for h := range w.scripts.Replies.Lines {
		if _, ok := w.person(h); !ok {
			t.Errorf("replies: unknown person %q", h)
		}
	}
	ts := w.Post(SelfID, GeneralID, "", "hey everyone, who has the good stapler?")
	tw.idle()
	if th := w.Thread(GeneralID, ts); len(th) == 0 {
		t.Error("nobody answered in #general")
	}
	for _, id := range []string{"D0DEMOGORD", "D0DEMOINKW"} {
		w.Post(SelfID, id, "", "what's the status?")
	}
	tw.idle()
	if h := w.History("D0DEMOGORD"); h[0].User != "U0DEMOGORD" {
		t.Errorf("Gordon's DM: %+v", h[0])
	}
	if ts := w.PostPoll(LunchID); ts == "" {
		t.Error("no poll")
	}
	w.PostStandup(GeneralID)
	w.AgentProgress()
	w.RingHuddle("priya")
	tw.idle()
	for _, sc := range w.scripts.Scenes[:min(4, len(w.scripts.Scenes))] {
		w.PlayScene(sc.ID)
	}
	tw.idle()
}

const activityAll = "at_user,at_user_group,at_channel,at_everyone,keyword,thread_v2,message_reaction,bot_dm_bundle,dm,internal_channel_invite,channel"

const testBase = "http://127.0.0.1:41234/"

// buildNows are the clocks Build is checked against: a Monday morning
// (the first workday back is the previous Friday), a Saturday night and
// an early Wednesday, so the workday arithmetic and the clamp to "never
// in the future" are both exercised.
func buildNows() []time.Time {
	ny := location(branchTZ)
	return []time.Time{
		time.Date(2026, 11, 9, 10, 30, 0, 0, ny),
		time.Date(2026, 11, 14, 22, 5, 0, 0, ny),
		time.Date(2026, 7, 1, 6, 45, 0, 0, ny), // daylight saving time
	}
}

var (
	tsRE      = regexp.MustCompile(`^\d{10}\.\d{6}$`)
	userRefRE = regexp.MustCompile(`<@([UW][A-Z0-9]+)(?:\|[^>]*)?>`)
	chanRefRE = regexp.MustCompile(`<#([CDG][A-Z0-9]+)(?:\|[^>]*)?>`)
	emojiRE   = regexp.MustCompile(`:([a-z0-9_+'-]+):`)
)

func testBuild(t *testing.T) {
	for _, now := range buildNows() {
		ws, err := Build(testBase, now)
		if err != nil {
			t.Fatalf("Build(%v): %v", now, err)
		}
		checkWorkspace(t, ws, now)
	}
}

func testBuildDeterministic(t *testing.T) {
	now := buildNows()[0]
	a, err := Build(testBase, now)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Build(testBase, now)
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if !bytes.Equal(ja, jb) {
		t.Fatal("two Builds at the same now differ")
	}
}

func checkWorkspace(t *testing.T, ws *Workspace, now time.Time) {
	t.Helper()
	users := map[string]bool{}
	for _, u := range ws.Users {
		if users[u.ID] {
			t.Errorf("user %s twice", u.ID)
		}
		users[u.ID] = true
	}
	for _, id := range []string{SelfID, InkwellID, PulseID} {
		if !users[id] {
			t.Errorf("no user %s", id)
		}
	}
	if ws.Self.ID != SelfID {
		t.Errorf("Self is %q", ws.Self.ID)
	}
	convs := map[string]slack.Conversation{}
	for _, c := range ws.Convs {
		if _, dup := convs[c.ID]; dup {
			t.Errorf("conversation %s twice", c.ID)
		}
		convs[c.ID] = c
		if c.Created == 0 || c.ContextTeamID != TeamID {
			t.Errorf("%s: Created %d, ContextTeamID %q", c.ID, c.Created, c.ContextTeamID)
		}
		if c.IsIM {
			if !users[c.User] {
				t.Errorf("%s: IM with unknown %s", c.ID, c.User)
			}
			continue
		}
		if !users[c.Creator] {
			t.Errorf("%s: unknown creator %q", c.ID, c.Creator)
		}
		if c.NumMembers == 0 || !contains(c.Members, SelfID) {
			t.Errorf("%s: %d members, viewer included %v", c.ID, c.NumMembers, contains(c.Members, SelfID))
		}
		for _, m := range c.Members {
			if !users[m] {
				t.Errorf("%s: unknown member %s", c.ID, m)
			}
		}
		if c.Purpose == nil || c.Purpose.Value == "" {
			t.Errorf("%s: no purpose", c.ID)
		}
	}
	for _, id := range []string{GeneralID, RandomID, SalesID, PartyID, ITHelpID, WareID, LunchID, KudosID, SantaID, CodeID, GroupDMID} {
		if _, ok := convs[id]; !ok {
			t.Errorf("no conversation %s", id)
		}
	}
	if c := convs[CodeID]; len(c.Properties) == 0 || !json.Valid(c.Properties) {
		t.Error("the code channel has no properties")
	}

	seen := map[string]string{} // ts -> channel: unique across the workspace
	checkMsg := func(ch string, m slack.Message) {
		if !tsRE.MatchString(m.TS) {
			t.Errorf("%s: ts %q", ch, m.TS)
		}
		if prev, dup := seen[m.TS]; dup {
			t.Errorf("%s: ts %s also in %s", ch, m.TS, prev)
		}
		seen[m.TS] = ch
		if !tsLess(m.TS, fmt.Sprintf("%d.000000", now.Unix())) {
			t.Errorf("%s %s: in the future of %v", ch, m.TS, now)
		}
		if !users[m.User] {
			t.Errorf("%s %s: unknown author %q", ch, m.TS, m.User)
		}
		for _, r := range m.Reactions {
			if r.Count != len(r.Users) || r.Count == 0 {
				t.Errorf("%s %s: reaction %s count %d of %d", ch, m.TS, r.Name, r.Count, len(r.Users))
			}
			for _, u := range r.Users {
				if !users[u] {
					t.Errorf("%s %s: reaction by unknown %s", ch, m.TS, u)
				}
			}
		}
		for _, ref := range userRefRE.FindAllStringSubmatch(m.Text+string(m.Blocks), -1) {
			if !users[ref[1]] {
				t.Errorf("%s %s: mentions unknown %s", ch, m.TS, ref[1])
			}
		}
		for _, ref := range chanRefRE.FindAllStringSubmatch(m.Text, -1) {
			if _, ok := convs[ref[1]]; !ok {
				t.Errorf("%s %s: links unknown %s", ch, m.TS, ref[1])
			}
		}
		if strings.Contains(m.Text, "@") && regexp.MustCompile(`(^|\s)@[a-z]+\b`).MatchString(m.Text) {
			t.Errorf("%s %s: unresolved mention in %q", ch, m.TS, m.Text)
		}
		if len(m.Blocks) > 0 && !json.Valid(m.Blocks) {
			t.Errorf("%s %s: invalid blocks", ch, m.TS)
		}
		if m.BotID != "" && m.BotProfile == nil {
			t.Errorf("%s %s: a bot message without bot_profile", ch, m.TS)
		}
	}
	for _, c := range ws.Convs {
		h := ws.History[c.ID]
		if len(h) == 0 {
			t.Errorf("%s: no history", c.ID)
			continue
		}
		for i, m := range h {
			checkMsg(c.ID, m)
			if i > 0 && !tsLess(m.TS, h[i-1].TS) {
				t.Errorf("%s: history not newest first at %s", c.ID, m.TS)
			}
			if m.ThreadTS != "" && m.ThreadTS != m.TS {
				t.Errorf("%s %s: a reply in the history", c.ID, m.TS)
			}
			replies := ws.Replies[c.ID][m.TS]
			if m.ReplyCount != len(replies) {
				t.Errorf("%s %s: ReplyCount %d, %d replies", c.ID, m.TS, m.ReplyCount, len(replies))
			}
			if len(replies) == 0 {
				continue
			}
			if m.LatestReply != replies[len(replies)-1].TS {
				t.Errorf("%s %s: LatestReply %s", c.ID, m.TS, m.LatestReply)
			}
			authors := map[string]bool{}
			prev := m.TS
			for _, r := range replies {
				checkMsg(c.ID, r)
				authors[r.User] = true
				if r.ThreadTS != m.TS || !tsLess(prev, r.TS) {
					t.Errorf("%s %s: reply %s out of order or thread", c.ID, m.TS, r.TS)
				}
				prev = r.TS
			}
			if len(authors) != len(m.ReplyUsers) {
				t.Errorf("%s %s: ReplyUsers %v", c.ID, m.TS, m.ReplyUsers)
			}
		}
	}
	for ch, threads := range ws.Replies {
		for ts := range threads {
			found := false
			for _, m := range ws.History[ch] {
				found = found || m.TS == ts
			}
			if !found {
				t.Errorf("%s: replies to missing parent %s", ch, ts)
			}
		}
	}

	// pins, read states, sections
	for ch, pins := range ws.Pins {
		for _, ts := range pins {
			if _, ok := seen[ts]; !ok || seen[ts] != ch {
				t.Errorf("%s: pin of missing %s", ch, ts)
			}
		}
	}
	for _, c := range ws.Convs {
		u := ws.Unread[c.ID]
		h := ws.History[c.ID]
		var unread []slack.Message
		for _, m := range h {
			if u.LastRead != "" && tsLess(u.LastRead, m.TS) {
				unread = append(unread, m)
			}
		}
		mentions := 0
		for _, m := range unread {
			if m.User == SelfID {
				t.Errorf("%s: the viewer's own %s is unread", c.ID, m.TS)
			}
			if c.IsIM || strings.Contains(m.Text, "<@"+SelfID+">") || strings.Contains(m.Text, "<!channel>") || strings.Contains(m.Text, "<!here>") {
				mentions++
			}
		}
		if u.Mentions > mentions {
			t.Errorf("%s: %d mentions, only %d unread messages mention the viewer", c.ID, u.Mentions, mentions)
		}
	}
	if ws.Unread[GeneralID].Mentions == 0 || len(ws.History[GeneralID]) == 0 {
		t.Error("#general should start with an unread mention")
	}
	if len(ws.Sections) < 4 {
		t.Errorf("%d sections", len(ws.Sections))
	}
	secIDs := map[string]bool{}
	for _, s := range ws.Sections {
		if secIDs[s.ID] || !strings.HasPrefix(s.ID, "L0DEMO") {
			t.Errorf("section id %q", s.ID)
		}
		secIDs[s.ID] = true
		for _, ch := range s.Channels {
			if _, ok := convs[ch]; !ok {
				t.Errorf("section %s: unknown %s", s.ID, ch)
			}
		}
	}

	// files: canvases and lists shared are in the workspace
	canv, lst := map[string]bool{}, map[string]bool{}
	for _, c := range ws.Canvases {
		canv[c.ID] = len(c.Doc.Blocks) > 0
	}
	for _, l := range ws.Lists {
		lst[l.ID] = len(l.Records) > 0
	}
	for _, id := range []string{PartyCanvasID, PlanCanvasID} {
		if !canv[id] {
			t.Errorf("canvas %s missing or empty", id)
		}
	}
	if !lst[RestockListID] {
		t.Errorf("list %s missing or empty", RestockListID)
	}
	eachMsg(ws, func(ch string, m slack.Message) {
		for _, f := range m.Files {
			switch f.Mode {
			case "quip":
				if !canv[f.ID] || f.Title == "" {
					t.Errorf("%s: shared canvas %s unknown or untitled", ch, f.ID)
				}
			case "list":
				if !lst[f.ID] || f.Title == "" {
					t.Errorf("%s: shared list %s unknown or untitled", ch, f.ID)
				}
			}
		}
	})
	if len(ws.Scheduled) == 0 || !ws.Scheduled[0].At.After(now) || !json.Valid(ws.Scheduled[0].Blocks) {
		t.Errorf("scheduled: %+v", ws.Scheduled)
	}
	if len(ws.Bots) != 2 {
		t.Errorf("%d bots", len(ws.Bots))
	}
	// Slack Connect: the shared channel has Papertrail Freight's people,
	// who are in no other channel
	sc := convs[ConnectID]
	ext := 0
	for _, m := range sc.Members {
		if u, _ := ws.UserByID(m); u.TeamID == PartnerTeamID {
			ext++
		}
	}
	if !sc.IsExtShared || ext < 2 || len(sc.ConnectedTeamIDs) == 0 || sc.ConnectedTeamIDs[0] != PartnerTeamID {
		t.Errorf("Slack Connect channel: ext_shared %v, %d external members, connected %v", sc.IsExtShared, ext, sc.ConnectedTeamIDs)
	}
	for _, c := range ws.Convs {
		if c.ID == ConnectID {
			continue
		}
		for _, m := range c.Members {
			if u, _ := ws.UserByID(m); u.TeamID == PartnerTeamID {
				t.Errorf("%s: external member %s outside the shared channel", c.ID, m)
			}
		}
	}
	// the org's user groups: members are people, the viewer is in some
	mine := 0
	for _, g := range ws.Usergroups {
		if g.Group.ID == "" || g.Group.Handle == "" || len(g.Members) == 0 {
			t.Errorf("user group %+v", g.Group)
		}
		for _, m := range g.Members {
			if !users[m] {
				t.Errorf("user group %s: unknown member %s", g.Group.Handle, m)
			}
			if m == SelfID {
				mine++
			}
		}
	}
	if len(ws.Usergroups) < 4 || mine < 2 {
		t.Errorf("%d user groups, the viewer in %d", len(ws.Usergroups), mine)
	}
	// the unfurls carry a picture
	unfurls := 0
	eachMsg(ws, func(_ string, m slack.Message) {
		for _, a := range m.Attachments {
			if a.FromURL != "" && a.ImageURL != "" {
				unfurls++
			}
		}
	})
	if unfurls < 2 {
		t.Errorf("%d unfurls with a picture", unfurls)
	}
}

func eachMsg(ws *Workspace, f func(ch string, m slack.Message)) {
	for ch, h := range ws.History {
		for _, m := range h {
			f(ch, m)
		}
	}
	for ch, th := range ws.Replies {
		for _, rs := range th {
			for _, m := range rs {
				f(ch, m)
			}
		}
	}
}

// imageURLs is every image URL the workspace hands out.
func imageURLs(ws *Workspace) []string {
	set := map[string]bool{}
	add := func(ss ...string) {
		for _, s := range ss {
			if s != "" {
				set[s] = true
			}
		}
	}
	for _, u := range ws.Users {
		p := u.Profile
		add(p.Image24, p.Image32, p.Image48, p.Image72, p.Image192, p.Image512, p.ImageOriginal)
	}
	for _, b := range ws.Bots {
		for _, u := range b.Icons {
			add(u)
		}
	}
	for _, u := range ws.Emoji {
		if !strings.HasPrefix(u, "alias:") {
			add(u)
		}
	}
	eachMsg(ws, func(_ string, m slack.Message) {
		if bp := m.BotProfile; bp != nil {
			add(bp.Icons.Image36, bp.Icons.Image48, bp.Icons.Image72)
		}
		for _, f := range m.Files {
			if f.Mimetype == "image/png" {
				add(f.URLPrivate, f.Thumb360, f.Thumb480, f.Thumb720, f.Thumb1024)
			}
			add(f.ThumbPDF)
		}
		for _, a := range m.Attachments { // the unfurls
			add(a.ImageURL, a.ServiceIcon)
		}
	})
	for _, px := range []string{"34", "44", "68", "88", "102", "132", "230"} {
		add(testBase+"img/"+imgTeam+px+".png", testBase+"img/"+imgPartner+px+".png")
	}
	var out []string
	for u := range set {
		out = append(out, u)
	}
	sort.Strings(out)
	return out
}

func testBuildImages(t *testing.T) {
	ws, err := Build(testBase, buildNows()[0])
	if err != nil {
		t.Fatal(err)
	}
	urls := imageURLs(ws)
	var mu sync.Mutex
	var bad []string
	work := make(chan string)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for u := range work {
				if !strings.HasPrefix(u, testBase+"img/") {
					mu.Lock()
					bad = append(bad, u+" (not on the fake)")
					mu.Unlock()
					continue
				}
				b, typ, ok := Image(strings.TrimPrefix(u, testBase+"img/"))
				if !ok || typ != "image/png" || !bytes.HasPrefix(b, []byte("\x89PNG")) {
					mu.Lock()
					bad = append(bad, u)
					mu.Unlock()
				}
			}
		}()
	}
	for _, u := range urls {
		work <- u
	}
	close(work)
	wg.Wait()
	for _, u := range bad {
		t.Errorf("not served: %s", u)
	}
	t.Logf("%d image URLs", len(urls))
}

// testBuildEmoji checks every emoji the workspace uses is either custom or
// a standard one StandardEmoji draws.
func testBuildEmoji(t *testing.T) {
	ws, err := Build(testBase, buildNows()[0])
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	scan := func(s string) {
		for _, m := range emojiRE.FindAllStringSubmatch(s, -1) {
			used[m[1]] = true
		}
	}
	eachMsg(ws, func(_ string, m slack.Message) {
		for _, r := range m.Reactions {
			used[r.Name] = true
		}
		scan(m.Text)
		var blocks any
		_ = json.Unmarshal(m.Blocks, &blocks)
		walkEmoji(blocks, used)
	})
	for _, p := range ws.People {
		scan(p.Status.Emoji)
		for _, s := range p.Statuses {
			scan(s.Emoji)
		}
	}
	for _, s := range ws.Sections {
		scan(s.Emoji)
	}
	drawn := map[string]bool{}
	for _, n := range standardDrawn {
		drawn[n] = true
	}
	var plain []string
	for name := range used {
		if strings.HasPrefix(name, "skin-tone-") {
			continue
		}
		if _, ok := ws.Emoji[name]; ok {
			continue
		}
		u, ok := emoji.StandardURL(name, "", "")
		if !ok {
			t.Errorf(":%s: is neither custom nor standard", name)
			continue
		}
		b, ok := StandardEmoji(u)
		if !ok || !bytes.HasPrefix(b, []byte("\x89PNG")) {
			t.Errorf(":%s: (%s) not drawn", name, u)
		}
		if _, _, ok := emoji.Standard(name); ok && !drawn[name] {
			plain = append(plain, name)
		}
	}
	sort.Strings(plain)
	if len(plain) > 0 {
		t.Logf("standard emoji drawn as the fallback face: %v", plain)
	}
	// a skin tone and an unknown codepoint still draw
	for _, raw := range []string{emoji.CDN + "apple-medium/1f44d-1f3fd.png", emoji.CDN + "apple-medium/1fae8.png"} {
		if b, ok := StandardEmoji(raw); !ok || len(b) == 0 {
			t.Errorf("StandardEmoji(%s) failed", raw)
		}
	}
}

func walkEmoji(v any, used map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		if x["type"] == "emoji" {
			if n, ok := x["name"].(string); ok {
				used[n] = true
			}
		}
		for _, c := range x {
			walkEmoji(c, used)
		}
	case []any:
		for _, c := range x {
			walkEmoji(c, used)
		}
	case string: // mrkdwn in sections and context blocks
		for _, m := range emojiRE.FindAllStringSubmatch(x, -1) {
			used[m[1]] = true
		}
	}
}

// testBuildOriginal keeps the demo its own: none of a certain sitcom paper
// company's names appear in the data.
func testBuildOriginal(t *testing.T) {
	deny := []string{"dunder", "mifflin", "scranton", "schrute", "michael scott", "dwight", "jim halpert", "halpert",
		"pam beesly", "beesly", "sabre", "stamford", "kevin malone", "angela martin", "creed", "toby flenderson",
		"ryan howard", "andy bernard", "stanley hudson", "phyllis", "kelly kapoor", "oscar martinez", "meredith palmer",
		"darryl", "jan levinson", "bears, beets", "beet farm", "that's what she said", "dundie"}
	// every data file, the bots' scripts included
	data := os.DirFS("data")
	err := fs.WalkDir(data, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := fs.ReadFile(data, p)
		low := strings.ToLower(string(b))
		for _, w := range deny {
			if strings.Contains(low, w) {
				t.Errorf("%s mentions %q", p, w)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A demo session refuses any host that isn't the loopback fake: demo
// credentials for another host don't make a client, and once the process
// is locked (clack demo locks it first thing) every transport refuses
// every other host, whatever the URL, with or without credentials. No
// request in this test leaves the machine: the lock comes first.
func TestDemoRefusesNonLoopbackHosts(t *testing.T) {
	LockNetwork()
	if !tlsfp.IsLoopbackOnly() {
		t.Fatal("LockNetwork didn't turn loopback-only mode on")
	}
	for _, u := range []string{"https://slack.com/", "https://hackclub.slack.com/", "https://app.slack.com/",
		"https://hackclub.enterprise.slack.com/", "http://10.0.0.1/", "http://192.168.1.1:8080/", "http://example.com/",
		"http://127.0.0.1.nip.io/", "http://user@127.0.0.1/", "ftp://127.0.0.1/", "", "127.0.0.1"} {
		if _, err := NewClient(slack.Creds{Token: "xoxc-x", TeamURL: u}); err == nil {
			t.Errorf("NewClient accepted team URL %q", u)
		}
		if _, err := NewClient(slack.Creds{Token: "xoxc-x", TeamURL: "http://127.0.0.1:1/", EnterpriseURL: u}); err == nil && u != "" {
			t.Errorf("NewClient accepted enterprise URL %q", u)
		}
	}

	s, err := Start(Options{Quiet: true, Speed: 50, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	cr := s.Creds()
	for _, u := range []string{cr.TeamURL, cr.EnterpriseURL} {
		if err := CheckLoopback(u); err != nil {
			t.Fatalf("the session's own credentials: %v", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := s.NewClient()
	if err != nil {
		t.Fatal(err)
	}
	var who struct {
		Team   string `json:"team"`
		UserID string `json:"user_id"`
	}
	if err := c.Call(ctx, "auth.test", nil, &who); err != nil || who.UserID != SelfID || who.Team != TeamName {
		t.Fatalf("auth.test on the fake: %+v %v", who, err)
	}

	refused := func(what string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s: went through", what)
		} else if !strings.Contains(err.Error(), "non-loopback") {
			t.Errorf("%s: %v, want the loopback guard's refusal", what, err)
		}
	}
	// a Slack client pointed at real Slack (as a bug might build one)
	real := slack.New(slack.Creds{Token: "xoxc-x", Cookie: "xoxd-x", TeamURL: "https://slack.com/"})
	refused("slack client to slack.com", real.Call(ctx, "auth.test", nil, nil))
	// the credential-free public client (CDN, image proxy)
	_, err = slack.PublicHTTP.Get("https://a.slack-edge.com/production-standard-emoji-assets/16.0/apple-large/1f600.png")
	refused("slack.PublicHTTP", err)
	// tlsfp's mixed client (plugins, themes, the update check, ring sounds)
	_, err = tlsfp.Client.Get("https://slack.com/api/api.test")
	refused("tlsfp.Client to Slack", err)
	_, err = tlsfp.Client.Get("https://example.com/")
	refused("tlsfp.Client elsewhere", err)
	// Go's default client (anything else)
	_, err = http.Get("http://93.184.216.34/")
	refused("http.DefaultClient", err)

	// the session's image fetcher: the fake and locally drawn standard
	// emoji only, never the CDN or anything else
	u, ok := emoji.StandardURL("smile", "apple", "large")
	if !ok {
		t.Fatal("no standard URL for smile")
	}
	if b, err := s.Fetch(ctx, u); err != nil || len(b) == 0 {
		t.Errorf("standard emoji drawn locally: %d bytes, %v", len(b), err)
	}
	// Slack's static images (huddle backgrounds, Slackbot) are drawn, not fetched
	if b, err := s.Fetch(ctx, "https://a.slack-edge.com/bv1-13-br/slackbot_72-5b8ea22.png"); err != nil || len(b) == 0 {
		t.Errorf("Slack's static image drawn locally: %d bytes, %v", len(b), err)
	}
	if _, err := s.Fetch(ctx, "https://example.com/cat.png"); err == nil {
		t.Error("Fetch fetched a non-demo URL")
	}
	if b, err := s.Fetch(ctx, s.FS.URL+"img/demo/team/88.png"); err != nil || len(b) == 0 {
		t.Errorf("the team icon from the fake: %d bytes, %v", len(b), err)
	}
	// and the session still works after all that
	if err := c.Call(ctx, "auth.test", nil, &who); err != nil {
		t.Fatalf("auth.test after the refusals: %v", err)
	}
}

// TestEmojiSheet draws the first 480 standard emoji (the picker's order)
// as the demo shows them, into one sheet (CLACK_DEMO_SHOTS only), and
// checks every one draws.
func TestEmojiSheet(t *testing.T) {
	list := emoji.StandardList()
	if len(list) > 480 {
		list = list[:480]
	}
	const px, cols = 48, 24
	rows := (len(list) + cols - 1) / cols
	sheet := image.NewRGBA(image.Rect(0, 0, cols*(px+4), rows*(px+4)))
	draw.Draw(sheet, sheet.Bounds(), image.White, image.Point{}, draw.Src)
	for i, e := range list {
		u, ok := emoji.StandardURL(e.Names[0], "google", "large")
		if !ok {
			continue
		}
		b, ok := StandardEmoji(strings.Replace(u, ".png", "@2x.png", 1))
		if !ok {
			b, ok = StandardEmoji(u)
		}
		if !ok {
			t.Errorf("%s: not drawn", e.Names[0])
			continue
		}
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%s: %v", e.Names[0], err)
		}
		x, y := (i%cols)*(px+4), (i/cols)*(px+4)
		r := image.Rect(x, y, x+px, y+px)
		// nearest-neighbour down to px (the drawings are 64px)
		ib := img.Bounds()
		for yy := 0; yy < px; yy++ {
			for xx := 0; xx < px; xx++ {
				sheet.Set(r.Min.X+xx, r.Min.Y+yy, img.At(ib.Min.X+xx*ib.Dx()/px, ib.Min.Y+yy*ib.Dy()/px))
			}
		}
	}
	dir := os.Getenv("CLACK_DEMO_SHOTS")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, "demo-emoji-sheet.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, sheet); err != nil {
		t.Fatal(err)
	}
}
