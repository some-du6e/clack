package slick

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/jsrt"
	"github.com/some-du6e/clack/internal/media/mediatest"
	"github.com/some-du6e/clack/internal/taut"
)

func TestNotifications(t *testing.T) {
	t.Run("NotificationsAPI", testNotificationsAPI)
	t.Run("NotificationHooksReachRemindersAndHuddles", testNotificationHooksReachRemindersAndHuddles)
	t.Run("ShowNotificationDispatchRunsTheFilters", testShowNotificationDispatchRunsTheFilters)
}

// api.notifications, from a plugin that declares it: present and filter
// over showNotification's arguments, sound over Slack's notification audio
// (and no other), all gone once the plugin stops.
func testNotificationsAPI(t *testing.T) {
	h := newHarness(t)
	const code = `// slick-plugin {"id":"NoteProbe","name":"NoteProbe","description":"probe"}
(globalThis.__slickPlugins ??= []).push((require) => {
var import_slick = require("$slick");
class NoteProbe extends import_slick.SlickPlugin {
  static id = "NoteProbe";
  static pluginName = "NoteProbe";
  static requiredAPIs = ["notifications"];
  start() {
    const n = this.api.notifications;
    n.filter((ctx) => ctx.channelId !== "C0HUSH00001");
    n.present((ctx) => ctx.senderId === "U0PROBE0001" ? { anonymous: true } : undefined);
    n.sound(() => "data:audio/mpeg;base64,SUQz");
  }
}
return NoteProbe;
});
`
	mustImport(t, h, code)
	if err := h.s.SetEnabled(h.ctx(), "NoteProbe", true); err != nil {
		t.Fatal(err)
	}
	if info := h.plugin("NoteProbe"); !info.Running || info.StartError != "" {
		t.Fatalf("NoteProbe: %+v", info)
	}

	type message struct {
		Channel string `json:"channel"`
		User    string `json:"user"`
		Text    string `json:"text"`
	}
	type args struct {
		Title   string `json:"title"`
		Message any    `json:"message"`
	}
	dispatch := func(channel, user string) (shown []args) {
		t.Helper()
		_, err := taut.Dispatch(h.ctx(), h.tt, "showNotification", args{"New message from probe", message{channel, user, "synthetic text"}},
			func(_ context.Context, a args) (any, error) { shown = append(shown, a); return nil, nil })
		if err != nil {
			t.Fatal(err)
		}
		return shown
	}
	eventually(t, 3*time.Second, "the filter", func() bool { return len(dispatch("C0HUSH00001", "U0OTHER0001")) == 0 })
	if got := dispatch("C0OPEN00001", "U0PROBE0001"); len(got) != 1 || got[0].Title != "Slack" || got[0].Message != "New message" {
		t.Errorf("anonymous notification: %+v", got)
	}
	if got := dispatch("C0OPEN00001", "U0OTHER0001"); len(got) != 1 || got[0].Title != "New message from probe" {
		t.Errorf("untouched notification: %+v", got)
	}

	src := func(url string) (s string) {
		h.jsInto(`const a = new Audio(`+"`"+url+"`"+`); a.play()?.catch(() => {}); return a.src`, &s)
		return s
	}
	const slackSound = "https://a.slack-edge.com/bv1-13-br/knock_brush-ac2b6e8.mp3"
	const userSound = "https://files.example.invalid/knock_brush.mp3"
	if got := src(slackSound); got != "data:audio/mpeg;base64,SUQz" {
		t.Errorf("Slack's sound played %q", got)
	}
	if got := src(userSound); got != userSound {
		t.Errorf("another site's sound played %q", got)
	}

	if err := h.s.SetEnabled(h.ctx(), "NoteProbe", false); err != nil {
		t.Fatal(err)
	}
	if got := src(slackSound); got != slackSound {
		t.Errorf("stopped, Slack's sound played %q", got)
	}
	eventually(t, 3*time.Second, "the filter gone", func() bool { return len(dispatch("C0HUSH00001", "U0OTHER0001")) == 1 })
}

// api.notifications' hooks reach the reminder and huddle thunks Clack
// dispatches: a rule drops them by conversation, and a silent presentation
// arrives as args.silent, which Clack's sounds read. Synthetic ids only.
func testNotificationHooksReachRemindersAndHuddles(t *testing.T) {
	h := newHarness(t)
	const code = `// slick-plugin {"id":"RuleProbe","name":"RuleProbe","description":"probe"}
(globalThis.__slickPlugins ??= []).push((require) => {
var import_slick = require("$slick");
class RuleProbe extends import_slick.SlickPlugin {
  static id = "RuleProbe";
  static pluginName = "RuleProbe";
  static requiredAPIs = ["notifications"];
  start() {
    const n = this.api.notifications;
    n.filter((ctx) => ctx.channelId !== "C0HUSH00001");
    n.present((ctx) => ctx.channelId === "C0QUIET0001" ? { silent: true } : undefined);
  }
}
return RuleProbe;
});
`
	mustImport(t, h, code)
	if err := h.s.SetEnabled(h.ctx(), "RuleProbe", true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"showNotification", "showSavedItemNotification", "showHuddleNotification",
		"showHuddleMissedNotification", "showHuddleRecommendNotification", "playHuddleInviteSound"} {
		dispatch := func(channel string) (shown []map[string]any) {
			t.Helper()
			_, err := taut.Dispatch(h.ctx(), h.tt, name, map[string]any{"channelId": channel},
				func(_ context.Context, a map[string]any) (any, error) { shown = append(shown, a); return nil, nil })
			if err != nil {
				t.Fatal(err)
			}
			return shown
		}
		eventually(t, 3*time.Second, name+" filtered", func() bool { return len(dispatch("C0HUSH00001")) == 0 })
		if got := dispatch("C0QUIET0001"); len(got) != 1 || got[0]["silent"] != true {
			t.Errorf("%s under a silent rule: %+v", name, got)
		}
		if got := dispatch("C0OPEN00001"); len(got) != 1 || got[0]["silent"] != nil {
			t.Errorf("%s with no rule: %+v", name, got)
		}
	}
}

// A main half's notifications.filter runs over the toast about to show,
// as Slick's Notification.prototype.show patch: it sees the toast's
// title, subtitle and body, one that doesn't permit it keeps it, and with
// no filter left a toast asks no JS.
func TestAllowNotificationRunsTheFilters(t *testing.T) {
	h := newHarness(t)
	toast := NotificationOptions{Title: "New message in #synthetic", Subtitle: "Fake Club", Body: "someone: quiet please"}
	if !h.s.AllowNotification(h.ctx(), toast) {
		t.Fatal("with no plugin a toast was kept")
	}
	mustImport(t, h, probePlugin("QuietProbe", `{}`, ""))
	mustImport(t, h, probeMain("QuietProbe", `["notifications"]`, `
  async ready(ctx) {
    globalThis.__quietSeen = [];
    return ctx.notifications.filter((o) => {
      globalThis.__quietSeen.push({ title: o.title, subtitle: o.subtitle, body: o.body, silent: o.silent });
      return !String(o.body).includes("quiet please");
    });
  }`))
	if err := h.s.SetEnabled(h.ctx(), "QuietProbe", true); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, "the filter registered", func() bool { return h.s.noteFilters.Load() == 1 })
	if h.s.AllowNotification(h.ctx(), toast) {
		t.Error("a toast the filter doesn't permit was shown")
	}
	if !h.s.AllowNotification(h.ctx(), NotificationOptions{Title: "New message from someone", Body: "a synthetic line"}) {
		t.Error("a toast the filter permits was kept")
	}
	var seen []NotificationOptions
	h.jsInto(`return globalThis.__quietSeen`, &seen)
	if len(seen) != 2 || seen[0] != toast {
		t.Errorf("the filter saw %+v, want the two toasts as they were about to show, first %+v", seen, toast)
	}
	if err := h.s.SetEnabled(h.ctx(), "QuietProbe", false); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, "the filter gone", func() bool { return h.s.noteFilters.Load() == 0 })
	if !h.s.AllowNotification(h.ctx(), toast) {
		t.Error("with the plugin off a toast was kept")
	}
}

// A showNotification dispatch is filtered as it comes, as Slick's patch
// sees every notification Slack shows: one a filter doesn't permit never
// reaches its native (Streamer Mode, Shut Up Slackbot), and with no
// filter the thunk isn't patched. Clack's own toasts (_clackToast) pass
// the thunk: they're asked as they're about to show, with the title and
// body they show (AllowNotification). Round 3 asked only there, and a
// dispatch with a native of its own skipped the filters.
func testShowNotificationDispatchRunsTheFilters(t *testing.T) {
	h := newHarness(t)
	mustImport(t, h, probePlugin("HushProbe", `{}`, ""))
	mustImport(t, h, probeMain("HushProbe", `["notifications"]`, `
  async ready(ctx) {
    return ctx.notifications.filter((o) => !String(o.body).includes("hush"));
  }`))
	if err := h.s.SetEnabled(h.ctx(), "HushProbe", true); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, "the filter registered", func() bool { return h.s.noteFilters.Load() == 1 })
	eventually(t, 10*time.Second, "the thunk patched", func() bool { return h.tt.ThunkPatched("showNotification") })
	shown := 0
	native := func(context.Context, map[string]any) (any, error) { shown++; return nil, nil }
	dispatch := func(args map[string]any) {
		t.Helper()
		if _, err := taut.Dispatch(h.ctx(), h.tt, "showNotification", args, native); err != nil {
			t.Fatal(err)
		}
	}
	dispatch(map[string]any{"title": "someone", "message": "hush now"})
	if shown != 0 {
		t.Error("a showNotification the filter doesn't permit reached its native")
	}
	dispatch(map[string]any{"title": "someone", "message": "a synthetic line"})
	if shown != 1 {
		t.Errorf("a permitted showNotification reached its native %d times, want once", shown)
	}
	dispatch(map[string]any{"title": "someone", "message": "hush now", "_clackToast": true})
	if shown != 2 {
		t.Error("Clack's own toast was filtered at the thunk: it's asked as it's about to show")
	}
	if err := h.s.SetEnabled(h.ctx(), "HushProbe", false); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, "the thunk unpatched", func() bool { return !h.tt.ThunkPatched("showNotification") })
}

// TestCustomAppIconLikeSlack: Slick's CustomAppIcon, from Slick's build with
// its main half, changes Clack's own app icon as it changes Slick's (here
// on Linux: the window's icon, Electron's BrowserWindow.setIcon).
//
//   - Enabled with its defaults (Slick's design, the system appearance) it
//     puts the app's own icon up, which Clack's build makes Clack's
//     (clack-512.png, fitted to 256 px as Slick fits a window icon).
//   - Its Icon setting is one its panel edits (hidden): Preferences draws
//     no row for it, and the Appearance row stays; it has a panel.
//   - The panel's previews come from the main half (rpc previews): each
//     built-in design at 128 px at most; Slack's own only where Slack is
//     installed.
//   - Choosing the Pride design puts that up (its light version: Linux has
//     no dark app icons).
//   - An uploaded image (dialog.openFile, the picked PNG decoded through
//     nativeImage) is kept in its storage and goes up as the custom icon;
//     removing it puts the app's own back.
//   - Stopped, the app's own icon is back.
func TestCustomAppIconLikeSlack(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS: the plugin's own icon is the Dock's (app.dock.setIcon(null)), which this test's icons don't follow")
	}
	dir := pluginsDir(t)
	h := newHarness(t)
	clack, err := os.ReadFile(filepath.Join("..", "..", "assets", "icon", "clack-512.png"))
	if err != nil {
		t.Fatal(err)
	}
	own := fitted(t, clack, 256)
	// the icon up last: each step below changes which, so waiting for the
	// next one is waiting for the last to be it
	icon := func(what string, want func(m *image.NRGBA) bool) *image.NRGBA {
		t.Helper()
		var got *image.NRGBA
		eventually(t, 10*time.Second, what, func() bool {
			ic := h.appIcons()
			if len(ic) == 0 || ic[len(ic)-1] == nil {
				return false
			}
			m, err := png.Decode(bytes.NewReader(ic[len(ic)-1]))
			if err != nil {
				return false
			}
			got = toNRGBA(m)
			return want(got)
		})
		return got
	}

	h.importFile(filepath.Join(dir, "CustomAppIcon.js"))
	h.importFile(filepath.Join(dir, "CustomAppIcon.main.js"))
	if err := h.s.SetEnabled(h.ctx(), "CustomAppIcon", true); err != nil {
		t.Fatal(err)
	}
	if info := h.plugin("CustomAppIcon"); !info.Running || info.StartError != "" || info.MainError != "" {
		t.Fatalf("CustomAppIcon: %+v", info)
	}
	icon("Clack's own icon up first", func(m *image.NRGBA) bool { return samePixels(m, own) })

	// Preferences: no Icon row, its Appearance row, its panel
	info := h.plugin("CustomAppIcon")
	rows := map[string]bool{}
	for _, o := range info.Options {
		rows[o.Key] = !o.Hidden
	}
	if v, ok := rows["icon"]; !ok || v {
		t.Errorf("its Icon setting: present %v, drawn %v; want present and hidden (its panel edits it)", ok, v)
	}
	if !rows["appearance"] {
		t.Error("its Appearance setting isn't drawn")
	}
	eventually(t, 5*time.Second, "its panel", func() bool { return h.plugin("CustomAppIcon").Panel })

	// the panel's previews, from the main half
	var previews map[string]string
	h.jsInto(`return await S.callMain('CustomAppIcon', 'previews', ['system'])`, &previews)
	for _, id := range []string{"slick", "inverted", "pride", "pride-inverted"} {
		b, ok := dataURLBytes(previews[id])
		m, err := png.Decode(bytes.NewReader(b))
		if !ok || err != nil {
			t.Errorf("no preview of %s: %.60q", id, previews[id])
			continue
		}
		if s := m.Bounds().Size(); max(s.X, s.Y) > 128 {
			t.Errorf("the %s preview is %v, want 128 px at most", id, s)
		}
	}
	if _, ok := previews["slack"]; ok && h.s.slackResources() == "" {
		t.Error("a preview of Slack's own icon with no Slack installed")
	}

	// the Pride design
	if err := h.s.SetOption(h.ctx(), "CustomAppIcon", "icon", "pride"); err != nil {
		t.Fatal(err)
	}
	pride := icon("the Pride icon", func(m *image.NRGBA) bool { return !samePixels(m, own) })
	if s := pride.Bounds().Size(); max(s.X, s.Y) > 256 {
		t.Errorf("the Pride icon is %v, want 256 px at most (a window icon)", s)
	}
	if src := os.Getenv("SLICK_SRC"); src != "" {
		b, err := os.ReadFile(filepath.Join(src, "src", "plugins", "CustomAppIcon", "icons", "pride-light.png"))
		if err != nil {
			t.Fatal(err)
		}
		if want := fitted(t, b, 256); !samePixels(pride, want) {
			t.Error("the icon up isn't Pride's light design fitted to 256 px")
		}
	}

	// an uploaded image: the picked file, decoded, kept and put up
	pic := filepath.Join(t.TempDir(), "my-icon.png")
	writeTestPNG(t, pic, 300, 200)
	h.iconMu.Lock()
	h.pick = pic
	h.iconMu.Unlock()
	var result string
	h.jsInto(`return await S.callMain('CustomAppIcon', 'importCustom', [])`, &result)
	if result != "saved" {
		t.Fatalf("importCustom: %q, want saved", result)
	}
	if err := h.s.SetOption(h.ctx(), "CustomAppIcon", "icon", "custom"); err != nil {
		t.Fatal(err)
	}
	// the next icon up (Pride's is 256 px wide too)
	custom := icon("the uploaded icon", func(m *image.NRGBA) bool { return !samePixels(m, pride) })
	if s := custom.Bounds().Size(); s != image.Pt(256, 170) {
		t.Errorf("the uploaded 300 × 200 image went up as %v, want 256 × 170 (fitted, its aspect kept)", s)
	}
	var stored string
	h.jsInto(`return await S.callMain('CustomAppIcon', 'customPreview', [])`, &stored)
	if b, ok := dataURLBytes(stored); !ok || len(b) == 0 {
		t.Errorf("no custom preview after the upload: %.60q", stored)
	}
	var removed bool
	h.jsInto(`return await S.callMain('CustomAppIcon', 'removeCustom', [])`, &removed)
	if !removed {
		t.Error("removeCustom didn't remove it")
	}
	icon("Clack's own icon once the custom one went", func(m *image.NRGBA) bool { return samePixels(m, own) })

	// stopped: Clack's own icon
	if err := h.s.SetOption(h.ctx(), "CustomAppIcon", "icon", "pride"); err != nil {
		t.Fatal(err)
	}
	icon("the Pride icon again", func(m *image.NRGBA) bool { return !samePixels(m, own) })
	if err := h.s.SetEnabled(h.ctx(), "CustomAppIcon", false); err != nil {
		t.Fatal(err)
	}
	icon("Clack's own icon once it stopped", func(m *image.NRGBA) bool { return samePixels(m, own) })
}

// fitted is PNG b fitted within size px as Slick's fitIcon does (the
// longer side at size, Electron's 'best' resize).
func fitted(t *testing.T, b []byte, size int) *image.NRGBA {
	t.Helper()
	m, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	n := toNRGBA(m) // as a main half's image is decoded (decodeNative)
	s := n.Bounds().Size()
	if max(s.X, s.Y) <= size {
		return n
	}
	w, hh := size, s.Y*size/s.X
	if s.Y > s.X {
		w, hh = s.X*size/s.Y, size
	}
	return scaled(n, w, hh, "best")
}

func samePixels(a, b *image.NRGBA) bool {
	return a.Bounds().Size() == b.Bounds().Size() && bytes.Equal(a.Pix, b.Pix)
}

func dataURLBytes(u string) ([]byte, bool) {
	head, data, ok := strings.Cut(u, ",")
	if !ok || !strings.HasSuffix(head, ";base64") {
		return nil, false
	}
	b, err := base64.StdEncoding.DecodeString(data)
	return b, err == nil
}

// writeTestPNG writes a w × h PNG (a gradient) to path.
func writeTestPNG(t *testing.T, path string, w, h int) {
	t.Helper()
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := m.PixOffset(x, y)
			m.Pix[i], m.Pix[i+1], m.Pix[i+2], m.Pix[i+3] = byte(x), byte(y), 200, 255
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestCustomSoundsLikeSlack: Slick's CustomSounds, from Slick's build with
// its main half. Clack plays a notification sound on the page through
// Slack's sound playback (Taut.PlaySound, client-boot Ofe8: an <audio>
// element per sound), so the element's player opens Slack's own sound
// (its CDN URL, which the host opens itself). With CustomSounds on, its
// patched HTMLMediaElement.prototype.play swaps that element's source for
// the file the user chose: slick-custom-sounds://current/sound.mp3?p=<path>,
// which the page fetches through the main half's protocol handler, so the
// player opens it with the file's bytes. Stopped, the plugin puts Slack's
// sound back.
func TestCustomSoundsLikeSlack(t *testing.T) {
	dir := pluginsDir(t)
	h := newHarness(t)
	const slackSound = "https://a.slack-edge.com/bv1-13-br/knock_brush-ac2b6e8.mp3"
	opened := func(what string, n int, ok func(mediaOpened) bool) mediaOpened {
		t.Helper()
		var last mediaOpened
		eventually(t, 10*time.Second, what, func() bool {
			o := h.media.opens()
			if len(o) < n {
				return false
			}
			last = o[n-1]
			return ok(last)
		})
		return last
	}

	h.rt() // the plugins' page is up while plugins run; nothing has started it here yet
	if !playSound(h, slackSound) {
		t.Fatal("PlaySound didn't play: no runtime or no media host")
	}
	opened("Slack's own sound", 1, func(o mediaOpened) bool { return o.src == slackSound && o.data == nil })

	sound := filepath.Join(t.TempDir(), "my-ding.mp3")
	body := append([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"), bytes.Repeat([]byte("custom sound "), 40)...)
	if err := os.WriteFile(sound, body, 0o644); err != nil {
		t.Fatal(err)
	}
	h.importFile(filepath.Join(dir, "CustomSounds.js"))
	h.importFile(filepath.Join(dir, "CustomSounds.main.js"))
	if err := h.s.SetOption(h.ctx(), "CustomSounds", "soundPath", sound); err != nil {
		t.Fatal(err)
	}
	if err := h.s.SetEnabled(h.ctx(), "CustomSounds", true); err != nil {
		t.Fatal(err)
	}
	if info := h.plugin("CustomSounds"); !info.Running || info.StartError != "" || info.MainError != "" {
		t.Fatalf("CustomSounds: %+v", info)
	}
	eventually(t, 5*time.Second, "its protocol", func() bool { return has(h.state().Protocols, "slick-custom-sounds") })

	playSound(h, slackSound)
	got := opened("the user's sound", 2, func(o mediaOpened) bool { return o.src != slackSound })
	// its own protocol (how it spells the rest is the plugin's), and the
	// bytes it serves are the chosen file's
	if !strings.HasPrefix(got.src, "slick-custom-sounds:") {
		t.Errorf("the element opened %q, want the plugin's slick-custom-sounds: URL", got.src)
	}
	if !bytes.Equal(got.data, body) {
		t.Errorf("the element opened %d bytes, want the chosen file's %d (fetched through the plugin's protocol handler)", len(got.data), len(body))
	}

	// stopped, the element plays Slack's sound again
	if err := h.s.SetEnabled(h.ctx(), "CustomSounds", false); err != nil {
		t.Fatal(err)
	}
	playSound(h, slackSound)
	opened("Slack's sound once the plugin stopped", 3, func(o mediaOpened) bool { return o.src == slackSound && o.data == nil })
}

// TestCustomNameRecordingLikeSlack: Slick's CustomNameRecording, built
// from Slick's source, in Edit profile's Name recording field: Slack's
// EditAudioButton with the props BaseEditProfileField gives it
// (onChangeFile, onFileUploadStart, onFileUploadEnd). Beside the field's
// own control the plugin renders its outline Upload audio button; clicked,
// it opens a chooser for MP3s (accept "audio/mpeg,.mp3"), reads the file
// with Web Audio's decodeAudioData and uploads it as Slack's recorder
// would name it (audio_name_pronunciation.mp3, subtype
// slack_name_pronunciation), the upload between onFileUploadStart and
// onFileUploadEnd and the new file's id handed to the field
// (onChangeFile). A file that isn't an MP3 gets its "Choose an MP3 file"
// in an error InlineAlert, and nothing uploads.
func TestCustomNameRecordingLikeSlack(t *testing.T) {
	dir := pluginsDir(t)
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	h := newBootedHarness(t, fs)
	h.importFile(filepath.Join(dir, "CustomNameRecording.js"))
	if err := h.s.SetEnabled(h.ctx(), "CustomNameRecording", true); err != nil {
		t.Fatal(err)
	}
	if info := h.plugin("CustomNameRecording"); !info.Running || info.StartError != "" {
		t.Fatalf("CustomNameRecording didn't start: %+v", info)
	}
	const changeFn, startFn, endFn = 525201, 525202, 525203
	props := map[string]any{
		"onChangeFile":      map[string]any{"$gofn": changeFn},
		"onFileUploadStart": map[string]any{"$gofn": startFn},
		"onFileUploadEnd":   map[string]any{"$gofn": endFn},
	}
	h.render(1, "EditAudioButton", props)
	button := func(nodes []any) map[string]any { return withClass(nodes, "slick-cnr__upload") }
	nodes := h.waitTree(t, 1, "the Upload audio button", func(n []any) bool { return button(n) != nil })
	b := button(nodes)
	bp, _ := b["p"].(map[string]any)
	if b["n"] != "Button" || bp["type"] != "outline" || bp["size"] != "medium" || !strings.Contains(treeText([]any{b}), "Upload audio") {
		t.Errorf("the button: %v, want an outline medium Button saying Upload audio", b)
	}
	if findNative(nodes, "EditAudioButton") == nil {
		t.Error("the field's own control (<Original/>) isn't drawn beside it")
	}

	uploads := len(fs.Uploads())
	h.willPick(jsrt.PickedFile{Name: "tones.mp3", Type: "audio/mpeg", Data: mediatest.TonesMP3, LastModified: time.Unix(1700000000, 0)})
	h.callFn(bp["onClick"], "[]")
	eventually(t, 15*time.Second, "the field given the upload's id", func() bool { return len(h.ui.argsOf(changeFn)) > 0 })
	if got := h.choosers(); len(got) != 1 || got[0] != "audio/mpeg,.mp3" {
		t.Errorf("the choosers opened: %q, want one for audio/mpeg,.mp3", got)
	}
	eventually(t, 5*time.Second, "the upload's end", func() bool { return h.ui.called(endFn) > 0 })
	if order := h.ui.callOrder(startFn, changeFn, endFn); !slices.Equal(order, []int64{startFn, changeFn, endFn}) {
		t.Errorf("the field's callbacks in order %v, want onFileUploadStart, onChangeFile, onFileUploadEnd once each", order)
	}
	var id string
	if args := h.ui.argsOf(changeFn); len(args) == 1 {
		var a []any
		if err := json.Unmarshal([]byte(args[0]), &a); err == nil && len(a) == 1 {
			id, _ = a[0].(string)
		}
	}
	all := fs.Uploads()
	if len(all) != uploads+1 || id == "" || all[len(all)-1].ID != id {
		t.Fatalf("onChangeFile got %q; the server has %d new uploads (want the one it names)", h.ui.argsOf(changeFn), len(all)-uploads)
	}
	u := all[len(all)-1]
	if u.Subtype != "slack_name_pronunciation" || u.CompleteSubtype != "slack_name_pronunciation" || u.URLArgs.Get("filename") != "audio_name_pronunciation.mp3" ||
		u.URLArgs.Get("length") != strconv.Itoa(len(mediatest.TonesMP3)) || u.Bytes != len(mediatest.TonesMP3) {
		t.Errorf("the upload: %s, subtype %q/%q, length %s, %d bytes; want the MP3 as audio_name_pronunciation.mp3, slack_name_pronunciation",
			u.URLArgs.Get("filename"), u.Subtype, u.CompleteSubtype, u.URLArgs.Get("length"), u.Bytes)
	}

	// a WAV: the plugin's own check stops it before any upload
	h.willPick(jsrt.PickedFile{Name: "tones.wav", Type: "audio/wav", Data: mediatest.TonesWAV})
	h.callFn(bp["onClick"], "[]")
	nodes = h.waitTree(t, 1, "the error", func(n []any) bool { return withClass(n, "slick-cnr__error") != nil })
	alert := withClass(nodes, "slick-cnr__error")
	ap, _ := alert["p"].(map[string]any)
	if alert["n"] != "InlineAlert" || !strings.Contains(" "+toString(ap["className"])+" ", " c-inline_alert--level_error ") || treeText([]any{alert}) != "Choose an MP3 file" {
		t.Errorf("the error: %v, want an error InlineAlert saying Choose an MP3 file", alert)
	}
	if n := len(fs.Uploads()); n != uploads+1 {
		t.Errorf("%d more uploads after the WAV, want none", n-uploads-1)
	}
}

// withClass is the first node of a host tree whose className has cls.
func withClass(nodes []any, cls string) map[string]any {
	for _, x := range nodes {
		m, ok := x.(map[string]any)
		if !ok {
			continue
		}
		if p, _ := m["p"].(map[string]any); strings.Contains(" "+toString(p["className"])+" ", " "+cls+" ") {
			return m
		}
		if kids, ok := m["c"].([]any); ok {
			if f := withClass(kids, cls); f != nil {
				return f
			}
		}
	}
	return nil
}

func toString(v any) string { s, _ := v.(string); return s }

// TestOnlineCountLikeSlack: Slick's OnlineCount, built from Slick's
// source, over fakeslack's workspace with the realtime socket up. Beside
// a channel's avatar stack (BaseAvatarStack) it shows how many of the
// channel's people are online, the way it does in Slack:
//
//   - it finds Slack's flannel query export (named query, its source
//     saying "Unsupported flannel method") and lists the channel's people
//     with it (edge users/list, people only, 100 a page);
//   - it subscribes to their presence (addMemberToPresenceSubscription),
//     so presence_sub carries every one of them, after sizing its own
//     subscriptions by getPresenceSubscriptionByTeamId, whose map counts
//     them too;
//   - once the gateway answered with everyone's presence it draws the
//     count, "4", with "4 online, 2 away" as its tip, and a presence_change
//     later moves it;
//   - stopped, it unsubscribes: presence_sub goes without them.
func TestOnlineCountLikeSlack(t *testing.T) {
	dir := pluginsDir(t)
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	const ch = fakeslack.ViewsChannel
	var members []string
	for i := 1; i <= 6; i++ {
		members = append(members, fakeslack.SynthMemberID(91000+i))
	}
	fs.SetRoster(ch, members...)
	for i, id := range members {
		p := "active"
		if i >= 4 {
			p = "away"
		}
		fs.SetPresence(id, p)
	}
	h := newBootedHarness(t, fs)
	// the channel's member count (users/counts), as its header's draw reads it
	if _, err := h.app.ChannelInfo(h.ctx(), ch); err != nil {
		t.Fatal(err)
	}
	if n, ok := h.app.MemberCountCached(ch); !ok || n != len(members) {
		t.Fatalf("%s's member count: %d (%v), want %d", ch, n, ok, len(members))
	}
	h.importFile(filepath.Join(dir, "OnlineCount.js"))
	if err := h.s.SetEnabled(h.ctx(), "OnlineCount", true); err != nil {
		t.Fatal(err)
	}
	if info := h.plugin("OnlineCount"); !info.Running || info.StartError != "" {
		t.Fatalf("OnlineCount didn't start: %+v", info)
	}
	h.render(1, "BaseAvatarStack", map[string]any{"channelId": ch, "memberCount": len(members)})
	shows := func(want string) func([]any) bool {
		return func(nodes []any) bool { text, _ := onlineCountOf(nodes); return text == want }
	}
	_, tip := onlineCountOf(h.waitTree(t, 1, "the count of the 4 online", shows("4")))
	if tip != "4 online, 2 away" {
		t.Errorf("its tip %q, want %q", tip, "4 online, 2 away")
	}

	// users/list asked for the channel's people the way the plugin does,
	// once (six people: one page), and nothing keeps asking: a second
	// with the count drawn adds no users/list and no presence_sub
	people := func() int {
		n := 0
		for _, f := range fs.UserListFilters() {
			if f == "everyone AND NOT bots AND NOT apps" {
				n++
			}
		}
		return n
	}
	subs := func() int {
		n := 0
		for _, f := range fs.SocketFrames() {
			if strings.Contains(f, `"presence_sub"`) {
				n++
			}
		}
		return n
	}
	if n := people(); n != 1 {
		t.Errorf("%d edge users/list for the channel's people, want 1", n)
	}
	lists, frames := fs.CallCount("edge/users/list"), subs()
	time.Sleep(time.Second)
	if n := fs.CallCount("edge/users/list"); n != lists {
		t.Errorf("%d more edge users/list in a second with the count drawn", n-lists)
	}
	if n := subs(); n != frames {
		t.Errorf("%d more presence_sub in a second with the count drawn", n-frames)
	}
	// presence_sub carries every one of the channel's people
	sub := lastPresenceSub(fs)
	for _, id := range members {
		if !slices.Contains(sub, id) {
			t.Errorf("presence_sub doesn't carry %s: %v", id, sub)
		}
	}
	// the presence manager's map counts them, and the viewer
	var counted map[string]int
	h.jsInto(`const g = T.getExport((e) => typeof e === 'function' && e.name === 'getPresenceSubscriptionByTeamId')
		return g(T.getRawState().selfTeamIds.teamId) ?? null`, &counted)
	for _, id := range append([]string{fakeslack.SelfID}, members...) {
		if counted[id] < 1 {
			t.Errorf("getPresenceSubscriptionByTeamId has no count for %s: %v", id, counted)
		}
	}
	for id := range counted {
		if !slices.Contains(sub, id) && !slices.Contains(lastPresenceSub(fs), id) {
			t.Errorf("getPresenceSubscriptionByTeamId counts %s, which presence_sub doesn't carry", id)
		}
	}

	// one of the away people comes online: the count follows
	fs.SetPresence(members[4], "active")
	_, tip = onlineCountOf(h.waitTree(t, 1, "the count after a presence_change", shows("5")))
	if tip != "5 online, 1 away" {
		t.Errorf("its tip after the change %q, want %q", tip, "5 online, 1 away")
	}
	if n := fs.CallCount("edge/users/list"); n != lists {
		t.Errorf("a presence_change made %d more edge users/list", n-lists)
	}

	// stopped, it lets their presence go
	if err := h.s.SetEnabled(h.ctx(), "OnlineCount", false); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "presence_sub without the channel's people", func() bool {
		s := lastPresenceSub(fs)
		return s != nil && !slices.ContainsFunc(members, func(id string) bool { return slices.Contains(s, id) })
	})
}

// onlineCountOf is what OnlineCount drew in a tree: its
// .slick-online-count's text, and the tip of the Tooltip round it.
func onlineCountOf(nodes []any) (text, tip string) {
	var walk func(ns []any, tipOf string) bool
	walk = func(ns []any, tipOf string) bool {
		for _, x := range ns {
			m, ok := x.(map[string]any)
			if !ok {
				continue
			}
			p, _ := m["p"].(map[string]any)
			in := tipOf
			if m["t"] == "@" && m["n"] == "Tooltip" {
				in, _ = p["tip"].(string)
			}
			kids, _ := m["c"].([]any)
			if c, _ := p["className"].(string); strings.Contains(" "+c+" ", " slick-online-count ") {
				text, tip = treeText(kids), in
				return true
			}
			if walk(kids, in) {
				return true
			}
		}
		return false
	}
	walk(nodes, "")
	return text, tip
}

// lastPresenceSub is the ids of the last presence_sub the client sent.
func lastPresenceSub(fs *fakeslack.Server) []string {
	var out []string
	for _, f := range fs.SocketFrames() {
		var m struct {
			Type string   `json:"type"`
			IDs  []string `json:"ids"`
		}
		if json.Unmarshal([]byte(f), &m) == nil && m.Type == "presence_sub" {
			out = m.IDs
		}
	}
	return out
}

// Plugins that are fine alone can break each other: the acceptance suite
// loads one at a time, so these run real built plugins together.

// probeJS runs an async function body with a short deadline and reports
// how long the JS thread took to answer.
func probeJS(h *harness, body string, d time.Duration) (string, time.Duration, error) {
	rt := h.rt()
	jsMu.Lock()
	jsN++
	name := fmt.Sprintf("__slickProbe%d", jsN)
	jsMu.Unlock()
	src := fmt.Sprintf("globalThis.%s = async () => { const S = globalThis.__slick; const T = globalThis.__taut; %s }", name, body)
	t0 := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	if _, err := rt.Eval(name+".js", src); err != nil {
		return "", time.Since(t0), err
	}
	out, err := rt.Call(ctx, name)
	return string(out), time.Since(t0), err
}

// HaikuWarning's send check with ChatTabs enabled: its renderer (the tab
// bar mounted on ClientPrimaryView, its 250 ms route poll) and its main
// half with closeShortcut wired (before-input-event on the window's keys).
// On Slack the haiku opens HaikuWarning's dialog. Live, Clack never showed
// it: the shell's key forwarding for ChatTabs' window listeners took the
// composer's Enter (TestSlickViewHaikuWarningWithChatTabs in internal/ui
// covers that path); this one keeps the runtime side honest.
func TestHaikuWarningWithChatTabs(t *testing.T) {
	haikuWithChatTabs(t, pluginsDir(t))
}

func haikuWithChatTabs(t *testing.T, dir string) {
	h := newHarness(t)
	h.importFile(filepath.Join(dir, "ChatTabs.js"))
	h.importFile(filepath.Join(dir, "ChatTabs.main.js"))
	h.importFile(filepath.Join(dir, "HaikuWarning.js"))
	h.s.SetRoute(teamID, chGen, "")
	for _, id := range []string{"ChatTabs", "HaikuWarning"} {
		if err := h.s.SetEnabled(h.ctx(), id, true); err != nil {
			t.Fatal(err)
		}
		if info := h.plugin(id); !info.Running || info.StartError != "" {
			t.Fatalf("%s didn't start: running=%v error=%q", id, info.Running, info.StartError)
		}
	}
	time.Sleep(150 * time.Millisecond)
	h.render(7, "ClientPrimaryView", map[string]any{"$key": "main", "windowId": "main"})
	h.waitTree(t, 7, "ChatTabs' tab layout", func(nodes []any) bool { return strings.Contains(jsonOf(nodes), "slick-chat-tabs-layout") })
	h.js(`await S.callMain('ChatTabs', 'closeShortcut', [true])`)
	// keys through before-input-event, as the shell forwards them
	h.js(`for (const key of ['a', 'Enter']) { window.dispatchEvent(new KeyboardEvent('keydown', { key, cancelable: true })); window.dispatchEvent(new KeyboardEvent('keyup', { key })) }`)
	if out, d, err := probeJS(h, `
		const enc = new Response(new Blob([new TextEncoder().encode('hello stream')]).stream().pipeThrough(new CompressionStream('gzip')))
		const gz = new Uint8Array(await enc.arrayBuffer())
		return await new Response(new Blob([gz]).stream().pipeThrough(new DecompressionStream('gzip'))).text()`, 10*time.Second); err != nil || out != `"hello stream"` {
		t.Errorf("stream round trip: %s %v (%v)", out, err, d)
	} else {
		t.Logf("stream round trip ok in %v", d)
	}

	bodyKids := func() (int, time.Duration, error) {
		out, d, err := probeJS(h, `return document.body.children.length`, 2*time.Second)
		var n int
		_ = json.Unmarshal([]byte(out), &n)
		return n, d, err
	}
	n0, _, _ := bodyKids()

	// a plain message first (decodes the dictionary)
	t0 := time.Now()
	plain := make(chan bool, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		plain <- h.tt.SendCheck(ctx, composerCtx(chGen, string(richText("just a normal message"))))
	}()
	select {
	case ok := <-plain:
		t.Logf("plain send check: %v in %v", ok, time.Since(t0))
		if !ok {
			t.Error("blocked a normal message")
		}
	case <-time.After(15 * time.Second):
		t.Errorf("plain send check still pending after 15 s")
		for i := 0; i < 3; i++ {
			n, d, err := bodyKids()
			t.Logf("  JS probe: body kids %d in %v err %v", n, d, err)
		}
	}

	t1 := time.Now()
	done := make(chan bool, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		done <- h.tt.SendCheck(ctx, composerCtx(chGen, string(richText("an old silent pond a frog jumps into the pond splash silence again"))))
	}()
	deadline := time.Now().Add(10 * time.Second)
	opened := false
	for time.Now().Before(deadline) {
		n, d, err := bodyKids()
		if d > 500*time.Millisecond || err != nil {
			t.Logf("  JS probe at %v: body kids %d, answered in %v, err %v", time.Since(t1).Round(time.Millisecond), n, d, err)
		}
		if n > n0 {
			opened = true
			break
		}
		select {
		case ok := <-done:
			t.Errorf("the haiku send check settled without a dialog (%v) after %v", ok, time.Since(t1))
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
	if !opened {
		t.Fatalf("no haiku dialog after %v", time.Since(t1))
	}
	t.Logf("haiku dialog opened after %v", time.Since(t1))
	var tag string
	h.jsInto(`return document.body.lastElementChild?.tagName + ':' + document.body.lastElementChild?.open`, &tag)
	if tag != "DIALOG:true" {
		t.Errorf("body's last child %q, want an open DIALOG", tag)
	}
	// Keep editing: the check settles false and the dialog goes away
	h.js(`[...document.querySelectorAll('.slick-haiku-dialog button')].find((b) => b.type === 'button').click()`)
	select {
	case ok := <-done:
		if ok {
			t.Error("Keep editing sent the haiku")
		}
	case <-time.After(5 * time.Second):
		t.Error("Keep editing didn't settle the send check")
	}
}
