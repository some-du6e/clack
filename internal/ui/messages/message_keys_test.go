package messages

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/unit"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/richclip"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// A focused message's keys are Slack's MessageActions key commands
// (popups/actions_keys.go): each runs its action where the action's rule
// gives the message one, and a letter the message doesn't take goes on to
// the conversation's input, as any other letter does.

// keysHost is ctxHost that records the threads it opens.
type keysHost struct {
	*ctxHost
	threads []string
	clicked bool // a click since the last nav key: no keyboard mode
}

func (h *keysHost) OpenThread(ch, ts string) { h.threads = append(h.threads, ch+"/"+ts) }

// KeyboardMode is the shell's (messages.KeyboardModer): these tests
// select messages with the keyboard, unless one sets clicked.
func (h *keysHost) KeyboardMode() bool { return !h.clicked }

// keysEnv is newEphEnv's #eph in a list over keysHost (the channel's or
// the thread pane's), with what its input steals gathered.
type keysEnv struct {
	*ctxEnv
	kh     *keysHost
	f      *fakeSlack
	s      *listState
	lay    func(gtx layout.Context) layout.Dimensions
	stolen string
}

func newKeysEnv(t *testing.T, thread bool) *keysEnv {
	t.Helper()
	e, f := newEphEnv(t)
	k := &keysEnv{ctxEnv: e, kh: &keysHost{ctxHost: e.h}, f: f}
	steal := func(gtx layout.Context, text string, keys []key.Event) event.Tag {
		k.stolen += text
		return nil
	}
	want := []string{tsEphPlain, tsEph, tsEphMine}
	if thread {
		tv := NewThreadView(k.kh, tEph, tsEphRoot)
		tv.SetSteal(steal)
		k.s, k.lay = tv.s, tv.Layout
		want = []string{tsEphR1, tsEphR2}
	} else {
		cv := NewChannelView(k.kh, tEph)
		cv.Preview = true
		cv.SetSteal(steal)
		k.s, k.lay = cv.s, cv.Layout
	}
	until(t, 5*time.Second, "the rows", k.frame, func() bool {
		for _, ts := range want {
			if k.s.rows[ts] == nil {
				return false
			}
		}
		return true
	})
	return k
}

// frame lays the list out over the env's router.
func (k *keysEnv) frame() {
	k.ops.Reset()
	k.now = k.now.Add(20 * time.Millisecond)
	gtx := layout.Context{Ops: &k.ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(900, 700)), Now: k.now, Source: k.r.Source()}
	k.lay(gtx)
	k.r.Frame(&k.ops)
}

// effects is what the actions did so far: overlays shown, threads opened,
// API calls made, the clipboard's last write.
type effects struct {
	overlays, threads, calls int
	clip                     string
}

func (k *keysEnv) effects() effects {
	k.f.mu.Lock()
	n := len(k.f.calls)
	k.f.mu.Unlock()
	return effects{overlays: len(k.kh.overlays), threads: len(k.kh.threads), calls: n, clip: k.clip()}
}

// selectMsg gives the list the keyboard focus at ts.
func (k *keysEnv) selectMsg(t *testing.T, ts string) {
	t.Helper()
	k.s.kb.want, k.s.kb.ts, k.s.kb.focusReq = "", ts, true
	until(t, 5*time.Second, "the list's keyboard focus at "+ts, k.frame, func() bool { return k.s.kb.on && k.s.kb.ts == ts })
	k.frame()
}

// press presses key name with mods, typing text (the key's character, ""
// for none), as the OS sends them.
func (k *keysEnv) press(name key.Name, mods key.Modifiers, text string) {
	evs := []event.Event{key.Event{Name: name, Modifiers: mods, State: key.Press}}
	if text != "" {
		evs = append(evs, key.EditEvent{Text: text})
	}
	evs = append(evs, key.Event{Name: name, Modifiers: mods, State: key.Release})
	k.r.Queue(evs...)
	k.frame()
	k.frame()
}

// fkey is one of a focused message's keys and what it does when bound.
type fkey struct {
	name  string
	key   key.Name
	mods  key.Modifiers
	text  string
	did   func(before, after effects) bool
	what  string
	copyC bool // Mod+C: its copy is the OS clipboard's where richclip is
}

var (
	overlayShown = func(b, a effects) bool { return a.overlays > b.overlays }
	threadOpened = func(b, a effects) bool { return a.threads > b.threads }
	apiCalled    = func(b, a effects) bool { return a.calls > b.calls }
	clipWritten  = func(b, a effects) bool { return a.clip != "" && a.clip != b.clip }
)

var focusedKeys = []fkey{
	{name: "R add reaction", key: "R", text: "r", did: overlayShown, what: "the reaction picker"},
	{name: "T reply in thread", key: "T", text: "t", did: threadOpened, what: "the thread"},
	{name: "S share", key: "S", text: "s", did: overlayShown, what: "the share dialog"},
	{name: "F forward", key: "F", text: "f", did: overlayShown, what: "the share dialog"},
	{name: "A add to-do", key: "A", text: "a", did: apiCalled, what: "saved.add"},
	{name: "U mark unread", key: "U", text: "u", did: apiCalled, what: "the mark"},
	{name: "P pin", key: "P", text: "p", did: apiCalled, what: "pins.add"},
	{name: "M remind", key: "M", text: "m", did: overlayShown, what: "the custom reminder dialog"},
	{name: "L copy link", key: "L", text: "l", did: clipWritten, what: "the link on the clipboard"},
	{name: "Mod+Shift+S save", key: "S", mods: key.ModShortcut | key.ModShift, did: apiCalled, what: "saved.add"},
	{name: "Mod+C copy message", key: "C", mods: key.ModShortcut, did: clipWritten, what: "the text on the clipboard", copyC: true},
	{name: "Delete", key: key.NameDeleteForward, did: overlayShown, what: "the delete dialog"},
}

// quiet lays frames out until the API calls stop coming (600 ms without
// one, at most 5 s): the writes an earlier key set off land before the
// next key's effects are measured.
func (k *keysEnv) quiet() {
	n, last := k.effects().calls, time.Now()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		k.frame()
		time.Sleep(20 * time.Millisecond)
		if m := k.effects().calls; m != n {
			n, last = m, time.Now()
		} else if time.Since(last) > 600*time.Millisecond {
			return
		}
	}
}

// settleFor lays frames out until did holds or 2s pass (the writes run off
// the UI goroutine), and reports whether it held.
func (k *keysEnv) settleFor(before effects, did func(b, a effects) bool) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if did(before, k.effects()) {
			return true
		}
		k.frame()
		time.Sleep(20 * time.Millisecond)
	}
	return did(before, k.effects())
}

// Each key on an ordinary message runs its action (Delete on one of the
// viewer's own) and its letter stays out of the input; on an ephemeral
// message only Copy message and Delete are bound (actions_rules.go), and
// every other letter goes to the input instead.
func TestFocusedMessageKeysLikeSlack(t *testing.T) {
	for _, c := range focusedKeys {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			if c.copyC && richclip.Supported() {
				t.Skip("Copy message writes the OS clipboard here (richclip)")
			}
			k := newKeysEnv(t, false)
			normal := tsEphPlain
			if c.key == key.NameDeleteForward {
				normal = tsEphMine
			}
			k.selectMsg(t, normal)
			before := k.effects()
			k.press(c.key, c.mods, c.text)
			if !k.settleFor(before, c.did) {
				t.Errorf("%s on an ordinary message: no %s", c.name, c.what)
			}
			if k.stolen != "" {
				t.Errorf("%s on an ordinary message: the input got %q too", c.name, k.stolen)
			}

			// the ephemeral message: Copy message and Delete still, the rest
			// unbound
			onEph := c.copyC || c.key == key.NameDeleteForward
			k.quiet() // the ordinary message's writes land first
			k.stolen = ""
			k.selectMsg(t, tsEph)
			k.quiet() // and what selecting it sets off
			before = k.effects()
			k.press(c.key, c.mods, c.text)
			did := k.settleFor(before, c.did)
			switch {
			case onEph && !did:
				t.Errorf("%s on the ephemeral message: no %s (Slack keeps it)", c.name, c.what)
			case !onEph && did:
				t.Errorf("%s on the ephemeral message: %s, which Slack has no action for", c.name, c.what)
			}
			if !onEph && c.text != "" && k.stolen != c.text {
				t.Errorf("%s on the ephemeral message: the input got %q, want the unbound letter %q", c.name, k.stolen, c.text)
			}
		})
	}
}

// A key with a modifier it doesn't have is no key of the message's
// (Mousetrap matches modifiers exactly): Shift+R or Alt+R opens no picker,
// and a temporary message (a notice this client made) binds no keys at
// all. A letter no action has goes to the input.
func TestFocusedMessageKeysExactly(t *testing.T) {
	k := newKeysEnv(t, false)
	k.selectMsg(t, tsEphPlain)
	for _, mods := range []key.Modifiers{key.ModShift, key.ModAlt} {
		before := k.effects()
		k.press("R", mods, "")
		if k.settleFor(before, overlayShown) {
			t.Errorf("R with %v opened %d overlays", mods, k.effects().overlays-before.overlays)
		}
	}
	k.stolen = ""
	k.press("X", 0, "x")
	if k.stolen != "x" {
		t.Errorf("x on a selected message: the input got %q", k.stolen)
	}

	ts := k.h.app.LocalEphemeral(tEph, "", "a synthetic local notice")
	until(t, 5*time.Second, "the notice's row", k.frame, func() bool { return k.s.rows[ts] != nil })
	k.selectMsg(t, ts)
	k.stolen = ""
	before := k.effects()
	k.press("T", 0, "t")
	if k.settleFor(before, threadOpened) {
		t.Error("T on the local notice opened a thread")
	}
	if k.stolen != "t" {
		t.Errorf("t on the local notice: the input got %q", k.stolen)
	}
}

// In the thread pane: no thread action (T goes to the reply box), U marks
// the thread unread from the reply, R reacts.
func TestFocusedReplyKeysLikeSlack(t *testing.T) {
	k := newKeysEnv(t, true)
	k.selectMsg(t, tsEphR1)
	before := k.effects()
	k.press("T", 0, "t")
	if k.settleFor(before, threadOpened) {
		t.Error("T on a reply in the thread pane opened a thread")
	}
	if k.stolen != "t" {
		t.Errorf("t on a reply: the reply box got %q, want t", k.stolen)
	}
	for _, c := range []struct {
		key  key.Name
		text string
		did  func(b, a effects) bool
		what string
	}{{"U", "u", apiCalled, "the thread's mark"}, {"R", "r", overlayShown, "the reaction picker"}} {
		k.stolen = ""
		before := k.effects()
		k.press(c.key, 0, c.text)
		if !k.settleFor(before, c.did) {
			t.Errorf("%s on a reply: no %s", c.key, c.what)
		}
		if k.stolen != "" {
			t.Errorf("%s on a reply: the reply box got %q too", c.key, k.stolen)
		}
	}
	// its ephemeral reply: neither (the calls the reply's U set off, the
	// thread's mark and what follows it, land first)
	k.quiet()
	k.selectMsg(t, tsEphR2)
	for _, c := range []struct {
		key  key.Name
		text string
	}{{"U", "u"}, {"R", "r"}} {
		k.quiet() // what selecting the reply sets off (the thread's read mark) lands first
		k.stolen = ""
		before := k.effects()
		k.press(c.key, 0, c.text)
		// no picker, and no thread marked unread from it
		// (subscriptions.thread.mark read=0: the read marks selecting a
		// reply sends are no key's)
		unreadFrom := func() int {
			n := 0
			for _, f := range k.f.called("subscriptions.thread.mark") {
				if f.Get("read") == "0" && f.Get("ts") == tsEphR2 {
					n++
				}
			}
			return n
		}
		marks := unreadFrom()
		if k.settleFor(before, func(b, a effects) bool { return a.overlays > b.overlays || unreadFrom() > marks }) {
			t.Errorf("%s on the ephemeral reply did something (%d overlays more, %d unread marks)", c.key, k.effects().overlays-before.overlays, unreadFrom()-marks)
		}
		if k.stolen != c.text {
			t.Errorf("%s on the ephemeral reply: the reply box got %q", c.key, k.stolen)
		}
	}
}

// P and U on a focused message are the pin and mark unread actions' keys,
// so they're bound only where Slack's rules give the message the action:
//   - P (Zn/q canPin → XRuW canPinMessage): none on a channel_join,
//     channel_leave, group_join or group_leave message, a pinned_item or
//     unpinned_item notice, nor in a conversation the viewer can't post in
//     (archived);
//   - U (QRkh → L4xk canMarkUnread): none on an automated message under
//     system_messages_redesign_m1 (a join, a topic change), nor in an
//     archived channel or one the viewer isn't a member of.
//
// Unbound, the letter goes to the input like any other.

const (
	tRuleKeys = "C0RULEKEY"
	tRuleArc  = "C0RULEARC"
	tRuleOut  = "C0RULEOUT"

	tsRulePlain = "1700000601.000100"
	tsRuleJoin  = "1700000602.000100"
	tsRuleTopic = "1700000603.000100"
	tsRuleArc   = "1700000604.000100"
	tsRuleOut   = "1700000605.000100"
)

func TestFocusedKeysFollowPinAndUnreadRules(t *testing.T) {
	app, f := newTestApp(t)
	app.S.PutConv(slack.Conversation{ID: tRuleKeys, Name: "rulekeys", IsChannel: true, IsMember: true, NumMembers: 3})
	app.S.PutConv(slack.Conversation{ID: tRuleArc, Name: "rulearc", IsChannel: true, IsMember: true, IsArchived: true, NumMembers: 3})
	app.S.PutConv(slack.Conversation{ID: tRuleOut, Name: "ruleout", IsChannel: true, NumMembers: 3})
	app.S.SetLatest(tRuleKeys, []slack.Message{
		{Type: "message", TS: tsRulePlain, User: "UALICE", Text: "a synthetic plan"},
		{Type: "message", TS: tsRuleJoin, User: "UBOB", Subtype: "channel_join", Text: "<@UBOB> has joined the channel"},
		{Type: "message", TS: tsRuleTopic, User: "UALICE", Subtype: "channel_topic", Text: "set the channel topic: synthetic"},
	}, false)
	app.S.SetLatest(tRuleArc, []slack.Message{{Type: "message", TS: tsRuleArc, User: "UALICE", Text: "an archived synthetic note"}}, false)
	app.S.SetLatest(tRuleOut, []slack.Message{{Type: "message", TS: tsRuleOut, User: "UALICE", Text: "a synthetic note outside"}}, false)
	for _, c := range []struct {
		name, ch, ts string
		key          key.Name
		text, method string
		bound        bool
	}{
		{"P pins a plain message", tRuleKeys, tsRulePlain, "P", "p", "pins.add", true},
		{"P on a join", tRuleKeys, tsRuleJoin, "P", "p", "pins.add", false},
		{"P in an archived channel", tRuleArc, tsRuleArc, "P", "p", "pins.add", false},
		{"U marks a plain message unread", tRuleKeys, tsRulePlain, "U", "u", "conversations.mark", true},
		{"U on a join", tRuleKeys, tsRuleJoin, "U", "u", "conversations.mark", false},
		{"U on a topic change", tRuleKeys, tsRuleTopic, "U", "u", "conversations.mark", false},
		{"U in an archived channel", tRuleArc, tsRuleArc, "U", "u", "conversations.mark", false},
		{"U where the viewer isn't a member", tRuleOut, tsRuleOut, "U", "u", "conversations.mark", false},
	} {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			k := newRuleKeysEnv(t, app, f, c.ch, c.ts)
			k.selectMsg(t, c.ts)
			k.quiet()
			n := len(f.called(c.method))
			k.press(c.key, 0, c.text)
			k.quiet()
			ran := len(f.called(c.method)) > n
			switch {
			case c.bound && !ran:
				t.Errorf("%s: no %s", c.name, c.method)
			case c.bound && k.stolen != "":
				t.Errorf("%s: the action ran and the input got %q too", c.name, k.stolen)
			case !c.bound && ran:
				t.Errorf("%s: %s went out, where Slack binds no %s", c.name, c.method, c.key)
			case !c.bound && k.stolen != c.text:
				t.Errorf("%s: the input got %q, want the letter %q", c.name, k.stolen, c.text)
			}
		})
	}
}

// newRuleKeysEnv is a keysEnv over channel ch of app, with ts laid out.
func newRuleKeysEnv(t *testing.T, app *core.App, f *fakeSlack, ch, ts string) *keysEnv {
	t.Helper()
	e := &ctxEnv{t: t, h: &ctxHost{coreHost: coreHost{app: app, th: theme.New(false)}}, now: time.Now()}
	k := &keysEnv{ctxEnv: e, kh: &keysHost{ctxHost: e.h}, f: f}
	cv := NewChannelView(k.kh, ch)
	cv.Preview = true
	cv.SetSteal(func(gtx layout.Context, text string, keys []key.Event) event.Tag {
		k.stolen += text
		return nil
	})
	k.s, k.lay = cv.s, cv.Layout
	until(t, 5*time.Second, "the row "+ts, k.frame, func() bool { return k.s.rows[ts] != nil })
	return k
}

// listAddHost is ctxHost with the ui root's "Add to list…" (ListAdder).
type listAddHost struct {
	*ctxHost
	added []core.Message
}

func (h *listAddHost) AddMessageToList(m core.Message) { h.added = append(h.added, m) }

// KeyboardMode is the shell's (messages.KeyboardModer): these tests select
// the message with the keyboard, which V needs (MessageActions binds its
// keys with keyboard focus only).
func (h *listAddHost) KeyboardMode() bool { return true }

// V on the keyboard-selected message is its "Add to list…" (Slack's
// add_to_list action, shortcut P2.ADD_TO_LIST: "v").
func TestAddToListShortcut(t *testing.T) {
	e := newCtxEnv(t)
	lh := &listAddHost{ctxHost: e.h}
	e.v = NewChannelView(lh, tGen)
	e.v.Preview = true
	until(t, 5*time.Second, "the rows laid out", e.frame, func() bool { return e.row(tsCtxFile) != nil })
	if !e.v.FocusNewest(func() {}) {
		t.Fatal("no message to select")
	}
	for k := 0; k < 3; k++ { // the focus frame holds that frame's events
		e.frame()
	}
	e.r.Queue(key.Event{Name: "V", State: key.Press}, key.Event{Name: "V", State: key.Release})
	e.frame()
	e.frame()
	if len(lh.added) != 1 || lh.added[0].TS != tsCtxFile {
		t.Fatalf("Add to list for %v", lh.added)
	}
}
