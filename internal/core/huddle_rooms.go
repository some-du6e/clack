package core

import (
	"context"
	"encoding/json"

	"github.com/some-du6e/clack/internal/store"
)

// A huddle message follows its huddle (store/rooms.go): its "{people} are
// already there", the Join Huddle button's faces and its LIVE status were
// the room's as the message arrived, and stayed while the header and the
// sidebar counted the people who joined since.

// onRoomEvent is updateCallState for the huddle's messages. The real
// event's room is the whole room; one with no participants only says who
// (user) joined or left.
func (a *App) onRoomEvent(typ, ch string, raw json.RawMessage) {
	switch typ {
	case "sh_room_join", "sh_room_leave", "sh_room_update":
	default:
		return
	}
	var e struct {
		User      string                     `json:"user"`
		ChannelID string                     `json:"channel_id"`
		Room      map[string]json.RawMessage `json:"room"`
		Huddle    map[string]json.RawMessage `json:"huddle"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return
	}
	str := func(v json.RawMessage) (s string) { _ = json.Unmarshal(v, &s); return s }
	room := e.Room
	if str(room["id"]) == "" {
		room = e.Huddle
	}
	id := str(room["id"])
	if id == "" {
		return
	}
	var chans []string
	_ = json.Unmarshal(room["channels"], &chans)
	for _, c := range []string{ch, e.ChannelID, str(room["channel_id"]), str(e.Huddle["channel_id"])} {
		addRef(&chans, c)
	}
	for _, k := range []string{"participants", "participant_history"} {
		v, ok := room[k]
		var l []string
		switch {
		case !ok:
		case json.Unmarshal(v, &l) != nil:
			delete(room, k) // not ids: user says who moved
		case l == nil: // null: nobody
			room[k] = json.RawMessage("[]")
		}
	}
	c := store.RoomChange{ID: id, Fields: room, User: e.User, Join: typ == "sh_room_join", Leave: typ == "sh_room_leave"}
	// behind the huddle's message when that waits for its conversation
	// (pump_later.go), which goes out as it arrived
	for _, x := range chans {
		if a.holdBehindConv(x) {
			a.convLater(x, func(context.Context) {
				defer a.releaseConv(x)
				a.announceRoom(a.S.NoteRoom(c, chans))
			})
			return
		}
	}
	a.announceRoom(a.S.NoteRoom(c, chans))
}

// noteActiveHuddles is upsertHuddleAndCallObjects for the huddles'
// messages: a huddles/list answer whose request began at LiveSeq since.
// Only who is in the huddle now: an entry has no history, and what a
// message's room says of the rest stays.
func (a *App) noteActiveHuddles(hs []Huddle, since uint64) {
	for i := range hs {
		h := &hs[i]
		if !h.Active || len(h.Participants) == 0 {
			continue
		}
		people, _ := json.Marshal(h.Participants)
		c := store.RoomChange{ID: h.ID, Fields: map[string]json.RawMessage{"participants": people}}
		a.announceRoom(a.S.NoteRoomSince(c, h.Channels, since))
	}
}

// announceRoom sends the changed messages out. The sentence names people
// in the message's own text, so they are asked for here ("names" converts
// it again), not by a row that draws them.
func (a *App) announceRoom(changed []store.ReadRevision) {
	for i := range changed {
		if h, ok := ParseHuddle(changed[i].Msg.Room); ok {
			for _, u := range h.Participants {
				a.S.User(u)
			}
		}
		a.announceHeld(changed[i].Channel, changed[i].Msg.TS) // read_changes.go
	}
}
