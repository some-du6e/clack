package slick

import (
	"context"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/taut"
)

// api.notifications' hooks reach the reminder and huddle thunks Clack
// dispatches: a rule drops them by conversation, and a silent presentation
// arrives as args.silent, which Clack's sounds read. Synthetic ids only.
func TestNotificationHooksReachRemindersAndHuddles(t *testing.T) {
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
