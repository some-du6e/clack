package taut

import (
	"testing"

	"github.com/some-du6e/clack/internal/store"
)

// ShowSendingBot checks bot.user_id !== msg.user to decide whether a bot
// posted on behalf of a person or as itself. state.bots[id] must include
// user_id (and app_id / team_id) so a bot's own messages aren't double-badged.
func TestMirrorBotsIncludesUserID(t *testing.T) {
	h := newHarness(t)
	h.app.S.PutBot("B0GITHUB1", store.BotInfo{
		Name:   "GitHub",
		Icon:   "https://avatars.invalid/gh.png",
		AppID:  "A0GITHUB1",
		UserID: "U0GITHUB1",
		TeamID: "T0TEAM001",
	})
	h.app.S.PutBot("B0CACHED1", store.BotInfo{
		Name: "Cached Bot",
		Icon: "https://avatars.invalid/c.png",
	})
	h.app.S.NoteBotUserID("B0CACHED1", "U0CACHED1")

	var got map[string]any
	h.jsInto(`
		const s = T.redux.getRawState()
		return {
			ghUser: s.bots.B0GITHUB1?.user_id,
			ghApp: s.bots.B0GITHUB1?.app_id,
			ghTeam: s.bots.B0GITHUB1?.team_id,
			cachedUser: s.bots.B0CACHED1?.user_id,
		}
	`, &got)
	if got["ghUser"] != "U0GITHUB1" {
		t.Errorf("bots.B0GITHUB1.user_id = %v, want U0GITHUB1", got["ghUser"])
	}
	if got["ghApp"] != "A0GITHUB1" {
		t.Errorf("bots.B0GITHUB1.app_id = %v, want A0GITHUB1", got["ghApp"])
	}
	if got["ghTeam"] != "T0TEAM001" {
		t.Errorf("bots.B0GITHUB1.team_id = %v, want T0TEAM001", got["ghTeam"])
	}
	if got["cachedUser"] != "U0CACHED1" {
		t.Errorf("bots.B0CACHED1.user_id = %v, want U0CACHED1", got["cachedUser"])
	}
}
