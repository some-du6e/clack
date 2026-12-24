package huddleui

import (
	"path/filepath"
	"testing"

	"github.com/some-du6e/clack/internal/taut"
)

// The invite ring goes through playHuddleInviteSound: a plugin that drops
// it, or marks it silent, keeps it from ringing. Synthetic invites only.
func TestInviteRingRunsTheHooks(t *testing.T) {
	for _, tc := range []struct {
		name, patch string
		rings       int
	}{
		{"dropped", `(orig) => () => () => Promise.resolve()`, 0},
		{"silent", `(orig) => (args) => orig({ ...args, silent: true })`, 0},
		{"passed on", `(orig) => (args) => orig(args)`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newInviteEnv(t, map[string]any{"huddle_invite_sound_v2": "boop.mp3"})
			dir := t.TempDir()
			tt, err := taut.New(taut.Options{App: e.app, Dir: dir, CredsPath: filepath.Join(dir, "creds.json")})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tt.Close() })
			rt, err := tt.JS()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := rt.Eval("ring.js", `globalThis.TautAPI.redux.patchThunk('playHuddleInviteSound', `+tc.patch+`)`); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the patch", func() bool { return tt.ThunkPatched("playHuddleInviteSound") })
			e.h.tt = tt
			e.invite(dmChannel)
			// the notification goes out after the ring was decided
			waitFor(t, "the notification", func() bool { return len(e.h.notifications()) == 1 })
			if got := e.h.ringed(); len(got) != tc.rings {
				t.Errorf("rang %q, want %d times", got, tc.rings)
			}
		})
	}
}
