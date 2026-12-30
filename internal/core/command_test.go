package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// The whole flow against fakeslack's Deploy Bot: /ticket opens the app's
// modal (view_opened for our token), the app's views.update follows,
// /ticket status replies through response_url, and the failures map to
// Slack's errors.
func TestTicketCommandFakeslack(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Gallery)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	a := New(slack.New(fs.Creds()), store.New(""))
	fs.Emit = func(ev map[string]any) {
		b, _ := json.Marshal(ev)
		typ, _ := ev["type"].(string)
		a.Inject(slack.Event{Type: typ, Raw: b})
	}
	ix := a.Interactive()
	ch, stop := ix.Subscribe()
	defer stop()
	ctx := context.Background()
	cmds, err := a.Commands(ctx, "tick")
	if err != nil || len(cmds) != 1 || cmds[0].AppID != fakeslack.AppAppID {
		t.Fatalf("commands.list: %+v %v", cmds, err)
	}
	gal := fakeslack.BlockKitGalleryID
	if _, err := a.Command(ctx, CommandOpts{Channel: gal, Command: fakeslack.TicketCommand, Text: "anchor"}); err != nil {
		t.Fatal(err)
	}
	ev := nextView(t, ch, "opened")
	if ev.View.ID != fakeslack.SurfTicketView {
		t.Fatalf("opened: %+v", ev.View)
	}
	ev = nextView(t, ch, "updated")
	if !strings.Contains(string(ev.View.Blocks), `"initial_value":"anchor"`) {
		t.Errorf("views.update: %s", ev.View.Blocks)
	}
	calls := fs.CommandApp().Snapshot()
	if len(calls) != 1 || !strings.HasPrefix(calls[0].Get("client_token"), "web-") || calls[0].Get("disp") != fakeslack.TicketCommand {
		t.Errorf("chat.command: %v", calls)
	}

	if _, err := a.Command(ctx, CommandOpts{Channel: gal, Command: fakeslack.TicketCommand, Text: "status"}); err != nil {
		t.Fatal(err)
	}
	if ev = nextView(t, ch, "ephemeral"); ev.Channel != gal || !ix.Ephemeral(gal, ev.TS) {
		t.Errorf("response_url ephemeral: %+v", ev)
	}

	_, err = a.Command(ctx, CommandOpts{Channel: gal, Command: fakeslack.TicketCommand, Text: "timeout"})
	if got := CommandFailureText(err, "/ticket"); !strings.Contains(got, "the app did not respond") {
		t.Errorf("timeout: %q (%v)", got, err)
	}
	_, err = a.Command(ctx, CommandOpts{Channel: gal, Command: "/nope"})
	if got := CommandFailureText(err, "/nope"); !strings.Contains(got, "is not a valid command") {
		t.Errorf("unknown: %q (%v)", got, err)
	}
}

// slashLocalApp is testApp with the channels and people /open and /msg
// are tried on (member-shaped ids: getMemberById takes only those).
func slashLocalApp(t *testing.T) (*App, *fakeSlack) {
	t.Helper()
	a, f := testApp(t)
	a.S.PutUsers([]slack.User{{ID: "U0BOBBY0001", Name: "bobby"}, {ID: "U0GONE00001", Name: "gone", Deleted: true},
		// one per API error case: the client answers an identical retry of
		// a failed call with that failure (slack-client backoff)
		{ID: "U0CODE00001", Name: "code1"}, {ID: "U0CODE00002", Name: "code2"}, {ID: "U0CODE00003", Name: "code3"}})
	for _, c := range []slack.Conversation{
		{ID: "C0GENERAL1", Name: "general", IsChannel: true, IsMember: true},
		{ID: "C0RANDOM01", Name: "random", IsChannel: true},
		{ID: "C0RANDOM02", Name: "random-two", IsChannel: true},   // joins that fail (C0RANDOM01 gets joined), one
		{ID: "C0RANDOM03", Name: "random-three", IsChannel: true}, // request each: a failed call's retry gets its failure
		{ID: "C0OLDNEWS1", Name: "old-news", IsChannel: true, IsMember: true, IsArchived: true},
		{ID: "G0OLDSECR1", Name: "old-secrets", IsChannel: true, IsPrivate: true, IsMember: true, IsArchived: true},
		{ID: "C0OTHERWS1", Name: "elsewhere", IsChannel: true, ContextTeamID: "T0OTHERWS1"},
	} {
		a.S.PutConv(c)
	}
	f.reply["conversations.open"] = `{"ok":true,"channel":{"id":"D0BOBBY001","is_im":true,"user":"U0BOBBY0001"}}`
	f.reply["conversations.join"] = `{"ok":true,"channel":{"id":"C0RANDOM01","name":"random","is_channel":true,"is_member":true}}`
	f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"C0RANDOM01","name":"random","is_channel":true,"is_member":true}}`
	f.reply["users.info"] = `{"ok":true,"user":{"id":"U0BOBBY0001","name":"bobby"}}`
	f.reply["info"] = `{"ok":true,"allowed":["CREATE_PUBLIC_CHANNEL"],"allowed_per_team":{}}` // edge permissions/info
	return a, f
}

func mention(id string) []CommandParam { return []CommandParam{{Type: "mention", Value: id}} }

// isSlashCommandEnabled (P+cE mE) as CheckCommand ports it
// (slash_enabled.go), against the rules of web client 66e72b57ade1.

// allow answers edge permissions/info (the fake's "info") with perms.
func allow(f *fakeSlack, perms ...string) {
	b, _ := json.Marshal(map[string]any{"ok": true, "allowed": perms})
	f.mu.Lock()
	f.reply["info"] = string(b)
	f.mu.Unlock()
}

func check(a *App, ch, cmd, ts string) error {
	o := CommandOpts{Channel: ch, Command: cmd, ThreadTS: ts}
	return a.CheckCommand(context.Background(), &o)
}

func isKind(err error, kind string) bool {
	var ce *CommandError
	return errors.As(err, &ce) && ce.Kind == kind
}

// The fixes' API the tests call: one place for the red tree to stand in
// for (red-evidence-branch).

// topicOpts is /topic's options with the composer's cleaned topic.
func topicOpts(ch, text, submit string) CommandOpts {
	return CommandOpts{Channel: ch, Command: "/topic", Disp: "/topic", Text: text, Submit: submit, Params: []CommandParam{}}
}

// Slack's local /invite (invite_command.go): in a channel it never sends
// chat.command. One person: conversations.invite {channel, users}; a
// user group: {channel, subteams}; several under invite_slash_command_multi,
// each invited and the failures joined (all failed: the command's
// feedback; some: Slackbot's message); without multi only the first; a
// private channel's people go to the invite modal; the permission texts;
// nobody named opens the invite modal; the Channel Expert's text; a DM
// keeps chat.command.

func inviteCmdApp(t *testing.T) (*App, *fakeSlack) {
	a, f := testApp(t)
	a.S.PutConv(slack.Conversation{ID: "C2", Name: "eng", IsChannel: true, IsMember: true})
	a.S.PutConv(slack.Conversation{ID: "G3", Name: "secret", IsChannel: true, IsPrivate: true, IsMember: true})
	f.reply["chat.command"] = `{"ok":true}`
	f.reply["conversations.invite"] = `{"ok":true}`
	f.reply["permissions.info"] = `{"ok":true,"allowed":["INVITE_TO_CHANNEL","INVITE_EXTERNAL_TO_CHANNEL"]}`
	// member-shaped ids: the parsed args' mentions are classified as Slack
	// does (kflk looksLikeMemberId, emAa looksLikeUserGroupId)
	a.S.PutUsers([]slack.User{
		{ID: invAlice, Name: "alice", Profile: slack.Profile{DisplayName: "Alice"}},
		{ID: invBob, Name: "bob", Profile: slack.Profile{RealName: "Bob B"}},
	})
	a.S.TeamName = "Hack Club"
	a.SetExperimentGroup("invite_slash_command_in_threads", "on")
	return a, f
}

const (
	invAlice = "U0ALICE0001"
	invBob   = "U0BOB000002"
	invGroup = "S0ENG000001"
)

func countCalls(f *fakeSlack, method string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == method {
			n++
		}
	}
	return n
}

func feedbackOf(err error) string {
	var ce *CommandError
	if errors.As(err, &ce) && ce.Kind == CmdCustom {
		return ce.Feedback
	}
	return ""
}

func TestCommand(t *testing.T) {
	// chat.command carries Slack's chatCommandApi fields, the client_token
	// among them, and the modal the app opens with that token is ours.
	t.Run("SendsClientToken", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["chat.command"] = `{"ok":true}`
		ix := a.Interactive()
		ch, stop := ix.Subscribe()
		defer stop()
		if _, err := a.Command(context.Background(), CommandOpts{Channel: "C1", Command: "/se", Text: "anchor", ThreadTS: "1.0", AppID: "A9"}); err != nil {
			t.Fatal(err)
		}
		p := f.last("chat.command")
		tok := p.Get("client_token")
		if p.Get("command") != "/se" || p.Get("disp") != "/se" || p.Get("text") != "anchor" || p.Get("channel") != "C1" ||
			p.Get("thread_ts") != "1.0" || p.Get("app_id") != "A9" || !strings.HasPrefix(tok, "web-") {
			t.Fatalf("chat.command params: %v", p)
		}
		ix.handle(rtm("view_opened", map[string]any{"view_id": "VS", "view_type": "modal", "client_token": tok, "timeout_range": 10000,
			"view": map[string]any{"id": "VS", "type": "modal", "title": map[string]any{"type": "plain_text", "text": "Anchor"}, "blocks": []any{}}}))
		if ev := nextView(t, ch, "opened"); ev.View.ID != "VS" || ev.ClientToken != tok {
			t.Errorf("opened: %+v", ev)
		}
	})

	// executeCommand's error classes and handleSlashCommand's Slackbot text.
	t.Run("FailureText", func(t *testing.T) {
		a, f := testApp(t)
		cases := []struct{ reply, want string }{
			{`{"ok":false,"error":"unknown_command"}`, "*/nope* is not a valid command. In Slack, all messages that start with the \"/\" character are interpreted as commands.\n\nIf you are trying to send a message and not run a command, try preceding the \"/\" with an empty space."},
			{`{"ok":false,"error":"restricted_action"}`, "*/nope* failed because you are not allowed to perform that action. Talk to your Workspace Owner."},
			{`{"ok":false,"error":"restricted_in_threads"}`, "*/nope* is not supported in threads. Sorry!"},
			{`{"ok":false,"error":"dlp_user_warning"}`, "This message may include sensitive info that your admins don\u2019t want shared. Make sure everything looks okay before sending."},
			{`{"ok":false,"error":"dispatch_failed"}`, "*/nope* failed because the app did not respond. Please try again or contact the app developer."},
			{`{"ok":false,"error":"invalid_arguments"}`, "*/nope* failed with the error \"invalid_arguments\""},
			{`{"ok":false,"error":"oops","silence_error":true}`, ""},
		}
		for _, c := range cases {
			f.reply["chat.command"] = c.reply
			_, err := a.Command(context.Background(), CommandOpts{Channel: "C1", Command: "/nope"})
			if err == nil {
				t.Fatalf("%s: no error", c.reply)
			}
			if got := CommandFailureText(err, "/nope"); got != c.want {
				t.Errorf("%s:\n got %q\nwant %q", c.reply, got, c.want)
			}
		}
		if got := CommandFailureText(&CommandError{Command: "/x", Kind: CmdUnknownAPIError}, "/x"); got != "*/x* failed with an unknown error." {
			t.Errorf("no feedback: %q", got)
		}
	})

	// Command feedback is Slackbot's temporary ephemeral; the next command
	// removes it.
	t.Run("FeedbackReplaced", func(t *testing.T) {
		a, _ := testApp(t)
		ix := a.Interactive()
		ts := a.CommandFeedback("C1", "", "first")
		if !ix.Ephemeral("C1", ts) {
			t.Fatal("feedback isn't ephemeral")
		}
		tts := a.CommandFeedback("C1", "9.0", "in the thread")
		a.ClearCommandFeedback(false)
		if ix.Ephemeral("C1", ts) {
			t.Error("channel feedback survived the next command")
		}
		if !ix.Ephemeral("C1", tts) {
			t.Error("a channel command removed the thread's feedback")
		}
		a.ClearCommandFeedback(true)
		if ix.Ephemeral("C1", tts) {
			t.Error("thread feedback survived the next thread command")
		}
	})

	// executeCommand (boot-render 5dbN) calls chatCommandApi with the
	// arguments' blocks and no text, so chat.command never carries the plain
	// words: the server reads mentions from the blocks. With no arguments it
	// sends neither. Callers that only have text (a plugin's command, the local
	// /invite's fallback) still send it.
	t.Run("SendsBlocksLikeSlack", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["chat.command"] = `{"ok":true}`
		blocks := json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"me "},{"type":"user","user_id":"U082DRXPMF1"},{"type":"text","text":" do that"}]}]}]`)
		ctx := context.Background()

		if _, err := a.Command(ctx, CommandOpts{Channel: "C1", Command: "/remind", Text: "me @karim do that", Blocks: blocks}); err != nil {
			t.Fatal(err)
		}
		p := f.last("chat.command")
		if p.Has("text") {
			t.Errorf("chat.command sent text %q with its blocks; Slack sends blocks only, and the plain words let the server match \"@karim\" to someone else", p.Get("text"))
		}
		if p.Get("blocks") != string(blocks) {
			t.Errorf("chat.command blocks = %q, want %s", p.Get("blocks"), blocks)
		}

		if _, err := a.Command(ctx, CommandOpts{Channel: "C1", Command: "/giphy"}); err != nil {
			t.Fatal(err)
		}
		if p := f.last("chat.command"); p.Has("text") || p.Has("blocks") {
			t.Errorf("a command with no arguments sent %v; Slack sends neither text nor blocks", p)
		}

		if _, err := a.Command(ctx, CommandOpts{Channel: "C1", Command: "/se", Text: "<@U1> anchor"}); err != nil {
			t.Fatal(err)
		}
		if p := f.last("chat.command"); p.Get("text") != "<@U1> anchor" || p.Has("blocks") {
			t.Errorf("a text-only caller sent %v", p)
		}
	})

	// isSlashCommandEnabled's thread rule (yX/v): in a thread a known command
	// runs only when allowed there; /invite needs invite_slash_command_in_threads;
	// is_runnable_from_thread commands always run. Refused ones fail locally
	// with UNSUPPORTED_IN_THREAD, before chat.command.
	t.Run("sInThreads", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["chat.command"] = `{"ok":true}`
		a.mu.Lock()
		a.cmdCache = []slack.Command{{Name: "/invite"}, {Name: "/poll", RunnableFromThread: true}, {Name: "/deploy"}, {Name: "/remind"}}
		a.mu.Unlock()
		run := func(cmd, ts string) error {
			_, err := a.Command(context.Background(), CommandOpts{Channel: "C1", Command: cmd, ThreadTS: ts})
			return err
		}
		unsupported := func(err error) bool {
			var ce *CommandError
			return errors.As(err, &ce) && ce.Kind == CmdUnsupportedInThread
		}
		for _, g := range []string{"off", ""} {
			a.SetExperimentGroup("invite_slash_command_in_threads", g)
			if err := run("/invite", "1.0"); !unsupported(err) {
				t.Errorf("group %q: /invite in a thread: %v", g, err)
			}
		}
		a.SetExperimentGroup("invite_slash_command_in_threads", "on")
		if err := run("/invite", "1.0"); unsupported(err) { // runs (locally in a channel: invite_command.go)
			t.Errorf("on: /invite in a thread: %v", err)
		}
		if err := run("/poll", "1.0"); err != nil {
			t.Errorf("a runnable-from-thread command: %v", err)
		}
		if err := run("/remind", "1.0"); err != nil {
			t.Errorf("an allowed command: %v", err)
		}
		if err := run("/deploy", "1.0"); !unsupported(err) {
			t.Errorf("/deploy in a thread: %v", err)
		}
		if err := run("/deploy", ""); err != nil {
			t.Errorf("/deploy in the channel: %v", err)
		}
		if got := CommandFailureText(&CommandError{Command: "/deploy", Kind: CmdUnsupportedInThread}, "/deploy"); got != "*/deploy* is not supported in threads. Sorry!" {
			t.Errorf("feedback %q", got)
		}
	})

	// chatCommandApi's command is the matched command's name (the typed word,
	// lowercased, when none matches) and disp the word as typed;
	// is_match_for_command reads a full-width slash as "/" and the command's
	// aliases and canonical name too.
	t.Run("NameAndDisp", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["chat.command"] = `{"ok":true}`
		a.mu.Lock()
		a.cmdCache = []slack.Command{{Name: "/remind", Type: "core"}, {Name: "/giphy", Aliases: []string{"/gif"}}}
		a.mu.Unlock()
		ctx := context.Background()
		for _, c := range []struct{ cmd, disp, want string }{
			{"/remind", "/Remind", "/remind"},
			{"／remind", "／remind", "/remind"},
			{"/gif", "/gif", "/giphy"},
			{"/nope", "/NoPe", "/nope"},
		} {
			if _, err := a.Command(ctx, CommandOpts{Channel: "C1", Command: c.cmd, Disp: c.disp, Params: []CommandParam{}}); err != nil {
				t.Fatalf("%s: %v", c.cmd, err)
			}
			if p := f.last("chat.command"); p.Get("command") != c.want || p.Get("disp") != c.disp {
				t.Errorf("%s: command %q disp %q, want %q %q", c.cmd, p.Get("command"), p.Get("disp"), c.want, c.disp)
			}
		}
		if !commandMatches(slack.Command{Name: "/café"}, "/cafe") || !commandMatches(slack.Command{Name: "/remind"}, "/remind`") {
			t.Error("is_match_for_command: deburred names and a trailing accent mark")
		}
	})
}

func TestSlash(t *testing.T) {
	// ia4_slash_command_fe (pymN executeCommand, Po0S's pick before it): the
	// picked app's command is the one checked; a command installed in the
	// channel's one workspace sends it as team_id (the pick's, and $.teams[0]
	// for a single one) with the app the pick found; one installed only
	// elsewhere is "This command is not available in this channel". Off, the
	// pick still sends the workspace, and only the app the send was given.
	t.Run("IA4CommandTeam", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["chat.command"] = `{"ok":true}`
		a.mu.Lock()
		a.cmdCache = []slack.Command{
			{Name: "/deploy", AppID: "A1", Teams: []string{"T1"}},
			{Name: "/deploy", AppID: "A2", Teams: []string{"T1", "T9"}, RunnableFromThread: true},
			{Name: "/deploy", AppID: "A3", Teams: []string{"T9"}},
		}
		a.mu.Unlock()
		run := func(app, ts string) (url.Values, error) {
			n := countCalls(f, "chat.command")
			_, err := a.Command(context.Background(), CommandOpts{Channel: "C1", Command: "/deploy", ThreadTS: ts, AppID: app})
			if err != nil {
				if countCalls(f, "chat.command") != n {
					t.Errorf("%s: refused after chat.command", app)
				}
				return nil, err
			}
			return f.last("chat.command"), nil
		}
		a.SetExperimentGroup("ia4_slash_command_fe", "on")
		for _, c := range []struct{ app, team string }{{"A1", "T1"}, {"A2", "T1"}, {"", "T1"}} {
			p, err := run(c.app, "")
			want := c.app
			if want == "" {
				want = "A1" // typed: the pick's first command installed here
			}
			if err != nil || p.Get("team_id") != c.team || p.Get("app_id") != want {
				t.Errorf("on, app %q: %v %v, want team %s app %s", c.app, err, p, c.team, want)
			}
		}
		if _, err := run("A2", "1.0"); err != nil {
			t.Errorf("on: A2's thread-runnable /deploy refused in a thread: %v", err)
		}
		if _, err := run("A3", ""); feedbackOf(err) != "This command is not available in this channel" {
			t.Errorf("on: A3 installed elsewhere: %v", err)
		}
		a.SetExperimentGroup("ia4_slash_command_fe", "off")
		if p, err := run("", ""); err != nil || p.Get("team_id") != "T1" || p.Has("app_id") {
			t.Errorf("off, typed: %v %v", err, p)
		}
	})

	// executeCommand's split between the server and the local commands
	// (boot-render pymN, Zrd3 getCommands; build 9f450b8ad3db): /shrug and /me
	// have no local action, so they go to chat.command with their blocks and
	// thread like any server command; /topic is local (MH7n topicCommand).
	t.Run("ShrugAndMeAreServerCommands", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["chat.command"] = `{"ok":true}`
		ctx := context.Background()
		blocks := json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"user","user_id":"U082DRXPMF1"}]}]}]`)
		for _, cmd := range []string{"/shrug", "/me"} {
			if _, err := a.Command(ctx, CommandOpts{Channel: "C1", ThreadTS: "1700000000.000100", Command: cmd, Disp: cmd,
				Blocks: blocks, Params: []CommandParam{{Type: "mention", Value: "U082DRXPMF1"}}}); err != nil {
				t.Fatalf("%s: %v", cmd, err)
			}
			p := f.last("chat.command")
			if p.Get("command") != cmd || p.Get("blocks") != string(blocks) || p.Get("thread_ts") != "1700000000.000100" || p.Has("text") {
				t.Errorf("%s: chat.command %v", cmd, p)
			}
		}
		if n := countCalls(f, "chat.postMessage") + countCalls(f, "chat.meMessage"); n != 0 {
			t.Errorf("%d local posts for /shrug or /me", n)
		}
	})

	// topicCommand: the arguments' texty value is the topic; nothing for an
	// empty one; Slack's too-long and error texts (CUSTOM_ERROR, shown as is).
	t.Run("TopicCommandLocal", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["conversations.setTopic"] = `{"ok":true,"channel":{"id":"C1","name":"general"}}`
		f.reply["info"] = `{"ok":true,"allowed":["SET_CHANNEL_TOPIC"]}` // edge permissions/info: isSlashCommandEnabled's check
		ctx := context.Background()
		run := func(text string) error {
			_, err := a.Command(ctx, CommandOpts{Channel: "C1", Command: "/topic", Disp: "/topic", Text: text, Params: []CommandParam{}})
			return err
		}
		if err := run("<@U1|@alice> owns the release"); err != nil {
			t.Fatal(err)
		}
		if p := f.last("conversations.setTopic"); p.Get("topic") != "<@U1|@alice> owns the release" || p.Get("channel") != "C1" ||
			p.Get("reason") != "submitChannelTopic" {
			t.Errorf("setTopic %v", p)
		}
		// the composer's Submit (submitChannelTopic's cleaning) is the topic
		// that goes out; the limit reads the value
		if _, err := a.Command(ctx, topicOpts("C1", "<@U1|@alice> & co", "<@U1> &amp; co")); err != nil {
			t.Fatal(err)
		}
		if p := f.last("conversations.setTopic"); p.Get("topic") != "<@U1> &amp; co" {
			t.Errorf("cleaned topic %q", p.Get("topic"))
		}
		if countCalls(f, "chat.command") != 0 {
			t.Error("/topic went to chat.command")
		}
		n := countCalls(f, "conversations.setTopic")
		if err := run(""); err != nil || countCalls(f, "conversations.setTopic") != n {
			t.Errorf("an empty /topic: %v, %d calls", err, countCalls(f, "conversations.setTopic")-n)
		}
		if got := feedbackOf(run(strings.Repeat("x", 251))); got != "Channel topics can only include up to 250 characters — please make this topic shorter." {
			t.Errorf("too long: %q", got)
		}
		f.reply["conversations.setTopic"] = `{"ok":false,"error":"restricted_action"}`
		if got := feedbackOf(run("x")); got != "It looks like you don’t have permission to change the channel topic. Please check with your workspace admin." {
			t.Errorf("restricted: %q", got)
		}
	})

	// The reminder modal's save for "/remind" alone: saved.add {item_type:
	// reminder, description: the blocks, client_id, date_due}, no todo_state.
	t.Run("AddReminder", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["saved.add"] = `{"ok":true}`
		desc := json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"stretch"}]}]}]`)
		if err := a.AddReminder(context.Background(), desc, 1700003600); err != nil {
			t.Fatal(err)
		}
		p := f.last("saved.add")
		if p.Get("item_type") != "reminder" || p.Get("description") != string(desc) || p.Get("date_due") != "1700003600" || p.Get("client_id") == "" || p.Has("todo_state") {
			t.Errorf("saved.add %v", p)
		}
		if err := a.AddReminder(context.Background(), nil, 1); err == nil {
			t.Error("a reminder without a description was saved")
		}
	})

	// Slack's client commands (Zrd3 getCommands) by name and alias, the
	// command store's own names first.
	t.Run("ClientCommandNames", func(t *testing.T) {
		for typed, want := range map[string]string{
			"/keys": "/shortcuts", "/shortcuts": "/shortcuts", "/s": "/search", "/search": "/search", "/join": "/open",
			"/open": "/open", "/dm": "/msg", "/msg": "/msg", "/colour": "/color", "/part": "/leave", "/close": "/leave",
			"/kick": "/remove", "/feedback": "/feedback", "／keys": "/shortcuts",
		} {
			if got, ok := ClientCommand(typed); !ok || got != want {
				t.Errorf("ClientCommand(%q) = %q %v, want %q", typed, got, ok, want)
			}
		}
		for _, typed := range []string{"/away", "/active", "/mute", "/star", "/shrug", "/me", "/nope", ""} {
			if got, ok := ClientCommand(typed); ok {
				t.Errorf("ClientCommand(%q) = %q, want none (the server's)", typed, got)
			}
		}
		a, _ := testApp(t)
		a.mu.Lock()
		a.cmdCache = []slack.Command{{Name: "/giphy", Aliases: []string{"/gif"}}, {Name: "/s3", CanonicalName: "/s3deploy"}}
		a.mu.Unlock()
		for typed, want := range map[string]string{"/gif": "/giphy", "/s3": "/s3deploy", "/keys": "/shortcuts", "/away": "/away"} {
			if got := a.LocalCommand(typed); got != want {
				t.Errorf("LocalCommand(%q) = %q, want %q", typed, got, want)
			}
		}
	})

	// The /feedback dialog's Submit: feedback.submitUserFeedback with the
	// fetcher's snake_case arguments; RateLimited reads 429 and ratelimited.
	t.Run("SubmitUserFeedback", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["feedback.submitUserFeedback"] = `{"ok":true}`
		if err := a.SubmitUserFeedback(context.Background(), "huddles", "The mute key is hard to find."); err != nil {
			t.Fatal(err)
		}
		p := f.last("feedback.submitUserFeedback")
		if p.Get("product_area") != "huddles" || p.Get("product_feedback") != "The mute key is hard to find." || p.Get("source") != "slash_feedback" {
			t.Errorf("feedback.submitUserFeedback %v", p)
		}
		for _, c := range []struct {
			err  error
			want bool
		}{
			{slack.RateLimited, true},
			{&slack.HTTPError{Status: 429}, true},
			{&slack.Error{Code: "ratelimited"}, true},
			{&slack.Error{Code: "invalid_arguments"}, false},
			{&slack.HTTPError{Status: 500}, false},
			{errors.New("other"), false},
		} {
			if got := RateLimited(c.err); got != c.want {
				t.Errorf("RateLimited(%v) = %v", c.err, got)
			}
		}
	})

	// openCommand (8FiW): the browser, a person's DM, a channel joined unless
	// the viewer is in it (an archived one shown anyway), the create-channel
	// modal or Slack's texts for the rest; UNKNOWN_COMMAND for a guest.
	t.Run("OpenCommand", func(t *testing.T) {
		ctx := context.Background()
		a, f := slashLocalApp(t)
		if tg, err := a.OpenCommand(ctx, "/open", nil, ""); err != nil || !tg.Browse {
			t.Errorf("no arguments: %+v %v", tg, err)
		}
		if tg, err := a.OpenCommand(ctx, "/open", mention("C0GENERAL1"), "general"); err != nil || tg.Conv != "C0GENERAL1" || countCalls(f, "conversations.join") != 0 {
			t.Errorf("a channel the viewer is in: %+v %v, %d joins", tg, err, countCalls(f, "conversations.join"))
		}
		if tg, err := a.OpenCommand(ctx, "/join", mention("C0RANDOM01"), "random"); err != nil || tg.Conv != "C0RANDOM01" ||
			f.last("conversations.join").Get("channel") != "C0RANDOM01" {
			t.Errorf("a channel to join: %+v %v", tg, err)
		}
		if tg, err := a.OpenCommand(ctx, "/open", mention("U0BOBBY0001"), ""); err != nil || tg.Conv != "D0BOBBY001" ||
			f.last("conversations.open").Get("users") != "U0BOBBY0001" {
			t.Errorf("a person: %+v %v", tg, err)
		}
		for _, params := range [][]CommandParam{{{Type: "string", Value: "plans"}}, mention("C0NOWHERE1")} {
			if tg, err := a.OpenCommand(ctx, "/open", params, "plans"); err != nil || !tg.Create || tg.Name != "plans" {
				t.Errorf("%v: %+v %v, want the create-channel modal", params, tg, err)
			}
		}
		f.reply["info"] = `{"ok":true,"allowed":[],"allowed_per_team":{}}`
		if _, err := a.OpenCommand(ctx, "/open", []CommandParam{{Type: "string", Value: "plans"}}, "plans"); feedbackOf(err) != "I couldn’t find a channel named “plans”, sorry!" {
			t.Errorf("can't create: %v", err)
		}
		if _, err := a.OpenCommand(ctx, "/join", mention("C0OTHERWS1"), "elsewhere"); feedbackOf(err) != "*/join* can’t open or join channels outside this workspace." {
			t.Errorf("another workspace: %v", err)
		}
		f.reply["conversations.join"] = `{"ok":false,"error":"is_archived"}`
		if tg, err := a.OpenCommand(ctx, "/open", mention("C0RANDOM02"), "random-two"); err != nil || tg.Conv != "C0RANDOM02" {
			t.Errorf("archived: %+v %v, want it shown", tg, err)
		}
		f.reply["conversations.join"] = `{"ok":false,"error":"method_not_supported_for_channel_type"}`
		if _, err := a.OpenCommand(ctx, "/open", mention("C0RANDOM03"), "random-three"); feedbackOf(err) != "There was a problem joining “random-three”, sorry!" {
			t.Errorf("join refused: %v", err)
		}
		f.reply["conversations.open"] = `{"ok":false,"error":"user_disabled"}`
		if _, err := a.OpenCommand(ctx, "/open", mention("U0BOBBY0001"), ""); feedbackOf(err) != "A valid member name is required." {
			t.Errorf("no DM: %v", err)
		}
		self, _ := a.S.User("USELF")
		guest := *self
		guest.IsRestricted = true
		a.S.PutUsers([]slack.User{guest})
		var ce *CommandError
		if _, err := a.OpenCommand(ctx, "/open", nil, ""); !errors.As(err, &ce) || ce.Kind != CmdUnknown {
			t.Errorf("a guest: %v, want UNKNOWN_COMMAND", err)
		}
	})

	// msgCommand (6bdk): the DMs, a person's DM, a channel joined; Slack's
	// texts for no mention, a user group, a member Slack doesn't hold, a
	// deactivated one with a message, an unknown, another workspace's or an
	// archived channel with a message, and the API's errors.
	t.Run("MsgCommand", func(t *testing.T) {
		ctx := context.Background()
		a, f := slashLocalApp(t)
		if tg, err := a.MsgCommand(ctx, "/msg", nil, false); err != nil || !tg.Browse {
			t.Errorf("no arguments: %+v %v", tg, err)
		}
		if tg, err := a.MsgCommand(ctx, "/msg", mention("U0BOBBY0001"), true); err != nil || tg.Conv != "D0BOBBY001" {
			t.Errorf("a person: %+v %v", tg, err)
		}
		if tg, err := a.MsgCommand(ctx, "/dm", mention("C0RANDOM01"), true); err != nil || tg.Conv != "C0RANDOM01" ||
			f.last("conversations.join").Get("channel") != "C0RANDOM01" {
			t.Errorf("a channel: %+v %v", tg, err)
		}
		if tg, err := a.MsgCommand(ctx, "/msg", mention("U0GONE00001"), false); err != nil || tg.Conv == "" {
			t.Errorf("a deactivated person, no message: %+v %v", tg, err)
		}
		if tg, err := a.MsgCommand(ctx, "/msg", mention("C0OLDNEWS1"), false); err != nil || tg.Conv != "C0OLDNEWS1" {
			t.Errorf("an archived channel, no message: %+v %v", tg, err)
		}
		for _, tc := range []struct {
			cmd    string
			params []CommandParam
			text   bool
			want   string
		}{
			{"/msg", []CommandParam{{Type: "string", Value: "hello"}}, true, "A valid member name is required."},
			{"/dm", mention("S0SNACKS01"), true, "*/dm* can’t send message to user groups."},
			{"/msg", mention("U0NOBODY001"), true, "A valid member name is required."},
			{"/msg", mention("U0GONE00001"), true, "That user has been deactivated."},
			{"/msg", mention("C0NOWHERE1"), true, "A valid channel name is required."},
			{"/msg", mention("C0OTHERWS1"), true, "*/msg* can’t send message to channels outside this workspace."},
			{"/msg", mention("C0OLDNEWS1"), true, "That channel has been archived."},
			{"/msg", mention("G0OLDSECR1"), true, "That private channel has been archived."},
		} {
			if _, err := a.MsgCommand(ctx, tc.cmd, tc.params, tc.text); feedbackOf(err) != tc.want {
				t.Errorf("%s %v: %v, want %q", tc.cmd, tc.params, err, tc.want)
			}
		}
		// a member each (an identical retry of a failed call gets that
		// failure), user_not_found last: the store then forgets its member
		for _, c := range []struct{ code, user, want string }{
			{"channel_not_found", "U0CODE00001", "A valid channel name is required."},
			{"access_denied", "U0CODE00002", "Hmm, something went wrong. Try again?"},
			{"user_not_found", "U0CODE00003", "A valid member name is required."},
		} {
			f.reply["conversations.open"] = `{"ok":false,"error":"` + c.code + `"}`
			if _, err := a.MsgCommand(ctx, "/msg", mention(c.user), true); feedbackOf(err) != c.want {
				t.Errorf("conversations.open %s: %v, want %q", c.code, err, c.want)
			}
		}
		f.reply["conversations.join"] = `{"ok":false,"error":"channel_not_found"}`
		if _, err := a.MsgCommand(ctx, "/msg", mention("C0RANDOM02"), true); feedbackOf(err) != "A valid channel name is required." {
			t.Errorf("join channel_not_found: %v", err)
		}
	})

	// A channel the viewer isn't in, picked from the composer's # list: only
	// the list's answer (edge channels/search) carries it. Slack's
	// getRemoteChannels upserts the hits into its channels store, so /join,
	// /open and /msg find it: /join joins it and shows it, /msg joins it
	// too, and another workspace's hit is turned down as such (not offered
	// the create-channel modal under an existing channel's name).
	// A channel a list or a search answered is a hit (store.ChannelHit), not
	// a conversation Conv answers: ResolveConv still reads it with
	// conversations.info, which has what a hit lacks (the purpose as set, the
	// Slack Connect teams), while /open, /join and /msg find it. A hit keeps
	// its workspace: a later hit that names none (the directory's) doesn't
	// drop it, and one that names it adds it, so /open refuses another
	// workspace's channel whichever list saw it first.
	t.Run("ListedChannelHits", func(t *testing.T) {
		ctx := context.Background()
		a, f := slashLocalApp(t)
		f.reply["search.modules.channels"] = `{"ok":true,"items":[` +
			`{"id":"C0LISTED01","name":"listed","is_member":false,"member_count":12,"purpose":{"value":"From the directory"}},` +
			`{"id":"C0LISTEDX1","name":"listed-there","is_member":false}],` +
			`"pagination":{"total_count":2,"page":1,"page_count":1}}`
		if pg, err := a.BrowseChannelsWith(ctx, ChannelBrowseOpts{Query: "listed"}); err != nil || len(pg.Channels) != 2 {
			t.Fatalf("Browse channels: %+v %v", pg, err)
		}
		if _, ok := a.Conv("C0LISTED01"); ok {
			t.Fatal("a directory hit is a conversation Conv answers: opening it reads no conversations.info")
		}
		if h, ok := a.S.ChannelHit("C0LISTED01"); !ok || h.Purpose == nil || h.Purpose.Value != "From the directory" {
			t.Errorf("the hit %+v %v: no purpose", h, ok)
		}
		f.reply["conversations.info"] = `{"ok":true,"channel":{"id":"C0LISTED01","name":"listed","is_channel":true,"is_ext_shared":true,` +
			`"connected_team_ids":["T1","T0PARTNER1"],"purpose":{"value":"Shared with a partner"}}}`
		infos := countCalls(f, "conversations.info")
		cv, ok := a.ResolveConv(ctx, "C0LISTED01")
		if !ok || countCalls(f, "conversations.info") != infos+1 || cv.Purpose != "Shared with a partner" || !cv.IsShared {
			t.Errorf("ResolveConv of a listed channel: %+v %v, %d reads", cv, ok, countCalls(f, "conversations.info")-infos)
		}

		// the # list names C0LISTEDX1's workspace after the directory didn't
		f.reply["search"] = `{"ok":true,"results":[{"id":"C0LISTEDX1","name":"listed-there","is_channel":true,"is_member":false,"context_team_id":"T0OTHERWS1"}]}`
		if _, err := a.AutocompleteChannels(ctx, "listed"); err != nil {
			t.Fatal(err)
		}
		joins := countCalls(f, "conversations.join")
		if _, err := a.OpenCommand(ctx, "/open", mention("C0LISTEDX1"), "listed-there"); feedbackOf(err) != "*/open* can’t open or join channels outside this workspace." ||
			countCalls(f, "conversations.join") != joins {
			t.Errorf("another workspace's listed channel: %v", err)
		}
		// a later directory answer without it keeps it
		if _, err := a.BrowseChannelsWith(ctx, ChannelBrowseOpts{Query: "listed"}); err != nil {
			t.Fatal(err)
		}
		if !a.FromAnotherTeam("C0LISTEDX1") {
			t.Error("a later hit without a workspace dropped the channel's")
		}
	})

	t.Run("PickedChannelOpens", func(t *testing.T) {
		ctx := context.Background()
		a, f := slashLocalApp(t)
		f.reply["search"] = `{"ok":true,"results":[` +
			`{"id":"C0PICKED01","name":"plans","is_channel":true,"is_member":false,"num_members":12},` +
			`{"id":"C0PICKED02","name":"plans-later","is_channel":true,"is_member":false},` +
			`{"id":"C0PICKEDX1","name":"plans-there","is_channel":true,"is_member":false,"context_team_id":"T0OTHERWS1"}]}`
		if _, ok := a.S.Conv("C0PICKED01"); ok {
			t.Fatal("the hit is in the sidebar set before the search")
		}
		hits, err := a.AutocompleteChannels(ctx, "plans")
		if err != nil || len(hits) != 3 {
			t.Fatalf("hits %+v %v", hits, err)
		}
		if _, ok := a.S.Conv("C0PICKED01"); ok {
			t.Error("the search put a channel the viewer isn't in into the sidebar set")
		}
		f.reply["conversations.join"] = `{"ok":true,"channel":{"id":"C0PICKED01","name":"plans","is_channel":true,"is_member":true}}`
		if tg, err := a.OpenCommand(ctx, "/join", mention("C0PICKED01"), "plans"); err != nil || tg.Conv != "C0PICKED01" || tg.Create ||
			f.last("conversations.join").Get("channel") != "C0PICKED01" {
			t.Errorf("/join a picked channel: %+v %v, joins %d", tg, err, countCalls(f, "conversations.join"))
		}
		f.reply["conversations.join"] = `{"ok":true,"channel":{"id":"C0PICKED02","name":"plans-later","is_channel":true,"is_member":true}}`
		if tg, err := a.MsgCommand(ctx, "/msg", mention("C0PICKED02"), true); err != nil || tg.Conv != "C0PICKED02" ||
			f.last("conversations.join").Get("channel") != "C0PICKED02" {
			t.Errorf("/msg a picked channel: %+v %v", tg, err)
		}
		joins := countCalls(f, "conversations.join")
		if _, err := a.OpenCommand(ctx, "/join", mention("C0PICKEDX1"), "plans-there"); feedbackOf(err) != "*/join* can’t open or join channels outside this workspace." ||
			countCalls(f, "conversations.join") != joins {
			t.Errorf("another workspace's hit: %v", err)
		}
	})

	// /topic (iJOl X, MgZJ Bw): a channel needs SET_CHANNEL_TOPIC; a DM the
	// viewer can post to needs none; archived, a Slack Connect DM, or no
	// conversation at all are refused in their own words.
	t.Run("CheckCommandTopic", func(t *testing.T) {
		a, f := testApp(t)
		restricted := "It looks like you don’t have permission to change the channel topic. Please check with your workspace admin."
		a.S.PutConv(slack.Conversation{ID: "C0TOPICNO", Name: "no", IsChannel: true, IsMember: true})
		a.S.PutConv(slack.Conversation{ID: "C0TOPICOK", Name: "ok", IsChannel: true, IsMember: true})
		a.S.PutConv(slack.Conversation{ID: "C0ARCHIVED", Name: "old", IsChannel: true, IsMember: true, IsArchived: true})
		a.S.PutConv(slack.Conversation{ID: "D0EXTSHARE", IsIM: true, User: "U2", IsExtShared: true})
		allow(f)
		if got := feedbackOf(check(a, "C0TOPICNO", "/topic", "")); got != restricted {
			t.Errorf("without SET_CHANNEL_TOPIC: %q", got)
		}
		if err := check(a, "D1", "/topic", ""); err != nil {
			t.Errorf("a DM: %v", err)
		}
		allow(f, PermSetChannelTopic)
		if err := check(a, "C0TOPICOK", "/topic", ""); err != nil {
			t.Errorf("with SET_CHANNEL_TOPIC: %v", err)
		}
		if got := feedbackOf(check(a, "C0ARCHIVED", "/topic", "")); got != restricted {
			t.Errorf("archived: %q", got)
		}
		if got := feedbackOf(check(a, "D0EXTSHARE", "/topic", "")); got != "Regrettably, direct messages do not have topics." {
			t.Errorf("a Slack Connect DM: %q", got)
		}
		if got := feedbackOf(check(a, "C0NOWHERE1", "/topic", "")); got != "It’s not possible to set a topic here, unfortunately." {
			t.Errorf("no conversation: %q", got)
		}
	})

	// /rename (kfQA be): a DM or group DM, a meeting's or a record's
	// channel, or no RENAME_CHANNEL, each in the check's words.
	t.Run("CheckCommandRename", func(t *testing.T) {
		a, f := testApp(t)
		noPerm := "You don’t have permission to rename."
		a.S.PutConv(slack.Conversation{ID: "C0RENAMENO", Name: "no", IsChannel: true, IsMember: true})
		a.S.PutConv(slack.Conversation{ID: "C0RENAMEOK", Name: "ok", IsChannel: true, IsMember: true})
		a.S.PutConv(slack.Conversation{ID: "C0MEETING1", Name: "mc:standup", IsChannel: true, IsMember: true})
		a.S.PutConv(slack.Conversation{ID: "C0RECORD01", Name: "rec", IsChannel: true, IsMember: true,
			Properties: json.RawMessage(`{"record_channel":{"record_id":"R:1"}}`)})
		a.S.PutConv(slack.Conversation{ID: "C0SALESFRC", Name: "sf", IsChannel: true, IsMember: true,
			Properties: json.RawMessage(`{"record_channel":{"record_id":"S:org:001"}}`)})
		a.S.PutConv(slack.Conversation{ID: "G0GROUPDM1", Name: "mpdm-a--b-1", IsMPIM: true, IsMember: true})
		a.S.PutConv(slack.Conversation{ID: "D0DIRECT01", IsIM: true, User: "U1"}) // jq: a channel-shaped id
		allow(f)
		for ch, want := range map[string]string{
			"C0RENAMENO": noPerm,
			"D1":         noPerm, // not channel-shaped (jq): InvalidParams
			"D0DIRECT01": "Direct messages don’t even have a name! Ergo, regrettably, you can’t change it.",
			"G0GROUPDM1": "Direct messages don’t even have a name! Ergo, regrettably, you can’t change it.",
			"C0MEETING1": "This channel can’t be renamed.",
			"C0RECORD01": "This channel can’t be renamed.",
			"C0NOWHERE2": noPerm, // InvalidParams
		} {
			if got := feedbackOf(check(a, ch, "/rename", "")); got != want {
				t.Errorf("%s: %q, want %q", ch, got, want)
			}
		}
		allow(f, PermRenameChannel)
		for _, ch := range []string{"C0RENAMEOK", "C0SALESFRC"} {
			if err := check(a, ch, "/rename", ""); err != nil {
				t.Errorf("%s with RENAME_CHANNEL: %v", ch, err)
			}
		}
	})

	// /archive (2Uru Jz, HT3j iz): unknown unless the viewer may archive the
	// channel: ARCHIVE_CHANNEL, a member (or an admin), not #general, a DM,
	// archived, a file's, or hosted elsewhere; a Slack Connect channel only
	// for its creator here.
	t.Run("CheckCommandArchive", func(t *testing.T) {
		a, f := testApp(t)
		a.S.PutConv(slack.Conversation{ID: "C0ARCHNOPE", Name: "nope", IsChannel: true, IsMember: true})
		allow(f)
		if err := check(a, "C0ARCHNOPE", "/archive", ""); !isKind(err, CmdUnknown) {
			t.Errorf("without ARCHIVE_CHANNEL: %v", err)
		}
		allow(f, PermArchiveChannel)
		ok := map[string]slack.Conversation{
			"C0ARCHIVE1": {Name: "a", IsChannel: true, IsMember: true},
			"C0ARCHSELF": {Name: "c", IsChannel: true, IsMember: true, IsExtShared: true, Creator: "USELF"},
		}
		refused := map[string]slack.Conversation{
			"C0ARCHGEN1": {Name: "general", IsChannel: true, IsMember: true, IsGeneral: true},
			"C0ARCHMAND": {Name: "all", IsChannel: true, IsMember: true, IsOrgMandatory: true},
			"C0ARCHOLD1": {Name: "old", IsChannel: true, IsMember: true, IsArchived: true},
			"C0ARCHOUT1": {Name: "out", IsChannel: true},
			"C0ARCHHOST": {Name: "away", IsChannel: true, IsMember: true, ConversationHostID: "E0THEIRS1"},
			"C0ARCHEXT1": {Name: "ext", IsChannel: true, IsMember: true, IsExtShared: true, Creator: "U1"},
			"C0ARCHFILE": {Name: "f", IsChannel: true, IsMember: true, IsFile: true},
		}
		for id, c := range ok {
			c.ID = id
			a.S.PutConv(c)
		}
		for id, c := range refused {
			c.ID = id
			a.S.PutConv(c)
		}
		for id := range ok {
			if err := check(a, id, "/archive", ""); err != nil {
				t.Errorf("%s: %v", id, err)
			}
		}
		for id := range refused {
			if err := check(a, id, "/archive", ""); !isKind(err, CmdUnknown) {
				t.Errorf("%s: %v, want unknown", id, err)
			}
		}
		a.S.PutConv(slack.Conversation{ID: "D0DIRECT02", IsIM: true, User: "U1", IsMember: true})
		if err := check(a, "D0DIRECT02", "/archive", ""); !isKind(err, CmdUnknown) {
			t.Errorf("a DM: %v", err)
		}
		// an admin needn't be a member
		u := a.S.Self
		u.IsAdmin = true
		a.S.PutUsers([]slack.User{u})
		if err := check(a, "C0ARCHOUT1", "/archive", ""); err != nil {
			t.Errorf("an admin outside the channel: %v", err)
		}
	})

	// The thread rule by canonical name: D's commands run in a DM's thread
	// too, not in a huddle's channel; an alias counts as its command; W's
	// commands are unknown in a file's conversation.
	t.Run("CheckCommandThreads", func(t *testing.T) {
		a, f := testApp(t)
		allow(f, PermSetChannelTopic)
		a.S.PutConv(slack.Conversation{ID: "C0HUDDLE01", Name: "h", IsChannel: true, IsMember: true,
			Properties: json.RawMessage(`{"huddles":{"is_huddle_channel":true}}`)})
		a.S.PutConv(slack.Conversation{ID: "C0FILECONV", IsChannel: true, IsMember: true, IsFile: true})
		if err := check(a, "D1", "/topic", "1.0"); err != nil {
			t.Errorf("/topic in a DM's thread: %v", err)
		}
		if err := check(a, "C0HUDDLE01", "/topic", "1.0"); !isKind(err, CmdUnsupportedInThread) {
			t.Errorf("/topic in a huddle channel's thread: %v", err)
		}
		if err := check(a, "C1", "/kick", "1.0"); err != nil {
			t.Errorf("/kick (/remove) in a thread: %v", err)
		}
		if err := check(a, "C1", "/part", "1.0"); !isKind(err, CmdUnsupportedInThread) {
			t.Errorf("/part (/leave) in a thread: %v", err)
		}
		if err := check(a, "C0FILECONV", "/topic", ""); !isKind(err, CmdUnknown) {
			t.Errorf("/topic in a file's conversation: %v", err)
		}
	})

	// A guest: /open is unknown, and so is a custom command under
	// commands_only_regular (not for a member, and not other commands).
	t.Run("CheckCommandGuests", func(t *testing.T) {
		a, _ := testApp(t)
		a.mu.Lock()
		a.cmdCache = []slack.Command{{Name: "/lunch", Type: "custom"}, {Name: "/poll", Type: "app"}}
		a.mu.Unlock()
		a.SetTeamPrefs(map[string]json.RawMessage{"commands_only_regular": json.RawMessage(`true`)})
		if err := check(a, "C1", "/lunch", ""); err != nil {
			t.Errorf("a member's custom command: %v", err)
		}
		u := a.S.Self
		u.IsRestricted = true
		a.S.PutUsers([]slack.User{u})
		for _, cmd := range []string{"/open", "/join", "/lunch"} {
			if err := check(a, "C1", cmd, ""); !isKind(err, CmdUnknown) {
				t.Errorf("a guest's %s: %v", cmd, err)
			}
		}
		if err := check(a, "C1", "/poll", ""); err != nil {
			t.Errorf("a guest's app command: %v", err)
		}
	})

	// A command's teams (the store's `if (t.teams)`): an empty list refuses
	// too; none at all isn't checked. The workspace pick: a typed command
	// installed here runs here with its app (ia4), a workspace-agnostic one
	// with neither.
	t.Run("CheckCommandTeams", func(t *testing.T) {
		a, _ := testApp(t)
		a.SetExperimentGroup("ia4_slash_command_fe", "on")
		a.mu.Lock()
		a.cmdCache = []slack.Command{
			{Name: "/here", AppID: "A1", Teams: []string{"T1"}},
			{Name: "/none", AppID: "A2", Teams: []string{}},
			{Name: "/plain", AppID: "A3"},
			{Name: "/agnostic", AppID: "A4", Teams: []string{"T1"}, WorkspaceAgnostic: true},
		}
		a.mu.Unlock()
		pick := func(cmd string) (CommandOpts, error) {
			o := CommandOpts{Channel: "C1", Command: cmd}
			err := a.CheckCommand(context.Background(), &o)
			return o, err
		}
		if o, err := pick("/here"); err != nil || o.TeamID != "T1" || o.AppID != "A1" || !o.Checked {
			t.Errorf("/here: %+v %v", o, err)
		}
		if _, err := pick("/none"); feedbackOf(err) != "This command is not available in this channel" {
			t.Errorf("/none: %v", err)
		}
		if o, err := pick("/plain"); err != nil || o.TeamID != "" || o.AppID != "" {
			t.Errorf("/plain: %+v %v", o, err)
		}
		if o, err := pick("/agnostic"); err != nil || o.TeamID != "" || o.AppID != "" {
			t.Errorf("/agnostic: %+v %v", o, err)
		}
		// a conversation the store doesn't hold has no workspaces
		o := CommandOpts{Channel: "C0NOWHERE3", Command: "/here"}
		if err := a.CheckCommand(context.Background(), &o); feedbackOf(err) != "This command is not available in this channel" {
			t.Errorf("/here outside the store: %v", err)
		}
	})

	// leaveCommand (OOqF): this conversation, or the one the first mention
	// names (a member's DM); text, a member without a DM or another
	// workspace's channel are refused; one the store doesn't hold is an
	// unknown error; a DM closes.
	t.Run("LeaveCommand", func(t *testing.T) {
		a, _ := testApp(t)
		// member-shaped ids (looksLikeMemberId: U and 8 more)
		a.S.PutUsers([]slack.User{{ID: "U0ALICE001", Name: "alice2"}, {ID: "U0NODM0001", Name: "nodm"}})
		a.S.PutConv(slack.Conversation{ID: "D0ALICE001", IsIM: true, User: "U0ALICE001"})
		a.S.PutConv(slack.Conversation{ID: "C0OTHERTM1", Name: "theirs", IsChannel: true, IsMember: true, ContextTeamID: "T9"})
		mention := func(id string) []CommandParam { return []CommandParam{{Type: "mention", Value: id}} }
		if lt, err := a.LeaveCommand("/leave", "C1", nil); err != nil || lt != (LeaveTarget{Conv: "C1"}) {
			t.Errorf("no arguments: %+v %v", lt, err)
		}
		if lt, err := a.LeaveCommand("/leave", "D1", nil); err != nil || lt != (LeaveTarget{Conv: "D1", Close: true}) {
			t.Errorf("in a DM: %+v %v", lt, err)
		}
		if lt, err := a.LeaveCommand("/close", "C1", mention("U0ALICE001")); err != nil || lt != (LeaveTarget{Conv: "D0ALICE001", Close: true}) {
			t.Errorf("a member with a DM: %+v %v", lt, err)
		}
		invalid := "A valid channel name is required."
		if _, err := a.LeaveCommand("/leave", "C1", []CommandParam{{Type: "string", Value: "hi"}}); feedbackOf(err) != invalid {
			t.Errorf("text: %v", err)
		}
		if _, err := a.LeaveCommand("/leave", "C1", mention("U0NODM0001")); feedbackOf(err) != invalid {
			t.Errorf("a member without a DM: %v", err)
		}
		if _, err := a.LeaveCommand("/part", "C1", mention("C0OTHERTM1")); feedbackOf(err) != "*/part* can’t leave channels outside this workspace." {
			t.Errorf("another workspace's channel: %v", err)
		}
		_, err := a.LeaveCommand("/leave", "C1", mention("C0NOWHERE4"))
		if got := CommandFailureText(err, "/leave"); got != "*/leave* failed with an unknown error." {
			t.Errorf("a channel the store doesn't hold: %q", got)
		}
	})

	// closeChannelApi's submitClose: conversations.close for a DM or group DM.
	t.Run("CloseConversation", func(t *testing.T) {
		a, f := testApp(t)
		f.reply["conversations.close"] = `{"ok":true}`
		if err := a.CloseConversation(context.Background(), "D1"); err != nil {
			t.Fatal(err)
		}
		if p := f.last("conversations.close"); p.Get("channel") != "D1" {
			t.Errorf("conversations.close %v", p)
		}
		if a.dmOpen("D1") {
			t.Error("the DM is still open")
		}
	})

	// channelGrantNow waits for permissions/info when the store has nothing,
	// asks once, and answers from the store after.
	t.Run("ChannelGrantNowWaits", func(t *testing.T) {
		a, f := testApp(t)
		allow(f, PermRenameChannel)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if !a.channelGrantNow(ctx, "C1", PermRenameChannel) || a.channelGrantNow(ctx, "C1", PermArchiveChannel) {
			t.Error("RENAME_CHANNEL only")
		}
		if n := countCalls(f, "info"); n != 1 {
			t.Errorf("%d permissions/info calls", n)
		}
		if !a.ChannelGrant("C1", PermRenameChannel) {
			t.Error("ChannelGrant reads the same answer")
		}
	})

	t.Run("InviteCommandLocal", func(t *testing.T) {
		ctx := context.Background()
		run := func(a *App, ch, text string) (CommandResult, error) {
			return a.Command(ctx, CommandOpts{Channel: ch, Command: "/invite", Text: text})
		}
		t.Run("one person", func(t *testing.T) {
			a, f := inviteCmdApp(t)
			if _, err := run(a, "C2", "<@"+invAlice+">"); err != nil {
				t.Fatal(err)
			}
			if countCalls(f, "chat.command") != 0 {
				t.Error("the local /invite sent chat.command")
			}
			if p := f.last("conversations.invite"); p.Get("channel") != "C2" || p.Get("users") != invAlice {
				t.Errorf("conversations.invite %v", p)
			}
		})
		t.Run("a user group", func(t *testing.T) {
			a, f := inviteCmdApp(t)
			if _, err := run(a, "C2", "<!subteam^"+invGroup+"|@eng>"); err != nil {
				t.Fatal(err)
			}
			if p := f.last("conversations.invite"); p.Get("subteams") != invGroup || p.Has("users") {
				t.Errorf("conversations.invite %v", p)
			}
		})
		t.Run("multi off: the first only", func(t *testing.T) {
			a, f := inviteCmdApp(t)
			a.SetExperimentGroup("invite_slash_command_multi", "off")
			if _, err := run(a, "C2", "<@"+invAlice+"> <@"+invBob+">"); err != nil {
				t.Fatal(err)
			}
			if n := countCalls(f, "conversations.invite"); n != 1 || f.last("conversations.invite").Get("users") != invAlice {
				t.Errorf("%d invites, last %v", n, f.last("conversations.invite"))
			}
		})
		t.Run("multi on: everyone, failures joined", func(t *testing.T) {
			a, f := inviteCmdApp(t)
			a.SetExperimentGroup("invite_slash_command_multi", "on")
			f.reply["conversations.invite"] = `{"ok":false,"error":"already_in_channel"}`
			_, err := run(a, "C2", "<@"+invAlice+"> <@"+invBob+">")
			if n := countCalls(f, "conversations.invite"); n != 2 {
				t.Errorf("%d invites, want 2", n)
			}
			got := feedbackOf(err)
			if !strings.Contains(got, "Alice is already in this channel.") || !strings.Contains(got, "Bob B is already in this channel.") || !strings.Contains(got, "\n") {
				t.Errorf("feedback %q", got)
			}
			if CommandFailureText(err, "/invite") != got {
				t.Errorf("failure text %q", CommandFailureText(err, "/invite"))
			}
		})
		t.Run("a private channel opens the invite modal", func(t *testing.T) {
			a, f := inviteCmdApp(t)
			res, err := run(a, "G3", "<@"+invAlice+">")
			if err != nil {
				t.Fatal(err)
			}
			if res.Invite == nil || res.Invite.AddPeople != "G3" || len(res.Invite.AddUsers) != 1 || res.Invite.AddUsers[0] != invAlice {
				t.Errorf("result %+v", res.Invite)
			}
			if countCalls(f, "conversations.invite") != 0 {
				t.Error("a private channel's member was invited directly")
			}
		})
		t.Run("private without permission", func(t *testing.T) {
			a, f := inviteCmdApp(t)
			f.reply["permissions.info"] = `{"ok":true,"allowed":[]}`
			_, err := run(a, "G3", "<@"+invAlice+">")
			if got := feedbackOf(err); got != "You don’t have permission to invite people to this channel." {
				t.Errorf("feedback %q (%v)", got, err)
			}
		})
		t.Run("not a member", func(t *testing.T) {
			a, _ := inviteCmdApp(t)
			_, err := run(a, "C1", "<@"+invAlice+">")
			if got := feedbackOf(err); got != "You don’t have permission to invite people from *Hack Club* to this channel." {
				t.Errorf("feedback %q (%v)", got, err)
			}
		})
		t.Run("nobody named: the invite modal", func(t *testing.T) {
			a, _ := inviteCmdApp(t)
			res, err := run(a, "C2", "")
			if err != nil || res.Invite == nil || res.Invite.AddPeople != "C2" || len(res.Invite.AddUsers) != 0 {
				t.Errorf("result %+v, %v", res.Invite, err)
			}
			a.SetExperimentGroup("invite_slash_command_in_threads", "off")
			_, err = run(a, "C2", "")
			if got := feedbackOf(err); got != "A valid member name is required." {
				t.Errorf("off: %q", got)
			}
		})
		t.Run("the Channel Expert", func(t *testing.T) {
			a, _ := inviteCmdApp(t)
			_, err := run(a, "C2", "<@UCHANNELEXPERT>")
			if got := feedbackOf(err); got != "*this agent* can be added in Channel Settings." {
				t.Errorf("feedback %q", got)
			}
		})
		t.Run("a DM keeps chat.command", func(t *testing.T) {
			a, f := inviteCmdApp(t)
			if _, err := run(a, "D1", "<@"+invBob+">"); err != nil {
				t.Fatal(err)
			}
			if countCalls(f, "chat.command") != 1 {
				t.Error("/invite in a DM didn't go to chat.command")
			}
		})
		t.Run("off: one person at a time", func(t *testing.T) {
			a, _ := inviteCmdApp(t)
			a.SetExperimentGroup("invite_slash_command_in_threads", "off")
			_, err := run(a, "C2", "<@"+invAlice+"> <@"+invBob+">")
			if got := feedbackOf(err); got != "*/invite* can only invite one user. Try the invite shortcut to add multiple users!" {
				t.Errorf("feedback %q", got)
			}
		})
	})
}
