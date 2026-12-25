package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/pluginlib"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

// Karim's capture (α.109, 2026-11-19): a DM's message link drawn as the
// pill "Unknown author". Slack labels a message slug for the linked
// message itself (getMessageSlugAttributes, client-boot N1tw): the
// message from the messages store (wClv getMessageByTimestamp), fetched
// by id when the store doesn't hold it (Za0J: messages.list), and its
// sender (hVKV getMsgSenderEntity) named as the members store names them
// (xbeB, getMemberById: users/info for one it doesn't hold). The
// element's author_id plays no part. While messages.list is out the
// pill is the Unavailable variant, "Private message"; "Unknown author"
// only while the sender is the members fetch's unknown stub.
//
// The DM holds two links: one whose element has no author_id, to a
// message of the same DM from the partner, and one whose author_id is a
// member nobody has fetched or asked for, to that member's message in a
// channel whose history the client never loaded. Synthetic people and
// text only.

// slugPermalink is a synthetic permalink to ts of ch.
func slugPermalink(ch, ts string) string {
	return "https://fakeslack.slack.com/archives/" + ch + "/p" + strings.ReplaceAll(ts, ".", "")
}

// slugBlocks is a rich_text message "see " and a message_mention of ts
// in ch, with author_id when author is set (Slack's composer sends one
// when it knew the linked message's sender).
func slugBlocks(ch, ts, author string) json.RawMessage {
	el := map[string]any{"type": "message_mention", "channel_id": ch, "message_ts": ts, "url": slugPermalink(ch, ts),
		"text": slugPermalink(ch, ts)}
	if author != "" {
		el["author_id"] = author
	}
	b, _ := json.Marshal([]any{map[string]any{"type": "rich_text", "block_id": "s" + strings.ReplaceAll(ts, ".", ""),
		"elements": []any{map[string]any{"type": "rich_text_section", "elements": []any{
			map[string]any{"type": "text", "text": "see "}, el}}}}})
	return b
}

// slugShownIn is the label the row of ts drew for its message slug (the
// body's text after "see "), and whether the row was drawn.
func slugShownIn(rows []messages.SenderView, ts string) (string, bool) {
	for _, sv := range rows {
		if sv.TS == ts {
			return strings.TrimSpace(strings.TrimPrefix(sv.Text, "see ")), true
		}
	}
	return "", false
}

// dmRows are the rows the DM's list drew in the last frame.
func dmRows(e *perfEnv, ch string) []messages.SenderView {
	var out []messages.SenderView
	for _, sv := range dmSenders(e, ch) {
		out = append(out, sv)
	}
	return out
}

// holdID makes a users/info request that asks for id wait until release.
func (l *usersInfoLog) holdID(id string) {
	l.mu.Lock()
	l.hold[id] = true
	l.mu.Unlock()
}

// waitSlug runs frames until rows() draws ts's slug as want, reporting
// (not stopping the test) what it drew instead when d runs out.
func waitSlug(t *testing.T, e *perfEnv, what string, rows func() []messages.SenderView, ts, want string, d time.Duration) bool {
	t.Helper()
	got, drawn := "", false
	for dl := time.Now().Add(d); time.Now().Before(dl); time.Sleep(5 * time.Millisecond) {
		e.frame()
		if got, drawn = slugShownIn(rows(), ts); drawn && got == want {
			return true
		}
	}
	if !drawn {
		t.Errorf("%s: the row of %s wasn't drawn", what, ts)
	} else {
		t.Errorf("%s: the pill reads %q, want %q (Slack's)", what, got, want)
	}
	return false
}

// keepSlugs runs frames for d, reporting each frame that draws a slug of
// want otherwise.
func keepSlugs(t *testing.T, e *perfEnv, what string, rows func() []messages.SenderView, want map[string]string, d time.Duration) {
	t.Helper()
	bad := 0
	for dl := time.Now().Add(d); time.Now().Before(dl); time.Sleep(5 * time.Millisecond) {
		e.frame()
		r := rows()
		for ts, w := range want {
			if got, drawn := slugShownIn(r, ts); drawn && got != w {
				if bad++; bad <= 3 {
					t.Errorf("%s: a frame draws %s's pill as %q, want %q (Slack's)", what, ts, got, w)
				}
			}
		}
	}
}

func TestDMMessageSlugsLikeSlack(t *testing.T) {
	sz := fakeslack.Small
	sz.MessagesByID = true // messages.list answers by ts, as Slack's does
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	partner := fs.UserIDs()[62]
	const dm = "D0DMSLUG0001" // a closed DM the test opens
	fs.AddClosedDM(dm, partner)
	users := watchUsersInfo(t, fs) // every users/info ask, from boot on
	// The launch channel's header reads its first members (edge
	// users/list, as Slack's fetchChannelFirstNMembers does, whose
	// processMembers puts them in the members store), sent as the boot
	// opens the channel, right when waitReady returns. Picked while that
	// read was out, the second link's sender was one of the members it
	// brings, named as soon as it answered with their users/info still
	// held: the pill read their name, never "Unknown author" (ci,
	// 2026-11-22, on a loaded runner). The read answers 300 ms late here,
	// so that order fails every run, and the pick waits for it.
	fs.SetFault("edge/users/list", fakeslack.Fault{Delay: 300 * time.Millisecond})
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	c := e.a.Core()
	e.until("the launch channel's header reads", 10*time.Second, func() bool {
		launch := e.a.router.Current().Channel()
		return launch != "" && e.a.data.tabsDone[launch]
	})
	fs.SetFault("edge/users/list", fakeslack.Fault{})
	// the second link's sender: a member nothing has fetched or asked
	// for, posting in a public channel whose history nothing loaded (not
	// the first channel, which a launch opens)
	var other, ch string
	for _, id := range fs.UserIDs()[1:] {
		if _, held := c.S.RawUser(id); id != fakeslack.SelfID && id != partner && !held && !users.wasAsked(id) && !c.S.Nonexistent(id) {
			other = id
			break
		}
	}
	chans := fs.ChannelIDs()
	for i := len(chans) - 1; i > 0; i-- {
		if k, ok := c.S.ConvKind(chans[i]); ok && k == "public" && e.loadedMessages(chans[i]) == 0 {
			ch = chans[i]
			break
		}
	}
	if other == "" || ch == "" {
		t.Fatalf("no member nothing asked for (%q), or no public channel nothing loaded (%q)", other, ch)
	}
	users.holdID(other) // its users/info waits for the test
	in := " in #" + strings.TrimPrefix(c.S.ChannelName(ch), "#")
	// the messages, once the client is up: nothing could read them at boot
	linked, _ := fs.PostQuiet(dm, partner, "a synthetic line the first link points at")
	farTS, _ := fs.PostQuiet(ch, other, "a synthetic line the second link points at")
	noAuthor := fs.PostBlocksQuiet(dm, fakeslack.SelfID, slugPermalink(dm, linked), slugBlocks(dm, linked, ""))
	withAuthor := fs.PostBlocksQuiet(dm, fakeslack.SelfID, slugPermalink(ch, farTS), slugBlocks(ch, farTS, other))
	fs.PostReplyQuiet(dm, noAuthor, partner, "a synthetic reply") // a thread to open on the first link
	if _, ok := c.S.FindHeld(ch, farTS); ok {
		t.Fatal("the second link's message is held before anything asked for it: the case checks nothing")
	}
	releaseList, listed := holdCalls(t, fs, "messages.list") // the messages fetch by id
	rows := func() []messages.SenderView { return dmRows(e, dm) }

	e.openChannel(dm)
	e.until("the DM's history", 20*time.Second, func() bool { return e.loadedMessages(dm) > 0 })
	e.toLatest()
	e.until("the links' rows", 20*time.Second, func() bool {
		r := rows()
		_, a := slugShownIn(r, noAuthor)
		_, b := slugShownIn(r, withAuthor)
		return a && b
	})
	e.until("the partner fetched", 10*time.Second, func() bool { _, ok := c.S.RawUser(partner); return ok })
	pn, _ := c.S.MemberNameHeld(partner)
	if pn == "" {
		t.Fatal("the partner has no name to show")
	}

	// messages.list held: the link without an author_id names the
	// partner, who sent the message it links to (the store holds it: the
	// DM's history); the other one's message isn't there yet, Slack's
	// Unavailable variant
	ok1 := waitSlug(t, e, "no author_id, the message held", rows, noAuthor, pn, 10*time.Second)
	ok2 := waitSlug(t, e, "messages.list out", rows, withAuthor, "Private message", 10*time.Second)
	if ok1 && ok2 {
		keepSlugs(t, e, "messages.list out", rows, map[string]string{noAuthor: pn, withAuthor: "Private message"}, 300*time.Millisecond)
	}
	if listed() == 0 {
		t.Error("nothing asked messages.list for the second link's message (getMessageByTimestamp's fetch)")
	}

	// the case needs a sender only their users/info (held) names
	if _, held := c.S.RawUser(other); held {
		t.Fatalf("the second link's sender is in the store with their users/info held (%d edge users/list calls): something else fetched them, and the case checks nothing",
			fs.CallCount("edge/users/list"))
	}

	// messages.list answers, users/info for its sender still out: the
	// sender is the members fetch's unknown stub, "Unknown author"
	releaseList()
	if waitSlug(t, e, "the message in, its sender's users/info out", rows, withAuthor, "Unknown author"+in, 10*time.Second) {
		// the label's read asks for the sender (getMemberById), on the
		// member fetcher's next tick; the pill stays the unknown stub's
		// while that is out
		for dl := time.Now().Add(10 * time.Second); !users.wasAsked(other) && time.Now().Before(dl); time.Sleep(5 * time.Millisecond) {
			e.frame()
		}
		if !users.wasAsked(other) {
			t.Error("nothing asked users/info for the second link's sender")
		}
		keepSlugs(t, e, "its sender's users/info out", rows, map[string]string{noAuthor: pn, withAuthor: "Unknown author" + in}, 300*time.Millisecond)
	}

	// users/info answers: the pill names the sender, and from then on no
	// frame draws "Unknown author" or "Private message" where Slack names
	// them
	users.release()
	e.until("the second link's sender fetched", 10*time.Second, func() bool { _, ok := c.S.RawUser(other); return ok })
	on, _ := c.S.MemberNameHeld(other)
	if on == "" {
		t.Fatal("the second link's sender has no name to show")
	}
	if waitSlug(t, e, "both answered", rows, withAuthor, on+in, 10*time.Second) {
		keepSlugs(t, e, "both answered", rows, map[string]string{noAuthor: pn, withAuthor: on + in}, 300*time.Millisecond)
	}

	// the thread pane on the first link's message draws it as its root
	e.a.OpenThread(dm, noAuthor)
	e.until("the thread", 15*time.Second, func() bool {
		tv := e.threadView(dm, noAuthor)
		return tv != nil && tv.ContentHeight() > 0
	})
	thread := func() []messages.SenderView {
		if tv := e.threadView(dm, noAuthor); tv != nil {
			return tv.Senders()
		}
		return nil
	}
	if waitSlug(t, e, "the thread pane", thread, noAuthor, pn, 10*time.Second) {
		keepSlugs(t, e, "the thread pane", thread, map[string]string{noAuthor: pn}, 300*time.Millisecond)
	}
	for _, r := range [][]messages.SenderView{rows(), thread()} {
		for _, sv := range r {
			if strings.Contains(sv.Text, "Unknown author") {
				t.Errorf("row %s draws %q", sv.TS, sv.Text)
			}
		}
	}
}

// Karim, 2026-11-19 (α.111/α.112): "unknown author for dms", in "dm's
// messages". A DM's rows name their senders the way Slack's do: the
// connected MessageSender (boot-shared JA+h) reads the member through
// getMemberById (client-boot DOS4 nv), whose UnknownFetchManager (0mwJ,
// made in DOS4 H) fetches a member the store doesn't hold from the first
// lookup on (its isEnabled is on outside Slack's test runners), and
// BaseMessageSender (AC4g) draws BaseMissingMember (MJkf) for the stub
// ("unknown") and for a member users/info didn't return ("non-existent",
// unless something names it). A message with no user, no username and no
// bot is isUnknown too (JA+h's z stays true): the bar, never a word.
//
// Each case opens a DM the way the viewer can (its route, as the sidebar
// and the switcher do; a notification's jump; a launch that restores it),
// with its partner a member nothing has fetched yet. Synthetic people and
// text only.

// dmSenders are the senders the DM's list drew in the last frame, by ts.
func dmSenders(e *perfEnv, ch string) map[string]messages.SenderView {
	out := map[string]messages.SenderView{}
	cv := e.a.convos[ch+"/"]
	if cv == nil {
		return out
	}
	l, ok := cv.list.(channelList)
	if !ok {
		return out
	}
	for _, sv := range l.Senders() {
		out[sv.TS] = sv
	}
	return out
}

// dmSendersDump is what the DM's rows drew, for a failure.
func dmSendersDump(e *perfEnv, ch string, tss ...string) string {
	s := dmSenders(e, ch)
	var out []string
	for _, ts := range tss {
		sv, ok := s[ts]
		if !ok {
			out = append(out, ts+": not drawn")
			continue
		}
		out = append(out, fmt.Sprintf("%s: user %q name %q missing %d", ts, sv.User, sv.Name, sv.Missing))
	}
	return strings.Join(out, "; ")
}

// memberNameOf is the name a row draws for member id as the store holds
// them ("" when it doesn't).
func memberNameOf(c *core.App, id string) string {
	u, ok := c.S.RawUser(id)
	if !ok {
		return ""
	}
	return store.DisplayName(u)
}

// usersInfoLog records the ids edge users/info is asked for; hold, when
// set, makes a request that asks for it wait until release.
type usersInfoLog struct {
	mu    sync.Mutex
	asked map[string]int
	hold  map[string]bool
	gate  chan struct{}
	once  sync.Once
}

func watchUsersInfo(t *testing.T, fs *fakeslack.Server, hold ...string) *usersInfoLog {
	l := &usersInfoLog{asked: map[string]int{}, hold: map[string]bool{}, gate: make(chan struct{})}
	for _, id := range hold {
		l.hold[id] = true
	}
	fs.SetEdgeHook(func(method string, body map[string]json.RawMessage) (any, bool) {
		if method != "edge/users/info" {
			return nil, false
		}
		var up map[string]int
		_ = json.Unmarshal(body["updated_ids"], &up)
		held := false
		l.mu.Lock()
		for id := range up {
			l.asked[id]++
			held = held || l.hold[id]
		}
		l.mu.Unlock()
		if held {
			<-l.gate
		}
		return nil, false
	})
	t.Cleanup(func() { l.release(); fs.SetEdgeHook(nil) }) // before fs.Close: a held request has to answer
	return l
}

func (l *usersInfoLog) release() { l.once.Do(func() { close(l.gate) }) }

func (l *usersInfoLog) wasAsked(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.asked[id] > 0
}

// dmFixture is a closed DM (no sidebar row, so boot fetches nobody for
// it) with partner, holding a message from the partner and one from the
// viewer, newest last.
type dmFixture struct {
	ch, partner      string
	fromPartner, own string
}

func addDMFixture(fs *fakeslack.Server, ch, partner string) dmFixture {
	fs.AddClosedDM(ch, partner)
	f := dmFixture{ch: ch, partner: partner}
	f.fromPartner, _ = fs.PostQuiet(ch, partner, "a synthetic line from the partner")
	f.own, _ = fs.PostQuiet(ch, fakeslack.SelfID, "the viewer's synthetic answer")
	return f
}

// waitNamed waits for the DM's partner's and the viewer's messages to be
// drawn with their names (want: the partner's), never a bar, an id or
// "Unknown".
func waitNamed(t *testing.T, e *perfEnv, f dmFixture, what string, d time.Duration) {
	t.Helper()
	c := e.a.Core()
	dl := time.Now().Add(d)
	for {
		e.frame()
		s := dmSenders(e, f.ch)
		p, own := s[f.fromPartner], s[f.own]
		pn, sn := memberNameOf(c, f.partner), memberNameOf(c, fakeslack.SelfID)
		if pn != "" && sn != "" && p.Name == pn && p.Missing == core.MemberKnown && own.Name == sn && own.Missing == core.MemberKnown {
			return
		}
		if time.Now().After(dl) {
			t.Fatalf("%s: the DM's senders after %v: %s (the store names the partner %q, the viewer %q)", what, d,
				dmSendersDump(e, f.ch, f.fromPartner, f.own), pn, sn)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// noUnknownWord fails when a frame draws Clack's old "Unknown" sender or
// one of ids: Slack draws neither (BaseMissingMember adds no text).
func noUnknownWord(t *testing.T, e *perfEnv, f dmFixture, what string, ids ...string) {
	t.Helper()
	for ts, sv := range dmSenders(e, f.ch) {
		if sv.Name == "Unknown" {
			t.Errorf("%s: message %s's sender is drawn as %q (user %q, missing %d)", what, ts, sv.Name, sv.User, sv.Missing)
		}
		for _, id := range ids {
			if id != "" && strings.Contains(sv.Name, id) {
				t.Errorf("%s: message %s's sender draws the id %s (%q)", what, ts, id, sv.Name)
			}
		}
	}
}

// dmToLatest scrolls the open DM to its newest message and waits for the
// fixture's rows.
func dmToLatest(t *testing.T, e *perfEnv, f dmFixture, what string) {
	t.Helper()
	e.until(what+": the DM's history", 20*time.Second, func() bool { return e.loadedMessages(f.ch) > 0 })
	e.toLatest()
	e.until(what+": the fixture's rows", 20*time.Second, func() bool {
		s := dmSenders(e, f.ch)
		_, a := s[f.fromPartner]
		_, b := s[f.own]
		return a && b
	})
}

func TestDMSendersLikeSlack(t *testing.T) {
	// Opened once the client is up (the sidebar's and the switcher's
	// route): the partner's row is the unknown stub while users/info is
	// out, the viewer's is named, and the name follows the answer with
	// no other input.
	t.Run("opened", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { fs.Close() })
		partner := fs.UserIDs()[61]
		f := addDMFixture(fs, "D0DMUAOPEN1", partner)
		l := watchUsersInfo(t, fs, partner)
		e := startEnv(t, fs, t.TempDir())
		e.waitReady()
		c := e.a.Core()
		if _, ok := c.S.RawUser(partner); ok {
			t.Fatal("the partner was fetched before the DM opened: the case checks nothing")
		}
		e.openChannel(f.ch)
		dmToLatest(t, e, f, "opened")
		e.until("users/info asked for the partner", 10*time.Second, func() bool { return l.wasAsked(partner) })
		e.settle(200 * time.Millisecond)
		if sv := dmSenders(e, f.ch)[f.fromPartner]; sv.Missing != core.MemberUnknown || sv.Name != "" {
			t.Errorf("held: the partner's row %+v, want BaseMissingMember's loading bar", sv)
		}
		if sv, n := dmSenders(e, f.ch)[f.own], memberNameOf(c, fakeslack.SelfID); n == "" || sv.Name != n {
			t.Errorf("held: the viewer's row %+v, want %q", sv, n)
		}
		noUnknownWord(t, e, f, "held", partner)
		l.release()
		waitNamed(t, e, f, "after users/info", 10*time.Second)
	})

	// A notification's jump (notificationClicked → jumpToMessage) to the
	// partner's message.
	t.Run("notification", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { fs.Close() })
		f := addDMFixture(fs, "D0DMUANOTE1", fs.UserIDs()[62])
		e := startEnv(t, fs, t.TempDir())
		e.waitReady()
		e.a.notificationClicked(f.ch, f.fromPartner, "", "")
		e.frame()
		if got := e.a.router.Current().Channel(); got != f.ch {
			t.Fatalf("the notification opened %q, want %s", got, f.ch)
		}
		dmToLatest(t, e, f, "notification")
		waitNamed(t, e, f, "notification", 10*time.Second)
		noUnknownWord(t, e, f, "notification", f.partner)
	})

	// A launch that restores the DM (ui.json's route, a warm start) while
	// boot's calls are still out: Slack's UnknownFetchManager asks for a
	// member the first frame misses, whatever the boot is doing. The
	// partner isn't in the metadata cache (the last session never drew
	// the DM), and the header's conversations.info, whose EnsureUsers
	// names the partner on its own, is held too: the rows name the
	// partner through the lazy fetcher alone, as Slack's do.
	t.Run("restored", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { fs.Close() })
		f := addDMFixture(fs, "D0DMUAREST1", fs.UserIDs()[63])
		home := freezeHome(t)
		e1 := startEnv(t, fs, home)
		e1.waitReady()
		e1.settle(300 * time.Millisecond)
		<-e1.a.data.stop() // meta.json and the boot data
		e1.shutdown()
		setUIRoute(t, home, "c/"+f.ch)
		release, held := holdCalls(t, fs, "users.conversations", "conversations.info") // boot can't finish, nor the header read
		e := startEnv(t, fs, home)
		c := e.a.Core()
		if _, ok := c.S.RawUser(f.partner); ok {
			t.Fatal("the partner is in the metadata cache: the case checks nothing")
		}
		dmToLatest(t, e, f, "restored")
		if held() == 0 {
			t.Fatal("users.conversations wasn't held: the case checks nothing")
		}
		waitNamed(t, e, f, "restored, boot still out", 10*time.Second)
		if !e.a.data.booted.IsZero() {
			t.Fatal("core finished booting while users.conversations was held")
		}
		noUnknownWord(t, e, f, "restored", f.partner)
		release()
		e.waitReady()
		waitNamed(t, e, f, "restored, booted", 10*time.Second)
	})

	// A partner users/info doesn't return: BaseMissingMember's
	// non-existent bar ("Private user info"), never the id or a word.
	t.Run("nonexistent", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { fs.Close() })
		const ghost = "U0DMUAGHOST1" // no such member
		f := addDMFixture(fs, "D0DMUAGONE1", ghost)
		e := startEnv(t, fs, t.TempDir())
		e.waitReady()
		c := e.a.Core()
		e.openChannel(f.ch)
		dmToLatest(t, e, f, "nonexistent")
		e.until("the ghost's non-existent bar", 10*time.Second, func() bool {
			sv := dmSenders(e, f.ch)[f.fromPartner]
			return c.S.Nonexistent(ghost) && sv.Missing == core.MemberNonExistent && sv.Name == ""
		})
		if sv, n := dmSenders(e, f.ch)[f.own], memberNameOf(c, fakeslack.SelfID); sv.Name != n || n == "" {
			t.Errorf("the viewer's row %+v, want %q", sv, n)
		}
		noUnknownWord(t, e, f, "nonexistent", ghost)
	})

	// A DM message with no user, no username and no bot (JA+h: isUnknown
	// stays true): BaseMissingMember's bar, never "Unknown".
	t.Run("userless", func(t *testing.T) {
		fs, err := fakeslack.Start(fakeslack.Small)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { fs.Close() })
		f := addDMFixture(fs, "D0DMUANONE1", fs.UserIDs()[64])
		// a bot nothing returns (no username, no bot_profile): getBotById's
		// stub while bots.info is out, non-existent once it said nothing
		const ghostBot = "B0DMUAGHOST1"
		botTS := fs.PostBotQuiet(f.ch, ghostBot, "", "a synthetic line from a bot nobody knows")
		bare, _ := fs.PostQuiet(f.ch, "", "a synthetic line nobody signed")
		e := startEnv(t, fs, t.TempDir())
		e.waitReady()
		c := e.a.Core()
		e.openChannel(f.ch)
		dmToLatest(t, e, f, "userless")
		waitNamed(t, e, f, "userless", 10*time.Second)
		e.until("the bare message's row", 10*time.Second, func() bool { _, ok := dmSenders(e, f.ch)[bare]; return ok })
		if sv := dmSenders(e, f.ch)[bare]; sv.Missing != core.MemberUnknown || sv.Name != "" {
			t.Errorf("a message with no user, username or bot: %+v, want BaseMissingMember's unknown bar", sv)
		}
		e.until("the unknown bot's non-existent bar", 10*time.Second, func() bool {
			sv, ok := dmSenders(e, f.ch)[botTS]
			return ok && sv.Missing == core.MemberNonExistent && sv.Name == ""
		})
		if _, ok := c.S.Bot(ghostBot); ok || !botGone(c, ghostBot) {
			t.Errorf("the unknown bot: stored %v, non-existent %v", ok, botGone(c, ghostBot))
		}
		noUnknownWord(t, e, f, "userless", ghostBot)
	})
}

// botGone is store.BotNonexistent: whether nothing returned bot id (the
// red evidence commit, on a tree without it, stubs this file).
func botGone(c *core.App, id string) bool { return c.S.BotNonexistent(id) }

// Karim, 2026-11-21 (Windows, α.113): "got a message from system slack and
// didnt notice until i opened normal slack", then "not slack bot but
// straight up slack". It was their DM with the Slack system user (USLACK,
// "Slack", served is_bot false), where apps post bot_message with no user
// (Hack Club's welcome app does). fakeslack's Size.SystemDM serves that DM
// in the real account's shape.
//
// Slack's rules for its sidebar row and its counts (web client build
// 35b42de8b870):
//   - The row goes under Apps: uSoP getDefaultSectionType files a DM whose
//     member qSRE isAppOrBot calls an app (is_app_user, is_bot or the id
//     "USLACK") there, and lJBI keeps an open DM, or a closed one that is
//     unread.
//   - Its badge is its unread count: fgSa shouldCountUnreadsInModel counts
//     an unmuted IM's unreads and shouldUseUnreadCountAsMentionCount makes
//     them its highlights (9dui refreshFilteredUnreadChannelCounts). Only
//     the rail's DMs badge leaves bot DMs out (boot-shared rHEx); the row
//     doesn't.
//   - client.counts (mtwS applyCountsToChannels): an IM's or group DM's
//     unread count is mention_count || has_unreads.
//   - A post on the socket counts (0CqO updateUnreadCounts,
//     countUnreadMessages over qxvW canCountAsUnreadForCurrentUser): a
//     bot_message with no user isn't the viewer's own.
//   - im_marked (boot-render conversationMarked) moves last_read; read
//     through the newest post, the DM is read.

// systemDMFake starts Small with the system DM; set runs on the fake
// before the client starts.
func systemDMFake(t *testing.T, set func(fs *fakeslack.Server)) *fakeslack.Server {
	t.Helper()
	sz := fakeslack.Small
	sz.SystemDM = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	if set != nil {
		set(fs)
	}
	return fs
}

// systemDMRow is the system DM's row as the sidebar draws it: the type of
// the section it sits in ("" when it has no row), whether its name is
// bold and the badge it draws (0: none).
func systemDMRow(a *App) (section string, bold bool, badge int) {
	m := a.model()
	for _, r := range a.sidebar.rows {
		if r.kind != sbConv || r.key != fakeslack.SystemDMID {
			continue
		}
		section = "?" + r.section
		for _, s := range m.Sections {
			if s.ID == r.section {
				section = s.Type
			}
		}
		break
	}
	if c := m.conv(fakeslack.SystemDMID); c != nil {
		bold, badge = c.Unread && !c.Muted && !a.focusQuiet(), c.Mentions
	}
	return section, bold, badge
}

// waitSystemDMRow waits for the system DM's row to sit under Apps with
// its name bold or not and badge, failing with what it read last.
func waitSystemDMRow(t *testing.T, e *perfEnv, what string, bold bool, badge int, d time.Duration) {
	t.Helper()
	dl := time.Now().Add(d)
	for {
		e.frame()
		sec, b, n := systemDMRow(e.a)
		if (sec == "apps" || sec == "recent_apps") && b == bold && n == badge {
			return
		}
		if time.Now().After(dl) {
			t.Fatalf("%s: the system DM's row is in section %q, bold %v, badge %d; want it under Apps, bold %v, badge %d",
				what, sec, b, n, bold, badge)
		}
		time.Sleep(time.Millisecond)
	}
}

// systemDMInject delivers a realtime event for the system DM as the
// socket would (the UI tests run without one).
func systemDMInject(e *perfEnv, ev map[string]any) {
	raw, _ := json.Marshal(ev)
	typ, _ := ev["type"].(string)
	e.a.Core().Inject(slack.Event{Type: typ, Channel: json.RawMessage(strconv.Quote(fakeslack.SystemDMID)), Raw: raw})
}

// systemDMPost has the app post into the DM on the socket, in the real
// posts' shape; it returns the post's ts.
func systemDMPost(e *perfEnv, text string) string {
	ts, ev := e.fs.PostSystemDMQuiet(text)
	systemDMInject(e, ev)
	return ts
}

// systemDMRecount has core read client.counts again (an
// update_thread_state asks for it) and waits for the answer to land.
func systemDMRecount(t *testing.T, e *perfEnv) {
	t.Helper()
	before := e.fs.CallCount("client.counts")
	e.a.Core().Inject(slack.Event{Type: "update_thread_state", Raw: json.RawMessage(`{"type":"update_thread_state"}`)})
	e.until("client.counts read again", 15*time.Second, func() bool { return e.fs.CallCount("client.counts") > before })
	e.settle(time.Second) // the fake counts the call before it answers
}

// The DM's row over a session and a restart: under Apps, plain while read;
// each post on the socket makes it bold and counts one more on its badge;
// client.counts read again agrees; read in another client (im_marked) it
// is plain again; and after a restart a post made while Clack was closed
// is bold with a 1 from boot's client.counts.
func TestSystemDMRowLikeSlack(t *testing.T) {
	fs := systemDMFake(t, nil)
	home := freezeHome(t)
	e := startEnv(t, fs, home)
	e.waitReady()
	waitSystemDMRow(t, e, "both of the app's posts read", false, 0, 20*time.Second)
	if c := e.a.model().conv(fakeslack.SystemDMID); c == nil || c.Name != "Slack" {
		t.Fatalf("the system DM's row %+v, want it named Slack", c)
	}

	systemDMPost(e, "a synthetic sign-in notice")
	waitSystemDMRow(t, e, "one post on the socket", true, 1, 10*time.Second)
	second := systemDMPost(e, "another synthetic notice")
	waitSystemDMRow(t, e, "two posts on the socket", true, 2, 10*time.Second)
	systemDMRecount(t, e)
	waitSystemDMRow(t, e, "client.counts read again after two posts", true, 2, 10*time.Second)

	systemDMInject(e, fs.ReadSystemDMElsewhere(second))
	waitSystemDMRow(t, e, "read in another client (im_marked)", false, 0, 10*time.Second)

	<-e.a.data.stop()
	e.shutdown()
	fs.PostSystemDMQuiet("a synthetic notice while Clack was closed")
	e2 := startEnv(t, fs, home)
	e2.waitReady()
	waitSystemDMRow(t, e2, "after a restart, one post made while Clack was closed", true, 1, 20*time.Second)
}

// client.counts can answer an IM unread with no mentions (has_unreads
// true, mention_count 0). Slack's applyCountsToChannels reads it as one
// unread message, mention_count || has_unreads, and an IM's badge is its
// unread count: the row is bold with a 1, at boot and after client.counts
// is read again.
func TestSystemDMUnreadWithoutMentionsLikeSlack(t *testing.T) {
	fs := systemDMFake(t, func(fs *fakeslack.Server) {
		fs.SetSystemDMMentions(false)
		fs.PostSystemDMQuiet("a synthetic notice before Clack started")
		fs.PostSystemDMQuiet("another synthetic notice before Clack started")
	})
	e := startEnv(t, fs, freezeHome(t))
	e.waitReady()
	waitSystemDMRow(t, e, "unread at boot, client.counts with no mentions", true, 1, 20*time.Second)
	systemDMRecount(t, e)
	waitSystemDMRow(t, e, "client.counts read again", true, 1, 10*time.Second)
}

// Karim (2026-11-14, macOS): on a fresh launch a message's sender drew as
// its raw user id where the name belongs. Core loads messages without
// their people (core/lazy_users.go) and a row looks its sender and the
// members its text mentions up as it draws, so a member the store doesn't
// hold yet is getMemberById's unknown stub until users/info answers: the
// row drew m.User meanwhile, and a mention its parsed "@U…". Slack draws
// BaseMissingMember (MissingText's bar) for both, and the names once the
// fetch upserts the members (core's "names" event here).
//
// This channel ends with messages from an id users/info doesn't know, the
// viewer, a bot, a member of the generated history, and a member nothing
// else names who mentions another; users/info is held while those two are
// asked for. Held: the sender and the mention are bars, the viewer and
// the bot are named. Released: both names, drawn again on "names" with no
// other input. The unknown id ends as the non-existent bar. No frame
// draws an id. Synthetic people.
func TestUnknownMembersDrawPlaceholders(t *testing.T) {
	sz := fakeslack.Small
	sz.Authors = 20 // the generated messages' people: the first 20 users
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	ids := fs.UserIDs()
	sender, mentioned := ids[len(ids)-1], ids[len(ids)-2]
	const ghost = "U0GHOSTUSER1" // no such member: users/info leaves it out
	const botName = "Deploy Bot"
	known := ids[3]
	ch := fs.ChannelIDs()[0]
	tsGhost, _ := fs.PostQuiet(ch, ghost, "from an id nobody knows")
	tsSelf, _ := fs.PostQuiet(ch, fakeslack.SelfID, "the viewer's own")
	tsBot := fs.PostBotQuiet(ch, "B0FAKEBOT0001", botName, "a bot's message")
	tsKnown, _ := fs.PostQuiet(ch, known, "from the generated history's people")
	ts, _ := fs.PostQuiet(ch, sender, "hey <@"+mentioned+"> have a look")

	hold := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(hold) }) }
	var mu sync.Mutex
	asked := map[string]int{}
	fs.SetEdgeHook(func(method string, body map[string]json.RawMessage) (any, bool) {
		if method != "edge/users/info" {
			return nil, false
		}
		var up map[string]int
		_ = json.Unmarshal(body["updated_ids"], &up)
		mu.Lock()
		for id := range up {
			asked[id]++
		}
		mu.Unlock()
		_, s := up[sender]
		_, m := up[mentioned]
		if s || m {
			<-hold
		}
		return nil, false
	})
	t.Cleanup(release) // before fs.Close: a held request has to answer
	askedFor := func(id string) bool {
		mu.Lock()
		defer mu.Unlock()
		return asked[id] > 0
	}

	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	c := e.a.Core()
	e.openChannel(ch)
	e.until("history", 20*time.Second, func() bool { return e.loadedMessages(ch) > 0 })
	e.toLatest() // the channel opens at its first unread; the messages above are the newest
	senders := func() map[string]messages.SenderView {
		out := map[string]messages.SenderView{}
		cv := e.a.convos[ch+"/"]
		if cv == nil {
			return out
		}
		l, ok := cv.list.(channelList)
		if !ok {
			return out
		}
		for _, sv := range l.Senders() {
			out[sv.TS] = sv
		}
		return out
	}
	// no frame draws the people the store can't name by their ids: not
	// as a label (the sender), nor in a body's text (a mention)
	noIDs := func(when string) {
		t.Helper()
		drawn := frameStrings(e)
		for _, id := range []string{sender, mentioned, ghost} {
			if drawnContains(drawn, id) {
				t.Errorf("%s: %s drawn", when, id)
			}
			for _, sv := range senders() {
				if strings.Contains(sv.Name, id) || strings.Contains(sv.Text, id) {
					t.Errorf("%s: message %s draws %s (name %q, text %q)", when, sv.TS, id, sv.Name, sv.Text)
				}
			}
		}
	}
	nameOf := func(id string) string {
		u, ok := c.S.RawUser(id)
		if !ok {
			return ""
		}
		return store.DisplayName(u)
	}

	// the row draws both lookups in one frame: one users/info request has
	// them (held), or the other waits behind it
	e.until("the new sender's row, users/info held", 20*time.Second, func() bool {
		_, ok := senders()[ts]
		return ok && (askedFor(sender) || askedFor(mentioned))
	})
	e.settle(300 * time.Millisecond)
	if _, ok := c.S.RawUser(sender); ok {
		t.Fatal("the sender is in the store before users/info answered")
	}
	row := senders()[ts]
	if row.Missing != core.MemberUnknown || row.Name != "" {
		t.Errorf("held: sender %+v, want BaseMissingMember's loading bar and no name", row)
	}
	if len(row.Mentions) != 1 || row.Mentions[0] != mentioned {
		t.Errorf("held: mention bars %v, want %s's", row.Mentions, mentioned)
	}
	if !strings.Contains(row.Text, "hey") || !strings.Contains(row.Text, "have a look") || strings.Contains(row.Text, "@") {
		t.Errorf("held: body %q, want the text around the mention's bar", row.Text)
	}
	noIDs("held")
	// the viewer and a bot (senderOf's bot path) are named meanwhile
	if sv := senders()[tsSelf]; sv.Name == "" || sv.Name != nameOf(fakeslack.SelfID) || sv.Missing != core.MemberKnown {
		t.Errorf("held: the viewer's row %+v, want %q", sv, nameOf(fakeslack.SelfID))
	}
	if sv := senders()[tsBot]; sv.Name != botName || sv.Missing != core.MemberKnown {
		t.Errorf("held: the bot's row %+v, want %q", sv, botName)
	}

	// users/info answers: "names" draws the sender and the mention again
	release()
	e.until("the sender's and the mention's names", 20*time.Second, func() bool {
		sv := senders()[ts]
		n, m := nameOf(sender), nameOf(mentioned)
		return n != "" && m != "" && sv.Name == n && sv.Missing == core.MemberKnown && len(sv.Mentions) == 0 &&
			strings.Contains(sv.Text, "@"+m)
	})
	noIDs("after users/info")
	// an id users/info doesn't return: the non-existent member's bar
	e.until("the unknown id's non-existent bar", 20*time.Second, func() bool {
		sv := senders()[tsGhost]
		return sv.Missing == core.MemberNonExistent && sv.Name == "" && c.S.Nonexistent(ghost)
	})
	e.until("the generated member's name", 20*time.Second, func() bool {
		sv := senders()[tsKnown]
		return sv.Name != "" && sv.Name == nameOf(known)
	})
	noIDs("settled")
	if sv := senders()[tsSelf]; sv.Name != nameOf(fakeslack.SelfID) {
		t.Errorf("settled: the viewer's row %+v", sv)
	}
	if sv := senders()[tsBot]; sv.Name != botName {
		t.Errorf("settled: the bot's row %+v", sv)
	}
}

// A mention pill's name is MemberSlug's: rich text's UserElement passes
// shouldDisplayRealNamesInMentions as forceRealNames (under the
// mentions_full_names_only_pref experiment: the viewer's
// mentions_real_names_override, 1 on and -1 off, else the team's
// display_real_names_in_mentions), and the pill then reads the member's
// real name, else their mention name. Clack's pills read the display name
// whatever the pref (toasts, search and message slugs already followed
// it). Synthetic member on the in-repo fake.

func TestMentionPillRealNamesLikeSlack(t *testing.T) {
	const id = "U0REALNM01"
	for _, c := range []struct {
		name       string
		prefs      map[string]any
		experiment string
		real       string // the member's real name ("Zed Real" when empty)
		want       string
	}{
		{"real names in mentions", map[string]any{"mentions_real_names_override": 1}, "on", "", "@Zed Real"},
		{"display names in mentions", map[string]any{"mentions_real_names_override": -1}, "on", "", "@zz.disp"},
		{"out of the experiment", map[string]any{"mentions_real_names_override": 1}, "off", "", "@zz.disp"},
		// Karim's profile: a real name that is a lone zero-width space
		// names nobody (core.userOf's rule): the display name, never "@"
		// and an invisible character
		{"a zero-width real name", map[string]any{"mentions_real_names_override": 1}, "on", "\u200b", "@zz.disp"},
		{"a real name of spaces", map[string]any{"mentions_real_names_override": 1}, "on", "   ", "@zz.disp"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fs, err := fakeslack.Start(fakeslack.Small)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { fs.Close() })
			ca := core.New(slack.New(fs.Creds()), store.New(t.TempDir()))
			t.Cleanup(ca.Shutdown)
			fs.SetPrefs(c.prefs)
			if _, err := ca.RefreshPrefs(context.Background()); err != nil {
				t.Fatal(err)
			}
			ca.SetExperimentGroup("mentions_full_names_only_pref", c.experiment)
			real := "Zed Real"
			if c.real != "" {
				real = c.real
			}
			ca.S.PutUsers([]slack.User{namedUser(id, "zz.handle", "zz.disp", real)})
			installMemberRead(ca)
			t.Cleanup(func() { uninstallMemberRead(ca) })
			sp := richtext.Span{Kind: richtext.User, ID: id}
			if got, ok := richview.MentionText(sp); !ok || got != c.want {
				t.Errorf("the mention pill reads %q (%v), Slack's MemberSlug %q", got, ok, c.want)
			}
			if got, ok := richview.MentionTextPeek(sp); !ok || got != c.want {
				t.Errorf("the pill's peek reads %q (%v), want %q", got, ok, c.want)
			}
		})
	}
}

// Slick's MentionProfiles the way Karim used it (α.37 on Windows, a fresh
// install, "pfp icon extension doesnt work"): installed from the plugin
// library it is on at once (its own default is off) and its MemberSlug
// patch applies without a restart; then a message you send with an
// @mention (pending, then confirmed by chat.postMessage) draws the
// member's picture in the pill: Slick's CSS puts it in the slug's
// ::before (content '', 1em, background: url(image_48) center / cover),
// from a real-shaped avatars.slack-edge.com URL. Synthetic data against
// internal/fakeslack; the ui-slick workflow builds Slick's plugins and has
// the GPU renderer for the pixels.

const (
	mpUser = "U0VERITY01"
	// Slack's avatar URLs: avatars.slack-edge.com/<date>/<id>_<hash>_<size>.png
	mpAvatar = "https://avatars.slack-edge.com/2025-06-01/9001234567890_0a1b2c3d4e5f60718293_"
)

// mpGreen is the avatar: solid green, a colour nothing else in the window
// draws.
var mpGreen = color.NRGBA{G: 0xff, A: 0xff}

// mpPNG is a 48px square of c.
func mpPNG(c color.NRGBA) []byte {
	im := image.NewNRGBA(image.Rect(0, 0, 48, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 48; x++ {
			im.SetNRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, im)
	return b.Bytes()
}

// mpGreenPixels counts the pixels close to mpGreen in img.
func mpGreenPixels(img *image.RGBA) int {
	n := 0
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if c.G > 0xc0 && c.R < 0x60 && c.B < 0x60 {
				n++
			}
		}
	}
	return n
}

func TestSlickViewMentionProfilesFromLibrary(t *testing.T) {
	dir := os.Getenv("SLICK_PLUGINS_DIR")
	if dir == "" {
		t.Skip("SLICK_PLUGINS_DIR not set: the ui-slick workflow builds Slick's plugins and runs this")
	}
	code, err := os.ReadFile(filepath.Join(dir, "MentionProfiles.js"))
	if err != nil {
		t.Fatal(err)
	}
	// the library: MentionProfiles as the published index lists it
	ls := newLibServer(t)
	entry := pluginlib.Entry{System: pluginlib.Slick, ID: "MentionProfiles", Name: "Mention Profiles",
		Description: "Show profile pictures inside @mentions", Category: "messages", CategoryLabel: "Messages",
		File: pluginlib.File{File: "slick-MentionProfiles.js", SHA256: pluginlib.Hash(code)}}
	ix, _ := json.Marshal(pluginlib.Index{Schema: 1, Plugins: []pluginlib.Entry{entry},
		Sources: map[string]pluginlib.Source{pluginlib.Slick: {Name: "Slick", Repo: "https://github.com/3kh0/slick", Commit: "f52d55dbd458feb0", License: "GPL-3.0"}}})
	ls.mu.Lock()
	ls.files["index.json"], ls.files[entry.File.File] = ix, code
	ls.mu.Unlock()

	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	// Verity's avatar is green; every other picture flat gray (the fake's
	// own gradients have green corners)
	avatar, gray := mpPNG(mpGreen), mpPNG(color.NRGBA{R: 0x88, G: 0x88, B: 0x88, A: 0xff})
	fs.SetImages(func(path string) ([]byte, string, bool) {
		if strings.Contains(path, "avatars.slack-edge.com") {
			return avatar, "image/png", true
		}
		return gray, "image/png", true
	})
	home := t.TempDir()
	t.Setenv("CLACK_HOME", home)
	e := startEnv(t, fs, home)
	if e.gpu == nil {
		w, err := pixeltest.NewWindow(e.size.X, e.size.Y)
		if err != nil {
			t.Skipf("no GPU renderer: %v", err)
		}
		e.gpu = w
	}
	e.waitReady()
	e.until("Slick", 60*time.Second, func() bool { return e.a.Slick() != nil })
	app := e.a.Core()
	app.S.PutUsers([]slack.User{{ID: mpUser, Name: "verity", RealName: "Verity Example", Profile: slack.Profile{DisplayName: "verity",
		Image24: mpAvatar + "24.png", Image32: mpAvatar + "32.png", Image48: mpAvatar + "48.png"}}})

	// Preferences > Plugins > Plugin library > Install
	var pm *prefsModal
	prefsTap = func(p *prefsModal) { pm = p }
	t.Cleanup(func() { prefsTap = nil })
	e.a.showPrefs(pluginsTabID)
	e.until("Preferences", 5*time.Second, func() bool { return pm != nil && pm.plugins != nil })
	pp := pm.plugins
	pp.setMode("browse")
	e.until("the library", 30*time.Second, func() bool { return pp.lib.ix != nil && !pp.lib.loading })
	var g libGroup
	for _, x := range libraryGroups(libraryEntries(pp.lib.ix)) {
		if x.first().ID == "MentionProfiles" {
			g = x
		}
	}
	if len(g.Entries) == 0 {
		t.Fatal("MentionProfiles isn't in the library")
	}
	act := pp.lib.action(g)
	if act.label != "Install" || act.do == nil {
		t.Fatalf("its action is %q", act.label)
	}
	act.do()
	info := func() (on, running bool) {
		for _, pl := range e.a.Slick().Settings().Plugins {
			if pl.ID == "MentionProfiles" {
				return pl.Enabled, pl.Running
			}
		}
		return false, false
	}
	e.until("MentionProfiles installed, on and running", 60*time.Second, func() bool {
		on, running := info()
		return on && running && slackc.Patched("MemberSlug")
	})
	if st := pp.lib.status[libKey(entry)]; st != "Installed and turned on." {
		t.Errorf("the row says %q after Install", st)
	}
	for e.a.dismissTop() {
	}

	// a fresh message with a mention of Verity, sent from #general
	const ch = "C0FAKE00000"
	e.openChannel(ch)
	e.settle(300 * time.Millisecond)
	shot := func() *image.RGBA {
		img := image.NewRGBA(image.Rectangle{Max: e.size})
		if err := e.gpu.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		return img
	}
	if n := mpGreenPixels(shot()); n != 0 {
		t.Fatalf("%d avatar-green pixels before the message: the check can't tell the pill's picture", n)
	}
	blocks, _ := json.Marshal([]any{map[string]any{"type": "rich_text", "block_id": "mp", "elements": []any{
		map[string]any{"type": "rich_text_section", "elements": []any{
			map[string]any{"type": "user", "user_id": mpUser}, map[string]any{"type": "text", "text": " the synthetic launch notes are up"}}}}}})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	m, err := app.Send(ctx, core.SendOpts{Channel: ch, Text: "<@" + mpUser + "> the synthetic launch notes are up", Blocks: blocks})
	if err != nil {
		t.Fatal(err)
	}
	if m.Pending || m.TS == "" {
		t.Fatalf("the send didn't land: %+v", m)
	}
	// #general opens at its unread line (the fake's unreads), and the list
	// doesn't follow a send on its own: show the newest message
	if c := e.a.convoFor(ch, ""); c != nil {
		if l, ok := c.list.(channelList); ok {
			l.ScrollToBottom()
		}
	}
	var img *image.RGBA
	n := 0
	e.until("Verity's picture in the mention pill", 20*time.Second, func() bool {
		img = shot()
		n = mpGreenPixels(img)
		return n >= 40
	})
	t.Logf("%d avatar pixels in the pill", n)
	// inside the pill, as CSS has the ::before inside .c-member_slug: the
	// pill's own (blue-tinted) background runs on left of the picture
	x0, y0, y1 := e.size.X, e.size.Y, 0
	for y := 0; y < e.size.Y; y++ {
		for x := 0; x < e.size.X; x++ {
			if c := img.RGBAAt(x, y); c.G > 0xc0 && c.R < 0x60 && c.B < 0x60 {
				x0, y0, y1 = min(x0, x), min(y0, y), max(y1, y)
			}
		}
	}
	if c := img.RGBAAt(x0-2, (y0+y1)/2); int(c.B) <= int(c.R)+8 {
		t.Errorf("the picture isn't inside the mention pill: left of it is %v, not the pill's background", c)
	}
	if d := os.Getenv("SLICK_SHOTS_DIR"); d != "" {
		f, err := os.Create(filepath.Join(d, "mention-profiles-library.png"))
		if err == nil {
			_ = png.Encode(f, img)
			f.Close()
		}
	}
}
