package slack

import (
	"context"
	"errors"
	"net/url"
	"strconv"
)

// ClientChannels is a client.channels answer: the one call Slack's client
// makes for the sidebar at boot and after a slow reconnect (client-boot
// vw1H fetchClientChannelsData, 3l54 dispatchChannelsDataInner). It names
// every conversation the viewer is in, which DMs are open, the sections,
// and the starred conversations (the stars section's channel_ids).
type ClientChannels struct {
	// Convs are the conversations sent whole: all of them, or with
	// minUpdated the ones changed since.
	Convs []Conversation
	// Unchanged are the viewer's other conversations, by id.
	Unchanged []string
	// Open are the open DMs and group DMs.
	Open map[string]bool
	// MoreMPDMs: group DMs were left out (has_more_mpdms).
	MoreMPDMs bool
	// Sections is the sidebar's section list, nil when the answer has
	// none; Starred is the stars section's content, which Sections leaves
	// out as users.channelSections.list does.
	Sections []Section
	Starred  []string
	HasStars bool // the answer has a stars section, so Starred is all of them
	// Updated is the newest updated among Convs (ms; 0: none).
	Updated int64
}

// errPartialChannels: the answer lacks a list that says what the viewer
// is in, so nothing can be told from a conversation missing in it.
var errPartialChannels = errors.New("slack client.channels: partial answer")

// ClientChannels asks for the viewer's conversations. minUpdated > 0 asks
// for whole objects of only those changed since (min_channel_updated), the
// rest by id.
func (c *Client) ClientChannels(ctx context.Context, minUpdated int64, reason string) (*ClientChannels, error) {
	p := url.Values{"version_all_channels": {"true"}, "return_all_relevant_mpdms": {"true"}, "_x_reason": {reason}}
	if minUpdated > 0 {
		p.Set("min_channel_updated", strconv.FormatInt(minUpdated, 10))
	}
	type conv struct {
		Conversation
		Updated float64 `json:"updated"`
	}
	var r struct {
		Channels *struct {
			Channels  *[]conv   `json:"channels"`
			IMs       *[]conv   `json:"ims"`
			MPIMs     *[]conv   `json:"mpims"`
			IsOpen    *[]string `json:"is_open"`
			Unchanged []string  `json:"unchanged_channel_ids"`
			MoreMPDMs bool      `json:"has_more_mpdms"`
		} `json:"channels"`
		Sections struct {
			List *[]struct {
				ID         string   `json:"channel_section_id"`
				Name       string   `json:"name"`
				Type       string   `json:"type"`
				Emoji      string   `json:"emoji"`
				IsRedacted bool     `json:"is_redacted"`
				ChannelIDs []string `json:"channel_ids"`
			} `json:"channel_sections"`
		} `json:"sections"`
	}
	if err := c.Call(ctx, "client.channels", p, &r); err != nil {
		return nil, err
	}
	l := r.Channels
	if l == nil || l.Channels == nil || l.IMs == nil || l.MPIMs == nil || l.IsOpen == nil {
		return nil, errPartialChannels
	}
	out := &ClientChannels{Unchanged: l.Unchanged, MoreMPDMs: l.MoreMPDMs, Open: make(map[string]bool, len(*l.IsOpen))}
	for _, id := range *l.IsOpen {
		out.Open[id] = true
	}
	for i, list := range [][]conv{*l.Channels, *l.IMs, *l.MPIMs} {
		for _, v := range list {
			if v.ID == "" {
				continue
			}
			out.Updated = max(out.Updated, int64(v.Updated))
			ch := v.Conversation
			ch.LastRead, ch.Latest = "", nil // client.counts' (hydrateChannelData drops them)
			switch i {                       // hydrateChannelData: every one is the viewer's
			case 0:
				ch.IsMember = true
			case 1:
				ch.IsIM = true
			case 2:
				ch.IsMPIM = true
			}
			if i > 0 {
				ch.IsOpen = out.Open[ch.ID]
			}
			out.Convs = append(out.Convs, ch)
		}
	}
	if r.Sections.List != nil {
		list := *r.Sections.List
		out.Sections = make([]Section, 0, len(list))
		for i, v := range list { // buildChannelSectionsListResponse: each links to the one after it
			s := Section{ID: v.ID, Name: v.Name, Type: v.Type, Emoji: v.Emoji, IsRedacted: v.IsRedacted}
			if i+1 < len(list) {
				s.Next = list[i+1].ID
			}
			switch v.Type {
			case "stars":
				out.HasStars = true
				out.Starred = append(out.Starred, v.ChannelIDs...)
			case "temporary_channels": // membership is the temporary channel store's
			default:
				s.ChannelIDsPage.ChannelIDs, s.ChannelIDsPage.Count = v.ChannelIDs, len(v.ChannelIDs)
			}
			out.Sections = append(out.Sections, s)
		}
	}
	return out, nil
}
