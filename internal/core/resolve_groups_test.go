package core

import (
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// User groups asked for by id (resolve_groups.go). Synthetic data.

const lateGroup = "S0LATEGRP01"

func groupText(a *App, id string) string {
	m := slack.Message{TS: "1700000000.000100", User: "U1", Text: "new: <!subteam^" + id + ">"}
	v := a.message("C1", &m)
	for _, b := range v.Doc.Blocks {
		for _, s := range b.Spans {
			if s.Kind == richtext.Usergroup {
				return s.Text
			}
		}
	}
	return ""
}

// groupApp is an App on the fake whose group list is in, before the late
// group was made with no subteam_created; asked counts usergroups/info.
func groupApp(t *testing.T) (a *App, fs *fakeslack.Server, asked func() int, fail func(bool)) {
	t.Helper()
	fs = bootFS(t)
	a = New(slack.New(fs.Creds()), store.New(t.TempDir()))
	t.Cleanup(a.Shutdown)
	var mu sync.Mutex
	n, failing := 0, false
	inner := a.C.HTTP.Transport
	if inner == nil {
		inner = http.DefaultTransport
	}
	a.C.HTTP.Transport = groupRT(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "" && len(r.URL.Path) > 16 && r.URL.Path[len(r.URL.Path)-16:] == "/usergroups/info" {
			mu.Lock()
			n++
			f := failing
			mu.Unlock()
			if f {
				return nil, fmt.Errorf("synthetic failure")
			}
		}
		return inner.RoundTrip(r)
	})
	gs, err := a.C.Usergroups(bgCtx())
	if err != nil {
		t.Fatal(err)
	}
	a.S.SetUsergroups(gs)
	a.ServeLookups()
	return a, fs, func() int { mu.Lock(); defer mu.Unlock(); return n }, func(on bool) { mu.Lock(); failing = on; mu.Unlock() }
}

type groupRT func(*http.Request) (*http.Response, error)

func (f groupRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func addLateGroup(fs *fakeslack.Server) {
	fs.AddUsergroupQuietly(slack.Usergroup{ID: lateGroup, Handle: "late-crew", Name: "Late crew", Description: "Synthetic", TeamID: fakeslack.TeamID},
		[]string{fakeslack.SelfID, "U0FAKE00001"}, []string{"C0FAKE00001"})
}

func TestMissingUsergroup(t *testing.T) {
	t.Run("MentionNamesIt", func(t *testing.T) {
		a, fs, asked, _ := groupApp(t)
		addLateGroup(fs)
		evs, stop := a.Subscribe()
		defer stop()
		if got := groupText(a, lateGroup); got != "@"+lateGroup {
			t.Fatalf("before the lookup: %q", got)
		}
		if unknown, gone := a.S.UsergroupMiss(lateGroup); !unknown || gone {
			t.Errorf("unknown %v, gone %v, want the unknown stub", unknown, gone)
		}
		if ev := next(t, evs, "names"); !slices.Equal(ev.Users, []string{lateGroup}) {
			t.Errorf("the event names %v", ev.Users)
		}
		if got := groupText(a, lateGroup); got != "@late-crew" {
			t.Errorf("after the lookup: %q", got)
		}
		if p, ok := a.StoredUsergroupProfile(lateGroup); !ok || p.Name != "Late crew" || !slices.Equal(p.Channels, []string{"C0FAKE00001"}) {
			t.Errorf("stored: %v %+v", ok, p)
		}
		if n := asked(); n != 1 {
			t.Errorf("%d usergroups/info requests, want 1", n)
		}
	})

	t.Run("NonexistentAskedOnceThenAfterReconnect", func(t *testing.T) {
		a, fs, asked, _ := groupApp(t)
		groupText(a, lateGroup)
		waitFor(t, "the non-existent mark", 5*time.Second, func() bool { _, gone := a.S.UsergroupMiss(lateGroup); return gone })
		for range 3 {
			groupText(a, lateGroup)
		}
		time.Sleep(400 * time.Millisecond) // past groupLoop's 150 ms
		if n := asked(); n != 1 {
			t.Errorf("%d requests for a group that doesn't exist, want 1", n)
		}
		addLateGroup(fs)
		a.socketConnected(false)
		waitFor(t, "the group after a slow reconnect", 5*time.Second, func() bool { return a.S.UsergroupName(lateGroup) == "late-crew" })
	})

	t.Run("FailureRetries", func(t *testing.T) {
		a, fs, asked, fail := groupApp(t)
		addLateGroup(fs)
		fail(true)
		groupText(a, lateGroup)
		waitFor(t, "the failed request", 5*time.Second, func() bool { return asked() > 0 })
		fail(false)
		// the mention on screen only draws again: nothing converts it
		waitFor(t, "a later draw's retry", 20*time.Second, func() bool {
			unknown, gone := a.S.UsergroupMiss(lateGroup)
			return !unknown && !gone
		})
		if got := groupText(a, lateGroup); got != "@late-crew" {
			t.Errorf("after the retry: %q", got)
		}
	})

	t.Run("PaneProfile", func(t *testing.T) {
		a, fs, _, _ := groupApp(t)
		addLateGroup(fs)
		p, err := a.UsergroupProfile(bgCtx(), lateGroup)
		if err != nil || p.Name != "Late crew" || p.Handle != "late-crew" || p.TeamID != fakeslack.TeamID || !slices.Equal(p.Channels, []string{"C0FAKE00001"}) {
			t.Errorf("profile %+v, %v", p, err)
		}
		if _, err := a.UsergroupProfile(bgCtx(), "S0NOSUCH001"); err == nil {
			t.Error("a group that doesn't exist gave a profile")
		}
	})
}
