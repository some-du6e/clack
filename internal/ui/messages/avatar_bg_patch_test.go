package messages

// A plugin that gives an avatar a CSS background-image (Custom Slackbot's
// rule for custom responses) replaces its picture. The picture was painted
// twice: rounded as the avatar, and again square behind it by the box the
// rule matched, which showed round the four corners like a phone case.
// Synthetic data: the plugin's picture is solid red, its rule's colour
// blue, and neither may show in an avatar's corners.

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"testing"
	"time"

	"gioui.org/op"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
)

const avBgCSS = `.c-message_kit__avatar { background-image: url(https://avatars.invalid/red.png); background-color: rgb(0, 0, 255) }`

func TestPluginAvatarBackgroundHasNoPhoneCase(t *testing.T) {
	for name, patch := range map[string]string{
		"css":     "",
		"patched": "    this.api.patchComponent('ConnectedBaseAvatar', (O) => (p) => React.createElement(O, p))\n",
	} {
		t.Run(name, func(t *testing.T) { avBgCorners(t, patch) })
	}
}

func avBgCorners(t *testing.T, patch string) {
	pixeltest.Need(t)
	tt, _, h := rpEnv(t, false)
	red := image.NewNRGBA(image.Rect(0, 0, 192, 192))
	for i := 0; i < len(red.Pix); i += 4 {
		red.Pix[i], red.Pix[i+3] = 0xff, 0xff
	}
	var b bytes.Buffer
	if err := png.Encode(&b, red); err != nil {
		t.Fatal(err)
	}
	h.imgs = imgcache.New(func(context.Context, string) ([]byte, error) { return b.Bytes(), nil }, "", nil)
	slackc.Init(slackc.Env{Theme: h.th, Core: h.app, Images: h.imgs, Invalidate: func() {}})
	const ch = "C0AVATARBG"
	h.app.S.PutConv(slack.Conversation{ID: ch, Name: "avatars", IsChannel: true, IsMember: true, NumMembers: 3})
	h.app.S.SetLatest(ch, []slack.Message{
		{Type: "message", TS: "1700001200.000100", User: "UALICE", Text: "a synthetic note"},
		{Type: "message", TS: "1700008400.000100", User: tBot, Subtype: core.SubtypeSlackbotResponse, Text: "a synthetic automated answer"},
	}, false)
	install(t, tt, pluginJS(`
class AvatarPicture extends TautPlugin {
  static id = 'AvatarPicture'
  static pluginName = 'Avatar picture (test)'
  static description = 'test: a background-image on message avatars'
  static authors = ['clack']
  static category = 'messages'
  static defaultConfig = { enabled: true }
  start() {
    this.api.setStyle(`+strconv.Quote(avBgCSS)+`)
`+patch+`  }
}
return AvatarPicture`))
	if patch != "" {
		patched(t, "ConnectedBaseAvatar")
	}
	v := NewChannelView(h, ch)
	v.Preview = true
	ops := new(op.Ops)
	frame := func() { rpFrame(v, h.th, ops) }
	var img *image.RGBA
	var avs []image.Rectangle
	until(t, 20*time.Second, "both avatars with the plugin's picture", frame, func() bool {
		for i := 0; i < 3; i++ {
			frame()
		}
		img = pixeltest.Render(t, rpW, rpH, ops)
		avs = avBgSquares(img)
		return len(avs) == 2
	})
	for _, r := range avs {
		if r.Dx() != 36 || r.Dy() != 36 {
			t.Errorf("avatar picture %v, want 36x36", r)
		}
		for _, p := range []image.Point{r.Min, {r.Max.X - 1, r.Min.Y}, {r.Min.X, r.Max.Y - 1}, r.Max.Sub(image.Pt(1, 1))} {
			c := img.RGBAAt(p.X, p.Y)
			if avBgRed(c) || (c.B > 0xc0 && c.R < 0x40 && c.G < 0x40) {
				t.Errorf("avatar %v: corner %v is %v, want the row behind the rounded corner", r, p, c)
			}
		}
	}
}

func avBgRed(c color.RGBA) bool { return c.R > 0xc0 && c.G < 0x40 && c.B < 0x40 }

// avBgSquares is the bounds of each picture-sized run of red rows.
func avBgSquares(img *image.RGBA) []image.Rectangle {
	var out []image.Rectangle
	var cur image.Rectangle
	for y := 0; y <= img.Bounds().Max.Y; y++ {
		var row image.Rectangle
		for x := 0; y < img.Bounds().Max.Y && x < img.Bounds().Max.X; x++ {
			if avBgRed(img.RGBAAt(x, y)) {
				row = row.Union(image.Rect(x, y, x+1, y+1))
			}
		}
		if !row.Empty() {
			cur = cur.Union(row)
		} else if !cur.Empty() {
			out, cur = append(out, cur), image.Rectangle{}
		}
	}
	return out
}
