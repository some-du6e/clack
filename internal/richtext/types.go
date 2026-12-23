// Package richtext turns Slack messages (mrkdwn, rich_text, Block Kit,
// attachments, unfurls, files) into a structured document (Doc) that the
// native UI lays out. It replaces the HTML renderer in internal/render.
//
// Everything here is pure: no I/O, no globals mutated, safe for concurrent use
// as long as the Resolver is.
package richtext

// Style is a bit set of inline text styles.
type Style uint16

const (
	Bold Style = 1 << iota
	Italic
	Strike
	Code
	Underline
	Highlight
	// FindHighlight is a find in thread match (ThreadSearchBar's query):
	// c-mrkdwn__highlight--find-in-thread, drawn over a keyword Highlight.
	FindHighlight
)

// SpanKind says what an inline span is.
type SpanKind uint8

const (
	Text SpanKind = iota
	Link
	User
	Channel
	Usergroup
	Broadcast // @here @channel @everyone
	Emoji
	Date
	Break // hard line break

	// Additions beyond the original contract (append-only):
	ColorSwatch // rich_text color element: Text is the hex value ("#1D9BD1"); draw a swatch before it
	InlineImage // small inline image (context block image element): URL, Text = alt text
	// MessageMention is a message_mention (a pasted Slack message
	// permalink): Slack's link pill "💬 karim in #clack". Text is the
	// label, URL the permalink, ID the message ts; Lock draws the private
	// channel's lock before the channel name, Off is the disabled pill
	// ("Private message").
	MessageMention
	// Canvas is a rich_text canvas element (canvasslug.go): Slack's
	// canvas slug. ID is the file id, URL the link that opens it (with
	// the section as focus_section_id), Icon the slug's icon, Parts its
	// label (text and emoji) and Text that label as plain text; Off is
	// the disabled slug (a deleted canvas).
	Canvas
	// ChannelTab is a resolved channel-tab slug (a channel element with a
	// tab_id; tabslug.go): Slack's ResolvedChannelTabSlug pill. ID is the
	// channel, URL its tab link, Icon the tab's icon, Text the label
	// ("Canvas in #general", or the tab alone in its own channel), Pre the
	// bytes of Text before the channel's name, ChIcon the channel's icon
	// drawn there instead of "#" (lock, code, archive, …) and Chan the
	// channel's name.
	ChannelTab
)

// Span is one run of inline content.
type Span struct {
	Kind  SpanKind
	Text  string // display text, already unescaped and resolved ("@karim", "#general", "@here", formatted date); never contains "\n" (see Break) unless Br is a raw kind
	Style Style
	URL   string // Link: target. Emoji: image URL (custom or Slack CDN standard).
	ID    string // User/Channel/Usergroup id; Emoji: name (with ::skin-tone-N); Broadcast: "here"|"channel"|"everyone"; Date: unix seconds
	Self  bool   // User mention of the viewer, or a broadcast (yellow highlight)

	// Additions (MessageMention and Channel; channel.go):
	Lock bool // the label's channel is private (lock icon before its name)
	Off  bool // the message or channel can't be shown ("Private message", "Private channel"): not a link
	Pre  int  // MessageMention with Lock, ChannelTab: bytes of Text before the channel name

	// Canvas (canvasslug.go): the slug's icon and label (behind a
	// pointer, so Spans stay comparable).
	Icon  string
	Parts *SpanParts

	// ChannelTab (tabslug.go): the channel's icon before its name ("" for
	// "#name") and the channel's name. MessageMention (msgmention.go):
	// Chan is the linked message's conversation id (ID its ts), ThreadTS
	// its thread_ts; Slack's MessageMention jumps with the three.
	ChIcon, Chan string
	ThreadTS     string

	// Hidden (User): a member the viewer hid, in a rollup or a system
	// message's text (RollupName, boot-shared quVX): Text is "Name hidden"
	// and the view draws HiddenUserIconAndName (q9bm), the user-hide icon
	// before it on a chip.
	Hidden bool

	// Truncated (Link): a rich_text link with truncated: true, a link
	// slug's label (Slack's composer sends a pasted link that way, its
	// text the server's short form of the URL). Slack's Link (+W5o) draws
	// it as a RichTextSlug (Pc7Q) chip with the "link" icon around the
	// link, data-qa rich_text_truncated_link_element.
	Truncated bool

	// Br (Break) is how a rich_text newline draws (BrKind). Every "\n"
	// stays one Break whatever its Br, so plain text, copy and the
	// newline budgets count the newlines the message has. On a Text span
	// a raw kind (BrRaw…) says Text is a long rich_text element's text
	// kept whole (rawtext.go), its newlines in it.
	Br BrKind

	// Pending (User, Channel, Usergroup in a canvas): the store can't
	// name the mention yet (its lookup is out). Slack's canvas draws such
	// a control as Quip's slack-control-missing-content skeleton, never
	// its id (core NameCanvasMention, richview canvasMissing).
	Pending bool

	// Control (Link in a canvas): the link is a Quip control's, a canvas,
	// file, message or list mention (canvas/parse.go), not a link in the
	// text: a save has to keep the control, never write it as a link.
	Control bool
}

// BrKind says how a Break draws. A rich_text text element's newlines go
// through Slack's BaseText (boot-shared kWQh, insertTextBreakPlaceholders):
//
//   - a run of k ≥ 2 newlines, with only spaces, tabs and no-break spaces
//     between them (/(?:\n[ \t ]*)+\n/g), becomes k-1 <span
//     class="c-mrkdwn__br">: .c-mrkdwn__br{height:8px;display:block}
//     (22px as a direct child of .c-mrkdwn__quote[data-stringify-border=
//     "1"]); the spaces between them are dropped;
//   - every other newline is a <br>;
//   - the first element of a section (isFirstElementInSection: index 0
//     of a rich_text_section, a rich_text_quote or a list item) that
//     starts with "\n" gets one more "\n" first, so "\nx" is an 8px
//     block, not a <br>;
//   - the first element of the block's first section
//     (isFirstElementInFirstSection) is trimStart-ed (lodash h5n5,
//     /^\s+/) before that;
//   - rich_text_preformatted text (rawLineBreaks) is left as it is.
//
// A run's k newlines are one BrNone and k-1 BrPara; a leading run that
// got the extra "\n" is k BrPara; a trimmed leading newline is BrNone.
type BrKind uint8

const (
	// BrPlain is a line break that isn't rich_text's (mrkdwn, plain_text,
	// preformatted): an empty line between two is an 8px line.
	BrPlain BrKind = iota
	// BrLine is rich_text's <br>: it ends the line, and an empty line
	// it ends is a full line box.
	BrLine
	// BrPara is a c-mrkdwn__br: it ends the line if anything is on it,
	// then adds its 8px block.
	BrPara
	// BrNone draws nothing (a newline Slack's placeholders swallow).
	BrNone

	// The raw kinds go on a Text span, never on a Break: its Text is a
	// rich_text text element's text kept whole, newlines and all, and it
	// stands for the Text and Break spans the element would be cut into
	// (rawtext.go: RawLines, Pieces). BrRaw is an element after its
	// section's first, BrRawLead isFirstElementInSection, BrRawFirst
	// isFirstElementInFirstSection, BrRawPre a rich_text_preformatted
	// element's text (rawLineBreaks: each "\n" a BrPlain Break).
	BrRaw
	BrRawLead
	BrRawFirst
	BrRawPre
)

// BlockKind says what a block is.
type BlockKind uint8

const (
	Paragraph BlockKind = iota
	Preformatted
	Quote
	List
	Header
	Divider
	Context
	Section
	ImageBlock // named *Block because Image, Attachment and File are also struct types
	Actions
	AttachmentBlock
	FileBlock
	Tombstone
	Table // Block Kit table: Rows of cells (first row is the header row Slack draws bold)
	Agent // plan / task_card / context_actions: Buttons[0] names the block (agent.go); Spans is the text fallback
	// Unsupported is a block Slack's renderer can't draw (one that doesn't
	// decode, an image block without an image): Slack's per-block error
	// fallback, "This content could not be displayed."
	Unsupported
	// UnknownBlock is a block whose type Slack's client doesn't know (an
	// agent's newer artifact type, say): UnsupportedBlockFallback (l2Ua),
	// a card reading "This message can’t be fully displayed."
	UnknownBlock
	// FileStatus is the line above an optimistic message's files while the
	// viewer's uploads finish (PendingFilesMetaTextWrapper,
	// c-message_kit__file__meta): Spans holds "Uploading…" and the like.
	FileStatus
	// CallBlock is a call block (call.go): Call holds what Slack's
	// PlatformCallSubtype card shows.
	CallBlock
	// AlertBlock is an alert block (kitcards.go): Slack's c-alert box,
	// Tone its level, Children the text.
	AlertBlock
	// CalloutBlock is a callout block: a tinted box (Tone the colour)
	// around its child blocks (Children).
	CalloutBlock
	// LoadingBlock is a loading block: the jumbo spinner.
	LoadingBlock
	// RichHeader is a rich_text_header (Slack's RichTextHeader, h1–h3 by
	// Level, p-rich_text_header--level_N); First marks the rich_text
	// block's first element, which loses its top margin.
	RichHeader
	// RichDivider is a rich_text_divider: .p-rich_text_divider's rule.
	RichDivider
	// ContainerBlock is a container block (kitcards.go): Container holds
	// its header, Children its child blocks.
	ContainerBlock
	// ShortcutBlock is a share_shortcut block (shortcut.go): Shortcut
	// holds the workflow card.
	ShortcutBlock
	// CardBlock is a card block (card.go): Card holds its parts.
	CardBlock
	// DataVizBlock is a data_visualization block (dataviz.go): DataViz
	// holds its title and chart.
	DataVizBlock
	// DataTableBlock is a data_table block (datatable.go): DataTable
	// holds its caption and rows.
	DataTableBlock
	// TimelineBlock is a timeline block (timeline.go): Timeline holds its
	// points.
	TimelineBlock
	// ContactCardBlock is a contact_card block (contact.go): Contact holds
	// its member.
	ContactCardBlock
	// SharePromptBlock is a share_prompt block (shareprompt.go): Prompt
	// holds its prompt and agent.
	SharePromptBlock
	// EventBlock is an event block (event.go): Event holds the calendar
	// event as the card reads it.
	EventBlock
	// CarouselBlock is a carousel block (carousel.go): Children are its
	// cards, Carousel its label.
	CarouselBlock
)

// Block is one vertical unit of a document.
type Block struct {
	Kind    BlockKind
	Spans   []Span   // inline content (Paragraph, Preformatted, Quote, Header, Context, Section text, Tombstone)
	Items   [][]Span // List items
	Ordered bool     // List
	// Check: a check list (N8wa BS: checklist true or style "check");
	// Checked is each item's state (its checked, else the list's). Slack
	// draws its checkboxes only where the rich_text renderable allows them
	// (richview Options.CheckLists), bullets elsewhere.
	Check      bool     // List
	Checked    []bool   // List
	Indent     int      // List
	Offset     int      // List
	Border     bool     // List (also Quote/Preformatted from rich_text border)
	Fields     [][]Span // Section fields / attachment fields (Short flag in FieldShort)
	FieldShort []bool
	Image      *Image   // Image block, section accessory, attachment image/thumb
	Buttons    []Button // Actions block / section button accessory
	Att        *Attachment
	File       *File
	Children   []Block    // nested blocks: attachment files; Section text that has quotes/pre (then Spans is nil); Context elements (Paragraph / ImageBlock each, Spans keeps the joined text)
	Rows       [][][]Span // Table: rows → cells → inline spans (multi-paragraph cells joined by Break)
	ColAlign   []string   // Table: per-column "left" | "center" | "right" ("" = left)
	ColWrap    []bool     // Table: per-column is_wrapped
	// Whole: a Table drawn whole, as a modal's (TableFullscreenModal: a
	// chart's View as table), not TablePreview's first 10 rows
	Whole bool
	// Kit marks a block made from a Block Kit layout block (section,
	// context, header, divider, image, actions, table): it gets Slack's
	// p-*_block margins and chrome. Canvases and attachments reuse the
	// kinds without it.
	Kit bool
	// BlockID is the Block Kit block_id (sections: the key their "Show
	// more" state is kept under); Expand is a section's "expand": true,
	// which turns that truncation off.
	BlockID string
	Expand  bool
	// Level is a header block's level (1–4, 0 for none): Slack's Header
	// (/WQN) classes its text p-header_block--level_1/2/3 (4 draws as 3).
	Level int
	// Call is a CallBlock's call (call.go).
	Call *CallCard
	// Tone is an AlertBlock's level (default, info, success, warning,
	// error) or a CalloutBlock's background colour (kitcards.go).
	Tone string
	// First: a RichHeader that is its rich_text block's first element.
	First bool
	// Container is a ContainerBlock's header and options (kitcards.go).
	Container *Container
	// Shortcut is a ShortcutBlock's workflow card (shortcut.go).
	Shortcut *ShortcutCard
	// Card is a CardBlock's parts (card.go).
	Card *Card
	// DataViz is a DataVizBlock's title and chart (dataviz.go).
	DataViz *DataViz
	// DataTable is a DataTableBlock's caption and rows (datatable.go).
	DataTable *DataTable
	// Timeline is a TimelineBlock's points (timeline.go).
	Timeline *Timeline
	// Contact is a ContactCardBlock's member (contact.go).
	Contact *ContactCard
	// Prompt is a SharePromptBlock's prompt and agent (shareprompt.go).
	Prompt *SharePrompt
	// Event is an EventBlock's calendar event (event.go).
	Event *Event
	// Carousel is a CarouselBlock's label (carousel.go).
	Carousel *Carousel
}

// Container is a container block's header and options (Slack's
// ContainerBlock, boot-shared yWQF).
type Container struct {
	Title, Subtitle []Span // one line each
	Icon            string // 36px image ("" none)
	// Width is narrow, standard, wide or full (the max-width class).
	Width string
	// Collapsible: the header toggles the content, which starts hidden
	// with DefaultCollapsed. HeaderDivider draws a rule under a fixed
	// header.
	Collapsible, DefaultCollapsed, HeaderDivider bool
	// Key names the container within its message across rebuilds: its
	// block_id, else "#n", its place among the message's containers
	// (richview keeps the collapse state by it).
	Key string
}

// Image is a remote image reference.
type Image struct {
	URL   string
	Alt   string
	W, H  int
	Title string
	Proxy bool  // needs the session cookie (files.slack.com)
	Bytes int64 // image block image_bytes (the title row's "(12 kB)")
}

// Button is a Block Kit button (or a placeholder for another interactive element).
type Button struct {
	Text     string
	URL      string
	Style    string // primary|danger|""
	ActionID string
	Value    string
	BlockID  string
	Kind     string // addition: "button", "overflow", "select", "datepicker", "timepicker", "datetimepicker", "input", "checkboxes", "radio_buttons"
	// Invisible: an Actions block's element whose visible_to_user_ids
	// leave the viewer out (blocks.go actionHidden). It isn't drawn, but
	// it keeps its place: Slack's Actions block counts it for "+ N more"
	// and for the five shown before it. A hidden icon_button keeps its
	// empty action box (X2Vm hides only itself); a button or checkboxes
	// leaves none (maybeRenderActionsElement).
	Invisible bool
}

// Attachment is a legacy attachment, link unfurl or shared/forwarded message.
type Attachment struct {
	// Huddle is a huddle_thread message's huddle (huddle.go): its body is
	// Text's automated sentence, with a Join Huddle button while Joinable.
	Huddle       *HuddleRoom
	Color        string
	Pretext      []Span
	ServiceName  string
	ServiceIcon  string
	AuthorName   string
	AuthorIcon   string
	AuthorLink   string
	Title        []Span
	TitleLink    string
	Text         []Block
	Footer       []Span
	FooterIcon   string
	TS           int64
	Image        *Image
	Thumb        *Image
	IsUnfurl     bool
	IsShare      bool
	ShareChannel string // channel name without "#"
	FromURL      string

	// Additions beyond the original contract (append-only):
	AuthorSubname  string // e.g. "@handle" next to the author name in unfurls
	ShareChannelID string // shared message's channel id
	VideoURL       string // video block: the playable/embeddable URL
	// AppUnfurlURL is app_unfurl_url: an app's unfurl, the link
	// getExternalSourceUrl falls back to after title_link and original_url.
	AppUnfurlURL string

	// MsgCard is a message permalink unfurl (is_msg_unfurl) drawn as
	// Slack's MessageAttachmentSlackMessageCard: 36px avatar, author,
	// time, the Context line ("Posted in # clack"), then Text and the
	// message's files (Block.Children). AuthorID is the linked message's
	// author, MsgTS its ts.
	MsgCard  bool
	AuthorID string
	// Embed: a message_embed block's card (messageembed.go: MessageEmbed's
	// .container, margin 12px 0)
	Embed bool

	// Unfurl fields Slack's MessageAttachment reads (gantry-v2 shared boot
	// async, 2026-11): ID is the attachment's id (chat.deleteAttachment's
	// "attachment"), OriginalURL its original_url, ServiceURL service_url.
	// VideoHTML is set when the attachment has video_html (the player
	// Slack embeds after its play button), AudioHTML for audio_html;
	// Thumb then is the video's poster (thumb_url) even with Image set.
	// ImageBytes is image_bytes. BotID is the attachment's bot_id or, for
	// a bot's message, the message's (ax2i: attachment.botId ||
	// msg.bot_id): such attachments draw as the classic v1 card.
	// LinkedInText: from_url is linked in the message's text or blocks
	// (djIX shouldShow: such previews follow expand_non_media_attachments).
	// Hidden is attachment.hidden.
	// Legacy: made from a message's attachments array (not a video or
	// call block, a huddle card or a file).
	Legacy bool
	ID     string
	// Index is the attachment's place in the message's attachments array
	// (the search answer's order: core.AttachmentKey keys an attachment
	// without an id by it).
	Index int
	// MediaKey is the attachment's media expandable without the view's
	// context (getExpandableKey("attachment", the message's ts, {id,
	// imageUrl, …}): richview appends Options.ViewContext; "" for an
	// attachment without image, audio or video).
	MediaKey    string
	OriginalURL string
	ServiceURL  string
	VideoHTML   bool
	AudioHTML   bool
	OtherHTML   bool
	// AudioHTMLCode is audio_html itself (the player's iframe markup) and
	// AudioHTMLHeight audio_html_height: AttachmentMedia's audioHtml and
	// audioHtmlHeight props (ClickToLoad reads the iframe's src). Kept in
	// memory only, like the rest of a message.
	AudioHTMLCode   string
	AudioHTMLHeight int
	ImageBytes      int64
	BotID           string
	IsAppUnfurl     bool
	// BotName is BotID's bot name as Slack's getBotById reads it (the
	// bots store: bots.info, or the message's bot_profile for the same
	// bot), "" while it is unknown: the "Added by" attribution then says
	// "a bot" (AttachmentFooterBotAttribution, renderAttributionMaybe).
	BotName      string
	LinkedInText bool
	Hidden       bool
	// HideBorder is MessageAttachment's hideBorder (a canvas link card's
	// EmbeddedFallbackUnfurl): no colour bar. NoMaxWidth is its
	// unsetWidthStyle (.p-embedded_fallback_unfurl .c-message_attachment
	// {max-width:none}): the card's width, not the 600px cap.
	HideBorder bool
	NoMaxWidth bool
	// Kit: the attachment has Block Kit blocks (Slack draws it as
	// MessageAttachmentDefaultV2: the color bar and the blocks only);
	// they are Text[KitFrom:].
	Kit     bool
	KitFrom int
	// HasBlocks: the attachment's blocks field is set (JS-truthy, as
	// MessageKitAttachments reads `t.blocks`: an empty list or blocks
	// Clack draws nothing of count), whatever Kit drew of them.
	HasBlocks bool
	MsgTS     string
	// Context is the card's second line: plain spans and at most one
	// Channel span, drawn as Slack's InlineChannelEntity (hash or, with
	// ContextLock, lock icon + name). ContextLink is where it links.
	Context     []Span
	ContextLock bool
	ContextLink string
	// CardMember: a MsgCard whose AuthorID the Resolver knew (MemberNamer).
	// Slack draws such a card's author as the member, not the attachment's
	// author_name / author_icon (which the server fills from the real name
	// and a 48px picture): CardAuthor is the member's name under Slack's
	// display-name rule (AttachmentAuthorName's MemberLink, boot-shared
	// jnrm/25Rg) and CardAvatar their own picture (AttachmentAuthorAvatar's
	// ConnectedBaseAvatar, SMrF).
	CardMember bool
	CardAuthor string
	CardAvatar string

	// Anchor is a canvas-section unfurl (document_section, canvasslug.go):
	// Slack draws it as MessageAttachmentQuipAnchorLink, Text being the
	// section's blocks.
	Anchor *CanvasAnchor

	// WorkObject is the attachment's work object (workobject.go): Slack
	// draws such an attachment as MessageAttachmentWorkObject, an entity
	// card, instead of an unfurl.
	WorkObject *WorkObject

	// VideoBlock: a video block's, which Slack draws as VideoBlock (u8h8),
	// not an unfurl; BlockID is its block_id ("" without one).
	VideoBlock bool
	BlockID    string
}

// File is a file shared in a message.
type File struct {
	ID, Name, Title, Mime, Type, PrettyType string
	Size                                    int64
	URL, Download, Permalink                string
	Thumb                                   *Image // best thumb for images/videos/pdfs
	IsImage, IsVideo, IsAudio, IsSnippet    bool   // IsVideo: Slack's fileIsPlayableVideo
	Preview                                 string
	Lines                                   int
	DurationMS                              int
	OrigW, OrigH                            int    // original_w/h (videos: original, else thumb_video)
	Subtype                                 string // "slack_audio", "slack_video" (clips)
	Mode                                    string // files.mode: hosted, snippet, post, quip (canvases), list…
	Waveform                                []int  // audio_wave_samples (0..100)
	User                                    string // uploader
	Created                                 int64  // unix seconds
	IsExternal                              bool
	// Still is what Slack draws in Thumb's place with Accessibility >
	// "Allow animations" off (getThumbSrcForFile with suppressAnimations:
	// deanimate, deanimate_gif, then a static thumb), nil when that's
	// Thumb itself. Deanimate: the file has Slack's deanimated copy
	// (file.deanimate), which its PlayPauseAnimations button and
	// FileActions' Expand need.
	Still     *Image
	Deanimate bool
	// A playable video's (IsVideo; URL is its progressive source, mp4 ||
	// url_private, and Thumb its poster, thumb_video_ts ?? thumb_video):
	// where the viewer stopped watching it (media_progress.offset_ms) and
	// whether they watched it to the end (media_watched), which make the
	// player start there or at 0 (xnwb).
	MediaOffsetMS int
	MediaWatched  bool
	// A playable audio file's (IsAudio, Slack's fileIsPlayableAudio):
	// MediaURL is its aac rendition, which FileAudio plays first
	// (getMediaURL's aac || url_private; a build that can't decode AAC
	// plays URL, the upload, as do Download, Open in new tab and the
	// plugins' url_private). Transcript is its transcription's status ("",
	// none, processing, complete, failed, fatal), TranscriptRegion
	// is_transcription_region_supported and VTT its captions' URL
	// (MediaTranscriptPopoverButton).
	MediaURL         string
	Transcript       string
	TranscriptRegion bool
	VTT              string
	// Salesforce is is_salesforce_file: its progress is never sent (9NKl)
	Salesforce bool
	// Pending: the viewer's own upload, not finished yet (drawn at .5
	// with a spinner, c-pending_files__thumbnail--pending); Percent is its
	// percentComplete.
	Pending bool
	Percent int

	// Canvases (canvasfile.go): TitleSpans is the title as Slack's
	// CanvasFileName draws it (title_blocks, else the title with its
	// :emoji:); CanvasPreview is the canvas's opening sections for the
	// message card's preview (FileQuip: the Block Kit thumbnail's
	// opening blocks), nil when it has none or while not fetched.
	// CanvasPreviewWanted: no thumbnail read since the file's updated
	// time CanvasUpdated is held, so the card asks for one once it is on
	// screen (richview.WantCanvasPreview).
	TitleSpans          []Span
	CanvasPreview       []Block
	CanvasPreviewWanted bool
	CanvasUpdated       int64
	// Uploader is the file's owner's name when someone other than the
	// message's sender owns it (FilesMetaTextWrapper's renderUploader),
	// UploaderID their id.
	Uploader, UploaderID string

	// Snippets (Slack's FileSnippet; richview snippet.go). Highlight is
	// the server's CodeMirror HTML of the first lines (preview_highlight)
	// as read by ParseCodeMirror; LinesMore and PreviewTruncated say
	// there's more of it (lines_more, preview_is_truncated: Slack's
	// isExpandableSnippet). EditLink is the file's edit_link.
	Highlight        *CodeMirror
	LinesMore        int
	PreviewTruncated bool
	EditLink         string
	ExternalType     string // external_type: gdrive, dropbox, box, onedrive, app…
	// Expanded and Expanding are the file's expandable in this message
	// (Slack's expandedFiles: fetchAndExpand going, done). Content is the
	// whole highlighted content once files.info brought it
	// (content_highlight_html as computePreviewsForSnippet keeps it), and
	// ContentTruncated says it was cut for display (is_truncated ||
	// content_highlight_html_truncated).
	Expanded, Expanding bool
	Content             *CodeMirror
	ContentTruncated    bool

	// Email is an email file's message (mode "email"; email.go), nil for
	// any other file.
	Email *Email
}

// Email is an email file as Slack's FileEmailV2 and EmailFileDetails
// draw it (new_email_rendering): who sent it and to whom, the subject (the
// file's title), the body (HTML is its preview's HTML, PlainText the
// plain text whose length sizes the inline body), the files it carried,
// the sender's DMARC check, and the email app that brought it in.
type Email struct {
	From, To, Cc []EmailAddress
	Subject      string
	HTML         string
	// Title is the file's title with its :shortcode: emoji resolved, nil
	// when it has none.
	Title     []Span
	PlainText string
	// Preview is preview_plain_text: the legacy FileEmail's (new_email_
	// rendering off) collapsed view shows it.
	Preview     string
	Attachments []EmailAttachment
	// Removed is how many of the email's attachments Slack dropped
	// (original_attachment_count less the attachments and the inline
	// ones): the legacy FileEmail says so.
	Removed int
	// Unverified: email_security.has_valid_dmarc is false (FileEmailV2's
	// "Heads up" under From). An absent check counts as valid.
	Unverified bool
	// Timestamp is the email's own time (the file's timestamp).
	Timestamp int64
	// AppID and AppName are the app that posted it (renderEmailMetaText's
	// "Email from {appName}").
	AppID, AppName string
}

// EmailAddress is one of an email's senders or recipients: UserID is the
// member who it is (slack_user_id), when Slack knows.
type EmailAddress struct {
	Name, Address, UserID string
}

// EmailAttachment is a file an email carried (FileID: its Slack file).
type EmailAttachment struct {
	Name, Mime, URL, FileID string
	Size                    int64
}

// Doc is a whole message body.
type Doc struct {
	Blocks []Block
	Jumbo  bool // emoji-only, render emoji 32px
	// Fallback is the message's own text, converted, when its blocks
	// drew instead and give no plain text (FromMessage: a carousel of
	// cards): what PlainText reads then, as convertMessageToPlainText
	// falls back to getMessageText. Plain data like the rest of Doc: a
	// conversion again of the same message is DeepEqual to this one
	// (messages' takeConverted).
	Fallback []Block
}

// MemberNamer is an optional Resolver extension: a member's name as
// Slack prints it for messages (getPrefCompliantMemberName, client-boot
// vUCu: the display name, the real name under display_real_names, "Name
// hidden" for someone the viewer hid; never the username) and their
// picture for a 36px avatar. ok is false while the member isn't known
// (the resolver asks for them and the Doc is rebuilt when they arrive).
type MemberNamer interface {
	MemberName(id string) (name string, ok bool)
	MemberAvatar(id string) string
}

// BotNamer is an optional Resolver extension: a bot's name from the
// bots cache (bots.info), "" when it isn't cached yet (the resolver then
// asks for it and the Doc is rebuilt when it arrives).
type BotNamer interface {
	BotName(id string) string
}

// Resolver supplies names and emoji while building a Doc.
type Resolver interface {
	UserName(id string) string
	ChannelName(id string) string
	UsergroupName(id string) string
	Emoji(name string) (url, text string, ok bool)
	SelfID() string
}
