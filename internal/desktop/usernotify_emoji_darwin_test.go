//go:build darwin && cgo

package desktop

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"reflect"
	"strings"
	"testing"
)

// synthEmojiPNG is a synthetic emoji: a wide, half-transparent picture.
func synthEmojiPNG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 200, 100))
	for x := 50; x < 150; x++ {
		for y := 20; y < 80; y++ {
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestUserNotificationInlineEmoji: on macOS 15 each custom emoji's
// :shortcode: in the body becomes an adaptive image glyph made from its
// picture, carrying its identifier and name; a picture that doesn't decode
// and a name the body lacks change nothing.
func TestUserNotificationInlineEmoji(t *testing.T) {
	n := UserNotification{
		Body: "Ada: :synth_wave: hi :synth_parrot::synth_wave: :synth_broken:",
		Emoji: []NotificationEmoji{
			{Shortcode: "synth_wave", ID: "wave1", Data: synthEmojiPNG(t, color.RGBA{R: 255, A: 255})},
			{Shortcode: "synth_parrot", ID: "parrot1", Data: synthEmojiPNG(t, color.RGBA{G: 255, A: 255})},
			{Shortcode: "synth_broken", ID: "broken1", Data: []byte("not an image")},
			{Shortcode: "synth_absent", ID: "absent1", Data: synthEmojiPNG(t, color.RGBA{B: 255, A: 255})},
		},
	}
	got, err := inlineEmojiBody(n)
	if err != nil {
		t.Fatal(err)
	}
	if !UserNotificationInlineEmoji() {
		if got.Replaced != 0 {
			t.Errorf("before macOS 15: %+v", got)
		}
		t.Skip("inline emoji need macOS 15")
	}
	if got.Replaced != 3 {
		t.Fatalf("%d shortcodes replaced, want 3: %+v", got.Replaced, got)
	}
	if strings.Contains(got.Text, ":synth_wave:") || strings.Contains(got.Text, ":synth_parrot:") ||
		!strings.HasPrefix(got.Text, "Ada: ") || !strings.HasSuffix(got.Text, " :synth_broken:") {
		t.Errorf("the attributed body reads %q", got.Text)
	}
	if want := []string{"io.github.some-du6e.clack.emoji.wave1", "io.github.some-du6e.clack.emoji.parrot1"}; !reflect.DeepEqual(got.Identifiers, want) {
		t.Errorf("identifiers %q, want %q", got.Identifiers, want)
	}
	if want := []string{":synth_wave:", ":synth_parrot:"}; !reflect.DeepEqual(got.Descriptions, want) {
		t.Errorf("descriptions %q, want %q", got.Descriptions, want)
	}
}
