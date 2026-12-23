package views

import (
	"testing"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/ui/slackc"
)

// activityItem is Slack's shape: the thread's unread bounds and the person
// behind an item without a message, which plugins filter rows by.
func TestActivityItemShapeFields(t *testing.T) {
	r := &actRow{v: &Activity{}, it: &core.ActivityItem{Type: "thread_v2", ThreadTS: "1.0",
		LatestTS: "3.0", MinUnreadTS: "2.0", Priority: true, Archived: true}}
	p := r.itemShape()
	for k, want := range map[string]any{"latestTs": "3.0", "minUnreadTs": "2.0", "isPriority": true, "isArchived": true} {
		if p[k] != want {
			t.Errorf("%s = %v, want %v", k, p[k], want)
		}
	}
	for typ, f := range map[string][2]string{
		"quietly_added_to_channel": {"quietlyAddedToChannelPayload", "inviter_user_id"},
		"unjoined_channel_mention": {"unjoinedChannelMentionPayload", "inviter_user_id"},
		"list_user_mentioned":      {"listUserMentionPayload", "mentioned_by"},
		"list_record_edited":       {"listEditPayload", "edited_by"},
		"list_record_assigned":     {"listPayload", "assigned_by"},
	} {
		r.it = &core.ActivityItem{Type: typ, Actor: "U_SYNTH"}
		got, _ := r.itemShape()[f[0]].(slackc.Props)
		if got[f[1]] != "U_SYNTH" {
			t.Errorf("%s: %s = %v", typ, f[0], got)
		}
	}
	r.it = &core.ActivityItem{Type: "team_joiner_invite", Actor: "U_SYNTH"}
	if got := r.itemShape()["invite"]; got != "U_SYNTH" {
		t.Errorf("joiner invite = %v", got)
	}
}

// The avatar slot: "small" 28px Detailed rows, "large" 36px only in the
// peek, density "dense" in both, as Slack's rows pass it.
func TestActivityAvatarSlotSize(t *testing.T) {
	v := &Activity{}
	r := &actRow{v: v, it: &core.ActivityItem{}}
	for _, c := range []struct {
		dense, peek bool
		size        string
		px          int
	}{{false, false, "small", 28}, {true, false, "small", 20}, {false, true, "large", 36}} {
		v.dense, v.pk.peeking = c.dense, c.peek
		p := r.avatarProps()
		if p["size"] != c.size || int(r.avSize()) != c.px || p["density"] != "dense" || p["isCentered"] != c.dense {
			t.Errorf("dense=%v peek=%v: size %v, %vpx, density %v, centred %v", c.dense, c.peek, p["size"], r.avSize(), p["density"], p["isCentered"])
		}
	}
}

// The row components get the row's place in the list and its focus.
func TestActivityRowPositionProps(t *testing.T) {
	v := &Activity{superNarrow: true}
	r := &actRow{v: v, it: &core.ActivityItem{}, key: "k", idx: 3, hasFocus: true, precedesHeader: true}
	p := r.singleProps()
	for k, want := range map[string]any{"index": 3, "hasFocus": true, "isFirstEntry": false,
		"followsDivider": false, "precedesHeader": true, "isSuperNarrowDense": true} {
		if p[k] != want {
			t.Errorf("%s = %v, want %v", k, p[k], want)
		}
	}
}

func TestActivityThreadMinUnreadProp(t *testing.T) {
	r := &actRow{v: &Activity{}, key: "k", it: &core.ActivityItem{Type: "thread_v2", ThreadTS: "1.0", TS: "3.0", MinUnreadTS: "2.0"}}
	if got := r.threadProps()["minUnreadTs"]; got != "2.0" {
		t.Errorf("minUnreadTs = %v", got)
	}
}
