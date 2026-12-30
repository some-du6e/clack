// Package core is yoloslack's in-process service API for the native UI:
// boot, reads, writes and typed realtime events, on top of internal/slack
// (network) and internal/store (memory). It has no HTTP surface.
//
// Scraping policy: message contents only ever live in memory. Nothing in
// this package writes message text, files or rendered documents to disk or
// logs; logs carry method names, ids, counts and timings only.
package core

import (
	"encoding/json"
	"time"

	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// Message is a UI-ready message: metadata plus a structured document.
type Message struct {
	TS, Channel, User, BotID string
	// XFiles are the files uploaded with the message (x_files: the ones
	// its sender may remove from it)
	XFiles                []string
	Name                  string       // the sender's name when it isn't a member's (user-less bots: username or the bot's name); sender.go
	Avatar                string       // the avatar of a user-less sender (icon_emoji, icons, the bot's, Slack's default); sender.go
	Username              string       // msg.username as sent (chat.postMessage username)
	Icons                 *SenderIcons // msg.icons as sent (icon_emoji / icon_url)
	Subtype, Text         string       // Text: raw mrkdwn (editing, copy, search)
	ThreadTS, LatestReply string
	EditedTS              string
	EditedBy              string // edited.user: who made the last edit (EditedLabel names them on a workflow message)
	Permalink             string // set on search results
	// Search results only (search.go): requestor_replied (the viewer
	// replied in the thread) and the index of the first block that held a
	// highlight marker (0 when none), compactCardBlocks' start
	// (exp_wave7.go).
	RequestorReplied bool
	SearchHitBlock   int
	// SearchMatches: which attachments and files held a match (search
	// results only, nil elsewhere; search_matches.go).
	SearchMatches         *SearchMatches
	ClientMsgID           string
	PinnedBy              string // who pinned it (when Pinned)
	IsBot, Edited, Pinned bool
	Broadcast, System     bool // System: join/leave/topic… drawn compactly
	// NewerReplies: a thread broadcast whose thread has a reply newer than
	// it, so Slack's ThreadBroadcastFooter draws "View newer replies"
	// under it (broadcast_footer.go).
	NewerReplies bool
	// A system message's own fields: who added the joiner (inviter), the
	// topic or purpose it set, a rename's old and new names.
	Inviter, Topic, Purpose, OldName, NewName string
	// Tombstone: a deleted message kept for its replies (Slack's subtype
	// "tombstone", user USLACKBOT, hidden): drawn as Slack's
	// MessageTombstone, never as a Slackbot message.
	Tombstone       bool
	Pending         bool // optimistic local send not yet confirmed (TS is local)
	Failed          bool // optimistic send failed: offer Resend / DiscardPending
	Saved           bool // in the viewer's Saved / To-dos
	FollowingThread bool // the viewer follows this thread (root messages)
	ReplyCount      int
	ReplyUsers      []string
	ReplyUserIcons  []slack.ReplyUserIcon // reply_user_icons (bot repliers' pictures)
	Reactions       []Reaction
	Huddle          json.RawMessage
	Doc             richtext.Doc
	// Refs are the members and conversations Doc was built from (msg_refs.go)
	Refs MsgRefs
	// Raw Slack data for plugins (Taut): memory only, never written to disk.
	Blocks      json.RawMessage // Block Kit blocks as sent
	Attachments json.RawMessage // legacy attachments / unfurls as sent
	Metadata    json.RawMessage // app metadata {event_type, event_payload}
	BotProfile  *BotProfile     // bot_profile of bot messages
	// NoteFiles is what a notification's text reads of the files
	// (richtext.NoteFilesOf: the first one's title, kind and uploader,
	// the sender it's compared with, the clips; note_files.go), nil with
	// none; a toast reads them again from the store (NoteFilesNow).
	// Upload is msg.upload (the sender uploaded the files with it), which
	// picks the file meta line's "uploaded" over "shared".
	NoteFiles *richtext.NoteFiles
	Upload    bool
	// StreamingState is an app's chat stream (chat.startStream /
	// appendStream / stopStream): "in_progress" while open, then
	// "completed" or "errored" (agent.go).
	StreamingState string
	// WorkflowID and TriggerID are a workflow message's workflow_id and
	// trigger_id (the message menu's workflow rows, message_menu.go).
	WorkflowID, TriggerID string
	// AgentSession is the message's agent_session: a thread session's
	// state on its root message (nil for other messages).
	AgentSession *slack.MessageAgentSession
	// AssistantThread is an assistant thread root's assistant_app_thread
	// (nil for other messages).
	AssistantThread *slack.MessageAssistantThread
	// Stopped is an agent reply whose stream the person stopped
	// (ai_context.result_status "stopped_by_user": Slack's StoppedLabel);
	// StoppedBy is ai_context.stopped_by_user_id.
	Stopped   bool
	StoppedBy string
	// ThreadLastRead is a followed thread's last read reply (root
	// messages; the subscription's last_read from conversations.replies,
	// thread_marked and subscriptions.thread.mark): Slack's
	// use_thread_subscription lastRead.
	ThreadLastRead string
	// ReplyUsersN is reply_users_count: how many people replied (the
	// reply bar's "+N" when ReplyUsers holds more than five).
	ReplyUsersN int
	// FunctionExecutionID is a workflow step message's
	// function_execution_id: its block actions send it (workflows.go).
	FunctionExecutionID string
	// Locked is a thread root's is_locked: an admin turned its replies
	// off (Slack's p6HR isLocked), so the thread pane shows
	// MessageInputLockedThreadRoadblock instead of the reply box
	// (ThreadLocked, thread_lock.go). LockedByTeam is locked_by_team_id.
	Locked       bool
	LockedByTeam string
	// DocumentComment is a canvas comment root's document_comment (nil
	// for other messages; canvas_comments.go).
	DocumentComment *slack.MessageDocumentComment
	// DocumentMention is a canvas mention's document_mention (nil for
	// other messages): the canvas and section a jump to it opens.
	DocumentMention *slack.MessageDocumentMention
	// Ephemeral is is_ephemeral: an "Only visible to you" message (an
	// app's chat.postEphemeral, Slackbot's local ones), never in history
	// and never a thread's read point (Slack's isRealMsg, 8GqV).
	Ephemeral bool
	// NoDisplay and NoNotifications are the server's no_display and
	// no_notifications: no desktop notification for the message
	// (client-boot Fpyc's reasons 4 and 5; ui/notify_dm.go).
	// DNDSuppressed is dnd_suppressed: a mention held for Do Not Disturb
	// (canCountAsUnreadForCurrentUser; core NotifyMention's callers).
	NoDisplay, NoNotifications, DNDSuppressed bool
}

// SubtypeSlackbotResponse is the subtype of Slackbot's answers to the
// workspace's custom responses (Customize Slack > Slackbot, the
// slackbot.responses API): user USLACKBOT, subtype "slackbot_response".
const SubtypeSlackbotResponse = "slackbot_response"

// SlackbotCustomResponse reports whether m is Slackbot answering with one
// of the workspace's custom responses.
func (m *Message) SlackbotCustomResponse() bool { return m.Subtype == SubtypeSlackbotResponse }

// CustomResponse is Slack's isCustomResponse (ZO): a custom response
// posted by Slackbot itself, which Slack shows as the team
// (App.CustomResponseTeam) with an info badge; build 4d0c78085232 no
// longer reads reskin_custom_responses for it.
// SlackbotCustomResponse, the subtype alone, is what MessageLabels and the
// row's custom_response class check.
func (m *Message) CustomResponse() bool {
	return m.Subtype == SubtypeSlackbotResponse && m.User == "USLACKBOT"
}

// BotProfile is the bot_profile Slack attaches to app messages.
type BotProfile struct {
	ID, Name, AppID, UserID, TeamID string
	Icon                            string      // best icon URL
	Icons                           SenderIcons // bot_profile.icons as sent
	Deleted                         bool
	Workflow                        bool // is_workflow_bot: a Workflow Builder bot (badged WORKFLOW), whose keywords count (shouldIgnoreHighlightWords)
}

type Reaction struct {
	Name  string
	Count int
	Users []string
	URL   string // emoji image
	Self  bool   // the viewer reacted
}

// User is a person or bot as the UI shows it.
type User struct {
	ID, Name, RealName, Handle string // Name: display name as Slack shows it
	// DisplaySet: profile.display_name is set, so Name is it and Slack's
	// member rows (MediumMemberEntity) show RealName after it as the
	// secondary name; otherwise Name is the real name and there is none.
	DisplaySet                   bool
	Avatar, Avatar192, Avatar512 string
	Title, Pronouns              string
	Email                        string // only when Slack shows it (Hack Club: the viewer's own)
	StatusText, StatusEmoji      string
	StatusEmojiURL               string
	// StatusEmojiInfo is profile.status_emoji_display_info by emoji_name
	// (Slack's statusEmojiDisplayInfo): the pictures for the status emoji
	// and the :codes: in StatusText (StatusTextParts).
	StatusEmojiInfo map[string]StatusEmojiDisplay
	// DND: the member's notifications are paused (BasePresence's isDnd,
	// MemberInDND when the User was read).
	DND                              bool
	StatusCanonical                  string // profile.status_text_canonical (a preset's key)
	StatusExp                        int64
	TZ, TZLabel                      string
	TZOffset                         int
	IsBot, Deleted, IsAdmin, IsOwner bool
	Guest                            bool
	// Frontline: restricted_user_type "frontline_worker" (Slack's eX W
	// isFrontlineUser; the Members tab's Frontline filter).
	Frontline       bool
	Color, Presence string // Presence: active | away | ""
	Huddle          bool
	// HuddleChannel and HuddleExpires are profile.huddle_state_channel_id
	// and huddle_state_expiration_ts: the huddle's channel and when the
	// state lapses (Slack shows the sender's headphones only while both
	// are set and the time is in the future).
	HuddleChannel                 string
	HuddleExpires                 int64
	Agent                         bool // agent_status consistently_an_agent (read for the badge only under support_lots_of_agents; sender.go)
	Workflow, Agentforce, AppUser bool // is_workflow_bot, is_agentforce_bot, is_app_user (the sender badge; sender.go)
	// ProfileOnly is is_profile_only_user, NoInteract interact false (an
	// information barrier): the member searches leave both out.
	ProfileOnly, NoInteract bool

	// TeamID is the member's team as Slack's computeLocality reads it
	// (the org on Enterprise Grid for org members, else team_id).
	// External: a Slack Connect member (neither on the viewer's team nor
	// in its org); Stranger: users.info is_stranger.
	TeamID   string
	External bool
	Stranger bool
	// The autocomplete's matcher and model read these (internal/acrank):
	// profile display_name as set (Name falls back to the real name),
	// first_name and last_name, and the Grid enterprise and workspaces
	// (enterprise_user).
	DisplayName, FirstName, LastName string
	EnterpriseID                     string
	Teams                            []string
	// EnterpriseAdmin is enterprise_user.is_admin (Xfgd FQ
	// isCurrentUserEnterpriseAdmin, for the viewer).
	EnterpriseAdmin bool
	// BotID and AppID are a bot user's profile.bot_id and api_app_id
	// (Slack opens AppHoverCard for them instead of the member card).
	BotID, AppID string
}

// Conv is a sidebar conversation.
type Conv struct {
	ID, Name   string
	Kind       string // channel | private | im | mpim
	User       string // IM partner
	Members    []string
	Topic      string
	TopicDoc   []richtext.Block
	Purpose    string
	PurposeDoc []richtext.Block
	NumMembers int
	IsArchived bool
	IsGeneral  bool
	IsShared   bool
	Created    int64
	Creator    string
	Priority   float64
	Muted      bool
	Starred    bool
	// Preview: a channel the viewer isn't in (Slack's isPreview), shown
	// with JoinChannelPane instead of the composer (preview.go).
	Preview bool
	// Member: the viewer is in it (Slack's isMember, JUrK bl: is_member,
	// or in the viewer's conversations; DMs and group DMs always).
	Member bool
	// ConnectedTeams are the other organizations in a Slack Connect
	// channel (connectedTeamIds: connected_team_ids without the viewer's
	// top-level team, each once), in the API's order.
	ConnectedTeams []string
	// TempUntil: a temporary membership's expiration_ts ("Join…"), 0 when
	// the membership is permanent.
	TempUntil int64
	// Code is set for a code channel (codechannel.go); CodeStatus is its
	// effective agent status (active | processing | suspended | closed |
	// stale) and AgentName its agent's name ("Agent" when unknown).
	Code       *CodeChannel
	CodeStatus string
	AgentName  string
	// File is set for a canvas's or list's hidden conversation (a file
	// channel, sidebar_docs.go): FileID is its file. Doc is how the sidebar
	// row draws it ("canvas" | "list", "" for a private channel row), and a
	// document row's name draws NameSpans (its :emoji: as images).
	File      bool
	FileID    string
	Doc       string
	NameSpans []richtext.Span
	// NoDMsBadge and NoDMsCount (IMs): the DM badges leave the IM out of
	// the DMs tab's highlights (rHEx dmsBadgeCount: Slackbot's, the Slack
	// system user's, a bot's, USEARCH's, the security bot's) or out of its
	// unread conversations (6Z4k Sm: a bot member's). rail.go
	// dmBadgeSkips, over the member the store holds (members.go
	// readBadgePeople asks for a missing one). BotDM is DUy0 G isBotDm
	// alone (Slackbot's, the Slack system user's, a bot's IM), which the
	// classic app badge leaves out (ZVw+ getTotalUnreadHighlights).
	NoDMsBadge, NoDMsCount, BotDM bool
}

// ConvRef describes a conversation that may not be in the sidebar
// (search, activity and saved results).
type ConvRef struct {
	ID, Name, Kind, User string
}

// Section is a sidebar section in display order.
type Section struct {
	ID, Name string
	Type     string // stars | channels | direct_messages | standard | recent_apps | apps | …
	Emoji    string // Slack emoji name ("" when the section has none)
	EmojiURL string // its image (custom or standard), "" when unknown
	Channels []string
	// CollapsedChannels is what the section shows while collapsed: Slack
	// keeps its unread rows there, muted ones included (same order).
	CollapsedChannels []string
	// Collapsed is the user's saved collapsed state (channel_sections pref "c").
	Collapsed bool
	// All is every conversation the section holds before its filter
	// (lJBI channelsAssociatedOrdered), sorted like Channels: "Mark all as
	// read" and "Mute all conversations" act on it.
	All []string
	// Rows the filter hides, by reason (lJBI readHiddenChannelsOrdered,
	// mutedHiddenChannelsOrdered, dormantHiddenChannelsOrdered,
	// unreadWithNoMentionsHiddenChannelsOrdered): the heading's right-click
	// menu lists them.
	HiddenRead, HiddenMuted, HiddenDormant, HiddenUnread []string
	// Filter and Sort are the section's effective "sidebar" and "sort"
	// values (all | active | hid | mentions | today | d7 | d30; default |
	// recent | priority).
	Filter, Sort string
	// StarredBanner (Starred only) is showEmptyStarredSectionBanner (m1KW
	// l, sidebar_rules.go starredBanner): the open section shows "Drag and
	// drop important stuff here" while it has no rows, and its heading may
	// carry the "New" badge (starred_section_new_badge).
	StarredBanner bool
}

// Count is a conversation's unread state. DMs count every unread message
// as a mention, like Slack's badge.
type Count struct {
	LastRead, Latest string
	Unread           bool
	Mentions         int
	Muted            bool
}

// ThreadsState is the unread state of the Threads view.
type ThreadsState struct {
	Unread   bool
	Mentions int
}

type Team struct {
	ID, Name, Icon, Domain string
}

// Prefs are the user preferences that change rendering.
type Prefs = store.Prefs

// Snapshot is everything the sidebar needs, at one instant.
type Snapshot struct {
	Self         User
	Team         Team
	Convs        []Conv // sorted by name
	Sections     []Section
	Counts       map[string]Count
	Threads      ThreadsState
	Users        map[string]User // users the sidebar shows (IM partners, self)
	Connected    bool
	Prefs        Prefs
	EmojiCount   int
	EnterpriseID string
	Rail         RailState // the left rail from Navigation prefs and experiments (rail.go)
	// Seq orders snapshots by when their build started (1, 2, …): one
	// started later holds at least what an earlier one does, so a UI that
	// applies them from several goroutines skips one older than what it
	// shows. 0 for a snapshot core didn't build.
	Seq uint64
	// FilterNames is what the sidebar text filter matches (sidebar_filter.go).
	FilterNames FilterNames
}

// Page is a window of a conversation's history.
type Page struct {
	Messages []Message // ascending
	HasMore  bool      // older messages exist
	LastRead string
	Conv     *Conv
	// Epoch is the window's (store.Timeline.Epoch): a newest page that
	// didn't meet the window started a new one, which a list takes whole
	Epoch uint64
}

// Event is a realtime change. Type is one of: message, update, delete,
// typing, marked, presence, user, conv, conv_removed, counts, connection,
// emoji_changed, sidebar_changed, prefs, huddle, resync, poll (realtime
// is off or down: refetch what is open), realtime (live updates turned
// on/off, in Connected), activity_badges (the Activity badge counts
// moved: ActivityBadgeCount), history_caught_up (Channel's window, whose
// end went stale at a slow connect, was read forward: its lists load it
// again, reached_end.go), plus raw
// passthroughs (thread_marked, update_thread_state, dnd_updated,
// dnd_updated_user, pref_change, badge_counts_updated) in Raw.
type Event struct {
	Type     string
	Channel  string
	TS       string
	ThreadTS string
	UserID   string
	Name     string // typing: display name
	Msg      *Message
	User     *User
	Conv     *Conv
	Count    *Count // message, marked: the conversation's new unread state
	// BadgesGen (marked, thread_read): ActivityBadgesGen when the read
	// came, for the Activity view's decrement (DecActivityBadges)
	BadgesGen uint64
	Reply     bool   // message: a thread reply
	Mention   bool   // message: mentions the viewer
	ConvKind  string // message: kind of the conversation
	// Ahead (message, update): a top-level message past the end of a
	// window whose end went stale at a slow connect (store
	// UpsertHeard): the channel's lists don't draw it until the window is
	// read forward to it ("history_caught_up"), since after the window it
	// left out what the socket missed (reached_end.go)
	Ahead bool
	// StreamDone marks the update (message_changed) that ends an app's chat
	// stream: the stored copy was streaming_state in_progress and this one
	// isn't. It carries UserID, User, Reply, Mention and ConvKind like a
	// message event (Slack's messageChanged shows the deferred
	// notification then, under defer_notification_3p_streaming).
	StreamDone bool
	// Seq (update, delete, gone) is the change's place in the change
	// table: the n-th message change core made (msg_changes.go,
	// MessageChangeSeq, MsgChange.Seq, an item's MsgSeq), consecutive over
	// those three event types and 0 on every other event. It is not every
	// event's emit order: plugin-render-3's counter of all events is
	// Event.EmitSeq, and the two never stand in for each other.
	Seq uint64
	// Removes (update) is a message_changed that Slack's messageChanged
	// answers with "Remove activity item" (P0K2): the new copy is a
	// tombstone, moderated or thread_hidden, or the edit took the viewer's
	// mention out (checkForMentionInMessage of previous_message and not
	// of the new copy)
	Removes   bool
	Connected bool // connection: socket up; realtime: live updates on
	// Fast (connection, up): the connect reused a reconnect_url, Slack's
	// FAST_RECONNECTING (lastConnectWasFast); a slow one missed the gap
	Fast bool
	// Seen (user): when a view last read the member before this change
	// (store.MemberAccessed); zero: none did, or the store didn't hold them
	Seen time.Time
	// SameNames (user, conv, conv_removed, tabs): the change left alone
	// what message Docs read of the member or conversation (its names
	// and picture; a channel's name, kind, membership and tabs): a
	// status, a huddle, a topic, a bookmark (msg_refs.go)
	SameNames bool
	// NamePrefs (prefs): how messages name people changed
	// (display_real_names, hidden_users)
	NamePrefs bool
	// DocPrefs (prefs): a pref every message's Doc reads changed (the
	// highlight words, emoji_mode)
	DocPrefs bool
	Presence string // presence: active | away
	Users    []string
	Prefs    *Prefs
	// sent: the confirmed message replaces the local pending row whose TS
	// is ReplacesTS. message/sent/update/delete of own sends carry ClientMsgID.
	ReplacesTS  string
	ClientMsgID string
	ID          string        // draft id (draft), activity key (activity)
	Draft       *Draft        // draft: create | update | send
	Saved       *SavedItem    // saved: add | update | delete
	Activity    *ActivityItem // activity: updated item (hydrated when possible)
	Raw         json.RawMessage
	// EmitSeq is the event's place in the order core emitted its events (1
	// on), the same for every subscriber, which each gets them in this
	// order: a view that applied the event can tell when another
	// subscriber (taut's mirror) has handled it too (App.EmitSeq). 0: a
	// resync for a subscriber that fell behind, or an event core never
	// emitted. It numbers every event; it is not a message change counter
	// (activity-live-msg's per-message change sequence is another number,
	// and must keep another name: fed to the mirror's wait, a change
	// counter far below this one turns the wait off).
	EmitSeq uint64
}

// SendOpts are the options for Send.
type SendOpts struct {
	Channel, Text, ThreadTS string
	Broadcast               bool
	Blocks                  json.RawMessage
	// Attachments go out as chat.postMessage attachments (prepareAndSendMessage's
	// channelSectionBlocks: [{blocks: [channel_section]}]).
	Attachments json.RawMessage
	// BlocksOnly posts Blocks alone (slack.PostOpts.BlocksOnly); Text is
	// then the optimistic local copy's only.
	BlocksOnly bool
	// ClientMsgID is the message's client_msg_id, as sendMessage's
	// caller may pass one (`client_msg_id || uuid()`); "" makes one. The
	// composer passes its own so its message list can find the message
	// it jumps to (messages.ChannelView.JumpToOwnSend).
	ClientMsgID string
	// AgentMessageSourceType goes out as agent_message_source_type (a
	// shared prompt sent to its agent).
	AgentMessageSourceType string
}

// UploadOpts share one or more files (held in memory, never spooled to disk).
type UploadOpts struct {
	Channel, ThreadTS, Comment string
	Broadcast                  bool             // a thread reply also sent to the channel
	Blocks                     json.RawMessage  // the message's rich_text blocks (Comment is then unused)
	Attachments                json.RawMessage  // draft GIF attachments (files.share)
	Files                      []UploadFile     // uploaded now
	Prepared                   []PreparedUpload // uploaded earlier with PrepareUpload
	// Pending are attached files whose eager upload may still run: the
	// share waits for them (the placeholder draws them meanwhile).
	Pending  []*PendingFile
	Progress func(sent, total int64)
}

// PreparedUpload is a file uploaded with PrepareUpload but not yet shared.
type PreparedUpload struct {
	ID, Name, Title string
	Size            int64
	// File is files.info's object once Slack processed the upload (nil
	// for files restored from a draft).
	File *slack.File
}

type UploadFile struct {
	Name, Title string
	Data        []byte
	// SnippetType is a snippet's type (the snippet dialog's Type: "auto",
	// "text" or a SnippetFileTypes key), files.getUploadURL's
	// snippet_type; "" for an ordinary file.
	SnippetType string
	// AltText is an image's alt text (the Edit file dialog),
	// files.getUploadURL's alt_txt.
	AltText string
	// Type is the upload part's Content-Type: the Blob's type for a
	// snippet (uploadSnippet), the recorder's for a clip (audio/mp4), a
	// plugin File's own; else "" for slack.FileType(Name), the type
	// Chromium gives a File of that name. Slack files the upload by it.
	Type string
	// Subtype is the File's subtype ("slack_audio" for a voice clip,
	// internal/clip): UploadQueue sends it as files.getUploadURL's subtype
	// and in completeUpload's files entry. "" for an ordinary file.
	Subtype string
}

type UploadedFile struct {
	ID, Name, Title string
}

type SearchOpts struct {
	Query       string
	Page, Count int
	Sort        string // score (default) | timestamp | oldest
	Module      string // "messages" (default) | "dms"
	Context     string // search_context ("" = the module's results tab)
	ExactOnly   bool   // More > Exact matches only
	// ExcludeArchived is channel_type exclude_archived (More > Exclude
	// archived until Slack dropped it with search_explore_freshness_signals:
	// the 2026-11-21 drift)
	ExcludeArchived bool
	Session         SearchSession
	// InChannel is search in channel (⌘F): the query runs as
	// "in:<#InChannel> …" with count 10.
	InChannel      string
	RecentChannels []string // recent_channels
	ActiveCID      string   // request_context.active_cid: the open view
	// DisableSortOverride sends disable_sort_override: the viewer just
	// picked Most relevant (the sort select's disableSortOverride thunk;
	// rZ6M getSearchParams, O8Qt's search in channel), so the server
	// mustn't force the results newest first.
	DisableSortOverride bool
	// FetchSuggestions is fetchAll's fetchSuggestions: a new search (A+yj,
	// the search box or a filter) whose messages answer merges its
	// filter_suggestions into the window's (search_suggest.go).
	FetchSuggestions bool
}

type SearchResult struct {
	Messages             []Message
	Total, Page, Pages   int
	Convs                map[string]ConvRef
	FilterIn, FilterFrom []FilterSuggestion // filter_suggestions
	// Unfiltered is unfiltered_result_count: what the query finds without
	// its filters (unfiltered_result_filter names them), set when the
	// filtered search found less. The results page offers "Search without
	// filters" for it (RelaxationSuggestion).
	Unfiltered       int
	UnfilteredFilter map[string]json.RawMessage
	// SortForcedToRecent is the messages response's sort_forced_to_recent:
	// the server sorted newest first whatever the request asked, and the
	// sort select shows Newest (MessageEntity reads the module's
	// sortForcedToRecent).
	SortForcedToRecent bool
}

// ChannelHit is a channel search / browse result.
type ChannelHit struct {
	ID, Name, Kind string
	IsMember       bool
	IsArchived     bool
	NumMembers     int
	Purpose, Topic string
	Created        int64
}

type ChannelPage struct {
	Channels           []ChannelHit
	Total, Pages, Page int
}

type Usergroup struct {
	ID, Handle, Name, Description string
	UserCount                     int
	// TeamID is team_id: a workspace's T… id, or an E… enterprise id for
	// an org-level group (OrgLevel).
	TeamID string
	// AutoType is auto_type: "admin" or "owner" for the groups Slack
	// generates (AutoGenerated).
	AutoType string
	// IsSection is is_section (isSectionEnabled, client-boot jiA8 DF).
	IsSection bool
	// Updated is date_update.
	Updated int64
	// DateDelete is date_delete: a deactivated group's (isUserGroupActive,
	// 0dhJ V1, is false), which the directory draws dimmed as "{name}
	// (Deactivated)".
	DateDelete int64
}

// AutoGenerated is isAutoGeneratedUserGroup (client-boot jiA8 r2): a
// group Slack keeps for the workspace's admins or owners. Its name,
// handle and members can't be edited.
func (g Usergroup) AutoGenerated() bool { return g.AutoType != "" }

// OrgLevel is Slack's 9tRe d: the group's team_id looks like an
// enterprise id (looksLikeEnterpriseTeamId, client-boot ZSpp:
// /^E[A-Z0-9]{8,}$/). The User Group pane picks its members path by it.
func (g Usergroup) OrgLevel() bool {
	t := g.TeamID
	if len(t) < 9 || t[0] != 'E' {
		return false
	}
	for _, r := range t[1:] {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

type Pin struct {
	Type      string
	Created   int64
	CreatedBy string
	Msg       *Message
}

type Bookmark struct {
	ID, Title, Link, Emoji, EmojiURL, Icon, Type, EntityID, Rank, ParentID string
	Created                                                                int64
	ShortcutID                                                             string // a workflow bookmark's trigger (type shortcut)
	AppID                                                                  string // app_id: the app that owns it (the Channel Expert's folder)
}

// ChannelDetails is the channel-details view.
type ChannelDetails struct {
	Conv                     Conv
	Managers                 []string // channel managers ("Managed by")
	IsMember                 bool
	IsOrgShared, IsExtShared bool
	// Teams are the org workspaces with access (internal_team_ids, else
	// context_team_id), their names and icons loaded (App.Team).
	Teams        []string
	LastRead     string
	TopicSetBy   string
	TopicSetAt   int64
	PurposeSetBy string
	PurposeSetAt int64
	Props        ChannelProps // properties the Settings tab reads (chdetails.go)
	HostID       string       // conversation_host_id
	// OrgMandatory and OrgDefault are is_org_mandatory and is_org_default
	// (Settings' managing-this-channel rows; views/details_managing.go).
	OrgMandatory, OrgDefault bool
}

type ActivityOpts struct {
	View     string // all | mentions | threads | reactions | invites | apps
	Types    string // explicit activity.feed types (overrides View)
	Unread   bool
	Archived bool // cleared items instead of the inbox
	Cursor   string
	Limit    int

	// Priority is the VIP filter (filterVipSelected: priority_only).
	Priority bool
	// ChannelIDs and SectionIDs narrow the feed to conversations or
	// sidebar sections (a saved view's channel_ids / channel_section_ids).
	ChannelIDs, SectionIDs []string
	// Mode is activity.feed's mode; "" is chrono_v1 (TfjX w: VIP unreads
	// on top is priority_unreads_first_v1).
	Mode string
	// ExcludeAutomations and AutomationsOnly are the view's
	// filterExcludeAutomationsSelected / filterAutomationsOnlySelected
	// (eP2o fetchActivityFeed: exclude_automations, automations_only).
	ExcludeAutomations, AutomationsOnly bool
}

type ActivityItem struct {
	Key, Type, FeedTS string
	Unread            bool
	Channel, TS       string
	ThreadTS, Author  string
	Msg               *Message
	Root              *Message // thread parent, for thread items
	Reaction          *ActivityReaction
	Count             int // unread replies / bundled messages / posts
	// MsgSeq is the MessageChangeSeq the item was read at (before its feed
	// request, or its event's lookups): its entry and its copies of Msg
	// and Root are current as of then, so a later change core made to them
	// (MessageChange) is one they don't have (msg_changes.go).
	MsgSeq uint64
	// MsgGone: messages.list answered without the item's message, which
	// Slack stores as an isNonExistent stub (UFM) and draws no body for;
	// RootGone is the same of its thread root
	MsgGone, RootGone bool

	// Priority is the entry's priority (from a VIP; /29I isPriority:
	// !!priority) and Archived its is_archived (a cleared item).
	Priority, Archived bool
	// IsBot is the entry's is_bot: an automation's (an app's, a bot's or
	// an agent's), which the automations filters split on (sD/F).
	IsBot bool

	// Items that aren't (only) a message: the person behind it when that
	// isn't the message author (inviter, invitee, assigner), and the
	// payload's own text.
	Actor     string // user id
	ActorName string // when the payload names a user outside the workspace
	Title     string // invite channel name, calendar title, alert category
	Team      string // Slack Connect invite: the inviting organisation
	Text      string // alert text, invite message, reminder detail

	// list_* items: the list, the item and the column (list_*_payload
	// list_id, row_id, column_id).
	ListID, ListRecord, ListColumn string

	JoinerReminder bool   // team_joiner_invite_payload.is_reminder
	InviteStatus   string // Slack Connect invite: "revoked", "expired", ...
	ReminderItem   string // saved_reminder_payload.item_type: message, file, list_record, canvas_section, reminder
	// saved_reminder_payload item_id, item_id_2 and item_id_3: the saved
	// item Gjwd qy keys the reminder by (a message's channel and ts, a
	// file's or reminder's id, a canvas section's id).
	ReminderID, ReminderTS, ReminderDetail string
	// LatestTS is a bundle's latest message (thread_entry.latest_ts, a DM's
	// or channel's latest_message.ts): Slack's latestTs.
	LatestTS string
	// MinUnreadTS is a thread bundle's first unread reply
	// (thread_entry.min_unread_ts): Slack's minUnreadTs, where an unread
	// thread_v2 item opens its thread.
	MinUnreadTS string

	// Invite is a Slack Connect invitation's connect invite (nil for
	// anything else, or a feed entry without one).
	Invite *ActivityInvite
	// InviteID is the entry's item.invite for an external invite: the
	// connect invite's id (Slack's activityItem.invite), set with or
	// without the invite itself.
	InviteID string
}

// ActivityInvite is the part of a Slack Connect invite the Activity row
// reads (v+N2): what the Accept / Ignore buttons need and the inviting
// organisation's icon.
type ActivityInvite struct {
	ID, Sig      string
	Kind         string // "channel" | "im"
	Direction    string // "incoming" | "outgoing"
	Status       string // "sent", "revoked", "expired", "requested", ...
	DateInvalid  int64
	Acceptances  []InviteAcceptance
	TeamID       string
	TeamIcon     string // the inviting organisation's icon (image_34)
	TeamVerified bool
	TeamCreated  int64
	InviterName  string // real name, for the Ignore modals
	InviterEmail string
}

// InviteAcceptance is one of a connect invite's acceptances.
type InviteAcceptance struct {
	User   string // accepting_user.id
	Status string // approval_status: pending_approval, approved, rejected, expired
}

type ActivityReaction struct {
	User, Name, URL string
}

type ActivityPage struct {
	Items []ActivityItem
	Next  string
	Convs map[string]ConvRef
}

type Thread struct {
	Channel     string
	Root        Message
	Replies     []Message
	UnreadCount int
}

type ThreadsPage struct {
	Threads     []Thread
	HasMore     bool
	Next        string // pass back as the cursor
	TotalUnread int
	State       ThreadsState
	Convs       map[string]ConvRef
	// MsgSeq is the MessageChangeSeq the page was read at (before its
	// request): what core changed after it the threads may not have
	// (msg_changes.go)
	MsgSeq uint64
}

type SavedItem struct {
	ItemID, ItemType, Channel, TS       string
	State                               string // todo_state if set, else state (legacy)
	TodoState                           string // to_do | saved | completed
	Progress                            string // in_progress | completed | archived …
	DateCreated, DateDue, DateCompleted int64
	Archived                            bool
	// RecordID, SectionID and ColumnID are the rest of a list record's, a
	// canvas section's and a list field's key (getIdForSavedItem: SavedItemID);
	// Description is a reminder's or a section's text.
	RecordID, SectionID, ColumnID, Description string
	Msg                                        *Message
	// Gone: a saved message the history no longer has (messages.list
	// answered without it): deleted, Later's tombstone.
	Gone bool
}

type SavedPage struct {
	Items  []SavedItem
	Counts json.RawMessage
	Next   string
	Convs  map[string]ConvRef
}

// SavedUpdate changes a saved item; nil fields are left alone.
type SavedUpdate struct {
	Completed, Archived *bool
	DateDue             *int64
}

// Draft is a server-side draft (synced across clients). DateScheduled > 0
// makes it a scheduled message.
type Draft struct {
	ID, Channel, ThreadTS string
	ClientMsgID           string
	Users                 []string // DM / group DM destination without a channel yet
	Broadcast             bool
	Text                  string // plain text of Doc
	Doc                   richtext.Doc
	Blocks                json.RawMessage
	DateCreated           int64
	DateScheduled         int64
	LastUpdated           string
	Files                 int
	FileIDs               []string
	FileInfo              []DraftFile // the attached files as drafts.list describes them (by FileIDs order when known)
	FromComposer          bool        // is_from_composer
	DateStashed           int64       // date_stashed (ms): when the composer's "Save as draft" saved it
	// Attachments are the draft's message attachments (the composer's GIFs).
	Attachments json.RawMessage
}

// DraftFile is a file attached to a draft: uploaded but not shared yet
// (files.getUploadURL, the bytes, files.completeUpload; no files.share).
type DraftFile struct {
	ID, Name, Title, Mimetype, PrettyType string
	Size                                  int64
	Thumb                                 string // thumb_360 for images ("" for other files)
	// File is the file object as a message draws it (drafts.list's, or
	// the edited message's): Slack's draft chip is the store's file
	// (draftComposerFiles, createBaseDraftFileByFile), so its icon goes by
	// its filetype and mode and a playable video or audio file draws as
	// media. nil for a file the draft names by id alone. Read-only: drafts
	// and composers share it.
	File *richtext.File
}

// DraftOpts create (ID == "") or update a draft. Without Blocks, Text is
// stored as one plain rich_text section.
type DraftOpts struct {
	ID, Channel, ThreadTS string
	Users                 []string
	Broadcast             bool
	Text                  string
	Blocks                json.RawMessage
	FileIDs               []string
	DateScheduled         int64 // set when editing a scheduled draft (keeps it scheduled)
	// DateStashed (ms) saves a composer draft (is_from_composer, with
	// date_stashed): the composer's "Save as draft"
	DateStashed int64
	// Attachments are the draft's message attachments (drafts.create's
	// attachments: the composer's GIFs); nil sends "[]".
	Attachments json.RawMessage
	// NoDestination saves a draft addressed to no one yet (destinations
	// []): the share dialog's Save Draft before a conversation is picked
	// (Slack's saveDraft categorizes an empty selection).
	NoDestination bool
}

// ScheduledMessage is a message waiting to be posted at PostAt (unix s).
type ScheduledMessage struct {
	ID, Channel, ThreadTS string
	PostAt, DateCreated   int64
	Text                  string
	Doc                   richtext.Doc
	Blocks                json.RawMessage
}

type DM struct {
	Channel string
	Conv    Conv
	Latest  *Message
	Count   Count
}

type DMPage struct {
	DMs  []DM // newest first
	Next string
}

type Command struct {
	Name, Desc, Usage, Type, AppID string
	AppName                        string   // app commands: the app's display name
	IconURL                        string   // app commands: the app's icon (Slack CDN)
	Teams                          []string // the workspaces it is installed in
}

type CommandOpts struct {
	// Command is parseSlashCmdArgsFromDelta's cmd: the command word,
	// lowercased (chat.command's command when the word is no known
	// command's). Disp is the word as typed (chat.command's disp; Command
	// when empty).
	Channel, Command, Text, ThreadTS string
	Disp                             string
	// Blocks is the arguments as executeCommand sends them (the
	// composer's commandBlocks, convertDeltaToBlocks of deltaWithoutCmd):
	// chat.command carries them and no text, as in Slack, and the server
	// reads mentions from them; nil for blank arguments, when it gets
	// neither. Text is for the local commands that read text (/topic: the
	// arguments as the texty input's value) and for callers without
	// blocks, whose chat.command carries it.
	Blocks json.RawMessage
	// Params are the parsed userParams the local commands read (the
	// tokens after the command word: a mention's id, or a word). nil: the
	// mention escapes in Text stand in (callers without a composer).
	Params []CommandParam
	// AppID is executeCommand's slashCommandAppId: the app whose command
	// a plugin turned the message into (chat.command app_id).
	AppID string
	// TeamID is slashCommandApplicableTeamId (chat.command team_id).
	TeamID string
	// Submit is Text as submitChannelTopic sends it (s0VR:
	// linkifyPhoneNumbers(clean_message_text_with_state(value)), the
	// composer's TextyInput.Submit rule): the local /topic's topic ("":
	// Text as it is).
	Submit string
	// Checked: CheckCommand ran for these options (the composer's send
	// checks before its own client commands), so Command doesn't again.
	Checked bool
}

// CommandParam is one of a command's parsed arguments
// (convertDeltaToSlashCommandParams): Type "mention" with the mentioned
// id as Value, or "string" with a word.
type CommandParam struct {
	Type, Value string
}

type CommandResult struct {
	Msg         *Message
	Response    string
	ResponseDoc []richtext.Block
	// KeepInput is chat.command's keep_input: the composer gets the
	// command back.
	KeepInput bool
	// Invite is the local /invite's request for the channel's invite
	// modal (invite_command.go).
	Invite *InviteModalRequest
}
