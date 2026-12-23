package slick

import (
	"context"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/taut"
)

// api.notifications, from a plugin that declares it: present and filter
// over showNotification's arguments, sound over Slack's notification audio
// (and no other), all gone once the plugin stops.
func TestNotificationsAPI(t *testing.T) {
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
