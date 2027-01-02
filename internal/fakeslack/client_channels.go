package fakeslack

import (
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/some-du6e/clack/internal/slack"
)

// client.channels {min_channel_updated}, the sidebar's lists in one answer
// (Slack's boot and slow reconnect): the viewer's conversations, whole when
// changed since min_channel_updated and by id otherwise, the open DMs, and
// the sections with the starred conversations in the stars section.
//
// The Quietly methods change the account as another device does while this
// client's socket is down: nothing is pushed.

// convUpdates is each server's conversations changed Quietly: id -> updated
// (ms), under convMu.
var convUpdates = newPerServer() // *Server -> map[string]int64

// baseUpdated is the updated of a conversation no test changed (ms).
const baseUpdated = FakeUpdated * 1000

func (s *Server) convUpdatesLocked() map[string]int64 {
	v, _ := convUpdates.LoadOrStore(s, map[string]int64{})
	return v.(map[string]int64)
}

// updatedConv is a conversation with its updated (ms), as the lists send it.
type updatedConv struct {
	slack.Conversation
	Updated int64 `json:"updated"`
}

func (s *Server) updatedLocked(id string) int64 {
	if up, ok := s.convUpdatesLocked()[id]; ok {
		return up
	}
	return baseUpdated
}

func (s *Server) withUpdated(cs []slack.Conversation) []updatedConv {
	s.convMu.Lock()
	defer s.convMu.Unlock()
	out := make([]updatedConv, len(cs))
	for i, c := range cs {
		out[i] = updatedConv{c, s.updatedLocked(c.ID)}
	}
	return out
}

func (s *Server) clientChannels(f url.Values) any {
	since, _ := strconv.ParseInt(f.Get("min_channel_updated"), 10, 64)
	lists := [3][]updatedConv{{}, {}, {}}
	open, unchanged := []string{}, []string{}
	created := s.Created()
	s.convMu.Lock()
	for _, c := range append(slices.Clone(s.convs), created...) {
		i := 0
		switch {
		case c.IsIM:
			i = 1
		case c.IsMPIM:
			i = 2
		}
		if i > 0 && !closedDM(c) {
			open = append(open, c.ID)
		}
		up := s.updatedLocked(c.ID)
		if up < since {
			unchanged = append(unchanged, c.ID)
			continue
		}
		c.IsMember = false // not in the real answer either
		lists[i] = append(lists[i], updatedConv{c, up})
	}
	s.convMu.Unlock()
	chans := map[string]any{"channels": lists[0], "ims": lists[1], "mpims": lists[2], "is_open": open, "has_more_mpdms": false}
	if since > 0 {
		chans["unchanged_channel_ids"] = unchanged
	}
	secs := []map[string]any{}
	for _, x := range s.Sections() {
		ids := []string{}
		switch x.Type {
		case "stars":
			ids = append(ids, x.Channels...)
			s.chans.mu.Lock()
			for id := range s.chans.starred {
				if !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
			}
			s.chans.mu.Unlock()
			slices.Sort(ids)
		case "standard":
			ids = append(ids, x.Channels...)
		}
		secs = append(secs, map[string]any{"channel_section_id": x.ID, "name": x.Name, "type": x.Type, "emoji": x.Emoji, "channel_ids": ids})
	}
	return ok("channels", chans, "sections", map[string]any{"channel_sections": secs})
}

// memberOf is channels/info's member_channels (check_membership): which of
// ids the viewer is in.
func (s *Server) memberOf(ids map[string]int) []string {
	out := []string{}
	for _, c := range s.Created() {
		if _, ok := ids[c.ID]; ok {
			out = append(out, c.ID)
		}
	}
	s.convMu.Lock()
	defer s.convMu.Unlock()
	for _, c := range s.convs {
		if _, ok := ids[c.ID]; ok && !c.IsArchived {
			out = append(out, c.ID)
		}
	}
	return out
}

func (s *Server) touchConvLocked(id string) { s.convUpdatesLocked()[id] = time.Now().UnixMilli() }

// EditQuietly changes conversation id (a rename, an archive, a DM's
// is_open); false when unknown.
func (s *Server) EditQuietly(id string, f func(*slack.Conversation)) bool {
	if !s.editConv(id, f) {
		return false
	}
	s.convMu.Lock()
	s.touchConvLocked(id)
	s.convMu.Unlock()
	return true
}

// JoinQuietly adds the viewer to c: a channel joined or created, a DM
// started. fresh false leaves its updated alone, as Slack does for a join:
// the answer only names it.
func (s *Server) JoinQuietly(c slack.Conversation, fresh bool) {
	s.convMu.Lock()
	defer s.convMu.Unlock()
	s.others = slices.DeleteFunc(s.others, func(o slack.Conversation) bool { return o.ID == c.ID })
	c.IsMember = !c.IsIM && !c.IsMPIM
	s.convs = append(s.convs, c)
	if fresh {
		s.touchConvLocked(c.ID)
	} else {
		s.convUpdatesLocked()[c.ID] = 1
	}
}

// LeaveQuietly takes the viewer out of channel id.
func (s *Server) LeaveQuietly(id string) {
	s.convMu.Lock()
	defer s.convMu.Unlock()
	if i := slices.IndexFunc(s.convs, func(c slack.Conversation) bool { return c.ID == id }); i >= 0 {
		c := s.convs[i]
		c.IsMember = false
		s.convs = slices.Delete(slices.Clone(s.convs), i, i+1)
		s.others = append(s.others, c)
	}
}

// StarQuietly stars or unstars conversation id.
func (s *Server) StarQuietly(id string, on bool) {
	m := "stars.remove"
	if on {
		m = "stars.add"
	}
	s.handleChannels(m, url.Values{"channel": {id}})
}

// MuteQuietly mutes or unmutes channel id.
func (s *Server) MuteQuietly(id string, on bool) {
	s.setChannelNotify(id, "muted", strconv.FormatBool(on))
}
