package taut

import (
	"encoding/json"
	"testing"

	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// state.userPrefs is the whole users.prefs.get map, not only the prefs Clack
// parses (SlimMessageBox, BetterHuddles and ReplyActions read others).
func TestMirrorUserPrefsKeepsEveryPref(t *testing.T) {
	h := newHarness(t)
	h.app.S.SetRawPrefs(map[string]json.RawMessage{
		"msg_input_sticky_composer": json.RawMessage(`true`),
		"dnd_end_hour":              json.RawMessage(`"08:00"`),
	})
	var got map[string]any
	h.jsInto(`
		const p = T.redux.getRawState().userPrefs
		return { sticky: p.msg_input_sticky_composer, end: p.dnd_end_hour, use: p.emoji_use }
	`, &got)
	if got["sticky"] != true || got["end"] != "08:00" || got["use"] != "{}" {
		t.Errorf("userPrefs = %v", got)
	}
}

// userGroups carries team_id, auto_type and the fetched members, and
// userGroupMembership holds the viewer's groups.
func TestMirrorUsergroups(t *testing.T) {
	h := newHarness(t)
	h.app.S.PutUsergroup(slack.Usergroup{ID: "S0GROUP01", Handle: "crew", Name: "Crew", UserCount: 2, TeamID: "T0TEAM001"})
	h.app.S.SetGroupUsers("S0GROUP01", []string{"UALICE", "UBOB"}, false)
	h.app.S.SetMyUsergroups([]string{"S0GROUP01"})
	var got map[string]any
	h.jsInto(`
		const s = T.redux.getRawState()
		const g = s.userGroups.S0GROUP01
		return { team: g?.team_id, users: g?.users?.join(), mine: s.userGroupMembership.S0GROUP01?.isMember }
	`, &got)
	if got["team"] != "T0TEAM001" || got["users"] != "UALICE,UBOB" || got["mine"] != true {
		t.Errorf("user group = %v", got)
	}
}

func TestMirrorBotDeleted(t *testing.T) {
	h := newHarness(t)
	h.app.S.PutBot("B0GONE001", store.BotInfo{Name: "Old Bot", Deleted: true})
	var got map[string]any
	h.jsInto(`return { deleted: T.redux.getRawState().bots.B0GONE001?.deleted }`, &got)
	if got["deleted"] != true {
		t.Errorf("bots.B0GONE001.deleted = %v, want true", got["deleted"])
	}
}

// An idle viewer is away without having set themselves away.
func TestMirrorManualPresenceIsTheViewersChoice(t *testing.T) {
	h := newHarness(t)
	h.app.S.Lock()
	h.app.S.Self.ManualPresence = "active"
	h.app.S.Presence[selfID] = "away"
	h.app.S.Unlock()
	var got map[string]any
	h.jsInto(`return { mp: T.redux.getRawState().members.`+selfID+`?.manual_presence }`, &got)
	if got["mp"] != "active" {
		t.Errorf("manual_presence = %v, want active", got["mp"])
	}
}

// Fields Clack doesn't read still reach plugins.
func TestMirrorMessageKeepsPluginFields(t *testing.T) {
	var sm slack.Message
	if err := json.Unmarshal([]byte(`{"type":"message","ts":"1700000000.000100","text":"x",
		"team":"T0TEAM001","user_team":"T0TEAM002","source_team":"T0TEAM003",
		"delegate_sender_user_id":"UALICE","user_profile":{"name":"alice"}}`), &sm); err != nil {
		t.Fatal(err)
	}
	e := messageJSON("C0SYNTH01", &sm)
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"team": "T0TEAM001", "user_team": "T0TEAM002", "source_team": "T0TEAM003", "delegate_sender_user_id": "UALICE"} {
		if got[k] != want {
			t.Errorf("%s = %v, want %s", k, got[k], want)
		}
	}
	if p, _ := got["user_profile"].(map[string]any); p["name"] != "alice" {
		t.Errorf("user_profile = %v", got["user_profile"])
	}
	if _, ok := got["is_pending"]; ok {
		t.Error("a confirmed message has is_pending")
	}
}

// Slick's injectMessages restores a saved message without rolling back the
// live copy's thread.
func TestSlickInjectKeepsLiveThread(t *testing.T) {
	h := newHarness(t)
	sm, ok := h.app.S.Find(chGen, "1700000001.000100")
	if !ok {
		t.Fatal("no seeded message")
	}
	sm.ReplyCount = 3
	tl := h.app.S.Timeline(chGen)
	msgs := append(tl.Msgs[:0:0], tl.Msgs...)
	for i := range msgs {
		if msgs[i].TS == sm.TS {
			msgs[i] = sm
		}
	}
	h.app.S.SetLatest(chGen, msgs, false)
	var got map[string]any
	h.jsInto(`
		const saved = { type: 'message', channel: '`+chGen+`', ts: '1700000001.000100', text: 'saved copy', reply_count: 0 }
		const off = T.messages.injectMessages(() => [saved], { liveThread: true })
		const m = T.redux.getState().messages.`+chGen+`['1700000001.000100']
		const out = { text: m.text, replies: m.reply_count }
		off()
		return out
	`, &got)
	if got["text"] != "saved copy" || got["replies"] != float64(3) {
		t.Errorf("injected message = %v", got)
	}
}
