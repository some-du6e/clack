package store

import (
	"encoding/json"
	"slices"

	"github.com/some-du6e/clack/internal/slack"
)

// A huddle message's room, kept as the huddle is now.
//
// Slack's message holds only the room's id (makeHuddleObject's room_id).
// Its sentence, faces and LIVE status read the calls store, which every
// message's room (slurpCalls), every sh_room_join, sh_room_leave and
// sh_room_update (client-boot-render updateCallState) and every
// huddles/list answer (client-boot wFwk) is upserted into. Clack's message
// carries the room itself, so a change to the room is written to every
// copy of the messages that have it, and kept a while for the reads that
// were out when it came, as reactions are (reacts.go): their older room
// must not put the people who were there before back.

// RoomChange is what an event or a huddles/list entry says of a room.
type RoomChange struct {
	ID string
	// Fields are the room's fields it carries, by their JSON names.
	// "participants" is a list of ids when it is there.
	Fields map[string]json.RawMessage
	// User joined (Join) or left (Leave): what moves when Fields has no
	// participants.
	User        string
	Join, Leave bool
}

type roomOp struct {
	seq uint64
	c   RoomChange
}

type roomRec struct {
	ops []roomOp
	at  uint64 // LiveSeq as the latest change came (liveStampLocked)
	// end is the change that ended the room: upsertCall refuses a later
	// copy that isn't ended ("trying to unend call")
	end map[string]json.RawMessage
}

const (
	maxRooms   = 256 // rooms remembered
	maxRoomOps = 64  // changes remembered of one
)

// RoomID is the id of a message's room ("" without one).
func RoomID(raw json.RawMessage) string {
	if len(raw) <= 2 {
		return ""
	}
	var r struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &r)
	return r.ID
}

// NoteRoom takes a change to a room whose messages are in channels: every
// copy of them has it, and a read out now keeps it. It returns the
// messages it changed, by channel.
func (s *Store) NoteRoom(c RoomChange, channels []string) []ReadRevision {
	return s.noteRoom(c, channels, ^uint64(0))
}

// NoteRoomSince is NoteRoom for a list whose request began at LiveSeq
// since: an event that came after that is newer, and the list's entry
// changes nothing.
func (s *Store) NoteRoomSince(c RoomChange, channels []string, since uint64) []ReadRevision {
	return s.noteRoom(c, channels, since)
}

func (s *Store) noteRoom(c RoomChange, channels []string, since uint64) []ReadRevision {
	if c.ID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.rooms[c.ID]
	if rec != nil && len(rec.ops) > 0 && rec.ops[len(rec.ops)-1].seq > since {
		return nil
	}
	if rec != nil && rec.end != nil && !jsonTrue(c.Fields["has_ended"]) {
		return nil // over: a late join or leave doesn't start it again
	}
	if rec == nil {
		if s.rooms == nil {
			s.rooms = map[string]*roomRec{}
		}
		rec = &roomRec{}
		s.rooms[c.ID] = rec
		s.roomQ = append(s.roomQ, c.ID)
		for len(s.roomQ) > maxRooms {
			delete(s.rooms, s.roomQ[0])
			s.roomQ = s.roomQ[1:]
		}
	}
	s.liveSeq++
	rec.at = s.liveSeq
	if c.Fields["participants"] != nil && c.Fields["participant_history"] != nil {
		rec.ops = nil // the whole room: what came before it is in it
	} else if len(rec.ops) >= maxRoomOps {
		rec.ops = slices.Clone(rec.ops[1:])
	}
	// a list is as old as its request: a read begun after that is newer
	rec.ops = append(rec.ops, roomOp{seq: min(s.liveSeq, since), c: c})
	if jsonTrue(c.Fields["has_ended"]) {
		rec.end = c.Fields
	}

	var out []ReadRevision
	for _, ch := range channels {
		for _, ts := range s.roomMessagesLocked(ch, c.ID) {
			if r, ok := s.live[ch+"/"+ts]; ok && r.seq > since {
				continue // the socket's copy is newer than the list
			}
			changed := false
			m, ok := s.mutateLocked(ch, ts, func(x *slack.Message) {
				if room := c.apply(x.Room); !jsonSame(room, x.Room) {
					x.Room, changed = room, true
				}
			})
			if ok && changed {
				// the room alone is noted (rec), not the message: a read out
				// now takes the change (replayRoomLocked) and keeps the rest
				// of its answer, which may be newer than this copy
				out = append(out, ReadRevision{Channel: ch, Msg: m})
			}
		}
	}
	return out
}

// roomMessagesLocked are the ts of ch's messages whose room is id.
func (s *Store) roomMessagesLocked(ch, id string) []string {
	var out []string
	see := func(m *slack.Message) {
		if len(m.Room) > 2 && !slices.Contains(out, m.TS) && RoomID(m.Room) == id {
			out = append(out, m.TS)
		}
	}
	all := func(ms []slack.Message) {
		for i := range ms {
			see(&ms[i])
		}
	}
	if t := s.timelines[ch]; t != nil {
		all(t.Msgs)
		all(t.Ahead)
	}
	for _, w := range s.windows[ch] {
		all(w.Msgs)
	}
	for _, k := range s.threadKeysLocked(ch) {
		all(s.threads[k])
	}
	for _, m := range s.fetchedInLocked(ch) {
		see(m)
	}
	return out
}

// replayRoomLocked brings m, a copy of ch's as of LiveSeq since (or the
// socket's own, newer than that), up to its room's changes after it.
func (s *Store) replayRoomLocked(ch string, m *slack.Message, since uint64) {
	if len(s.rooms) == 0 || len(m.Room) <= 2 {
		return
	}
	rec := s.rooms[RoomID(m.Room)]
	if rec == nil {
		return
	}
	if r, ok := s.live[ch+"/"+m.TS]; ok && !r.gone {
		since = max(since, r.seq)
	}
	for _, op := range rec.ops {
		if op.seq > since {
			m.Room = op.c.apply(m.Room)
		}
	}
	if rec.end != nil && !roomEnded(m.Room) {
		m.Room = RoomChange{Fields: rec.end}.apply(m.Room)
	}
}

// apply is room with c merged in, in bytes of its own (copies handed out
// share the old ones).
func (c RoomChange) apply(room json.RawMessage) json.RawMessage {
	var r map[string]json.RawMessage
	if json.Unmarshal(room, &r) != nil || r == nil {
		return room
	}
	if jsonTrue(r["has_ended"]) && !jsonTrue(c.Fields["has_ended"]) {
		return room
	}
	people, history := idList(r["participants"]), idList(r["participant_history"])
	for k, v := range c.Fields {
		r[k] = v
	}
	if c.Fields["participants"] != nil {
		people = idList(r["participants"])
	} else if c.User != "" && c.Join && !slices.Contains(people, c.User) {
		people = append(people, c.User)
	} else if c.Leave {
		people = slices.DeleteFunc(people, func(u string) bool { return u == c.User })
	}
	if c.Fields["participant_history"] != nil {
		history = idList(r["participant_history"])
	}
	for _, u := range people { // whoever is in it has been in it
		if !slices.Contains(history, u) {
			history = append(history, u)
		}
	}
	r["participants"], _ = json.Marshal(append([]string{}, people...))
	r["participant_history"], _ = json.Marshal(append([]string{}, history...))
	out, err := json.Marshal(r)
	if err != nil {
		return room
	}
	return out
}

func idList(raw json.RawMessage) []string {
	var l []string
	_ = json.Unmarshal(raw, &l)
	return l
}

func jsonTrue(raw json.RawMessage) bool { return string(raw) == "true" }

func roomEnded(room json.RawMessage) bool {
	var r struct {
		HasEnded bool `json:"has_ended"`
	}
	return json.Unmarshal(room, &r) == nil && r.HasEnded
}
