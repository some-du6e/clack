package views

import (
	"encoding/json"
	"fmt"
	"image"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/layout"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// A launch restored to Activity lays out before core's Boot finished:
// α.89 painted nothing for 2.3 s on one, its first frame waiting in a
// core snapshot that waited for Boot. With Boot never run (Ready stays
// open), the page lays out with an In filter (a channel, a section), the
// In popover's options, the "+" menu's suggestions, the live filter and a
// person's In id all answer, and no core call waits for Boot.
func testActivityNeverWaitsForBoot(t *testing.T) {
	sz := fakeslack.Small
	sz.Views = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	s := store.New("")
	s.Lock()
	s.TeamID, s.TeamName = fakeslack.TeamID, "Synthetic Club"
	s.Unlock()
	s.PutUsers([]slack.User{{ID: fakeslack.SelfID, Name: "self"}, {ID: "U0FAKE00001", Name: "ada"}})
	s.PutConv(slack.Conversation{ID: fakeslack.ViewsChannel, Name: "views-fixtures", IsChannel: true, IsMember: true, NumMembers: 3})
	s.PutConv(slack.Conversation{ID: "D0FAKE00000", IsIM: true, User: "U0FAKE00001", IsMember: true})
	app := core.New(slack.New(fs.Creds()), s)
	offline := sync.OnceFunc(app.ServeOffline) // what lets a stuck frame finish
	var mu sync.Mutex
	var waits []string
	core.SetBootWaitHook(func(method, caller string) {
		mu.Lock()
		waits = append(waits, method+" from "+caller)
		mu.Unlock()
	})
	t.Cleanup(func() {
		core.SetBootWaitHook(nil)
		offline()
		app.Shutdown()
	})
	h := &vaHost{slickHost: &slickHost{app: app, th: theme.New(false)}}
	v := NewActivity(h)
	e := &vaEnv{size: image.Pt(1200, 1000)}
	e.draw = func(gtx layout.Context) {
		v.Layout(gtx)
		for _, o := range h.open() {
			o.Layout(gtx)
		}
	}
	// guard runs f off the test goroutine and fails when it takes 5 s
	// (it waits for Boot): then Boot's stand-in lets it finish
	guard := func(what string, f func()) {
		t.Helper()
		done := make(chan struct{})
		go func() { defer close(done); f() }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			offline()
			<-done
			t.Fatalf("%s waited for core's Boot", what)
		}
	}
	for i := 0; i < 5; i++ {
		guard("the first frames", e.frame)
	}
	v.channels = []string{fakeslack.ViewsChannel}
	guard("In: one channel", func() {
		if txt, _, _ := v.inPillText(); txt == "" {
			t.Error("no In pill text")
		}
		e.frame()
		e.frame()
	})
	v.channels, v.sections = nil, []string{"S0FAKE0001"}
	guard("In: one section", func() { v.inPillText(); e.frame() })
	v.channels = []string{fakeslack.ViewsChannel, "D0FAKE00000"}
	guard("the live filter", func() {
		v.liveAccepts(&core.ActivityItem{Type: "at_user", Channel: fakeslack.ViewsChannel})
	})
	guard("the In popover", func() {
		v.in.init()
		v.inOptions()
		if id := v.inFilterID("U0FAKE00001"); id != "D0FAKE00000" {
			t.Errorf("a person's In id is %q, want their DM D0FAKE00000", id)
		}
	})
	guard("the + menu", func() {
		v.suggestions()
		v.plus.Click()
		e.frame()
		e.frame()
	})
	select {
	case <-app.Ready():
		t.Fatal("Ready closed: the test's Boot stand-in ran")
	default:
	}
	mu.Lock()
	defer mu.Unlock()
	if len(waits) > 0 {
		t.Errorf("core calls waited for Boot: %v", waits)
	}
}

func TestActivityLoading(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"NeverWaitsForBoot", testActivityNeverWaitsForBoot},
		{"RereadsAfterSocketGap", testActivityRereadsAfterSocketGap},
		{"MissedEvents", testActivityMissedEvents},
		{"SettlesAnswerBeforeNextLoad", testActivitySettlesAnswerBeforeNextLoad},
		{"RowsFollowProfileChanges", testActivityRowsFollowProfileChanges},
		{"PeekKeepsThePage", testActivityPeekKeepsThePage},
		{"LayoutSnapshotsNotPerFrame", testActivityLayoutSnapshotsNotPerFrame},
		{"PlusRowsOnlyWhileOpen", testActivityPlusRowsOnlyWhileOpen},
	} {
		t.Run(c.name, c.run)
	}
}

// An entry that came while the socket was down shows in the open list once
// it reconnects, with no refresh: the badge counted it already.
func testActivityRereadsAfterSocketGap(t *testing.T) {
	sz := fakeslack.Small
	sz.Views = true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	v, e := actOrderView(actOrderBoot(t, fs, t.TempDir()))
	e.until(t, "the feed", func() bool { return len(actPage(v).Items) > 0 && !v.data.busy() })

	// nothing about this thread is pushed: the socket never tells of it
	ch := fakeslack.ViewsChannel
	at := func(ago time.Duration) string { return fmt.Sprintf("%d.000100", time.Now().Add(-ago).Unix()) }
	root, reply := at(time.Hour), at(time.Minute)
	fs.PostAtQuiet(ch, root, fakeslack.SelfID, "a synthetic question")
	fs.ReplyAtQuiet(ch, root, reply, "U0FAKE00001", "a synthetic answer")
	fs.UpsertActivity(fakeslack.ActivityThreadEntry(ch, root, reply, reply, 1))
	key := fakeslack.ActivityThreadKey(ch, root)
	fs.DropSockets()
	e.until(t, "the missed entry after the reconnect", func() bool {
		for _, it := range actPage(v).Items {
			if actKey(&it) == key {
				return true
			}
		}
		return false
	})
}

func testActivityMissedEvents(t *testing.T) {
	for _, c := range []struct {
		ev   core.Event
		want bool
	}{
		{core.Event{Type: "connection", Connected: true}, true},
		{core.Event{Type: "connection", Connected: true, Fast: true}, false}, // replayed
		{core.Event{Type: "connection"}, false},
		{core.Event{Type: "poll"}, true},
		{core.Event{Type: "resync"}, true},
		{core.Event{Type: "counts"}, false},
	} {
		if got := actMissed(c.ev); got != c.want {
			t.Errorf("actMissed(%s connected=%v fast=%v) = %v, want %v", c.ev.Type, c.ev.Connected, c.ev.Fast, got, c.want)
		}
	}
}

// Activity's rows keep their text across loads and are described again
// only when what they were described from changed (activity_settle.go):
// a load's answer settles before the next load starts, and a profile
// change reaches the rows that read the member. Synthetic content only.

// actEditStoredMessage edits, in core's store, the message of a built row
// whose item hydrates from there, and returns the row's key and the new
// text (the next feed answer carries it).
func actEditStoredMessage(t *testing.T, v *Activity) (key, text string) {
	t.Helper()
	s := v.h.Core().S
	page := actPage(v)
	for i := range page.Items {
		it := &page.Items[i]
		r := v.rows[actKey(it)]
		if it.Msg == nil || it.Msg.TS != it.TS || r == nil || !r.built {
			continue
		}
		tl := s.Timeline(it.Channel)
		if tl == nil {
			continue
		}
		msgs := append([]slack.Message(nil), tl.Msgs...)
		for j := range msgs {
			if msgs[j].TS == it.TS {
				text = "synthetic edit seen after the reload"
				msgs[j].Text = text
				s.SetLatest(it.Channel, msgs, tl.HasMore)
				return actKey(it), text
			}
		}
	}
	t.Fatal("no built row whose message core's store holds")
	return "", ""
}

// actIdle waits, without a frame, for the feed's load to answer.
func actIdle(t *testing.T, v *Activity) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); v.data.busy(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the feed's load didn't answer")
		}
	}
}

// A load that starts before any frame settled the previous answer (the
// peek opened again off screen; an activity_invalidated reload, which
// notes.drain runs before settle in the same frame) still describes again
// the rows that answer changed: their text is the new one.
func testActivitySettlesAnswerBeforeNextLoad(t *testing.T) {
	for _, order := range []string{"peek again", "invalidated in a frame"} {
		t.Run(order, func(t *testing.T) {
			v, _, e, _ := vaFakeActivity(t, false)
			e.frame()
			key, text := actEditStoredMessage(t, v)
			if strings.Contains(v.rows[key].d.prev, text) {
				t.Fatal("the row has the edit before any reload")
			}
			v.PeekOpened(func() {}, "activity") // load A: its answer brings the edit
			actIdle(t, v)                       // landed; no frame settled it
			switch order {
			case "peek again":
				v.PeekOpened(func() {}, "activity") // load B, still no frame
				actIdle(t, v)
				v.settle()
			case "invalidated in a frame":
				queued := func() int { v.notes.mu.Lock(); defer v.notes.mu.Unlock(); return len(v.notes.fns) }
				n0 := queued()
				raw, _ := json.Marshal(map[string]any{"type": "activity", "subtype": "activity_invalidated"})
				v.h.Core().Inject(slack.Event{Type: "activity", Subtype: "activity_invalidated", Raw: raw})
				for deadline := time.Now().Add(5 * time.Second); queued() <= n0; time.Sleep(5 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatal("activity_invalidated queued no reload")
					}
				}
				time.Sleep(100 * time.Millisecond) // the watcher handles events in order: ours is in by now
				e.frame()                          // drains the reload (load B) before it settles
				actIdle(t, v)
			}
			e.frame()
			e.frame()
			if r := v.rows[key]; r == nil || !strings.Contains(r.d.prev, text) {
				t.Errorf("row %s still reads %q; the first reload's answer changed it to %q", key, r.d.prev, text)
			}
		})
	}
}

// A member's new name and picture reach the rows that read them (their
// sender, a DM's title) on the profile change, with no reload: the rows
// keep their text across loads now, and core announces the change with a
// "user" event (user_change).
func testActivityRowsFollowProfileChanges(t *testing.T) {
	v, _, e, _ := vaFakeActivity(t, false)
	e.frame()
	const id = "U0FAKE00001"
	var keys []string
	for k, r := range v.rows {
		if r.built && strings.Contains(r.d.name, "Ada") {
			keys = append(keys, k)
			found := false
			for _, x := range r.d.reads {
				found = found || x == id
			}
			if !found {
				t.Fatalf("row %s names Ada without recording that it read %s (reads %v)", k, id, r.d.reads)
			}
		}
	}
	if len(keys) == 0 {
		t.Fatal("no built row names Ada")
	}
	raw, _ := json.Marshal(map[string]any{"type": "user_change", "user": map[string]any{
		"id": id, "name": "ada", "real_name": "Ada Renamed",
		"profile": map[string]any{"real_name": "Ada Renamed", "display_name": "Ada Renamed", "image_48": "https://avatars.invalid/ada-new-48.png", "image_72": "https://avatars.invalid/ada-new-72.png"}}})
	v.h.Core().Inject(slack.Event{Type: "user_change", Raw: raw})
	e.until(t, "the rows' new name", func() bool {
		for _, k := range keys {
			if r := v.rows[k]; r == nil || !strings.Contains(r.d.name, "Ada Renamed") {
				return false
			}
		}
		return true
	})
	if u, ok := v.h.Core().User(id); !ok || u.Name != "Ada Renamed" {
		t.Fatalf("core has %+v", u)
	}
}

// An activity entry whose message is deleted, or edited to drop the
// viewer's mention, while the entry waits behind another's lookups never
// shows (α.110's review; Karim's 2026-11-17 ghost row: "a deleted reply's
// thread row stayed"). Core runs an entry's lookups (its messages, its
// people) off the event pump, one entry after another; Activity drops an
// entry whose message changed after the entry's stamp (landMsgs: RemoveSeq
// > MsgSeq), so the stamp must be the socket's order, not the moment the
// entry's turn came. Here users/info answers after 1.5 s, a first entry
// names someone the store doesn't hold, the second is about a message
// whose removal comes right after it, and a third about a message nobody
// touched shows the queue drained. Synthetic data only.

func TestActivityEntryLeavesWhenItsMessageGoesWhileItWaits(t *testing.T) {
	for _, how := range []string{"deleted", "mention dropped"} {
		t.Run(how, func(t *testing.T) { activityEntryWaits(t, how) })
	}
}

func activityEntryWaits(t *testing.T, how string) {
	v, h, e, fs := vaFakeActivity(t, false)
	app := h.Core()
	ch := fakeslack.ViewsChannel
	const stranger = "U0WAITNEW01" // nobody the store holds: the first entry's users/info
	const author = "U0FAKE00002"
	mention := "<@" + fakeslack.SelfID + "> "
	first, _ := fs.PostQuiet(ch, stranger, mention+"a synthetic question first")
	gone, _ := fs.PostQuiet(ch, author, mention+"a synthetic question that goes")
	kept, _ := fs.PostQuiet(ch, author, mention+"a synthetic question that stays")

	// users/info answers after 1.5 s, as on a busy Grid
	var asked atomic.Bool // the first entry waited for it
	fs.SetEdgeHook(func(method string, _ map[string]json.RawMessage) (any, bool) {
		if method == "edge/users/info" {
			asked.Store(true)
			time.Sleep(1500 * time.Millisecond)
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetEdgeHook(nil) })

	evs, stop := app.Subscribe()
	defer stop()
	entry := func(key, ts, by string) {
		raw, _ := json.Marshal(map[string]any{"type": "activity", "subtype": "activity_updated", "entry": map[string]any{
			"key": key, "feed_ts": ts, "is_unread": true,
			"item": map[string]any{"type": "at_user", "message": map[string]any{"ts": ts, "channel": ch, "author_user_id": by}}}})
		app.Inject(slack.Event{Type: "activity", Subtype: "activity_updated", Raw: raw})
	}
	entry("fa-wait-first", first, stranger)
	entry("fa-wait-gone", gone, author)
	prev := slack.Message{Type: "message", TS: gone, User: author, Text: mention + "a synthetic question that goes"}
	switch how {
	case "deleted":
		lvInject(app, ch, map[string]any{"type": "message", "subtype": "message_deleted", "hidden": true,
			"deleted_ts": gone, "previous_message": prev})
	default:
		now := prev
		now.Text = "a synthetic question that goes, for the team"
		now.Edited = &slack.Edited{User: author, TS: fmt.Sprintf("%d.000001", time.Now().Unix())}
		lvInject(app, ch, map[string]any{"type": "message", "subtype": "message_changed", "hidden": true,
			"message": now, "previous_message": prev})
	}
	entry("fa-wait-kept", kept, author)

	// core's announcements of the three
	seen := map[string]bool{}
	for dl := time.After(20 * time.Second); !seen["fa-wait-first"] || !seen["fa-wait-gone"] || !seen["fa-wait-kept"]; {
		select {
		case ev := <-evs:
			if ev.Type == "activity" {
				seen[ev.ID] = true
			}
		case <-dl:
			t.Fatalf("core announced %v of the three entries", seen)
		}
	}
	ghost := false
	e.until(t, "the untouched message's entry", func() bool {
		ghost = ghost || actListed(v, "fa-wait-gone")
		return actListed(v, "fa-wait-kept")
	})
	if ghost {
		t.Fatalf("%s: Activity listed the entry whose message was %s while it waited", how, how)
	}
	if !asked.Load() {
		t.Fatal("no entry asked users/info: the second never waited behind the first, and the test checks nothing")
	}
	for i := 0; i < 10; i++ {
		e.frame()
		if actListed(v, "fa-wait-gone") {
			t.Fatalf("%s: frame %d lists the entry whose message was %s while it waited", how, i, how)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The rail's Activity peek and the Activity page share one Activity. A
// peek used to clear the page (rows, data and scroll position) to refetch
// it, so clicking through after a hover showed an empty list until
// activity.feed answered, and every row was described again in one frame.
// Synthetic content only.

// Opening the peek refetches the feed's first page with what the page
// shows kept (Slack's peek mounts the page, which refetches; nothing is
// cleared before the answer): the rows, the data and the page's scroll
// position stay while the fetch is out. When it answers, only the rows
// whose item changed are described again.
func testActivityPeekKeepsThePage(t *testing.T) {
	v, _, e, fs := vaFakeActivity(t, false)
	e.frame()
	before := actPage(v)
	rows := map[string]*actRow{}
	for k, r := range v.rows {
		rows[k] = r
	}
	if len(rows) == 0 {
		t.Fatal("the page drew no rows")
	}
	pos := layout.Position{First: 3, Offset: 7}
	v.list.Position = pos

	hold := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(hold) }) }
	t.Cleanup(release)
	calls := fs.CallCount("activity.feed")
	fs.SetHook(func(method string, _ url.Values) (any, bool) {
		if method == "activity.feed" {
			<-hold
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetHook(nil) })

	v.PeekOpened(func() {}, "activity")
	if !v.data.busy() {
		t.Fatal("the peek didn't refetch the feed")
	}
	if len(v.rows) != len(rows) {
		t.Errorf("the peek left %d rows of %d", len(v.rows), len(rows))
	}
	for k, r := range rows {
		if v.rows[k] != r {
			t.Errorf("row %s was replaced", k)
		}
	}
	if v.list.Position != pos {
		t.Errorf("the page's list moved to %+v, want %+v", v.list.Position, pos)
	}
	if p := actPage(v); len(p.Items) != len(before.Items) {
		t.Errorf("the page has %d items while the fetch is out, want the %d it had", len(p.Items), len(before.Items))
	}
	if v.pk.list.Position != (layout.Position{}) {
		t.Errorf("the peek's own list starts at %+v, want the top", v.pk.list.Position)
	}

	// built before the answer: the rows as the page has them now
	built := map[string]bool{}
	for k, r := range v.rows {
		built[k] = r.built
	}
	release()
	deadline := time.Now().Add(10 * time.Second)
	for fs.CallCount("activity.feed") == calls || v.data.busy() { // no frame: settle below is the first to see the answer
		if time.Now().After(deadline) {
			t.Fatal("the refetch didn't answer")
		}
		time.Sleep(5 * time.Millisecond)
	}
	after := actPage(v)
	same := map[string]bool{}
	for i := range after.Items {
		k := actKey(&after.Items[i])
		for j := range before.Items {
			if actKey(&before.Items[j]) == k && reflect.DeepEqual(after.Items[i], before.Items[j]) &&
				before.Convs[after.Items[i].Channel] == after.Convs[after.Items[i].Channel] {
				same[k] = true
			}
		}
	}
	v.settle()
	kept := 0
	for k := range same {
		r := v.rows[k]
		if r == nil || !built[k] {
			continue
		}
		if !r.built {
			t.Errorf("row %s is described again though the answer left its item as it was", k)
			continue
		}
		kept++
	}
	if kept == 0 {
		t.Fatalf("no built row with an unchanged item to check (%d items the same of %d)", len(same), len(after.Items))
	}
}

// Activity.Layout ran a full core snapshot every frame (plusClicks built
// the "+" menu's items, the sidebar's sections among them): α.89's freeze
// report caught one 2 s frame there on a 1665-conversation workspace.
// Frames with the menu shut build none; with it open, RecentSnapshot's
// one is reused frame to frame.
func testActivityLayoutSnapshotsNotPerFrame(t *testing.T) {
	v, _, e, _ := vaFakeActivity(t, false)
	e.until(t, "the saved views", func() bool { return v.viewsLoaded })
	c := v.h.Core()
	e.frame()
	b0 := c.SnapshotBuilds()
	for i := 0; i < 30; i++ {
		e.frame()
	}
	if n := c.SnapshotBuilds() - b0; n > 2 { // a background event (names, user) may drop RecentSnapshot's
		t.Errorf("30 frames with the menu shut built %d snapshots", n)
	}

	v.plus.Click()
	e.frame()
	if v.menu != actMenuPlus {
		t.Fatalf("plus: menu %d", v.menu)
	}
	b1 := c.SnapshotBuilds()
	for i := 0; i < 30; i++ {
		e.frame()
	}
	if n := c.SnapshotBuilds() - b1; n > 2 {
		t.Errorf("30 frames with the menu open built %d snapshots", n)
	}
	// the menu still lists the sidebar's suggestions and runs a click
	row := -1
	for i, it := range v.plusItems() {
		if it.label == "Reactions" {
			row = i
		}
	}
	if row < 0 {
		t.Fatal("no Reactions suggestion in the menu")
	}
	v.plusC[row].Click()
	e.frame()
	if v.menu != actMenuNone {
		t.Errorf("clicked row left the menu %d", v.menu)
	}
	e.until(t, "the Reactions view", func() bool { return actTabsNow(v) == "All,DMs,Mentions,Threads,Reactions" })
}
