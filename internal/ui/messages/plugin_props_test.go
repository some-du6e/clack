package messages

import (
	"reflect"
	"strings"
	"testing"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme"
)

// The props plugins read off a row's parts, and what they pass back to
// <Original>. Synthetic data.

// BetterBlock hides a blocked person's files and attachments by their ids.
func TestSlackPropsNameTheAuthor(t *testing.T) {
	if got := slackFile(&richtext.File{ID: "F1", User: "UCARA0001"})["user"]; got != "UCARA0001" {
		t.Errorf("file.user = %v", got)
	}
	a := slackAttachment(&richtext.Block{Att: &richtext.Attachment{AuthorID: "UCARA0001"}})
	if got := a["author_id"]; got != "UCARA0001" {
		t.Errorf("attachment.author_id = %v", got)
	}
}

// reply_users_count is how many replied, which the list can cut short.
func TestReplyUsersCount(t *testing.T) {
	m := core.Message{TS: "1700000000.000100", ReplyCount: 12, ReplyUsers: []string{"UA", "UB"}, ReplyUsersN: 9}
	msg := slackMessage(&m)
	if got := msg["reply_users_count"]; got != 9 {
		t.Errorf("reply_users_count = %v, want 9", got)
	}
	msg["reply_users"], msg["reply_users_count"] = []any{"UA"}, 8
	count, total, users, _ := replyBarData(&m, msg)
	if count != 12 || total != 8 || !reflect.DeepEqual(users, []string{"UA"}) {
		t.Errorf("reply bar: %d replies, %d repliers %v", count, total, users)
	}
}

// A Reaction patch's count and users are what the pill and its tooltip
// show (BetterBlock); props from before a new reaction cut nothing.
func TestReactionOverride(t *testing.T) {
	r := &row{rc: &rowCtx{}, ts: "1700000000.000100"}
	r.m = core.Message{TS: r.ts, Channel: "C1", Reactions: []core.Reaction{{Name: "tada", Count: 2, Users: []string{"UALICE", "UBOB"}}}}
	r.growPills()
	pl := r.pills[0]
	p := pl.props()
	p["count"], p["users"] = 1, []any{"UALICE"}
	pl.override(p)
	if n := pl.shownCount(); n != 1 {
		t.Errorf("count %d, want 1", n)
	}
	rs, g := r.shownGroup(0)
	if g.count != 1 || rs[0].Count != 1 || !reflect.DeepEqual(rs[0].Users, []string{"UALICE"}) {
		t.Errorf("tooltip's group %d of %+v", g.count, rs[0])
	}
	gt := r.groupTip(coreHost{th: theme.New(false)}, 0, "USELF")
	if tip := gt.text(); strings.Contains(tip, "UBOB") {
		t.Errorf("the dropped reactor is named: %q", tip)
	}
	if len(r.m.Reactions[0].Users) != 2 {
		t.Error("the message's reactions changed")
	}

	stale := pl.props()
	r.m.Reactions = []core.Reaction{{Name: "tada", Count: 3, Users: []string{"UALICE", "UBOB", "UCARA"}}}
	r.growPills()
	pl.override(stale)
	if n := pl.shownCount(); n != 3 {
		t.Errorf("stale props: count %d, want 3", n)
	}
	pl.override(slackc.Props(nil))
	if pl.cut != 0 || len(pl.hidden) != 0 {
		t.Error("an unpatched draw kept the override")
	}
}
