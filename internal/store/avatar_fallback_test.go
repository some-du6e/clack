package store

import (
	"testing"

	"github.com/some-du6e/clack/internal/slack"
)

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
