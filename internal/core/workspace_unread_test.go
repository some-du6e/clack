package core

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/slack"
)

// The per-workspace unread summary (UnreadSummary, app_badge.go) against
// ui recount (ui/backend.go): the DM branch, muted and archived
// conversations, the bot DMs' skips, the open archived row, duplicate IDs,
// the bullet, and concurrent reads. Synthetic conversations only.

// unreadEnv is testApp, ready (Snapshot waits for boot), with the activity
// inbox on or off.
func unreadEnv(t *testing.T, inbox bool) *App {
	t.Helper()
	a, _ := testApp(t)
	close(a.ready)
	group := "off"
	if inbox {
		group = "on"
	}
	a.SetExperimentGroup("activity_inbox", group)
	if a.ActivityInbox() != inbox {
		t.Fatalf("the activity inbox is %v, want %v", a.ActivityInbox(), inbox)
	}
	return a
}

// seedUnread stores c with its counts (nil: none yet) and its mute.
func seedUnread(t *testing.T, a *App, c slack.Conversation, cnt *slack.CountEntry, muted bool) {
	t.Helper()
	a.S.PutConv(c)
	a.S.Lock()
	defer a.S.Unlock()
	if cnt != nil {
		a.S.Counts[c.ID] = cnt
	}
	if muted {
		a.S.Muted[c.ID] = true
	}
}

// seedWorkspace is one workspace's conversations: every kind recount
// reads, the bot DMs, a muted DM and an archived one.
func seedWorkspace(t *testing.T, a *App) {
	t.Helper()
	unread := func(id string, mentions int) *slack.CountEntry {
		return &slack.CountEntry{ID: id, HasUnreads: true, MentionCount: mentions}
	}
	seedUnread(t, a, slack.Conversation{ID: "C1", Name: "general", IsChannel: true}, unread("C1", 0), false)
	seedUnread(t, a, slack.Conversation{ID: "C2", Name: "muted", IsChannel: true}, unread("C2", 3), true)
	seedUnread(t, a, slack.Conversation{ID: "C3", Name: "old", IsChannel: true, IsArchived: true}, unread("C3", 0), false)
	seedUnread(t, a, slack.Conversation{ID: "C4", Name: "pinged", IsChannel: true},
		&slack.CountEntry{ID: "C4", MentionCount: 2}, false)
	seedUnread(t, a, slack.Conversation{ID: "D1", IsIM: true, User: "U1"}, unread("D1", 0), false)
	seedUnread(t, a, slack.Conversation{ID: "D2", IsIM: true, User: "U2"}, unread("D2", 3), false)
	seedUnread(t, a, slack.Conversation{ID: "D3", IsIM: true, User: "UB"}, unread("D3", 0), false)
	seedUnread(t, a, slack.Conversation{ID: "D4", IsIM: true, User: SlackbotUserID}, unread("D4", 2), false)
	seedUnread(t, a, slack.Conversation{ID: "D5", IsIM: true, User: "U2"}, unread("D5", 5), true)
	seedUnread(t, a, slack.Conversation{ID: "D6", IsIM: true, User: "U1", IsArchived: true}, unread("D6", 4), false)
	seedUnread(t, a, slack.Conversation{ID: "G1", IsMPIM: true, Members: []string{"USELF", "U1", "U2"}},
		unread("G1", 2), false)
}

// convsByID indexes a summary's conversations by ID.
func convsByID(s UnreadSummary) map[string]UnreadConv {
	m := make(map[string]UnreadConv, len(s.Convs))
	for _, u := range s.Convs {
		m[u.ID] = u
	}
	return m
}

// A message the typed decode refuses (here a files field that isn't a
// list) was still heard: its ts goes into the notifications' maxTs, read
// on its own, so the desktop_notification about it that follows isn't
// dropped as 19.
func TestMaxTSFromAMessageTheDecodeRefuses(t *testing.T) {
	a, _ := testApp(t)
	const ts = "1762600000.000100"
	a.handle(rtm("message", map[string]any{"channel": "C1", "ts": ts, "user": "U1", "text": "synthetic", "files": "not a list"}))
	if got := a.S.NotificationsMaxTS(); got != ts {
		t.Errorf("after a message the typed decode refused maxTs is %q, want its ts %s", got, ts)
	}
}

// An optimistic send's local copy carries the local clock's ts, which can
// run ahead of the server's: maxTs keeps the server's newest until the
// send is confirmed, then takes the server's ts for it.
func TestOptimisticSendKeepsMaxTS(t *testing.T) {
	a, f := testApp(t)
	const server, sent = "1700000000.000100", "1700000001.000200"
	a.S.SetLatest("C1", []slack.Message{{Type: "message", TS: server, User: "U1", Text: "synthetic"}}, false)
	f.mu.Lock()
	f.reply["chat.postMessage"] = `{"ok":true,"channel":"C1","ts":"` + sent + `","message":{"type":"message","user":"USELF","text":"a synthetic reply","ts":"` + sent + `"}}`
	f.mu.Unlock()
	release, started := gateOnce(f, "chat.postMessage")
	defer release()
	done := make(chan error, 1)
	go func() {
		_, err := a.Send(context.Background(), SendOpts{Channel: "C1", Text: "a synthetic reply"})
		done <- err
	}()
	waitFor(t, "the send out", 3*time.Second, started)
	if got := a.S.NotificationsMaxTS(); got != server {
		t.Errorf("with the send's local copy in, maxTs is %q, want the server's newest %s (the copy's ts is the local clock's)", got, server)
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := a.S.NotificationsMaxTS(); got != sent {
		t.Errorf("once the send was confirmed maxTs is %q, want the server's ts for it %s", got, sent)
	}
}

// The Threads view's subscriptions.thread.getView answer doesn't put an
// older threads state back over an update_thread_state that came while
// it was out.
func TestThreadsViewKeepsNewerThreadState(t *testing.T) {
	a, f := testApp(t)
	// the backstop read the event asks for stays off (TestUpdateThreadStateAtOnce)
	a.mu.Lock()
	hold := time.AfterFunc(time.Hour, func() {})
	a.countsTimer = hold
	a.mu.Unlock()
	t.Cleanup(func() { hold.Stop() })
	f.mu.Lock()
	f.reply["subscriptions.thread.getView"] = `{"ok":true,"threads":[],"has_more":false,"total_unread_replies":0,"threads_state":{"has_unreads":false,"mention_count":0}}`
	f.mu.Unlock()
	release, started := gateOnce(f, "subscriptions.thread.getView")
	defer release()
	done := make(chan error, 1)
	go func() {
		_, err := a.Threads(context.Background(), "", 20)
		done <- err
	}()
	waitFor(t, "getView out", 3*time.Second, started)
	a.handle(rtm("update_thread_state", map[string]any{"has_unreads": true, "mention_count": 1,
		"unread_count_by_channel": map[string]int{"C1": 1}, "org_wide": a.IsEnterprise()}))
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if st := a.ThreadsState(); !st.Unread || st.Mentions != 1 {
		t.Errorf("the Threads view's answer, requested before the update_thread_state, put its older state back: %+v, want the event's unread with 1 mention", st)
	}
}

// replyBarFeed makes activity.feed answer items and messages.list nothing
// (the items' messages aren't needed here).
func replyBarFeed(f *fakeSlack, items ...map[string]any) {
	b, _ := json.Marshal(map[string]any{"ok": true, "items": items, "response_metadata": map[string]any{"next_cursor": ""}})
	f.mu.Lock()
	f.reply["activity.feed"] = string(b)
	f.reply["messages.list"] = `{"ok":true,"messages":{}}`
	f.mu.Unlock()
}

// replyBarBundle is the thread_v2 item of root in C1 whose latest reply is
// latest.
func replyBarBundle(root, latest string, unread bool) map[string]any {
	return map[string]any{"key": "thread_v2-C1-" + root, "feed_ts": latest, "is_unread": unread,
		"item": map[string]any{"type": "thread_v2", "bundle_info": map[string]any{"payload": map[string]any{
			"thread_entry": map[string]any{"channel_id": "C1", "thread_ts": root, "latest_ts": latest, "unread_msg_count": 1}}}}}
}

// The socket missed a thread being read in another client (a sleep, a
// slow reconnect): the counts read after the gap says C1 has no unread
// threads, and C1's reply bar list goes with it. Kept, the thread read as
// unread for the rest of the session.
func TestThreadActivityClearedWithItsCount(t *testing.T) {
	a, f := testApp(t)
	a.SetExperimentGroup("unread_thread_indication_in_replybar", "on")
	ctx := context.Background()
	const root, latest = "1700000001.000100", "1700000001.000200"
	replyBarFeed(f, replyBarBundle(root, latest, true))
	if _, err := a.ChannelUnreadThreads(ctx, "C1"); err != nil {
		t.Fatal(err)
	}
	if n := a.UnreadThreadsFor("C1", root); n != 1 {
		t.Fatalf("setup: the fetch left %d unread items for %s, want 1", n, root)
	}
	f.mu.Lock()
	f.reply["client.counts"] = `{"ok":true,"threads":{"has_unreads":false,"mention_count":0,"unread_count_by_channel":{}},"channels":[],"ims":[],"mpims":[]}`
	f.mu.Unlock()
	a.refreshCountsAfterGap(ctx)
	if n := a.UnreadThreadsFor("C1", root); n != 0 {
		t.Errorf("after a counts read with no unread threads in C1, its reply bar list kept %d unread items for %s", n, root)
	}
}

// The viewer reads a thread while the first fetch of its channel's thread
// activity is out (a toast's click opens the channel and the thread at
// once): the mark and its thread_marked echo come before the answer,
// which the server made before the mark. The answer doesn't put the
// thread back as unread.
func TestThreadActivityKeepsAMarkFromBeforeItsList(t *testing.T) {
	a, f := testApp(t)
	a.SetExperimentGroup("unread_thread_indication_in_replybar", "on")
	ctx := context.Background()
	const root, latest = "1700000001.000100", "1700000001.000200"
	replyBarFeed(f, replyBarBundle(root, latest, true))
	f.mu.Lock()
	f.reply["subscriptions.thread.mark"] = `{"ok":true}`
	f.mu.Unlock()
	release, started := gateOnce(f, "activity.feed")
	defer release()
	done := make(chan error, 1)
	go func() {
		_, err := a.ChannelUnreadThreads(ctx, "C1")
		done <- err
	}()
	waitFor(t, "the fetch out", 3*time.Second, started)
	if err := a.MarkThread(ctx, "C1", root, latest); err != nil {
		t.Fatal(err)
	}
	a.handle(rtm("thread_marked", map[string]any{"subscription": map[string]any{"channel": "C1", "thread_ts": root, "last_read": latest}}))
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := a.UnreadThreadsFor("C1", root); n != 0 {
		t.Errorf("a fetch answered after the thread was read put %s back as unread (%d items): the mark came before the list", root, n)
	}
}

// A message the event buffer had no room for still raises maxTs (the
// socket's OnDrop); a dropped edit's event ts (the edit's time) doesn't.
func TestDroppedMessageRaisesMaxTS(t *testing.T) {
	a, _ := testApp(t)
	if a.RTM == nil || a.RTM.OnDrop == nil {
		t.Fatal("the socket has no OnDrop: a message the buffer drops never reaches maxTs")
	}
	const ts = "1762600100.000100"
	a.RTM.OnDrop(slack.Event{Type: "message", Raw: raw(map[string]any{"type": "message", "channel": "C1", "ts": ts, "user": "U1"})})
	if got := a.S.NotificationsMaxTS(); got != ts {
		t.Errorf("after a dropped message maxTs is %q, want its ts %s", got, ts)
	}
	a.RTM.OnDrop(slack.Event{Type: "message", Raw: raw(map[string]any{"type": "message", "subtype": "message_changed", "channel": "C1", "ts": "1762600200.000100"})})
	if got := a.S.NotificationsMaxTS(); got != ts {
		t.Errorf("a dropped edit's event ts raised maxTs to %q", got)
	}
}

// The reply bar's channel lists as Slack's activityIA4 keeps them: a
// channel's list is there once a fetch answered; the socket's items go in
// at once after that (none before), a read one comes out under
// replybar_unread_reliability_fix only, a thread read in another client
// takes its items out, and a fetch requested before a live item keeps it.
func TestChannelThreadActivityLikeSlack(t *testing.T) {
	a, f := testApp(t)
	a.SetExperimentGroup("unread_thread_indication_in_replybar", "on")
	ctx := context.Background()
	const r1, r2, r3 = "1700000001.000100", "1700000002.000100", "1700000003.000100"
	bundle := func(root, latest string, unread bool) map[string]any {
		return map[string]any{"key": "thread_v2-C1-" + root, "feed_ts": latest, "is_unread": unread,
			"item": map[string]any{"type": "thread_v2", "bundle_info": map[string]any{"payload": map[string]any{
				"thread_entry": map[string]any{"channel_id": "C1", "thread_ts": root, "latest_ts": latest, "unread_msg_count": 1}}}}}
	}
	live := func(e map[string]any) {
		a.handle(rtm("activity", map[string]any{"subtype": "activity_updated", "entry": e}))
	}
	feed := func(items ...map[string]any) {
		b, _ := json.Marshal(map[string]any{"ok": true, "items": items, "response_metadata": map[string]any{"next_cursor": ""}})
		f.mu.Lock()
		f.reply["activity.feed"] = string(b)
		f.reply["messages.list"] = `{"ok":true,"messages":{}}`
		f.mu.Unlock()
	}
	feeds := func() int {
		f.mu.Lock()
		defer f.mu.Unlock()
		n := 0
		for _, c := range f.calls {
			if c == "activity.feed" {
				n++
			}
		}
		return n
	}
	live(bundle(r1, "1700000001.000200", true))
	if n := a.UnreadThreadsFor("C1", r1); n != 0 || a.ThreadActivityLoaded("C1") {
		t.Errorf("before any fetch the socket's item went in (%d, loaded %v): Slack's has no cursor for it", n, a.ThreadActivityLoaded("C1"))
	}
	feed(bundle(r1, "1700000001.000200", true))
	if _, err := a.ChannelUnreadThreads(ctx, "C1"); err != nil {
		t.Fatal(err)
	}
	if n := a.UnreadThreadsFor("C1", r1); n != 1 || !a.ThreadActivityLoaded("C1") {
		t.Fatalf("after the fetch %s has %d unread items (loaded %v), want 1", r1, n, a.ThreadActivityLoaded("C1"))
	}
	before := feeds()
	live(bundle(r2, "1700000002.000200", true))
	if n := a.UnreadThreadsFor("C1", r2); n != 1 {
		t.Errorf("a live item for %s gave %d unread items, want 1 at once", r2, n)
	}
	if n := feeds(); n != before {
		t.Errorf("a live item fetched activity.feed again (%d calls, was %d)", n, before)
	}
	live(bundle(r2, "1700000002.000200", false))
	if n := a.UnreadThreadsFor("C1", r2); n != 1 {
		t.Errorf("a read item without replybar_unread_reliability_fix changed the list (%d), Slack's leaves it", n)
	}
	a.SetExperimentGroup("replybar_unread_reliability_fix", "on")
	live(bundle(r2, "1700000002.000200", false))
	if n := a.UnreadThreadsFor("C1", r2); n != 0 {
		t.Errorf("a read item under replybar_unread_reliability_fix left %d unread items", n)
	}
	a.handle(rtm("thread_marked", map[string]any{"subscription": map[string]any{"channel": "C1", "thread_ts": r1, "last_read": "1700000001.000200"}}))
	if n := a.UnreadThreadsFor("C1", r1); n != 0 {
		t.Errorf("a thread read in another client kept %d unread items", n)
	}
	release, started := gateOnce(f, "activity.feed")
	defer release()
	feed() // the answer is as the server was when the request went out
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = a.ChannelUnreadThreads(ctx, "C1")
	}()
	waitFor(t, "the fetch out", 3*time.Second, started)
	live(bundle(r3, "1700000003.000200", true))
	release()
	<-done
	if n := a.UnreadThreadsFor("C1", r3); n != 1 {
		t.Errorf("a fetch requested before %s's live item dropped it (%d)", r3, n)
	}
}

func TestUnread(t *testing.T) {
	t.Run("SummaryMirrorsRecount", func(t *testing.T) {
		a := unreadEnv(t, false) // classic badges, where the app badge is the highlights
		seedWorkspace(t, a)
		s := a.UnreadSummary("")
		got := convsByID(s)

		// archived rows (C3, D6) are out of recount's list; muted (C2, D5) stay
		// listed but count nothing
		for _, id := range []string{"C3", "D6"} {
			if _, ok := got[id]; ok {
				t.Errorf("archived %s is in the summary", id)
			}
		}
		if len(s.Convs) != 9 {
			t.Errorf("%d conversations, want 9", len(s.Convs))
		}
		if !got["C2"].Muted || got["C2"].Highlights != 0 || got["C2"].HomeUnread {
			t.Errorf("muted channel C2 counted: %+v", got["C2"])
		}
		if got["D5"].Highlights != 0 || got["D5"].DMUnread || got["D5"].DMHighlights != 0 {
			t.Errorf("muted DM D5 counted: %+v", got["D5"])
		}

		// the DMs: a DM's highlights are its mention count, or 1 when it's only unread
		if h := got["D1"].Highlights; h != 1 {
			t.Errorf("unread DM D1 highlights %d, want 1", h)
		}
		if h := got["D2"].Highlights; h != 3 {
			t.Errorf("DM D2 with 3 mentions highlights %d, want 3", h)
		}
		if h := got["G1"].Highlights; h != 2 {
			t.Errorf("group DM G1 highlights %d, want 2", h)
		}
		// bot DMs: Slackbot's and a bot's are out of the app badge (DUy0 G)
		// and the DMs tab's highlights (rHEx dmsBadgeCount), but Slackbot's
		// still makes the DMs tab's conversation count (6Z4k Sm)
		if d3 := got["D3"]; !d3.BotDM || d3.Highlights != 0 || d3.DMHighlights != 0 || d3.DMUnreadConv || !d3.DMUnread {
			t.Errorf("bot DM D3: %+v", d3)
		}
		if d4 := got["D4"]; !d4.BotDM || d4.Highlights != 0 || d4.DMHighlights != 0 || !d4.DMUnreadConv {
			t.Errorf("Slackbot DM D4: %+v", d4)
		}
		// a channel's mention alone is not an unread (the channel_badges count it)
		if c4 := got["C4"]; c4.HomeUnread || c4.Highlights != 0 || c4.DM {
			t.Errorf("channel C4 with only a mention: %+v", c4)
		}

		// the sums: app highlights D1 1 + D2 3 + G1 2; DMs tab highlights the same
		// without the bot DMs; DM conversations D1, D2, D4 and G1 (not the bot's D3)
		if s.HomeCount != 6 {
			t.Errorf("HomeCount %d, want 6", s.HomeCount)
		}
		if s.DMHighlights != 6 {
			t.Errorf("DMHighlights %d, want 6", s.DMHighlights)
		}
		if s.DMUnreadConvs != 4 {
			t.Errorf("DMUnreadConvs %d, want 4", s.DMUnreadConvs)
		}
		if !s.DMUnread || !s.HomeUnread {
			t.Errorf("DMUnread %v HomeUnread %v, want both", s.DMUnread, s.HomeUnread)
		}
		if s.ActivityCount != 0 || s.ActivityDot || s.ChannelHighlights != 0 {
			t.Errorf("classic channel badges without channel_badges: %+v", s)
		}
		// classic: the app badge is the highlights, and unread anything shows the dot
		if s.Desktop.Count != 6 || !s.Desktop.HasUnreads || !s.Desktop.Bullet {
			t.Errorf("classic desktop %+v, want count 6, unread, bullet", s.Desktop)
		}
	})

	t.Run("SummaryInboxAppBadgeIsActivity", func(t *testing.T) {
		a := unreadEnv(t, true)
		seedWorkspace(t, a)
		s := a.UnreadSummary("")
		// recount still sums the DMs for Home, but the inbox's app badge is the
		// Activity badge (getAppBadgeCount under activity_inbox)
		if s.HomeCount != 6 {
			t.Errorf("HomeCount %d, want 6 (the DMs' own count)", s.HomeCount)
		}
		if s.Desktop.Count != 0 || !s.Desktop.HasUnreads {
			t.Errorf("inbox desktop %+v, want no count, unread with the bullet", s.Desktop)
		}
		a.setActivityBadges(map[string]int{"at_user": 2})
		s = a.UnreadSummary("")
		if s.ActivityCount != 2 || s.Desktop.Count != 2 {
			t.Errorf("Activity %d, app badge %d, want 2 and 2", s.ActivityCount, s.Desktop.Count)
		}
		// the bullet is mac_ssb_bullet: off, nothing counted means nothing shown
		a.setActivityBadges(map[string]int{})
		a.installPrefs(map[string]json.RawMessage{"mac_ssb_bullet": raw(false)})
		s = a.UnreadSummary("")
		if s.Desktop.Bullet || s.Desktop.HasUnreads {
			t.Errorf("bullet off: %+v, want no bullet and no unread mark", s.Desktop)
		}
	})

	t.Run("SummaryOpenArchivedRow", func(t *testing.T) {
		a := unreadEnv(t, false)
		seedWorkspace(t, a)
		// the UI keeps the open archived conversation's row, and its count
		s := a.UnreadSummary("D6")
		got := convsByID(s)
		if d6, ok := got["D6"]; !ok || d6.Highlights != 4 {
			t.Errorf("open archived D6: present %v, %+v", ok, got["D6"])
		}
		if _, ok := got["C3"]; ok {
			t.Errorf("another archived row C3 is in the summary")
		}
		if s.HomeCount != 10 {
			t.Errorf("HomeCount %d with the open archived DM, want 10", s.HomeCount)
		}
	})

	// Duplicate IDs take recount's map semantics: the last entry replaces the
	// first, and an archived entry never does.
	t.Run("OfDuplicateIDs", func(t *testing.T) {
		im := func(id string, archived bool, mentions int) Conv {
			return Conv{ID: id, Kind: "im", User: "U1", IsArchived: archived}
		}
		count := func(id string, n int) map[string]Count { return map[string]Count{id: {Unread: true, Mentions: n}} }
		cases := []struct {
			name   string
			convs  []Conv
			counts map[string]Count
			want   int // HomeCount
		}{
			{"later entry wins", []Conv{im("D9", false, 0), im("D9", false, 0)}, count("D9", 5), 5},
			{"archived never replaces", []Conv{im("D9", false, 0), im("D9", true, 0)}, count("D9", 9), 9},
			{"archived first is skipped", []Conv{im("D9", true, 0), im("D9", false, 0)}, count("D9", 2), 2},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				s := unreadOf(tc.convs, tc.counts, "")
				if len(s.Convs) != 1 {
					t.Fatalf("%d entries for one ID", len(s.Convs))
				}
				if s.HomeCount != tc.want {
					t.Errorf("HomeCount %d, want %d", s.HomeCount, tc.want)
				}
			})
		}
	})

	// Reads from many goroutines, with the store changing under them: each
	// summary is one snapshot, so its sums agree with its own entries.
	t.Run("SummaryConcurrentReads", func(t *testing.T) {
		a := unreadEnv(t, false)
		seedWorkspace(t, a)
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 200 {
				a.S.Lock()
				a.S.Counts["D1"] = &slack.CountEntry{ID: "D1", HasUnreads: true, MentionCount: i % 4}
				a.S.Counts["C1"] = &slack.CountEntry{ID: "C1", HasUnreads: i%2 == 0}
				a.S.Unlock()
			}
		}()
		errs := make(chan string, 64)
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 50 {
					s := a.UnreadSummary("")
					home, tab, convs := 0, 0, 0
					seen := map[string]bool{}
					for _, u := range s.Convs {
						if seen[u.ID] {
							errs <- "duplicate " + u.ID
						}
						seen[u.ID] = true
						home += u.Highlights
						tab += u.DMHighlights
						if u.DMUnreadConv {
							convs++
						}
					}
					if home != s.HomeCount || tab != s.DMHighlights || convs != s.DMUnreadConvs {
						errs <- "sums disagree with entries"
					}
				}
			}()
		}
		wg.Wait()
		close(errs)
		for e := range errs {
			t.Error(e)
		}
	})
}
