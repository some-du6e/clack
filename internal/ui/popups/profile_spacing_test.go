package popups

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
)

const pfSynthID = "U0SPACING1"

// pfSynthUser is a made-up member with every header row: a title that
// wraps, pronouns, presence, a status and a time zone.
func pfSynthUser() slack.User {
	const base = "https://avatars.slack-edge.com/2026-01-01/synthetic_"
	u := slack.User{ID: pfSynthID, Name: "sample", RealName: "Sample Person", TZ: "Etc/UTC", Presence: "active"}
	u.Profile = slack.Profile{RealName: "Sample Person", Pronouns: "they/them",
		Title:      strings.Repeat("Synthetic placeholder role, ", 5),
		StatusText: "Placeholder status",
		Image72:    base + "72.png", Image192: base + "192.png", Image512: base + "512.png"}
	return u
}

func pfSynthFrame(v *ProfileView) {
	gtx := layout.Context{Ops: new(op.Ops), Now: time.Date(2026, 11, 8, 15, 42, 0, 0, time.UTC),
		Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(pvW, pvH))}
	v.Layout(gtx)
}

// The header's rows sit as Slack's CSS puts them: name, title and pronouns
// flush, 12 above the meta rows, 22px meta rows 8 apart, 12 above buttons.
func TestProfilePaneHeaderSpacing(t *testing.T) {
	h, _ := pfEnv(t)
	h.a.S.PutUsers([]slack.User{pfSynthUser()})
	v := NewProfileView(h, pfSynthID)
	pfSynthFrame(v)
	s := v.spans

	for _, r := range []struct {
		name        string
		span        image.Point
		top, height int
	}{
		{"name", s.name, s.avatar.Y + 12, 30},
		{"pronouns", s.pronouns, s.title.Y, 22},
		{"presence", s.presence, s.pronouns.Y + 12, 22},
		{"status", s.status, s.presence.Y + 8, 22},
		{"local time", s.clock, s.status.Y + 8, 22},
	} {
		if r.span.X != r.top || r.span.Y-r.span.X != r.height {
			t.Errorf("%s row at %v, want top %d height %d (rows %+v)", r.name, r.span, r.top, r.height, s)
		}
	}
	if n := s.title.Y - s.title.X; s.title.X != s.name.Y || n < 54 || n%27 != 0 {
		t.Errorf("title at %v, want wrapped 27px lines from %d", s.title, s.name.Y)
	}
	if s.buttons.X != s.clock.Y+12 {
		t.Errorf("buttons at %d, want %d", s.buttons.X, s.clock.Y+12)
	}
}

// The pane asks for image_512, shows the cached image_72 while that loads,
// then swaps to the large one and repaints.
func TestProfilePaneAvatarUpgrades(t *testing.T) {
	h, _ := pfEnv(t)
	u := pfSynthUser()
	h.a.S.PutUsers([]slack.User{u})
	release := make(chan struct{})
	repaint := make(chan struct{}, 16)
	fetch := func(ctx context.Context, url string) ([]byte, error) {
		px := 72
		if url == u.Profile.Image512 {
			px = 512
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		var b bytes.Buffer
		err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, px, px)))
		return b.Bytes(), err
	}
	h.im = imgcache.New(fetch, "", func() {
		select {
		case repaint <- struct{}{}:
		default:
		}
	})
	wait := func() {
		t.Helper()
		select {
		case <-repaint:
		case <-time.After(10 * time.Second):
			t.Fatal("no repaint after an image loaded")
		}
	}
	h.im.Get(u.Profile.Image72, 72) // as a message row already has it
	wait()

	v := NewProfileView(h, pfSynthID)
	pfSynthFrame(v)
	img, ok := h.im.Get(u.Profile.Image512, 256)
	if !ok || img.Size().X != 72 {
		t.Fatalf("placeholder: drawn %v at %v, want the cached 72px", ok, img.Size())
	}
	close(release)
	for dl := time.Now().Add(10 * time.Second); img.Size().X != 256; img, _ = h.im.Get(u.Profile.Image512, 256) {
		if time.Now().After(dl) {
			t.Fatalf("avatar stayed at %v", img.Size())
		}
		wait()
	}
}
