package richview

import (
	"image/color"
	"testing"

	"gioui.org/op"

	rt "github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// A group mention converted before usergroups.membership answered (a
// launch's first messages, Activity's rows) takes the self highlight once
// it does, and loses it on leaving or deactivation, without being
// converted again (groups.go). Synthetic groups.
func TestGroupMentionFollowsLateMembership(t *testing.T) {
	s := store.New("")
	SetGroupMember(s.InUsergroup)
	t.Cleanup(func() { SetGroupMember(nil) })
	d := rt.Doc{Blocks: rt.FromMrkdwn(s, "<!subteam^S1> <!subteam^S2>")}
	s.SetUsergroups([]slack.Usergroup{{ID: "S1", Handle: "mine"}, {ID: "S2", Handle: "other"}})
	// converted with raw ids: the names are a reconversion's job
	st := newTestStyle()
	v := layoutAt(st, d, Options{}, 480)
	check := func(when string, self bool) {
		t.Helper()
		var ops op.Ops
		v.Layout(testGtx(&ops, 480), st, &recHandler{})
		want := map[bool]color.NRGBA{false: st.Palette.MentionText, true: st.Palette.SelfLinkText}
		if got := findFrag(t, &v.d, "@S1").col; got != want[self] {
			t.Errorf("%s: your group %v, want %v", when, got, want[self])
		}
		if got := findFrag(t, &v.d, "@S2").col; got != want[false] {
			t.Errorf("%s: another group %v, want %v", when, got, want[false])
		}
	}
	check("before membership", false)
	s.SetMyUsergroups([]string{"S1"})
	check("usergroups.membership answered", true)
	s.SetMyUsergroup("S1", false)
	check("subteam_self_removed", false)
	s.SetMyUsergroup("S1", true)
	check("subteam_self_added", true)
	s.PutUsergroup(slack.Usergroup{ID: "S1", Handle: "mine", DateDelete: 1})
	check("deactivated", false)
	for _, sp := range d.Blocks[0].Spans {
		if sp.Self {
			t.Errorf("the shared doc's span was written: %+v", sp)
		}
	}
}
