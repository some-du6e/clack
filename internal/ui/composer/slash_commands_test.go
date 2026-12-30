package composer

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// The composer's whole slash-command path, through submit() and the send
// job, against the fake API (synthetic workspace): what chat.command gets
// is what Slack's executeCommand sends (blocks of the parsed arguments,
// no text; the expected blocks are Slack's own convertDeltaToBlocks
// output for the same delta, slash_oracle_data_test.go's harness), the
// local commands read the parsed mentions, and messages Slack posts stay
// messages.

// cmdHost records what the command path asks of the composer's host.
type cmdHost struct {
	slickHost
	mu       sync.Mutex
	overlays []popups.Overlay
	invites  []string
	navs     []string
	toggles  int // ToggleKeyboardShortcuts
	searches int // OpenSearchFromCommand
}

func (h *cmdHost) Navigate(r string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.navs = append(h.navs, r)
}

func (h *cmdHost) ToggleKeyboardShortcuts() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.toggles++
}

func (h *cmdHost) OpenSearchFromCommand() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.searches++
}

func (h *cmdHost) ShowOverlay(o popups.Overlay) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.overlays = append(h.overlays, o)
}

func (h *cmdHost) OpenInviteToChannel(ch string, users []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.invites = append(h.invites, ch+":"+strings.Join(users, ","))
}

const (
	tBobby = "U0BOBBY0001" // a member-shaped id: /invite classifies mentions as Slack does
	tReply = "1700000000.000100"
)

// cmdComposer is a composer in #general (a thread's when ts is set) over
// the fake API, the store seeded with Bobby and seed. Drafts are
// process-global: the box's is cleared before, and after Close saves
// whatever a failed command put back.
func cmdComposer(t *testing.T, ts string, seed ...func(s *store.Store)) (*Composer, *cmdHost, *fakeSlack) {
	t.Helper()
	app, fs := syntheticApp(t, append([]func(*store.Store){func(s *store.Store) {
		s.PutUsers([]slack.User{{ID: tBobby, Name: "bobby", RealName: "Bobby Tables", Profile: slack.Profile{DisplayName: "bobby", RealName: "Bobby Tables"}}})
	}}, seed...)...)
	stubTyping(t)
	withTaut(t, nil)
	clearDraft(tChGen, ts)
	h := &cmdHost{slickHost: slickHost{app: app, th: theme.New(false)}}
	c := New(h, tChGen, ts)
	t.Cleanup(func() {
		c.Close()
		clearDraft(tChGen, ts)
	})
	return c, h, fs
}

// cmdDoc builds a document of text and atoms.
func cmdDoc(parts ...any) *Doc {
	d := NewDoc()
	pos := 0
	for _, p := range parts {
		switch p := p.(type) {
		case string:
			pos = d.Insert(pos, p, Attr{})
		case *Atom:
			pos = d.InsertAtom(pos, p)
		}
	}
	return d
}

// submitWait submits d and waits for n calls of method.
func submitWait(t *testing.T, c *Composer, fs *fakeSlack, d *Doc, method string, n int) []url.Values {
	t.Helper()
	before := len(fs.called(method))
	c.ed.SetDoc(d)
	c.submit()
	for end := time.Now().Add(5 * time.Second); len(fs.called(method)) < before+n && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	calls := fs.called(method)
	if len(calls) < before+n {
		t.Fatalf("%d %s calls, want %d", len(calls)-before, method, n)
	}
	return calls[before:]
}

var (
	selfChip  = &Atom{Kind: AtomUser, ID: tSelf, Text: "@self"}
	aliceChip = &Atom{Kind: AtomUser, ID: "UALICE", Text: "@alice"}
	bobbyChip = &Atom{Kind: AtomUser, ID: tBobby, Text: "@bobby"}
)

func TestSlashCommandSend(t *testing.T) {
	t.Run("SlashCommandSendsSlacksBlocks", subSlashCommandSendsSlacksBlocks)
	t.Run("SlashInviteReadsMentions", subSlashInviteReadsMentions)
	t.Run("SlashEscapesPostMessages", subSlashEscapesPostMessages)
	t.Run("SlashRemindAloneOpensModal", subSlashRemindAloneOpensModal)
	t.Run("SlashFailurePutsTextBack", subSlashFailurePutsTextBack)
	t.Run("SlashBroadcastWarningFirst", subSlashBroadcastWarningFirst)
	t.Run("SlashRelayedCommandLikeSlack", subSlashRelayedCommandLikeSlack)
}

// subSlashCommandSendsSlacksBlocks: chips and typed names alike go out
// as their members (Karim's /remind with his own chip mentioned someone
// else when the plain words went out), /shrug and /me are the server's
// commands (no chat.postMessage, /me keeps its thread), and the picked
// app command carries its app_id, the typed word as disp.
func subSlashCommandSendsSlacksBlocks(t *testing.T) {
	cases := []struct {
		name, ts   string
		d          *Doc
		pick       core.Command
		cmd, disp  string
		appID      string
		blocks     string
		postsCount int
	}{
		{name: "self chip", d: cmdDoc("/remind ", selfChip, " to stretch in 5 minutes"), cmd: "/remind", disp: "/remind",
			blocks: `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"user","user_id":"USELF"},{"type":"text","text":" to stretch in 5 minutes"}]}]}]`},
		{name: "typed name", d: cmdDoc("/remind @alice tomorrow"), cmd: "/remind", disp: "/remind",
			blocks: `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"user","user_id":"UALICE"},{"type":"text","text":" tomorrow"}]}]}]`},
		{name: "shrug", d: cmdDoc("/shrug ", aliceChip), cmd: "/shrug", disp: "/shrug",
			blocks: `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"user","user_id":"UALICE"}]}]}]`},
		{name: "me in a thread", ts: tReply, d: cmdDoc("/me waves at ", aliceChip), cmd: "/me", disp: "/me",
			blocks: `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"waves at "},{"type":"user","user_id":"UALICE"}]}]}]`},
		{name: "app command", d: cmdDoc("/Deploy prod"), pick: core.Command{Name: "/deploy", AppID: "A0DEPLOY01"}, cmd: "/deploy", disp: "/Deploy", appID: "A0DEPLOY01",
			blocks: `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"prod"}]}]}]`},
		{name: "app command in a thread", ts: tReply, d: cmdDoc("/deploy prod"), pick: core.Command{Name: "/deploy", AppID: "A0DEPLOY01"}, cmd: "/deploy", disp: "/deploy",
			blocks: `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"prod"}]}]}]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _, fs := cmdComposer(t, tc.ts)
			c.cmdPick = tc.pick
			p := submitWait(t, c, fs, tc.d, "chat.command", 1)[0]
			if p.Get("command") != tc.cmd || p.Get("disp") != tc.disp || p.Get("channel") != tChGen {
				t.Errorf("command %q disp %q channel %q, want %q %q %q", p.Get("command"), p.Get("disp"), p.Get("channel"), tc.cmd, tc.disp, tChGen)
			}
			if p.Has("text") {
				t.Errorf("chat.command carried text %q; executeCommand sends only blocks", p.Get("text"))
			}
			if ok, got, want := sameJSON(t, []byte(p.Get("blocks")), []byte(tc.blocks)); !ok {
				t.Errorf("blocks\n got %s\nwant %s", got, want)
			}
			if p.Get("thread_ts") != tc.ts {
				t.Errorf("thread_ts %q, want %q", p.Get("thread_ts"), tc.ts)
			}
			if p.Get("app_id") != tc.appID {
				t.Errorf("app_id %q, want %q (MessagePaneInput's slashCommandAppId; the thread's InputContainer passes none)", p.Get("app_id"), tc.appID)
			}
			if p.Get("client_token") == "" {
				t.Error("no client_token")
			}
			if n := len(fs.called("chat.postMessage")) + len(fs.called("chat.meMessage")); n != 0 {
				t.Errorf("%d messages posted for a command", n)
			}
			if !c.ed.Doc().Empty() {
				t.Errorf("the composer kept %q", c.ed.Doc().Text())
			}
		})
	}
}

// subSlashInviteReadsMentions: the local /invite reads the people the
// parsed arguments mention, a chip or a typed name, and invites them;
// chat.command never runs.
func subSlashInviteReadsMentions(t *testing.T) {
	for _, d := range []*Doc{cmdDoc("/invite ", bobbyChip), cmdDoc("/invite @bobby")} {
		c, _, fs := cmdComposer(t, "")
		p := submitWait(t, c, fs, d, "conversations.invite", 1)[0]
		if p.Get("channel") != tChGen || p.Get("users") != tBobby {
			t.Errorf("%q: conversations.invite %v, want users=%s", d.Text(), p, tBobby)
		}
		if n := len(fs.called("chat.command")); n != 0 {
			t.Errorf("%q: %d chat.command calls for the local /invite", d.Text(), n)
		}
	}
}

// subSlashEscapesPostMessages: what Slack's slash test turns down is a
// message (its own error text says to put a space before the "/"): a
// leading space, "/" alone, "/ x", "//", inline code, a quote or code
// line first. None runs as a command; each is posted.
func subSlashEscapesPostMessages(t *testing.T) {
	code := cmdDoc("/tmp is a dir")
	for i := 0; i < 4; i++ {
		code.Attrs[i].Style = Code
	}
	quote := cmdDoc("/remind me")
	quote.Lines[0] = Line{Kind: Quote}
	block := cmdDoc("/etc/hosts")
	block.Lines[0] = Line{Kind: CodeBlock}
	for _, d := range []*Doc{cmdDoc(" /remind me"), cmdDoc("/"), cmdDoc("/ x"), cmdDoc("//x"), code, quote, block} {
		c, _, fs := cmdComposer(t, "")
		txt := d.Text()
		submitWait(t, c, fs, d, "chat.postMessage", 1)
		if n := len(fs.called("chat.command")); n != 0 {
			t.Errorf("%q ran as a command (%d chat.command)", txt, n)
		}
	}
}

// subSlashRemindAloneOpensModal: "/remind" without arguments is
// executeCommand's openLaterCustomModal (isMsgContext false): the
// Reminder dialog, no chat.command.
func subSlashRemindAloneOpensModal(t *testing.T) {
	c, h, fs := cmdComposer(t, "")
	c.ed.SetDoc(cmdDoc("/remind"))
	c.submit()
	var n int
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		runRestores()
		h.mu.Lock()
		n = len(h.overlays)
		h.mu.Unlock()
		if n > 0 {
			break
		}
	}
	if n != 1 {
		t.Fatalf("%d overlays, want the Reminder dialog", n)
	}
	h.mu.Lock()
	m, ok := h.overlays[0].(*popups.Modal)
	h.mu.Unlock()
	if !ok || m.Title() != "Reminder" {
		t.Fatalf("overlay %T, want the Reminder modal", h.overlays[0])
	}
	if k := len(fs.called("chat.command")); k != 0 {
		t.Errorf("%d chat.command calls for /remind alone", k)
	}
	// with arguments it is the server's
	p := submitWait(t, c, fs, cmdDoc("/remind me in 5 minutes"), "chat.command", 1)[0]
	if p.Get("command") != "/remind" {
		t.Errorf("chat.command %v", p)
	}
}

// subSlashFailurePutsTextBack: a command that fails (unknown_command)
// leaves the composer with what was typed (InputContainer's catch:
// setContents when it's still empty); Slackbot says why.
func subSlashFailurePutsTextBack(t *testing.T) {
	c, _, fs := cmdComposer(t, "")
	fs.mu.Lock()
	if fs.reply == nil {
		fs.reply = map[string]any{}
	}
	fs.reply["chat.command"] = map[string]any{"ok": false, "error": "unknown_command"}
	fs.mu.Unlock()
	submitWait(t, c, fs, cmdDoc("/nope hi"), "chat.command", 1)
	var got string
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		runRestores()
		if got = c.ed.Doc().Text(); got != "" {
			break
		}
	}
	if got != "/nope hi" {
		t.Fatalf("composer %q after the failure, want the command back", got)
	}
	c.ed.SetDoc(NewDoc()) // nothing left for Close to save as the box's draft
}

// subSlashBroadcastWarningFirst: a command with a keyword goes through
// the broadcast keyword warning first (prepareAndSendMessage's
// includeBroadcastKeywordWarning, ahead of handleSlashCommand): dismissed,
// nothing runs; sent, the command runs with the keyword as a broadcast
// element of its blocks.
func subSlashBroadcastWarningFirst(t *testing.T) {
	app, fs := broadcastApp(t, nil)
	people(fs, 30)
	warnPrefs(app, map[string]any{"warn_before_at_channel": "always", "loud_channel_mentions_limit": 10000})
	d := cmdDoc("/ticket ping ", &Atom{Kind: AtomBroadcast, ID: "channel", Text: "@channel"}, " please")
	no := &confirmRecorder{ok: false}
	if err := warnSend(t, app, tChOpen, "", d, no); !isShoutyRooster(err) || no.n() != 1 {
		t.Fatalf("dismissed: %v, %d asks", err, no.n())
	}
	if n := len(fs.called("chat.command")); n != 0 {
		t.Fatalf("%d chat.command calls after Edit Message", n)
	}
	yes := &confirmRecorder{ok: true}
	if err := warnSend(t, app, tChOpen, "", d, yes); err != nil || yes.n() != 1 {
		t.Fatalf("sent: %v, %d asks", err, yes.n())
	}
	cmds := fs.called("chat.command")
	want := `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"ping "},{"type":"broadcast","range":"channel"},{"type":"text","text":" please"}]}]}]`
	if len(cmds) != 1 || cmds[0].Get("command") != "/ticket" || cmds[0].Has("text") {
		t.Fatalf("chat.command %v", cmds)
	}
	if ok, got, w := sameJSON(t, []byte(cmds[0].Get("blocks")), []byte(want)); !ok {
		t.Errorf("blocks\n got %s\nwant %s", got, w)
	}
	if n := len(fs.called("chat.postMessage")); n != 0 {
		t.Errorf("%d posts", n)
	}
}

// subSlashRelayedCommandLikeSlack: a delta a plugin hands back to
// prepareAndSendMessage runs as Slack runs it: its link and message slugs
// keep their URLs in the blocks (no text), and a full-width slash starts a
// command, kept in its word.
func subSlashRelayedCommandLikeSlack(t *testing.T) {
	app, fs := syntheticApp(t)
	withTaut(t, nil)
	relay := func(ops string) url.Values {
		t.Helper()
		before := len(fs.called("chat.command"))
		j := &sendJob{api: coreAPI{app}, ch: tChGen, o: &outgoing{doc: NewDoc()}}
		if err := j.prepareAndSend(context.Background(), prepareSendArgs{ChannelID: tChGen, Delta: oracleDelta(t, ops)}); err != nil {
			t.Fatal(err)
		}
		cmds := fs.called("chat.command")
		if len(cmds) != before+1 {
			t.Fatalf("%d chat.command calls", len(cmds)-before)
		}
		return cmds[before]
	}
	p := relay(`[{"insert":"/ticket see "},{"insert":"example.com/docs/\u2026/guide","attributes":{"slackslug":{"type":"link","id":"https://example.com/docs/a/guide","url":"https://example.com/docs/a/guide","label":"example.com/docs/\u2026/guide"}}},{"insert":" and "},{"insert":"clod in #clack","attributes":{"slackslug":{"type":"message","id":"1700000000.000100","label":"clod in #clack","secondaryObjectId":"C0CFT52NEGM","url":"https://hackclub.slack.com/archives/C0CFT52NEGM/p1700000000000100","authorId":"U0CLOD00001"}}},{"insert":"\n"}]`)
	want := `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"see "},{"type":"link","url":"https://example.com/docs/a/guide"},{"type":"text","text":" and "},{"type":"message_mention","message_ts":"1700000000.000100","channel_id":"C0CFT52NEGM","text":"https://hackclub.slack.com/archives/C0CFT52NEGM/p1700000000000100","url":"https://hackclub.slack.com/archives/C0CFT52NEGM/p1700000000000100","author_id":"U0CLOD00001"}]}]}]`
	if p.Get("command") != "/ticket" || p.Has("text") {
		t.Errorf("chat.command %v", p)
	}
	if ok, got, w := sameJSON(t, []byte(p.Get("blocks")), []byte(want)); !ok {
		t.Errorf("blocks\n got %s\nwant %s", got, w)
	}
	fw := string(rune(0xff0f)) + "bchannel"
	p = relay(`[{"insert":"\uff0fbchannel relay-aaaaaaaa\n"}]`)
	if p.Get("command") != fw || p.Get("disp") != fw || p.Get("blocks") != `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"relay-aaaaaaaa"}]}]}]` {
		t.Errorf("full-width: chat.command %v", p)
	}
}

// sameJSON reports whether a and b are the same JSON value (key order
// aside), and both re-encoded.
func sameJSON(t *testing.T, a, b []byte) (bool, string, string) {
	t.Helper()
	var x, y any
	if len(a) == 0 {
		a = []byte("null")
	}
	if len(b) == 0 {
		b = []byte("null")
	}
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatalf("bad JSON %s: %v", a, err)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatalf("bad JSON %s: %v", b, err)
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return string(xa) == string(ya), string(xa), string(ya)
}

func oracleDelta(t *testing.T, ops string) map[string]any {
	t.Helper()
	var v []any
	if err := json.Unmarshal([]byte(ops), &v); err != nil {
		t.Fatalf("ops %s: %v", ops, err)
	}
	return map[string]any{"ops": v}
}

// /rename, /archive and /leave are Slack's client commands (Zrd3: BasZ,
// Oc3D, OOqF) once isSlashCommandEnabled lets them run (core.CheckCommand
// before any client command): their dialogs open here and nothing goes to
// chat.command; refused, Slackbot says why.

// plainGeneral makes C0GENERAL an ordinary channel the viewer is in.
func plainGeneral(s *store.Store) {
	s.PutConv(slack.Conversation{ID: tChGen, Name: "general", IsChannel: true, IsMember: true, NumMembers: 12})
}

// grants answers edge permissions/info with perms.
func grants(fs *fakeSlack, perms ...string) {
	fs.mu.Lock()
	fs.reply["edge/permissions/info"] = map[string]any{"ok": true, "allowed": perms, "allowed_per_team": map[string]any{}}
	fs.mu.Unlock()
}

func saysSlackbot(t *testing.T, c *Composer, want string) {
	t.Helper()
	waitUI(t, "Slackbot's "+want, func() bool {
		m, ok := slackbotSaid(c.api.a, tChGen)
		return ok && m.Text == want
	})
}

func subSlashRenameArchiveLeave(t *testing.T) {
	t.Run("refused", func(t *testing.T) {
		c, _, fs := localComposer(t, "", plainGeneral)
		grants(fs)
		c.ed.SetDoc(cmdDoc("/rename new-name"))
		c.submit()
		saysSlackbot(t, c, "You don’t have permission to rename.")
		c.ed.SetDoc(cmdDoc("/archive"))
		c.submit()
		saysSlackbot(t, c, "*/archive* is not a valid command. In Slack, all messages that start with the \"/\" character are interpreted as commands.\n\n"+
			"If you are trying to send a message and not run a command, try preceding the \"/\" with an empty space.")
		c.ed.SetDoc(cmdDoc("/topic a new topic"))
		c.submit()
		saysSlackbot(t, c, "It looks like you don’t have permission to change the channel topic. Please check with your workspace admin.")
		if n := len(fs.called("chat.command")) + len(fs.called("conversations.setTopic")); n != 0 {
			t.Errorf("%d calls for refused commands", n)
		}
	})
	t.Run("allowed", func(t *testing.T) {
		c, h, fs := localComposer(t, "", plainGeneral)
		grants(fs, "RENAME_CHANNEL", "ARCHIVE_CHANNEL")
		c.ed.SetDoc(cmdDoc("/rename Q3 Plans"))
		c.submit()
		waitUI(t, "the rename modal", func() bool {
			m, ok := shown[*popups.RenameChannelModal](h)
			return ok && m.Name() == "Q3 Plans"
		})
		c.ed.SetDoc(cmdDoc("/archive"))
		c.submit()
		waitUI(t, "the archive modal", func() bool {
			_, ok := shown[*popups.ArchiveChannelModal](h)
			return ok
		})
		// a public channel is left at once (maybeLeaveChannel)
		fs.mu.Lock()
		fs.reply["conversations.leave"] = map[string]any{"ok": true}
		fs.mu.Unlock()
		c.ed.SetDoc(cmdDoc("/part"))
		c.submit()
		waitUI(t, "conversations.leave", func() bool { return len(fs.called("conversations.leave")) == 1 })
		if p := fs.called("conversations.leave")[0]; p.Get("channel") != tChGen {
			t.Errorf("left %v", p)
		}
		if n := len(fs.called("chat.command")); n != 0 {
			t.Errorf("%d chat.command calls", n)
		}
	})
	t.Run("general", func(t *testing.T) {
		c, h, fs := localComposer(t, "")
		c.ed.SetDoc(cmdDoc("/leave"))
		c.submit()
		waitUI(t, "#general's alert", func() bool {
			m, ok := shown[*popups.Modal](h) // its title runs up to the channel entity
			return ok && m.Title() == "Membership is required in "
		})
		if n := len(fs.called("conversations.leave")) + len(fs.called("chat.command")); n != 0 {
			t.Errorf("%d calls for #general", n)
		}
	})
}

// huddleHost is a host with the ui root's /huddle.
type huddleHost struct {
	slickHost
	started []string
}

func (h *huddleHost) SlashHuddle(ch string) { h.started = append(h.started, ch) }

// /huddle starts or joins the huddle in the conversation (Slack's
// startHuddle, through the ui root) instead of going to chat.command,
// after the processor and the broadcast warning like any command.
func subSlashHuddle(t *testing.T) {
	app, fs := syntheticApp(t, func(*store.Store) {})
	stubTyping(t)
	h := &huddleHost{slickHost: slickHost{app: app, th: theme.New(false)}}
	c := New(h, tChGen, "")
	t.Cleanup(c.Close)
	d := NewDoc()
	d.Insert(0, "/huddle", Attr{})
	c.ed.SetDoc(d)
	c.submit()
	// handleSlashCommand runs in the send job; the huddle starts on the UI
	// goroutine
	for end := time.Now().Add(5 * time.Second); len(h.started) == 0 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		runRestores()
	}
	if len(h.started) != 1 || h.started[0] != tChGen {
		t.Fatalf("SlashHuddle calls %q", h.started)
	}
	if n := len(fs.called("chat.command")); n != 0 {
		t.Fatalf("%d chat.command calls for /huddle", n)
	}
	if !c.ed.Doc().Empty() {
		t.Fatal("the composer kept /huddle")
	}
}

// Mod+Z's unsend window (onCmdZWhenEmpty) opens only for a message that
// was posted: Slack's prepareAndSendMessage returns from
// handleSlashCommand before updateMessageEligibleForUnsending (s0Qa), so
// after a command Mod+Z in the empty composer is a plain undo. Opened by
// a command, it would unsend (delete) the user's previous real message.

// unsendHost records the unsends asked for, with the ui root's /huddle.
type unsendHost struct {
	cmdHost
	unsends []string
	huddles []string
}

func (h *unsendHost) UnsendLast(ch, ts string, _ func(*Doc)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.unsends = append(h.unsends, ch+"/"+ts)
}

func (h *unsendHost) SlashHuddle(ch string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.huddles = append(h.huddles, ch)
}

func (h *unsendHost) seen() (overlays, huddles, unsends int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.overlays), len(h.huddles), len(h.unsends)
}

// unsendComposer is #general's composer over the fake API, its draft
// cleared before and after.
func unsendComposer(t *testing.T) (*Composer, *unsendHost, *fakeSlack) {
	t.Helper()
	app, fs := syntheticApp(t, func(*store.Store) {})
	stubTyping(t)
	withTaut(t, nil)
	clearDraft(tChGen, "")
	h := &unsendHost{cmdHost: cmdHost{slickHost: slickHost{app: app, th: theme.New(false)}}}
	c := New(h, tChGen, "")
	t.Cleanup(func() {
		c.Close()
		clearDraft(tChGen, "")
	})
	return c, h, fs
}

// armedWithin runs what the send queued for the UI goroutine for up to d
// and reports whether the unsend window opened.
func armedWithin(c *Composer, d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		runRestores()
		if !c.unsendBy.IsZero() {
			return true
		}
	}
	return false
}

// untilUI runs the UI goroutine's queue until cond holds.
func untilUI(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		runRestores()
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestCommandsUnsendArming(t *testing.T) {
	t.Run("CommandsDontArmUnsend", subCommandsDontArmUnsend)
	t.Run("MessageArmsUnsend", subMessageArmsUnsend)
}

// subCommandsDontArmUnsend: a typed command that succeeds, "/remind"
// alone (the Reminder dialog), /huddle and a command a plugin relayed
// (NativeAtChannel's /channel, through the job's native) post nothing,
// so Mod+Z in the empty composer unsends nothing after them.
func subCommandsDontArmUnsend(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		done       func(h *unsendHost, fs *fakeSlack) bool
	}{
		{"typed command", "/shrug ok", func(_ *unsendHost, fs *fakeSlack) bool { return len(fs.called("chat.command")) == 1 }},
		{"/remind alone", "/remind", func(h *unsendHost, _ *fakeSlack) bool { o, _, _ := h.seen(); return o > 0 }},
		{"/huddle", "/huddle", func(h *unsendHost, _ *fakeSlack) bool { _, n, _ := h.seen(); return n == 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, h, fs := unsendComposer(t)
			c.ed.SetDoc(cmdDoc(tc.text))
			c.submit()
			untilUI(t, tc.name, func() bool { return tc.done(h, fs) })
			if armedWithin(c, time.Second) {
				t.Fatalf("%s opened the unsend window", tc.text)
			}
			if c.tryUnsend() {
				t.Error("Mod+Z would unsend")
			}
			if _, _, n := h.seen(); n != 0 || len(fs.called("chat.postMessage")) != 0 {
				t.Errorf("%d unsends, %d posts", n, len(fs.called("chat.postMessage")))
			}
		})
	}
	t.Run("relayed command", func(t *testing.T) {
		c, h, fs := unsendComposer(t)
		job, finish := c.newSendJob(&outgoing{doc: cmdDoc("ping the channel")})
		_, err := job.native(context.Background(), prepareSendArgs{ChannelID: tChGen,
			Delta: oracleDelta(t, `[{"insert":"/ticket relay-aaaaaaaa\n"}]`)})
		finish(err)
		if err != nil || len(fs.called("chat.command")) != 1 || len(fs.called("chat.postMessage")) != 0 {
			t.Fatalf("relayed: %v, %d commands, %d posts", err, len(fs.called("chat.command")), len(fs.called("chat.postMessage")))
		}
		if armedWithin(c, time.Second) || c.tryUnsend() {
			t.Fatal("the relayed command opened the unsend window")
		}
		if _, _, n := h.seen(); n != 0 {
			t.Errorf("%d unsends", n)
		}
	})
}

// subMessageArmsUnsend: a posted message opens the window (Mod+Z
// unsends it once); a post that fails doesn't.
func subMessageArmsUnsend(t *testing.T) {
	c, h, fs := unsendComposer(t)
	c.ed.SetDoc(cmdDoc("hello"))
	c.submit()
	untilUI(t, "the post", func() bool { return len(fs.called("chat.postMessage")) == 1 })
	if !armedWithin(c, 5*time.Second) {
		t.Fatal("a posted message didn't open the unsend window")
	}
	if !c.tryUnsend() || c.tryUnsend() {
		t.Error("Mod+Z should unsend once")
	}
	if _, _, n := h.seen(); n != 1 {
		t.Errorf("%d unsends, want 1", n)
	}

	fs.mu.Lock()
	if fs.reply == nil {
		fs.reply = map[string]any{}
	}
	fs.reply["chat.postMessage"] = map[string]any{"ok": false, "error": "msg_too_long"}
	fs.mu.Unlock()
	c.ed.SetDoc(cmdDoc("again"))
	c.submit()
	untilUI(t, "the failed post", func() bool { return len(fs.called("chat.postMessage")) == 2 })
	if armedWithin(c, time.Second) {
		t.Error("a failed post opened the unsend window")
	}
	untilUI(t, "the message back", func() bool { return c.ed.Doc().Text() == "again" })
	c.ed.SetDoc(NewDoc())
}

// lockedLog is a log sink the composer's goroutines may write while the
// test reads it.
type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// The Slack CLI's sign-in (docs/SLACKAUTHTICKET.md): `slack login` prints
// "/slackauthticket <ticket>" to run in any channel or DM. No Slack client
// has code for it. The composer's executeCommand (boot-render 5dbN) finds
// no local or listed command, so it goes to chat.command like any server
// command, in a thread too, and the modals Slack opens for it (the CLI's
// permissions, then the challenge code) answer the command's
// client_token. The ticket is a credential: it leaves only as the
// command's text, is never posted as a message and never reaches the log.
// Synthetic data only.
func TestSlackAuthTicketCommand(t *testing.T) {
	const ticket = "MDAwMDAwMDAtMDAwMC00MDAwLTgwMDAtMDAwMDAwMDAwMDAw" // base64 of a made-up UUID
	logged := &lockedLog{}
	prev := log.Writer()
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(prev) })

	app, fs := syntheticApp(t, func(*store.Store) {})
	stubTyping(t)
	views, stop := app.Interactive().Subscribe()
	defer stop()
	h := &slickHost{app: app, th: theme.New(false)}
	for _, ts := range []string{"", "1700000000.000100"} {
		c := New(h, tChGen, ts)
		t.Cleanup(c.Close)
		d := NewDoc()
		d.Insert(0, "/slackauthticket "+ticket, Attr{})
		c.ed.SetDoc(d)
		before := len(fs.called("chat.command"))
		c.submit()
		for end := time.Now().Add(5 * time.Second); len(fs.called("chat.command")) == before && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
		cmds := fs.called("chat.command")
		if len(cmds) != before+1 {
			t.Fatalf("thread %q: %d chat.command calls, want 1", ts, len(cmds)-before)
		}
		p := cmds[before]
		tok := p.Get("client_token")
		// executeCommand: the ticket goes out as the arguments' blocks, with no text
		tj, _ := json.Marshal(ticket)
		wantBlocks := `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":` + string(tj) + `}]}]}]`
		if p.Get("command") != "/slackauthticket" || p.Get("disp") != "/slackauthticket" || p.Has("text") || p.Get("blocks") != wantBlocks ||
			p.Get("channel") != tChGen || p.Get("thread_ts") != ts || !strings.HasPrefix(tok, "web-") {
			t.Errorf("thread %q: chat.command %v", ts, p)
		}
		if !c.ed.Doc().Empty() {
			t.Errorf("thread %q: the composer kept the command", ts)
		}

		// Slack's modal for the command arrives for that token. Its blocks
		// are Slack's (never seen live), so this one is made up.
		b, _ := json.Marshal(map[string]any{"type": "view_opened", "view_id": "V0CLI", "view_type": "modal", "client_token": tok,
			"timeout_range": 10000, "view": map[string]any{"id": "V0CLI", "type": "modal",
				"title": map[string]any{"type": "plain_text", "text": "Synthetic"}, "blocks": []any{}}})
		app.Inject(slack.Event{Type: "view_opened", Raw: b})
		timeout := time.After(2 * time.Second)
	wait:
		for {
			select {
			case ev := <-views:
				if ev.Kind != "opened" {
					continue
				}
				if ev.View == nil || ev.View.ID != "V0CLI" || ev.ClientToken != tok {
					t.Errorf("thread %q: opened %+v", ts, ev)
				}
				break wait
			case <-timeout:
				t.Fatalf("thread %q: the command's modal didn't open", ts)
			}
		}
	}
	time.Sleep(100 * time.Millisecond) // the commands' answers
	if n := len(fs.called("chat.postMessage")); n != 0 {
		t.Errorf("posted %d messages", n)
	}
	fs.mu.Lock()
	for _, c := range fs.calls {
		if c.Method == "chat.command" {
			continue
		}
		for k, vs := range c.Form {
			for _, v := range vs {
				if strings.Contains(v, ticket) {
					t.Errorf("%s sent the ticket in %s", c.Method, k)
				}
			}
		}
	}
	fs.mu.Unlock()
	if s := logged.String(); strings.Contains(s, ticket[:16]) {
		t.Errorf("the log has the ticket:\n%s", s)
	}
}
