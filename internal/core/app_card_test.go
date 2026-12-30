package core

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// Slack's computeLocality: org members (team_id the workspace, or the org
// on Grid) aren't external; a Slack Connect member is.
func TestLocality(t *testing.T) {
	a := New(slack.New(slack.Creds{Team: "T1", EnterpriseID: "E1"}), store.New(""))
	cases := []struct {
		name string
		u    slack.User
		team string
		ext  bool
	}{
		{"workspace member", slack.User{ID: "U1", TeamID: "T1"}, "T1", false},
		{"grid member of another workspace", slack.User{ID: "U2", TeamID: "T2", EnterpriseUser: &slack.EnterpriseUser{ID: "U2", EnterpriseID: "E1", Teams: []string{"T2"}}}, "E1", false},
		{"grid member listing the workspace", slack.User{ID: "U3", TeamID: "T9", EnterpriseUser: &slack.EnterpriseUser{Teams: []string{"T1"}}}, "T9", false},
		{"team_id the org", slack.User{ID: "U4", TeamID: "E1"}, "E1", false},
		{"no team", slack.User{ID: "U5"}, "T1", false},
		{"slack connect", slack.User{ID: "U6", TeamID: "TX"}, "TX", true},
		{"other org", slack.User{ID: "U7", TeamID: "TX", EnterpriseUser: &slack.EnterpriseUser{EnterpriseID: "EX", Teams: []string{"TX"}}}, "EX", true},
	}
	for _, c := range cases {
		team, ext := a.locality(&c.u)
		if team != c.team || ext != c.ext {
			t.Errorf("%s: team %q external %v, want %q %v", c.name, team, ext, c.team, c.ext)
		}
	}
}

// The fake's app and external fixtures through core: the bot user's ids,
// the external member's team, the app card mapped like Slack's ToML, the
// partner team's name.
func TestAppCardAndExternal(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	a := New(slack.New(fs.Creds()), store.New(""))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a.EnsureUsers(ctx, []string{fakeslack.AppUserID, fakeslack.ExternalID, fakeslack.ProfileID, fakeslack.ExternalAppUserID})
	u, ok := a.User(fakeslack.AppUserID)
	if !ok || !u.IsBot || u.BotID != fakeslack.AppBotID || u.AppID != fakeslack.AppAppID || u.External {
		t.Fatalf("app user %+v", u)
	}
	x, _ := a.User(fakeslack.ExternalID)
	if !x.External || x.TeamID != fakeslack.ExternalTeamID {
		t.Fatalf("external user: team %q external %v", x.TeamID, x.External)
	}
	if p, _ := a.User(fakeslack.ProfileID); p.External {
		t.Fatal("a workspace member is external")
	}
	c, err := a.AppCardOf(ctx, fakeslack.AppUserID, "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "Deploy Bot" || c.Tagline == "" || c.Color != "1264a3" || c.Icon == "" || !c.Active ||
		c.InstallerID != fakeslack.AdminID || c.AppUserID != fakeslack.AppUserID || c.External || len(c.Commands) != 1 || c.Commands[0].Name != "/deploy" {
		t.Fatalf("app card %+v", c)
	}
	// App details' fields (ToML: desc, long_desc, developer_name,
	// bot_user.memberships_count; messages tab on by default)
	if c.Desc != "Ships builds and posts release notes" || c.Developer != "Fake Club Tools" || !strings.HasPrefix(c.LongDesc, "Deploy Bot builds") ||
		c.Memberships != 12 || !c.MessagesTab || c.HomeTab || c.Installed == nil || !*c.Installed || c.IconDefault {
		t.Errorf("app details fields %+v", c)
	}
	none := a.appCardOf([]byte(`{"id":"A1","name":"test","icons":{"image_192":"https://a.slack-edge.com/80588/img/apps/default_new_app_icon.png"},"app_home_metadata":{"messages_tab_enabled":false,"home_tab_enabled":true}}`), "B1")
	if !none.IconDefault || none.MessagesTab || !none.HomeTab || none.Installed != nil {
		t.Errorf("default icon, tabs: %+v", none)
	}
	if got, ok := a.CachedAppCard("", fakeslack.AppBotID); !ok || got.Name != c.Name {
		t.Fatal("card not cached by bot id")
	}
	xc, err := a.AppCardOf(ctx, fakeslack.ExternalAppUserID, "")
	if err != nil || !xc.External || xc.TopTeam() != fakeslack.ExternalTeamID {
		t.Fatalf("external app card %+v %v", xc, err)
	}
	if _, err := a.AppCardOf(ctx, fakeslack.ProfileID, ""); err != ErrNotAnApp {
		t.Fatalf("a member's app card: %v", err)
	}
	a.EnsureTeam(ctx, fakeslack.ExternalTeamID)
	if name, icon, ok := a.Team(fakeslack.ExternalTeamID, 20); !ok || name != "Partner Co" || icon == "" {
		t.Fatalf("team %q %q %v", name, icon, ok)
	}
}

// A stale app card is refetched without forgetting it: while
// apps.profile.get is in flight, and after it fails, the last good card
// still answers (Slack keeps the stored app profile while it refetches,
// and its refetcher swallows a failed refetch and marks the app fresh), so
// the Tasks tab rule never reads the agent as not an agent and an open
// Tasks tab doesn't fall back to Messages.

// An app card whose fetch fails follows Slack's UnknownFetchManager (0mwJ)
// and the apps refetcher (FftE over p7oS): only timeouts are tried again,
// three attempts in all; any other error leaves the app non-existent,
// answered to every caller without a request, until a slow reconnect
// (_maybeResetState's "Connection count a -> n") or an app event
// (apps_installed, apps_changed, apps_uninstalled, bot_changed) marks it
// stale. One caller's deadline ends its own wait, not the shared fetch.

const (
	cardOKFmt   = `{"ok":true,"app_profile":{"id":"%s","name":"Atlas","is_agent_app":true}}`
	cardRefused = `{"ok":false,"error":"app_not_found"}`
)

// cardApp is testApp with bot users UBOT1…UBOT6 (bots BBOT1…, apps
// ABOT1…), and the client's failure backoff at 1 ms, so a repeated request
// the code sends reaches the fake.
func cardApp(t *testing.T) (*App, *fakeSlack) {
	t.Helper()
	a, f := testApp(t)
	var us []slack.User
	for i := 1; i <= 6; i++ {
		n := string(rune('0' + i))
		us = append(us, slack.User{ID: "UBOT" + n, Name: "atlas" + n, IsBot: true, Profile: slack.Profile{BotID: "BBOT" + n, APIAppID: "ABOT" + n}})
	}
	a.S.PutUsers(us)
	prev := slack.BackoffBase
	slack.BackoffBase = time.Millisecond
	t.Cleanup(func() { slack.BackoffBase = prev })
	return a, f
}

// setCardReply sets apps.profile.get's answer and hook (nil: none).
func setCardReply(f *fakeSlack, body string, hook func(url.Values)) {
	f.mu.Lock()
	f.reply["apps.profile.get"] = body
	if hook == nil {
		delete(f.hooks, "apps.profile.get")
	} else {
		f.hooks["apps.profile.get"] = hook
	}
	f.mu.Unlock()
}

func cardOK(app string) string { return fmt.Sprintf(cardOKFmt, app) }

func TestAgentAppCardKeptWhileRefetching(t *testing.T) {
	a, fs := agentTasksApp(t, nil)
	ctx := context.Background()
	card, err := a.AppCardOf(ctx, fakeslack.AgentTasksUserID, "")
	if err != nil || !card.AgentApp {
		t.Fatalf("first fetch: %+v %v", card, err)
	}
	k := a.appCardKey(fakeslack.AgentTasksUserID, "")
	expire := func() {
		c := a.appCards()
		c.mu.Lock()
		c.m[k].at = time.Now().Add(-2 * appCardTTL)
		c.mu.Unlock()
	}
	// what the Tasks tab rule and the badges read: the agent's card
	kept := func(when string) {
		t.Helper()
		if got, ok := a.CachedAppCard(fakeslack.AgentTasksUserID, ""); !ok || !got.AgentApp {
			t.Errorf("%s: cached %+v %v, want the last card (an agent)", when, got, ok)
		}
		if got, ok, known := a.AppCardSettled(fakeslack.AgentTasksUserID, ""); !ok || !known || !got.AgentApp {
			t.Errorf("%s: settled %+v ok %v known %v, want the last card, known (the Tasks tab rule reads it)", when, got, ok, known)
		}
	}
	// the refetch held in flight
	expire()
	gate := make(chan struct{})
	fs.SetHook(func(m string, _ url.Values) (any, bool) {
		if m == "apps.profile.get" {
			<-gate
		}
		return nil, false
	})
	done := make(chan struct{})
	go func() { _, _ = a.AppCardOf(ctx, fakeslack.AgentTasksUserID, ""); close(done) }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		c := a.appCards()
		c.mu.Lock()
		waiting := c.m[k] != nil && c.m[k].wait != nil
		c.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stale card's refetch never started")
		}
	}
	kept("while the card refetches")
	close(gate)
	<-done
	// a refetch that fails: Slack's refetcher swallows the error and keeps
	// the stored app, fresh again
	expire()
	var asked atomic.Int32
	fs.SetHook(func(m string, _ url.Values) (any, bool) {
		if m == "apps.profile.get" {
			asked.Add(1)
			return map[string]any{"ok": false, "error": "internal_error"}, true
		}
		return nil, false
	})
	t.Cleanup(func() { fs.SetHook(nil) })
	got, err := a.AppCardOf(ctx, fakeslack.AgentTasksUserID, "")
	if err != nil || !got.AgentApp {
		t.Errorf("the failing refetch answered %+v %v, want the last card and no error", got, err)
	}
	kept("after a failed refetch")
	if _, err := a.AppCardOf(ctx, fakeslack.AgentTasksUserID, ""); err != nil {
		t.Errorf("the next read: %v", err)
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("apps.profile.get asked %d times for the failed refetch and the read after it, want 1 (the kept card is fresh again)", n)
	}
}

func TestAppCard(t *testing.T) {
	t.Run("NonExistentUntilStale", func(t *testing.T) {
		a, f := cardApp(t)
		ctx := context.Background()
		a.socketConnected(false) // the boot connection: the cards' first epoch
		evs, stop := a.Subscribe()
		defer stop()

		setCardReply(f, cardRefused, nil)
		if _, err := a.AppCardOf(ctx, "UBOT1", ""); err == nil {
			t.Fatal("a refused fetch answered a card")
		}
		if n := f.count("apps.profile.get"); n != 1 {
			t.Fatalf("a refused fetch sent %d requests, want 1 (only a timeout is tried again)", n)
		}
		if _, ok, known := a.AppCardSettled("UBOT1", ""); ok || !known {
			t.Errorf("after the refusal: settled ok %v known %v, want known with no card (non-existent)", ok, known)
		}
		setCardReply(f, cardOK("ABOT1"), nil)
		for i := 0; i < 3; i++ {
			if _, err := a.AppCardOf(ctx, "UBOT1", ""); err == nil {
				t.Errorf("read %d after the refusal answered a card, want the app non-existent until it is marked stale", i+1)
			}
		}
		a.socketConnected(true) // a fast reconnect (a resume) marks nothing
		if _, err := a.AppCardOf(ctx, "UBOT1", ""); err == nil {
			t.Error("a fast reconnect made the non-existent app ask again")
		}
		if n := f.count("apps.profile.get"); n != 1 {
			t.Fatalf("the non-existent app sent %d requests in all, want only the refused one", n)
		}

		// a slow reconnect marks every card stale: the next read asks again
		a.socketConnected(false)
		next(t, evs, "app_card")
		if _, _, known := a.AppCardSettled("UBOT1", ""); known {
			t.Error("after a slow reconnect the failure is still known, want it forgotten")
		}
		card, err := a.AppCardOf(ctx, "UBOT1", "")
		if err != nil || card.AppID != "ABOT1" || !card.AgentApp {
			t.Errorf("after the slow reconnect: %+v %v, want the card", card, err)
		}
		if n := f.count("apps.profile.get"); n != 2 {
			t.Errorf("%d requests, want the refused one and one after the reconnect", n)
		}

		// each app event marks its app's (or bot's) card stale
		for i, c := range []struct {
			typ    string
			fields func(app, bot string) map[string]any
		}{
			{"apps_installed", func(app, _ string) map[string]any { return map[string]any{"app": map[string]any{"id": app}} }},
			{"apps_changed", func(app, _ string) map[string]any { return map[string]any{"app": map[string]any{"id": app}} }},
			{"apps_uninstalled", func(app, _ string) map[string]any { return map[string]any{"app_id": app} }},
			{"bot_changed", func(app, bot string) map[string]any {
				return map[string]any{"bot": map[string]any{"id": bot, "app_id": app}}
			}},
		} {
			n := string(rune('2' + i))
			user, app, bot := "UBOT"+n, "ABOT"+n, "BBOT"+n
			setCardReply(f, cardRefused, nil)
			if _, err := a.AppCardOf(ctx, user, ""); err == nil {
				t.Fatalf("%s: the refused fetch answered a card", c.typ)
			}
			before := f.count("apps.profile.get")
			setCardReply(f, cardOK(app), nil)
			a.handle(rtm(c.typ, c.fields("AOTHER", "BOTHER"))) // another app's event marks nothing
			if _, err := a.AppCardOf(ctx, user, ""); err == nil || f.count("apps.profile.get") != before {
				t.Errorf("%s for another app made %s ask again", c.typ, user)
			}
			a.handle(rtm(c.typ, c.fields(app, bot)))
			next(t, evs, "app_card")
			card, err := a.AppCardOf(ctx, user, "")
			if err != nil || card.AppID != app {
				t.Errorf("%s: after the event %+v %v, want the card asked for again", c.typ, card, err)
			}
			if got := f.count("apps.profile.get"); got != before+1 {
				t.Errorf("%s: %d requests after the event, want 1", c.typ, got-before)
			}
		}
	})

	t.Run("RetriesOnlyTimeouts", func(t *testing.T) {
		a, f := cardApp(t)
		prev := appCardAttempt
		appCardAttempt = 100 * time.Millisecond
		t.Cleanup(func() { appCardAttempt = prev })
		ctx := context.Background()

		// two attempts time out, the third answers
		var calls atomic.Int32
		setCardReply(f, cardOK("ABOT1"), func(url.Values) {
			if calls.Add(1) <= 2 {
				time.Sleep(400 * time.Millisecond)
			}
		})
		card, err := a.AppCardOf(ctx, "UBOT1", "")
		if err != nil || card.AppID != "ABOT1" {
			t.Fatalf("after two timeouts: %+v %v, want the third attempt's card", card, err)
		}
		if n := calls.Load(); n != 3 {
			t.Errorf("%d attempts, want 3 (two timed out)", n)
		}

		// three timeouts: no fourth attempt, and the app is non-existent
		calls.Store(0)
		setCardReply(f, cardOK("ABOT2"), func(url.Values) {
			calls.Add(1)
			time.Sleep(400 * time.Millisecond)
		})
		if _, err := a.AppCardOf(ctx, "UBOT2", ""); err == nil {
			t.Fatal("three timeouts answered a card")
		}
		if n := calls.Load(); n != 3 {
			t.Errorf("%d attempts for a fetch that kept timing out, want 3", n)
		}
		if _, err := a.AppCardOf(ctx, "UBOT2", ""); err == nil || calls.Load() != 3 {
			t.Errorf("a read after three timeouts sent another request (%d in all), want the app non-existent", calls.Load())
		}

		// any other error ends the fetch at once
		calls.Store(0)
		setCardReply(f, cardRefused, func(url.Values) { calls.Add(1) })
		if _, err := a.AppCardOf(ctx, "UBOT3", ""); err == nil {
			t.Fatal("a refused fetch answered a card")
		}
		if n := calls.Load(); n != 1 {
			t.Errorf("a refused fetch made %d attempts, want 1", n)
		}
	})

	t.Run("CallerDeadlineEndsOnlyItsWait", func(t *testing.T) {
		a, f := cardApp(t)
		gate := make(chan struct{})
		setCardReply(f, cardOK("ABOT1"), func(url.Values) { <-gate })
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		if _, err := a.AppCardOf(ctx, "UBOT1", ""); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("the first caller's deadline: %v, want its own context's error", err)
		}
		close(gate)
		card, err := a.AppCardOf(context.Background(), "UBOT1", "")
		if err != nil || card.AppID != "ABOT1" {
			t.Errorf("a second caller after the first one's deadline: %+v %v, want the shared fetch's card", card, err)
		}
		if n := f.count("apps.profile.get"); n != 1 {
			t.Errorf("%d requests, want the one shared fetch", n)
		}
	})

	// A member with no bot and no app (getAppById has nothing to ask for) is
	// known at once and never fetched; a slow reconnect forgets it like any
	// other card.
	t.Run("NotAnApp", func(t *testing.T) {
		a, f := cardApp(t)
		ctx := context.Background()
		a.socketConnected(false)
		if _, err := a.AppCardOf(ctx, "U1", ""); !errors.Is(err, ErrNotAnApp) {
			t.Fatalf("a member with no bot: %v, want ErrNotAnApp", err)
		}
		if _, ok, known := a.AppCardSettled("U1", ""); ok || !known {
			t.Errorf("settled ok %v known %v, want known with no card", ok, known)
		}
		a.socketConnected(false)
		if _, _, known := a.AppCardSettled("U1", ""); known {
			t.Error("a slow reconnect kept the member known as not an app, want it forgotten like any card")
		}
		if _, err := a.AppCardOf(ctx, "U1", ""); !errors.Is(err, ErrNotAnApp) {
			t.Errorf("read again: %v, want ErrNotAnApp", err)
		}
		if n := f.count("apps.profile.get"); n != 0 {
			t.Errorf("a member with no bot sent %d apps.profile.get requests, want none", n)
		}
	})

	// A reset asks again at once, even right after the failure it forgets:
	// with the client's failure backoff at its default, the read after an app
	// event or a slow reconnect still reaches the server (the guard would
	// answer it with the refusal it remembers).
	t.Run("ResetAsksPastBackoff", func(t *testing.T) {
		a, f := testApp(t)
		a.S.PutUsers([]slack.User{{ID: "UBOT1", Name: "atlas1", IsBot: true, Profile: slack.Profile{BotID: "BBOT1", APIAppID: "ABOT1"}}})
		ctx := context.Background()
		a.socketConnected(false)
		for i, reset := range []func(){
			func() { a.handle(rtm("apps_changed", map[string]any{"app": map[string]any{"id": "ABOT1"}})) },
			func() { a.socketConnected(false) },
		} {
			setCardReply(f, cardRefused, nil)
			if _, err := a.AppCardOf(ctx, "UBOT1", ""); err == nil {
				t.Fatalf("reset %d: the refused fetch answered a card", i)
			}
			before := f.count("apps.profile.get")
			setCardReply(f, cardOK("ABOT1"), nil)
			reset()
			card, err := a.AppCardOf(ctx, "UBOT1", "")
			if err != nil || card.AppID != "ABOT1" {
				t.Errorf("reset %d: the read right after it answered %+v %v, want the card (sent past the backoff)", i, card, err)
			}
			if n := f.count("apps.profile.get") - before; n != 1 {
				t.Errorf("reset %d: %d requests after the reset, want 1", i, n)
			}
			// make the card fail again for the next reset: stale, and no card to keep
			c := a.appCards()
			c.mu.Lock()
			delete(c.m, a.appCardKey("UBOT1", ""))
			c.mu.Unlock()
		}
	})
}
