package core

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

func TestDNDUpdated(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		d    DNDStatus
		want bool
	}{
		{DNDStatus{}, false},
		{DNDStatus{SnoozeEnabled: true, SnoozeEnd: now.Add(time.Hour).Unix()}, true},
		{DNDStatus{SnoozeEnabled: true, SnoozeEnd: now.Add(-time.Minute).Unix()}, false},
		{DNDStatus{DNDEnabled: true, NextStart: now.Add(-time.Hour).Unix(), NextEnd: now.Add(time.Hour).Unix()}, true},
		{DNDStatus{DNDEnabled: true, NextStart: now.Add(time.Hour).Unix(), NextEnd: now.Add(2 * time.Hour).Unix()}, false},
	} {
		if got := c.d.Active(now); got != c.want {
			t.Errorf("%+v: %v, want %v", c.d, got, c.want)
		}
	}
	st := store.New("")
	st.Self = slack.User{ID: "U0SELF"}
	a := New(slack.New(slack.Creds{}), st)
	ev := func(user string, snooze bool) {
		raw, _ := json.Marshal(map[string]any{"type": "dnd_updated", "user": user,
			"dnd_status": map[string]any{"snooze_enabled": snooze, "snooze_endtime": now.Add(time.Hour).Unix()}})
		a.onDNDUpdated(nil, raw)
	}
	ev("U0SELF", true)
	if !a.DNDActive(t.Context()) {
		t.Fatal("snoozed, not active")
	}
	ev("U0OTHER", false) // someone else's
	if !a.DNDActive(t.Context()) {
		t.Fatal("another user's dnd_updated ended yours")
	}
	ev("U0SELF", false)
	if a.DNDActive(t.Context()) {
		t.Fatal("snooze ended, still active")
	}
}

// The control strip's status emoji (T6Tm): a preset status's own emoji;
// the headphones in a huddle; under availability_prefs_section, with no
// status emoji, dnd.info's dnd_profile_status (its emoji, the mantelpiece
// clock outside working hours, the telescope in focus mode); else the
// profile's emoji.
func TestSelfStatusEmoji(t *testing.T) {
	fs, a := bootFake(t)
	ctx := t.Context()
	now := time.Now()
	setSelf := func(emoji, canonical string, huddle bool) {
		u, ok := a.S.User(a.S.SelfID())
		if !ok {
			t.Fatal("no self user")
		}
		cp := *u
		cp.Profile.StatusEmoji, cp.Profile.StatusTextCanonical = emoji, canonical
		cp.Profile.HuddleState, cp.Profile.HuddleExpires = "", 0
		if huddle {
			cp.Profile.HuddleState, cp.Profile.HuddleExpires = "in_a_huddle", now.Add(time.Hour).Unix()
		}
		a.S.PutUsers([]slack.User{cp})
	}
	dnd := func(ps map[string]any) {
		st := map[string]any{"snooze_enabled": ps != nil}
		if ps != nil {
			st["dnd_profile_status"] = ps
		}
		fs.SetDND(st)
		if err := a.LoadDND(ctx); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what, want string) {
		t.Helper()
		if got, _ := a.SelfStatusEmoji(now); got != want {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	a.SetExperimentGroup("availability_prefs_section", "off")
	setSelf("", "", false)
	dnd(nil)
	check("nothing", "")
	dnd(map[string]any{"type": "focus_mode"})
	check("focus mode without availability_prefs_section", "")
	a.SetExperimentGroup("availability_prefs_section", "on")
	check("focus mode", "telescope")
	dnd(map[string]any{"type": "scheduled_dnd"})
	check("outside working hours", "mantelpiece_clock")
	dnd(map[string]any{"type": "focus_mode", "emoji": ":headphones:"})
	check("focus mode with a chosen emoji", "headphones")
	setSelf(":palm_tree:", "", false)
	check("a status emoji wins over the automatic one", "palm_tree")
	setSelf("", "", true)
	dnd(map[string]any{"type": "focus_mode"})
	check("in a huddle", "headphones")
	a.SetExperimentGroup("huddles_status_ultra", "on")
	check("huddles_status_ultra: no headphones", "telescope")
	setSelf(":calendar:", "In a meeting", true)
	check("a preset status", "calendar")
	if _, ok := a.DNDProfile(); !ok {
		t.Error("DNDProfile lost the profile status")
	}
	dnd(nil)
	if _, ok := a.DNDProfile(); ok {
		t.Error("DNDProfile kept a profile status dnd.info no longer has")
	}
}

// Others' DND (Slack's dndV2): dnd.teamInfo answers each member's window,
// isInDnd is start ≤ now < end (1 = none), a fresh answer isn't asked
// again, and dnd_updated_user makes the next read ask.
func TestMemberDND(t *testing.T) {
	a, f := testApp(t)
	now := time.Now().Unix()
	a.S.PutUsers([]slack.User{{ID: "U0DNDON001"}, {ID: "U0DNDOFF01"}, {ID: "U0DNDBOT01", IsBot: true}})
	f.mu.Lock()
	f.reply["dnd.teamInfo"] = `{"ok":true,"users":{"U0DNDON001":{"dnd_enabled":true,"next_dnd_start_ts":` +
		strconv.FormatInt(now-60, 10) + `,"next_dnd_end_ts":` + strconv.FormatInt(now+3600, 10) + `},"U0DNDOFF01":{"dnd_enabled":false,"next_dnd_start_ts":1,"next_dnd_end_ts":1}}}`
	f.mu.Unlock()
	if a.ClaimMemberDND("U0DNDBOT01", time.Now()) || a.ClaimMemberDND("USELF", time.Now()) {
		t.Error("claimed a bot's or the viewer's DND")
	}
	for _, id := range []string{"U0DNDON001", "U0DNDOFF01"} {
		if !a.ClaimMemberDND(id, time.Now()) {
			t.Fatalf("%s: not claimed before any answer", id)
		}
		if a.ClaimMemberDND(id, time.Now()) {
			t.Fatalf("%s: claimed twice", id)
		}
	}
	if err := a.LoadMemberDND(t.Context(), []string{"U0DNDON001", "U0DNDOFF01", "U0DNDBOT01"}); err != nil {
		t.Fatal(err)
	}
	if p := f.last("dnd.teamInfo"); p.Get("users") != "U0DNDON001,U0DNDOFF01" {
		t.Errorf("dnd.teamInfo users %q, want the two people", p.Get("users"))
	}
	if !a.MemberInDND("U0DNDON001", time.Now()) || a.MemberInDND("U0DNDOFF01", time.Now()) {
		t.Errorf("in DND: on %v off %v", a.MemberInDND("U0DNDON001", time.Now()), a.MemberInDND("U0DNDOFF01", time.Now()))
	}
	if u, _ := a.User("U0DNDON001"); !u.DND {
		t.Error("User.DND false for a member in their window")
	}
	if a.MemberInDND("U0DNDON001", time.Unix(now+3601, 0)) {
		t.Error("still in DND after the window's end")
	}
	if a.ClaimMemberDND("U0DNDON001", time.Now()) {
		t.Error("a fresh answer claimed again")
	}
	if !a.ClaimMemberDND("U0DNDON001", time.Now().Add(memberDNDMaxAge)) {
		t.Error("not claimed after maxAge")
	}
	a.LoadMemberDND(t.Context(), []string{"U0DNDON001"})
	a.onDNDUpdatedUser(raw(map[string]any{"type": "dnd_updated_user", "user": "U0DNDOFF01"}))
	if !a.ClaimMemberDND("U0DNDOFF01", time.Now()) {
		t.Error("dnd_updated_user didn't mark the member stale")
	}
}

// A dnd.teamInfo answer that leaves a member out still makes the member
// fresh (p7oS _updateAfterRefetch marks every id it asked for), after
// maxAge and after dnd_updated_user alike, so an open card doesn't ask
// again every round trip; the schedule held stays.
func TestMemberDNDOmittedAnswerIsFresh(t *testing.T) {
	a, f := testApp(t)
	now := time.Now().Unix()
	const id = "U0DNDOMIT1"
	a.S.PutUsers([]slack.User{{ID: id}})
	f.mu.Lock()
	f.reply["dnd.teamInfo"] = `{"ok":true,"users":{"` + id + `":{"dnd_enabled":true,"next_dnd_start_ts":` +
		strconv.FormatInt(now-60, 10) + `,"next_dnd_end_ts":` + strconv.FormatInt(now+3600, 10) + `}}}`
	f.mu.Unlock()
	if err := a.LoadMemberDND(t.Context(), []string{id}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.reply["dnd.teamInfo"] = `{"ok":true,"users":{}}`
	f.mu.Unlock()
	for _, c := range []struct {
		why   string
		stale func()
	}{
		{"after maxAge", func() {
			a.mdnd.mu.Lock()
			d := a.mdnd.m[id]
			d.at = time.Now().Add(-memberDNDMaxAge - time.Second)
			a.mdnd.m[id] = d
			a.mdnd.mu.Unlock()
		}},
		{"after dnd_updated_user", func() {
			a.onDNDUpdatedUser(raw(map[string]any{"type": "dnd_updated_user", "user": id}))
		}},
	} {
		c.stale()
		if !a.ClaimMemberDND(id, time.Now()) {
			t.Fatalf("%s: not claimed", c.why)
		}
		if err := a.LoadMemberDND(t.Context(), []string{id}); err != nil {
			t.Fatal(err)
		}
		if a.ClaimMemberDND(id, time.Now()) {
			t.Errorf("%s: an answer without the member left it stale: claimed again", c.why)
		}
		if !a.MemberInDND(id, time.Now()) {
			t.Errorf("%s: the held schedule was dropped", c.why)
		}
	}
}

// A slow (full) reconnect marks every member's DND stale.
func TestMemberDNDStaleAfterSlowReconnect(t *testing.T) {
	a, f := testApp(t)
	const id = "U0DNDRECO1"
	a.S.PutUsers([]slack.User{{ID: id}})
	f.mu.Lock()
	f.reply["dnd.teamInfo"] = `{"ok":true,"users":{"` + id + `":{"dnd_enabled":false,"next_dnd_start_ts":1,"next_dnd_end_ts":1}}}`
	f.mu.Unlock()
	if err := a.LoadMemberDND(t.Context(), []string{id}); err != nil {
		t.Fatal(err)
	}
	if a.ClaimMemberDND(id, time.Now()) {
		t.Fatal("fresh answer claimed")
	}
	a.socketConnected(true)
	if a.ClaimMemberDND(id, time.Now()) {
		t.Error("a fast reconnect marked it stale")
	}
	a.socketConnected(false)
	if !a.ClaimMemberDND(id, time.Now()) {
		t.Error("a slow reconnect left it fresh")
	}
}

// TestPluginSubscriptionsKeepClacksOwnPresence: the members a plugin
// subscribes to (addMemberToPresenceSubscription: OnlineCount's batch of
// 520 from a big channel) sit beside Clack's own presence set in
// presence_sub, as Slack's presence manager (client-boot 4hlf) keeps
// them beside its own: they don't count against the 500 people Clack keeps
// for what its views show. So the people a view showed before the batch
// stay subscribed, and a profile card opened during it subscribes its
// member, who gets presence (presence_change), instead of being added and
// dropped in the same call.
func TestPluginSubscriptionsKeepClacksOwnPresence(t *testing.T) {
	a, fs, _ := rtApp(t)
	lastSub := func() []string {
		var out []string
		for _, f := range fs.SocketFrames() {
			var m struct {
				Type string   `json:"type"`
				IDs  []string `json:"ids"`
			}
			if json.Unmarshal([]byte(f), &m) == nil && m.Type == "presence_sub" {
				out = m.IDs
			}
		}
		return out
	}
	carries := func(what string, ids ...[]string) {
		t.Helper()
		var sub []string
		dl := time.Now().Add(5 * time.Second)
		for {
			sub = lastSub()
			missing := ""
			for _, set := range ids {
				for _, id := range set {
					if !slices.Contains(sub, id) {
						missing = id
						break
					}
				}
			}
			if missing == "" {
				return
			}
			if time.Now().After(dl) {
				t.Fatalf("presence_sub doesn't carry %s (%s; %d ids)", missing, what, len(sub))
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	var shown []string // people Clack's views showed
	for i := 0; i < 20; i++ {
		shown = append(shown, fakeslack.SynthMemberID(94001+i))
	}
	a.SubscribePresence(shown)
	carries("the people a view showed", shown)

	var batch []string // a plugin's subscriptions
	for i := 0; i < 520; i++ {
		id := fakeslack.SynthMemberID(95000 + i)
		batch = append(batch, id)
		a.AddPresenceSubscription(id)
	}
	carries("the plugin's batch", batch)

	card := fakeslack.SynthMemberID(96001)
	fs.SetPresence(card, "active")
	a.SubscribePresence([]string{card})
	carries("a card opened during the batch, the views' people and the batch", []string{card, a.C.Creds.UserID}, shown, batch)
	dl := time.Now().Add(5 * time.Second)
	for {
		a.S.RLock()
		p := a.S.Presence[card]
		a.S.RUnlock()
		if p == "active" {
			break
		}
		if time.Now().After(dl) {
			t.Fatalf("the card's member got no presence (%q)", p)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n, want := len(lastSub()), len(a.presenceIDs(nil)); n != want {
		t.Errorf("presence_sub carries %d ids, the set is %d", n, want)
	}
	if got := a.PresenceSubscriptionOf(a.C.Creds.Team); len(got) < 1+len(shown)+1+len(batch) {
		t.Errorf("the presence manager's map has %d members, want the viewer, %d shown, the card and %d subscribed", len(got), len(shown), len(batch))
	}
}

// Members kept current as Slack keeps them (member_fresh.go): on Grid a
// member Clack fetched is subscribed to user_change, and the gateway's
// user_change brings their new picture; a member the gateway wouldn't
// subscribe Clack to is fetched again, conditionally, once its max age
// has passed and a view reads them. Synthetic: the in-repo fake's members.

const freshPic = "https://avatars.invalid/fresh-picture-72.png"

// unheldMember is a member of the fake the client hasn't stored.
func unheldMember(t *testing.T, a *App, fs *fakeslack.Server) string {
	t.Helper()
	for _, id := range fs.UserIDs() {
		if _, held := a.S.RawUser(id); !held && id != fakeslack.SelfID && strings.HasPrefix(id, "U") {
			return id
		}
	}
	t.Fatal("every member of the fake is stored")
	return ""
}

func newPicture(u *slack.User) {
	u.Profile.Image24, u.Profile.Image32, u.Profile.Image48, u.Profile.Image72 = freshPic, freshPic, freshPic, freshPic
	u.Profile.Image192, u.Profile.Image512 = freshPic, freshPic
	u.Profile.AvatarHash = "f0f0f0f0f0f0"
}

// A member a view looked up is fetched and, on Grid, subscribed
// (user_change_subscribe_request, at most 100 ids, the gateway's answer
// waited for); their new picture then arrives as user_change.
func TestMemberSubscribedFollowsUserChange(t *testing.T) {
	a, fs, _ := rtApp(t)
	id := unheldMember(t, a, fs)
	a.User(id) // a row draws them: the miss is fetched
	waitFor(t, "the member fetched and subscribed", 10*time.Second, func() bool {
		_, held := a.S.RawUser(id)
		return held && fs.UserSubscribed(id)
	})
	for _, f := range fs.UserSubscriptions() {
		if n := strings.Count(f, ",") + 1; strings.HasPrefix(f, "subscribe:") && n > slack.MaxUserSubs {
			t.Errorf("a subscribe request with %d ids; Slack's batches hold at most %d", n, slack.MaxUserSubs)
		}
	}
	before, _ := a.User(id)
	if _, ok := fs.EditMember(id, newPicture); !ok {
		t.Fatal("the fake has no such member")
	}
	if !fs.PushUserChange(id) {
		t.Fatal("user_change went to no subscriber")
	}
	waitFor(t, "the new picture", 10*time.Second, func() bool {
		u, _ := a.User(id)
		return u.Avatar != before.Avatar && strings.Contains(u.Avatar, "fresh-picture")
	})
}

// The gateway refuses the subscription (12, its id cap): the member is
// fresh for its max age, then the next lookup fetches them again with the
// stored copy's updated stamp, and their new picture comes back.
func TestMemberRefetchedPastMaxAgeLikeSlack(t *testing.T) {
	old := memberMaxAgeKnown
	memberMaxAgeKnown = 400 * time.Millisecond
	t.Cleanup(func() { memberMaxAgeKnown = old })
	a, fs, _ := rtApp(t)
	fs.SetUserSubCap(1) // nothing more fits
	var mu sync.Mutex
	stamps := map[string][]int64{}
	fs.SetEdgeHook(func(method string, body map[string]json.RawMessage) (any, bool) {
		if method == "edge/users/info" {
			var up map[string]int64
			_ = json.Unmarshal(body["updated_ids"], &up)
			mu.Lock()
			for k, v := range up {
				stamps[k] = append(stamps[k], v)
			}
			mu.Unlock()
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetEdgeHook(nil) })
	id := unheldMember(t, a, fs)
	a.User(id)
	waitFor(t, "the member fetched", 10*time.Second, func() bool { _, held := a.S.RawUser(id); return held })
	time.Sleep(1500 * time.Millisecond) // the cycle's subscription, refused, and its conditional fetch
	if fs.UserSubscribed(id) {
		t.Fatal("the member was subscribed past the cap: the case tests nothing")
	}
	held, _ := a.S.RawUser(id)
	stored := held.Updated
	if stored == 0 {
		t.Fatal("the stored member has no updated stamp")
	}
	before, _ := a.User(id)
	if _, ok := fs.EditMember(id, newPicture); !ok {
		t.Fatal("the fake has no such member")
	}
	waitFor(t, "the new picture from a refetch", 10*time.Second, func() bool {
		u, _ := a.User(id) // a view drawing them: the hit past the max age refetches
		return u.Avatar != before.Avatar && strings.Contains(u.Avatar, "fresh-picture")
	})
	mu.Lock()
	defer mu.Unlock()
	conditional := false
	for _, st := range stamps[id] {
		conditional = conditional || st == stored
	}
	if !conditional {
		t.Errorf("users/info asked for %s with stamps %v; Slack's refetch sends the stored copy's %d", id, stamps[id], stored)
	}
}

// A new connection starts over: after a fast reconnect the members that
// were subscribed are subscribed again on it (the gateway's subscriptions
// are the connection's). The fake has a subscription as its request
// comes; core counts it once the gateway has answered and the refetch
// after it is in (subscribeMembers), so the test waits for both. Read
// right after the fake's, core's count was sometimes still out ("core
// doesn't count the member subscribed", msg-latency-thread's push ci
// 45388429533); MF_SLOW_REFETCH holds that refetch 300 ms (slowRefetch).
func TestMemberSubscriptionsAfterReconnect(t *testing.T) {
	a, fs, _ := rtApp(t)
	slowRefetch(fs)
	id := unheldMember(t, a, fs)
	a.User(id)
	waitFor(t, "the member subscribed, on the fake and in core", 10*time.Second, func() bool {
		if !fs.UserSubscribed(id) {
			return false
		}
		a.mfresh.mu.Lock()
		defer a.mfresh.mu.Unlock()
		return a.mfresh.subscribed[id]
	})
	// what the old connection was sent, and which one it was: the
	// subscription after the reconnect must be a new request on a new
	// connection (the fake's subscribed set is the last connection's until
	// the new one opens)
	sent := len(fs.UserSubscriptions())
	a.mfresh.mu.Lock()
	conn := a.mfresh.conn
	a.mfresh.mu.Unlock()
	// a fast reconnect: the gateway's reconnect_url, then the socket drops
	// (Reconnect itself forgets the URL: a slow one)
	fs.Push(map[string]any{"type": "reconnect_url", "url": "ws" + strings.TrimPrefix(fs.URL, "http") + "ws?fast=1"})
	time.Sleep(100 * time.Millisecond) // handled before the drop
	fs.DropSockets()
	waitFor(t, "a new connection", 15*time.Second, func() bool {
		a.mfresh.mu.Lock()
		defer a.mfresh.mu.Unlock()
		return a.mfresh.conn != conn
	})
	if !a.RTM.LastConnectFast() {
		t.Fatal("the reconnect wasn't fast (no reconnect_url dialled): the case tests nothing")
	}
	waitFor(t, "the member subscribed again on the new connection", 15*time.Second, func() bool {
		for _, f := range fs.UserSubscriptions()[sent:] {
			if ids, ok := strings.CutPrefix(f, "subscribe:"); ok && slices.Contains(strings.Split(ids, ","), id) {
				return fs.UserSubscribed(id)
			}
		}
		return false
	})
}

// A subscription request waits for the connection's hello, as Slack's
// sendMessage waits for the socket to be connected: a frame sent before
// it isn't taken (no answer comes), and the member was left unsubscribed.
func TestMemberSubscribeWaitsForHello(t *testing.T) {
	a, fs, _ := rtApp(t)
	release := fs.HoldHello()
	t.Cleanup(release)
	ws := fs.CallCount("ws")
	a.RTM.Reconnect("test")
	// the fake counts the dial at its handler's entry: the client's side
	// (its conn, its hello gate) is set once it's connected
	waitFor(t, "the new connection open, its hello held", 15*time.Second, func() bool { return fs.CallCount("ws") > ws && a.RTM.Connected() })
	id := unheldMember(t, a, fs)
	a.User(id) // a row draws them: fetched, then a subscription asked for
	waitFor(t, "the member fetched", 10*time.Second, func() bool { _, held := a.S.RawUser(id); return held })
	time.Sleep(2 * time.Second) // the cycle's interval: its request is due
	if n := fs.EarlyFrames(); n != 0 {
		t.Errorf("%d subscription requests went out before the connection's hello", n)
	}
	release()
	waitFor(t, "the member subscribed once the connection said hello", 15*time.Second, func() bool { return fs.UserSubscribed(id) })
	if n := fs.EarlyFrames(); n != 0 {
		t.Errorf("%d subscription requests went out before the connection's hello", n)
	}
	// the request that waited sent nothing (ErrHelloWaited): the member
	// is asked for once, on the connection now up
	time.Sleep(2500 * time.Millisecond) // a cycle more, were it to ask again
	asks := 0
	for _, f := range fs.UserSubscriptions() {
		if ids, ok := strings.CutPrefix(f, "subscribe:"); ok && slices.Contains(strings.Split(ids, ","), id) {
			asks++
		}
	}
	if asks != 1 {
		t.Errorf("the member was asked for in %d subscribe requests, want one", asks)
	}
}

// A refetch's answer older than the copy the store took meanwhile (a
// user_change while the request was out) is the older one: the store
// keeps the newer copy.
func TestMemberRefetchKeepsNewerCopy(t *testing.T) {
	const livePic = "https://avatars.invalid/live-picture-72.png"
	a, fs, _ := rtApp(t)
	fs.SetUserSubCap(1) // nothing more fits: refetches, no user_change
	id := unheldMember(t, a, fs)
	a.User(id)
	waitFor(t, "the member fetched", 10*time.Second, func() bool { _, held := a.S.RawUser(id); return held })
	time.Sleep(1500 * time.Millisecond) // the cycle's refused subscription and its fetch, done
	edited, ok := fs.EditMember(id, newPicture)
	if !ok {
		t.Fatal("the fake has no such member")
	}
	var once sync.Once
	newer := false
	fs.SetEdgeHook(func(method string, body map[string]json.RawMessage) (any, bool) {
		var up map[string]int64
		if method == "edge/users/info" && json.Unmarshal(body["updated_ids"], &up) == nil {
			if _, asked := up[id]; asked {
				once.Do(func() {
					// user_change lands while users/info is out: newer than
					// what the answer will carry
					su, _ := a.S.RawUser(id)
					nu := *su
					nu.Profile.Image72, nu.Profile.Image48 = livePic, livePic
					nu.Updated = edited.Updated + 1000
					a.putUserLive(nu)
					newer = true
				})
			}
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetEdgeHook(nil) })
	a.refetchMembers(context.Background(), []string{id})
	if !newer {
		t.Fatal("users/info wasn't asked for the member: the case tests nothing")
	}
	if su, _ := a.S.RawUser(id); su.Profile.Image72 != livePic {
		t.Errorf("the store holds %q (updated %d) after the refetch; the copy that came while it was out (%q, updated %d) is the newer one",
			su.Profile.Image72, su.Updated, livePic, edited.Updated+1000)
	}
}

// Off Grid (ConditionalFetchManager) a member's freshness goes only when
// the freshness epoch moves: a fast reconnect keeps it, a slow one
// doesn't.
func TestMemberFreshnessKeptOnFastReconnectOffGrid(t *testing.T) {
	a := &App{} // no client: off Grid
	const id = "U0FRESH001"
	a.mfresh.mu.Lock()
	a.mfresh.init()
	a.mfresh.ttl[id] = time.Now().Add(time.Hour)
	a.mfresh.mu.Unlock()
	fresh := func() bool {
		a.mfresh.mu.Lock()
		defer a.mfresh.mu.Unlock()
		return a.mfresh.freshLocked(id, time.Now())
	}
	a.memberFreshConnected(true)
	if !fresh() {
		t.Error("a fast reconnect off Grid made the member stale; Slack's p7oS keeps the TTLs while the epoch stays")
	}
	a.memberFreshConnected(false)
	if fresh() {
		t.Error("a slow reconnect off Grid kept the member fresh")
	}
}

// slowRefetch holds the fake's users/info 300 ms with MF_SLOW_REFETCH set
// (flake-check member-subs): a member's refetch after its subscription
// then comes in well after the fake has the subscription.
func slowRefetch(fs *fakeslack.Server) {
	if os.Getenv("MF_SLOW_REFETCH") != "" {
		fs.SetFault("edge/users/info", fakeslack.Fault{Delay: 300 * time.Millisecond})
	}
}

// dnd_updated for the viewer asks dnd.info again for the profile status
// (Slack's dndUpdated marks the member stale).
func TestDNDUpdatedRefetches(t *testing.T) {
	fs, a := bootFake(t)
	fs.SetDND(map[string]any{"snooze_enabled": true, "snooze_endtime": time.Now().Add(time.Hour).Unix(),
		"dnd_profile_status": map[string]any{"type": "focus_mode"}})
	raw, _ := json.Marshal(map[string]any{"type": "dnd_updated", "user": a.S.SelfID(),
		"dnd_status": map[string]any{"snooze_enabled": true, "snooze_endtime": time.Now().Add(time.Hour).Unix()}})
	a.onDNDUpdated(t.Context(), raw)
	if ps, ok := a.DNDProfile(); !ok || ps.Type != "focus_mode" {
		t.Errorf("profile status after dnd_updated: %+v %v", ps, ok)
	}
	if !a.DNDActive(t.Context()) {
		t.Error("not snoozed")
	}
}

func TestDND(t *testing.T) {
	t.Run("MemberSubscriptionsResumeAfterOfflineFailures", func(t *testing.T) {
		a := &App{C: slack.New(slack.Creds{Team: "E1"})}
		m := &a.mfresh
		m.init()
		m.subDisabled, m.subKickStreak = true, 2
		m.subRetryAt = time.Now().Add(time.Minute)
		m.subscribed["U0FRESH001"] = true
		a.memberFreshConnected(true)
		if !m.subDisabled || m.subKickStreak != 2 {
			t.Fatal("quick reconnect bypassed the subscription cooldown")
		}
		m.resumeSubscriptions(m.subRetryAt)
		if m.subDisabled || m.subKickStreak != 0 || !m.pending["U0FRESH001"] {
			t.Fatalf("new connection did not restore subscriptions: disabled=%v streak=%d pending=%v", m.subDisabled, m.subKickStreak, m.pending)
		}
	})

	t.Run("MemberRetiredSubscriptionWorkCannotChangeNewConnection", func(t *testing.T) {
		a := &App{C: slack.New(slack.Creds{Team: "E1"})}
		a.RTM = a.C.NewRTM()
		m := &a.mfresh
		m.init()
		old := m.conn
		a.memberFreshConnected(false)
		const id = "U0FRESH001"
		m.held[id] = true
		ctx := context.Background()
		err := a.subscribeRequest(ctx, old, func(context.Context) error {
			t.Fatal("sent a request for a retired connection")
			return nil
		})
		if err != slack.ErrHelloWaited {
			t.Fatalf("retired subscription returned %v", err)
		}
		if a.unsubscribeMembers(ctx, []string{id}, old) || !m.held[id] || !m.lastSettled.IsZero() {
			t.Fatal("old unsubscribe changed the new connection's state")
		}
		if a.unsubscribeMembers(ctx, []string{id}, m.conn) || !m.held[id] {
			t.Fatal("unacknowledged unsubscribe lost track of a held member")
		}
	})
}
