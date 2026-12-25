package store

import (
	"fmt"
	"testing"

	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/slackasset"
)

// AvatarAt's table of a member's larger pictures holds the members the
// store holds, as they are now: a member's previous picture and a member
// the members pass let go leave it (it grew by ~350 B for every member a
// session ever saw). Synthetic ids and URLs.
func altPic(id string, v, px int) string {
	return fmt.Sprintf("https://avatars.invalid/%s-v%d-%d.png", id, v, px)
}

func altMember(id string, v int) slack.User {
	return slack.User{ID: id, Name: "m" + id, Profile: slack.Profile{
		Image72: altPic(id, v, 72), Image192: altPic(id, v, 192), Image512: altPic(id, v, 512)}}
}

func TestAvatarAltsFollowTheStore(t *testing.T) {
	s := New(t.TempDir())
	var us []slack.User
	for i := range 40 {
		us = append(us, altMember(fmt.Sprintf("U0ALT%05d", i), 1))
	}
	s.PutUsers(us)
	a, b := us[0].ID, us[1].ID
	if got := s.AvatarAt(altPic(a, 1, 72), 144); got != altPic(a, 1, 192) {
		t.Fatalf("a stored member's 72px picture at 144 px draws %q, want their 192px one: the case tests nothing", got)
	}

	// a member's new picture: the old one's sizes go, the new one's come
	s.PutUsers([]slack.User{altMember(b, 2)})
	if got := s.AvatarAt(altPic(b, 1, 72), 144); got != altPic(b, 1, 72) {
		t.Errorf("the picture a member had before still maps to %q", got)
	}
	if got := s.AvatarAt(altPic(b, 2, 72), 300); got != altPic(b, 2, 512) {
		t.Errorf("the member's new picture at 300 px draws %q, want %q", got, altPic(b, 2, 512))
	}

	// the members pass lets them go: so do their pictures' sizes
	s.SetMembersSizeForDebug(1, 1)
	gone := s.EvictMembers()
	s.SetMembersSizeForDebug(-1, -1)
	if len(gone) < 30 {
		t.Fatalf("the pass let %d members go: the case tests nothing", len(gone))
	}
	for _, id := range gone {
		v := 1
		if id == b {
			v = 2
		}
		if got := s.AvatarAt(altPic(id, v, 72), 144); got != altPic(id, v, 72) {
			t.Errorf("member %s, let go, still maps their picture to %q", id, got)
			break
		}
	}
	s.avatarMu.RLock()
	n := len(s.avatarAlts)
	s.avatarMu.RUnlock()
	if held, _ := s.MembersStats(); n > held {
		t.Errorf("avatarAlts holds %d pictures for the %d members the store holds", n, held)
	}
}

// Without image_512 (or an avatar_hash) a large slot takes the largest
// picture there is, not image_48.
func TestAvatarURLLargestFallback(t *testing.T) {
	u := &slack.User{ID: "U0SYNTH", Profile: slack.Profile{Image48: "p48", Image72: "p72", Image192: "p192"}}
	if got := AvatarURL(u, 512, ""); got != "p192" {
		t.Errorf("512 = %q, want p192", got)
	}
	u.Profile.Image192 = ""
	if got := AvatarURL(u, 512, ""); got != "p72" {
		t.Errorf("512 = %q, want p72", got)
	}
}

// getMemberProfileImage (client-boot 6Knt): memberId "USLACK" is the
// bundled slack_logo_mark at every size, whatever its profile carries:
// users.info's image_* SVGs, or (a member that came without them) only
// the avatar_hash whose ca.slack-edge.com picture is the generic blue
// person Karim saw in the DM's header (2026-11-21, α.113).
func TestAvatarURLSlackSystemUser(t *testing.T) {
	svg := "https://a.slack-edge.com/9cc0056/img/avatars/slack_system_user/slack_logo_mark.svg"
	full := &slack.User{ID: "USLACK", Name: "slack", RealName: "Slack", TeamID: "T0266FRGM", Color: "757575"}
	full.Profile.AvatarHash = "svb051040db2"
	full.Profile.Image48, full.Profile.Image72, full.Profile.Image192, full.Profile.Image512 = svg, svg, svg, svg
	bare := &slack.User{ID: "USLACK", TeamID: "T0266FRGM"}
	bare.Profile.AvatarHash = "svb051040db2"
	for _, u := range []*slack.User{full, bare, {ID: "USLACK"}} {
		for _, px := range []int{16, 20, 24, 32, 36, 48, 72, 192, 512, 1024} {
			if got := AvatarURL(u, px, "T0266FRGM"); got != slackasset.SlackLogoMark {
				t.Errorf("%+v at %d: %q, want %q", u.Profile, px, got, slackasset.SlackLogoMark)
			}
		}
	}
	// richtext's AvatarResolver (unfurl cards, mention chips)
	st := New("")
	st.PutUsers([]slack.User{*full})
	if got := st.UserAvatar("USLACK"); got != slackasset.SlackLogoMark {
		t.Errorf("UserAvatar(USLACK) = %q, want the logo", got)
	}
	// anyone else keeps their own picture
	o := &slack.User{ID: "U0SLACK0001", TeamID: "T0266FRGM"}
	o.Profile.AvatarHash = "abc"
	if got := AvatarURL(o, 72, "T0266FRGM"); got != "https://ca.slack-edge.com/T0266FRGM-U0SLACK0001-abc-72" {
		t.Fatalf("another member: %q", got)
	}
	if b, ok := slackasset.Get(slackasset.SlackLogoMark); !ok || len(b) != 883 {
		t.Fatalf("bundled logo: %d bytes, ok %v", len(b), ok)
	}
}

// A refetch's answer is stored only if the store doesn't hold a later
// copy, decided under the store's lock (PutUserNotOlder): a user_change
// stored while the answer was out stays. Synthetic member.
func TestPutUserNotOlder(t *testing.T) {
	s := New(t.TempDir())
	s.PutUsers([]slack.User{{ID: "U0NEWER001", Name: "live", Updated: 200}})
	if s.PutUserNotOlder(slack.User{ID: "U0NEWER001", Name: "older answer", Updated: 100}) {
		t.Error("an answer older than the held copy was stored")
	}
	if u, _ := s.RawUser("U0NEWER001"); u.Name != "live" {
		t.Errorf("the store holds %q, want the later copy", u.Name)
	}
	if !s.PutUserNotOlder(slack.User{ID: "U0NEWER001", Name: "same stamp", Updated: 200}) {
		t.Error("an answer as new as the held copy wasn't stored")
	}
	if !s.PutUserNotOlder(slack.User{ID: "U0NEWER002", Name: "unheld", Updated: 1}) {
		t.Error("a member the store doesn't hold wasn't stored")
	}
}
