package core

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// Every type the All badge counts is one the All feed asks for, or the
// badge stays up with no row to read it from (Karim's "1" over an Unreads
// list with nothing unread).
func TestActivityFeedAsksForBadgedTypes(t *testing.T) {
	a := New(slack.New(slack.Creds{}), store.New(""))
	for _, exp := range []string{"generic_system_user_alert", "code_review_requested_in_activity", "lists_monster_step", "approvals_in_todos"} {
		a.SetExperimentGroup(exp, "on")
	}
	asked := strings.Split(a.activityFeedTypes("all", ""), ",")
	for typ := range a.activityBadgeTypes() {
		// Slack's inbox feed request omits shared_workspace_invite and
		// generic_system_alert even when badged.
		if typ != "shared_workspace_invite" && typ != "generic_system_alert" && !slices.Contains(asked, typ) {
			t.Errorf("the All badge counts %q, which the All feed doesn't ask for", typ)
		}
	}
	mentions := strings.Split(a.activityFeedTypes("mentions", ""), ",")
	if !slices.Contains(mentions, "code_review_requested") || slices.Contains(mentions, "generic_system_alert") {
		t.Errorf("mentions feed types %v", mentions)
	}
	if got := a.activityFeedTypes("all", "thread_v2"); got != "thread_v2" {
		t.Errorf("a Threads filter asks for %q", got)
	}

	a.SetExperimentGroup("generic_system_user_alert", "off")
	a.SetExperimentGroup("code_review_requested_in_activity", "off")
	if got := a.activityFeedTypes("all", ""); got != activityTypes["all"] {
		t.Errorf("with the experiments off the All feed asks for %q", got)
	}
}

// activity.markRead names a ts for the types Slack's does
// (getActivityMarkReadArgs), and only those.
func TestActivityMarkReadTS(t *testing.T) {
	a, fs := actFake(t)
	err := a.MarkActivityRead(context.Background(),
		ActivityItem{Key: "k-dm", Type: "dm", FeedTS: "1762700700.000100", Unread: true},
		ActivityItem{Key: "k-at", Type: "at_user", FeedTS: "1762700100.000100", Unread: true})
	if err != nil {
		t.Fatal(err)
	}
	ws := fs.ActivityWrites()
	if len(ws) != 2 || ws[0].Form.Get("ts") != "1762700700.000100" || ws[1].Form.Has("ts") {
		t.Errorf("activity.markRead writes %+v", ws)
	}
}
