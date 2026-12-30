package messages

import (
	"encoding/json"
	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/op/clip"
	"github.com/some-du6e/clack/internal/ui/keepmove"
	"github.com/some-du6e/clack/internal/ui/popups"
	"image"
	"image/color"
	"log"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/expandable"
	"github.com/some-du6e/clack/internal/i18n"
	"github.com/some-du6e/clack/internal/logtag"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/composer"
	"github.com/some-du6e/clack/internal/ui/ctxclick"
	"github.com/some-du6e/clack/internal/ui/hovercard"
	"github.com/some-du6e/clack/internal/ui/icons"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

// row is the cached UI state of one message.
//
// A row is Slack's message component tree (docs/PLUGINS-components.md
// §1.1), each part a slackc boundary Taut plugins can patch:
//
//	MessageWrapper | ThreadRootGeneric      layoutWrapper (msg override)
//	└ Message | ThreadReplyGeneric (thread replies)  layoutMessage (msg override)
//	  └ MessageBackground                   layoutBackground
//	    └ MessageKitGutter {light|compact}  layoutGutter
//	      ├ MessageAvatar {BaseMessageAvatar {ConnectedBaseAvatar}}, or the compact Timestamp
//	      └ body column                     layoutColumn
//	        ├ BaseBroadcastPreamble {MessageSender, Timestamp} (threads:
//	        │ ThreadSenderAndTimestampGeneric) → MessageSender → BaseMessageSender
//	        ├ BaseVisuallyHiddenMessageText (screen-reader text: empty)
//	        ├ MessageText → MessageBlocks → Blocks  layoutBlocks (msg overrides)
//	        ├ MessageFiles, MessageKitAttachments   (drawn in the body; msg.files /
//	        │                                         msg.attachments overrides filter it)
//	        ├ ReactionBar {Reaction…, ReactionAddButton}
//	        │ └ Reaction → UnstyledButton data-qa=reactji
//	        ├ ThreadReplies → ReplyBarAvatar…  (the reply bar)
//	        └ CodeChannelEntityCard per channel mentioned (empty, while patched)
//
// Unpatched, every boundary is one atomic load and the natives get nil
// props.
type row struct {
	// fileRemovesOpt's last answer and what it was for
	frKey fileRemovesKey
	frSet bool
	frVal string
	ts    string
	rev   uint32
	bk    bkState // live Block Kit elements (blockkit.go)
	// media is the row's video players (MediaHost), for mediaKey's list,
	// conversation and message
	media    richview.Media
	mediaKey string
	// bkView is the row's drawing of its message's elements
	// (blockkit.InView): its plans' toggles and height transitions are
	// its own, apart from the same message elsewhere (a thread's root in
	// the channel and in the pane)
	bkView uint64
	src    core.Message // the message as core has it
	m      core.Message // what the row draws: src, or src with a plugin's msg

	rv      *richview.View
	handler richHandler
	drawn   time.Time // last frame the row was laid out (sweepRows)
	// hlDrawn: the jump highlight's strength the row last painted (0..1,
	// highlightAlpha), for SenderView
	hlDrawn float32
	// under is the row's fill as last painted (paintRowFill), opaque: its
	// see-through fills blend over it (seeFill, richview's SetUnder)
	under color.NRGBA

	// find in thread (thread_find.go): the query the body marks
	// (findInThreadHighlightWords) and whether the row is the current
	// result (c-message_kit__blocks--focused-result)
	find        string
	findFocused bool

	// a huddle message's room, status and activity (huddle_msg.go),
	// read once per message revision and users generation; hmName: the
	// sender line is the status (system_messages_redesign_m1 off)
	hm     huddleMsg
	hmOK   bool
	hmKey  [2]uint64
	hmName bool
	hmJoin widget.Clickable // the compact Join Huddle (system row)

	// inline edit composer (nil when not editing)
	edit                 *composer.Composer
	editFrames           int
	bodyRect             image.Rectangle // row-local rect of the message body
	retryBtn, discardBtn widget.Clickable

	// resolved author (refreshed when users change)
	uRev      uint64
	memAt     time.Time // last member-view check (patchSlice('members'))
	memEpoch  uint64    // taut's ViewEpoch at it
	name      string
	avatar    string
	statusURL string
	// the custom status's Tooltip (BaseCustomStatus; status_tip.go): its
	// text, expiration and the emoji's name for a status without text;
	// the pointer over the icon (statusHov, statusPt in the icon's box,
	// statusSize), drawn this frame (statusDrawn)
	statusText, statusName string
	statusExp              int64
	statusTag              int
	statusHov, statusDrawn bool
	statusPt               f32.Point
	statusSize             image.Point
	huddle                 string // the huddle channel while the sender is in one (headphones by the name)
	bot                    bool
	extTeam                string           // an external sender's organization (core.SenderTeam), "" for none
	teamBadge              popups.TeamBadge // its icon on the avatar, or before the name in Compact
	badge                  string           // the sender's app badge (core.SenderBadge: APP, AGENT, WORKFLOW…; "" for people)

	needChan bool   // body mentions channels not resolved yet
	allRich  bool   // richRaw's blocks are all rich_text (Compact: the text runs on after the sender)
	richRaw  []byte // the msg.blocks allRich was read from

	nameBtn, avatarBtn widget.Clickable
	askBot             func() string     // askedBotFn's
	nameHov, avatarHov hovercard.Trigger // Slack's ProfileHoverTrigger on both
	nameCtx, avatarCtx ctxTag            // right-click → the member context menu
	threadBtn          widget.Clickable
	barCancelAt        time.Time // the last cancelled reply bar press logged (logBarCancels)
	broadcastBtn       widget.Clickable
	newerBtn           widget.Clickable // ThreadBroadcastFooter's "View newer replies" (broadcast_footer.go)
	newerRect          image.Rectangle  // its box (row-local), empty when not drawn
	labelLink          widget.Clickable // the label's link (broadcastLabel)
	laterLink          widget.Clickable // LaterLabel's "View Saved" / "View to-dos" (laterLabelLine)
	pinnedLink         widget.Clickable // "Pinned by {member}"'s MemberLink (pinnedRuns)
	pinnedHov          hovercard.Trigger
	addReact           widget.Clickable
	groups             []reactGroup // getReactionGroups over m.Reactions (reaction_groups.go), one pill each
	// pills are the groups' pills in group order, each kept by its
	// group's emoji (pillBy) as Slack keys its Reaction elements: a pill
	// pressed while another group comes or goes stays that emoji's, at
	// the same address, so its release is its own click
	pills       []*reactPill
	pillBy      map[string]*reactPill
	reactExpand widget.Clickable // ReactionBar's "N more" / "Show less"
	// ReactionBar's own state (getDerivedStateFromProps, reactionCollapse):
	// collapsed, the viewer's reactions when it last derived, and what it
	// derived from (a change re-renders it: the reactions, isExpanded, the
	// bar's width)
	rxInit      bool
	rxCollapsed bool
	rxSel       []string
	rxSig       string
	expandTip   popups.TipState
	addTip      popups.TipState // ReactionAddButton's "Add reaction…"
	tsTip       tsTipper        // the header's Timestamp tooltip (timestamp_tip.go)
	compactTip  tsTipper        // the gutter's

	// the broadcast's root preview (rootPreview), looked up once per list
	// snapshot
	rootPrev    string
	rootRev     uint64
	rootURev    uint64   // the users revision rootPrev read its mentions at
	rootIDs     []string // the members rootPrev names
	rootNames   []string // and how each drew then (richview.MentionText)
	rootChecked bool

	// geometry of the last layout (row-local), for overlays
	reactRects []image.Rectangle
	// reactOff is !canReact (canAddReaction), as the bar last laid out:
	// the pills are disabled (.c-reaction:disabled, pointer-events none)
	reactOff bool
	// laidPill is the pill whose Reaction slot the last laid-out bar
	// child drew (-1 none): a plugin's ReactionBar children map to their
	// pills through it, for the tooltip (layoutReactionBar)
	laidPill int
	// laidPills counts the pills the bar child drew
	laidPills int
	addRect   image.Rectangle
	height    int

	// selW is the text column's width: Slack's rich_text sections are
	// blocks across it, so a press anywhere right of the text, past the
	// end of a line, starts a selection there (Chromium hit-tests the
	// block: LayoutBlockFlow PositionForPoint, then the nearest line's
	// end). bodyRect is only as wide as the widest line.
	selW int
	// plugin state (patched path only)
	rc *rowCtx // this frame's inputs, for the natives
	// truncate: in a thread pane, long Block Kit sections cut at "Show
	// more" (richview Options.Truncate)
	truncate bool

	// plugin view of the message (taut patchMessageText…), see applyView;
	// viewConv: the serial of the view's conversion it last compared
	viewAt   time.Time
	viewRev  uint32
	viewed   bool
	vmsg     *core.Message // the view itself (viewed): what the overrides lay over
	viewWait bool          // unviewed, a new revision (or a new row): its source until JS's copy of it is ready
	// heldTil: an edit's row the plugins left alone draws the view of
	// the revision before (the text it drew) while JS answers for the
	// edit under plugins that rewrite text (taut TextRewrites), until then
	// at most (taut.EditHold)
	heldTil   time.Time
	viewReady bool // the view it last read was ready (MessageViewState)
	viewAwait bool // … and JS still owes an answer for it (the open hold: open_hold.go)
	viewConv  uint64
	// need is the EmitSeq of the core event that wrote its message
	// (entry.seq; a load's: core's EmitSeq as it came back): JS's copy is
	// of this revision only once taut's mirror handled that event
	need             uint64
	viewEpoch        uint64       // taut's ViewEpoch when it last read the view (applyView)
	col              image.Point  // body column origin, row-local
	reactAt          image.Point  // reaction bar origin, row-local
	wrapOv, blocksOv uintptr      // msg overrides applied (propsID); 0 = none
	srcMsg, msg      slackc.Props // slackMessage of src and of m, built lazily
	reactAs          string       // ReactionBar's currentUser override ("" = the viewer)

	msgOv   uintptr      // Message / ThreadReplyGeneric msg override applied
	inMsg   slackc.Props // its msg (nil = none)
	wrapMsg slackc.Props // MessageWrapper's override (what msgOv falls back to; wrapped)
	// what the row handed each level of its patched components, by
	// content (contentFP), newest first: the wrapper (MessageWrapper,
	// ThreadRootGeneric) the source, Message and ThreadReplyGeneric what
	// wrapped gives, the parts inside them message(). A tree whose msg says
	// one of those changed nothing the message says, whichever revision it
	// answers; only its sender is a plugin's.
	outSent, inSent, msgSent sentFPs
	// … and what the parts inside MessageText got (bodyMessage: its
	// override, a plugin's, or message()): a MessageText tree is judged
	// against msgSent only, or its plugin's rewrite, once handed on below
	// it, counted as the row's own and lasted one frame
	bodySent             sentFPs
	srcFP, msgFP, wrapFP uint64       // contentFP of srcMsg, msg, wrapMsg
	inFP, textFP         uint64       // … of inMsg, textOv
	textMemo, blocksMemo fpMemo       // the MessageText and Blocks trees' msgs
	ovEl                 elMemo       // the element host of a plugin's msg the body draws (withElementsFor)
	filesMemo, attsMemo  fpMemo       // the MessageFiles and MessageKitAttachments trees'
	textOv               slackc.Props // MessageText's msg override (nil = none)
	filesOv, attsOv      slackc.Props // MessageFiles / MessageKitAttachments msg overrides
	tailOv               [2]uintptr   // file / attachment filters applied (propsIDs)
	hasFiles             bool         // the body has file cards (MessageFiles)
	hasAtts              bool         // … attachment cards (MessageKitAttachments)
	chans                []chanCard   // CodeChannelEntityCard per channel mentioned, while patched
	chansDoc             bool         // chans is for the current doc
	replyAvs             []replyAv    // the reply bar's ReplyBarAvatars
	replyN               int          // … drawn in the last frame
	replyLink            string       // … its count link's text (getLinkTextWithScheduledDrafts), last frame
	// the thread's draft and scheduled replies (reply_bar.go threadDrafts)
	draftGen            uint64
	draftSeen, hasDraft bool
	scheduled           int
	draftAt             string // the draft's last_updated
	schedAt             int64  // the first scheduled reply's date_scheduled

	// Slackbot custom response drawn as the team (custom_response.go)
	custom         bool
	crName, crIcon string
	crTag          crHoverTag
	crHovered      bool
	crTip          popups.TipState
	crTipText      string // the badge tooltip's text while hovered

	// a sender core can't name yet, or at all (missing_member.go): what
	// resolve found, and BaseMissingMember's tooltip (made when first drawn)
	miss    core.MemberState
	missBar *missingTipState

	// what the header drew last frame (CSS may replace both)
	compactBL  int         // the compact time's baseline, gutter-local (tests)
	nameBL     int         // the sender line's baseline, column-local (tests)
	nameX      int         // the sender's x, column-local (Compact: -8)
	unreadMark bool        // the reply bar drew the "Unread" mark (tests)
	avDrawn    string      // the avatar's picture: a CSS background-image wins
	bgDrawn    color.NRGBA // MessageBackground's fill (labels' tints, hover)
	nameShown  string      // the sender label: ::before + name (unless font-size 0) + ::after

	// a hidden sender's message (hidden_msg.go): HiddenMessageBody's
	// contents line, whether it mentions the viewer (for rev), its link
	// and the link's text last frame (tests); avHidden, the avatar drew
	// HiddenUserAvatar
	hidView     *richview.View
	hidKey      string
	hidRev      uint32
	hidChecked  bool
	hidMention  bool
	hidLink     widget.Clickable
	hidLinkText string
	avHidden    bool
}

// chanCard is one CodeChannelEntityCard under a message.
type chanCard struct {
	r  *row
	id string
}

// replyAv is one ReplyBarAvatar in the reply bar.
type replyAv struct {
	r     *row
	id    string
	sz    int
	w     int    // width drawn last frame (0: a plugin hid it)
	drawn string // the picture drawn last frame (tests)
	team  bool   // … the team icon (a Slackbot custom response in the thread)
}

// reactPill is one reaction group's state (getReactionGroups: a pill for
// every skin tone of one emoji): Reaction / UnstyledButton natives.
type reactPill struct {
	r   *row
	i   int // the group, r.groups[i]
	btn widget.Clickable
	// where the pointer is on the pill, and the pill's size, for its
	// ReactionTip when a plugin's bar child holds several pills and its
	// box is no one pill's (pillPointer)
	ptTag  int
	pt     f32.Point
	ptSize image.Point
	// what a Reaction patch took out of the group (override): how much
	// less its count shows, and the reactors it dropped
	cut    int
	hidden []string
	// the native pill's parts as content laid them out last, in the
	// pill's coordinates (reaction_menu.go): each emoji's <img> and the
	// count's text; none when a plugin's children drew the pill
	emojiAt []pillEmoji
	countAt image.Rectangle
	// the children a plugin's tree drew (a patched Reaction or
	// ReactionBar): a right-click tag over each emoji and the count, and
	// what the last context press there was on (reaction_menu.go)
	emojiTags map[string]*ctxTag
	countTag  ctxTag
	ctxPart   pillPart
}

// pillPart is the part of a plugin-drawn pill a context press was on.
type pillPart struct {
	on    bool
	count bool   // the count, else an emoji
	url   string // the emoji's image
}

// pillEmoji is one emoji image in a reaction pill.
type pillEmoji struct {
	r   image.Rectangle
	url string
}

// rowCtx carries per-frame inputs to a row layout.
type rowCtx struct {
	h         Host
	th        *theme.Theme
	st        *richview.Style
	c         *colors
	header    bool // first of a group: avatar + name line
	hovered   bool
	thread    bool // inside a thread pane (no thread bar, no "replied to")
	dense     bool // messages_theme "dense" (Messages & media > Theme > Compact)
	persist   bool // Simplified layout mode's persistent message actions (persist.go)
	list      *listState
	parent    bool // the thread parent row
	now       time.Time
	selfID    string
	usersRev  uint64
	origin    func(image.Point) image.Point
	winOrigin image.Point // the row's top-left in window coordinates (last frame)
	onRetry   func(r *row)
	onDiscard func(r *row)
	highlight float32 // 0..1 flash for jump targets
	// findFlash is find in thread's flash on its result (0..1 of
	// --dt_color-base-hgl-3: p-threads_flexpane__find_flash)
	findFlash float32
	onReact   func(r *row, name string, add bool)
	// onReactGroup is a pill's click: handleReactionClick with the
	// group's name (reaction_groups.go toggleTargets)
	onReactGroup func(r *row, base string)
	// activeThread: the row is the root of the thread open in the side pane
	// (thread_root_selected_state, active_thread.go)
	activeThread bool
	// hiddenUser: the sender is someone the viewer hid (isUserHidden);
	// unhidden: this message was shown anyway (hidden_msg.go)
	hiddenUser, unhidden bool
	// where the list is putting the row being laid out (listState.itemEdge):
	// its top on screen, or its bottom with edgeBottom, in a list viewH
	// tall; viewH 0 outside the list's layout of an item
	edge       int
	edgeBottom bool
	viewH      int
}

// padX is the gutter's side padding: 20 in a channel, 16 in a thread
// (mt). contentX is where the body column starts: padX + 36 + 8; under
// Compact 92 in a channel (the 56px time, its 8px margin and the indent)
// and padX in a thread, whose gutter has no left side (MessageKitGutter
// draws only gutter__right for "dense" without a compact slot, and
// ThreadReply hands one only to the Threads view).
func (rc *rowCtx) padX() float32 {
	if rc.thread {
		return mt.padX
	}
	return mt.chanPadX
}

func (rc *rowCtx) contentX() float32 {
	switch {
	case rc.dense && rc.thread:
		return mt.padX
	case rc.dense:
		return mt.denseX
	case rc.thread:
		return mt.contentX
	}
	return mt.chanContentX
}

// denseChan is a channel row under Compact.
func (rc *rowCtx) denseChan() bool { return rc.dense && !rc.thread }

// noAvatar: the row has no avatar column (Compact).
func (rc *rowCtx) noAvatar() bool { return rc.dense }

func newRow(e *entry) *row { return newListRow(e, false) }

// editFocusFrames is how many frames a new inline editor asks for the
// keyboard (its first Focus can land before its editor registered).
const editFocusFrames = 3

// newListRow is a row of a list; thread rows truncate long Block Kit
// sections behind "Show more" like Slack's thread pane (a channel never
// does).
func newListRow(e *entry, thread bool) *row {
	r := &row{ts: e.m.TS, truncate: thread}
	r.set(e)
	return r
}

func (r *row) set(e *entry) {
	r.rev, r.need = e.rev, e.seq
	r.src = e.m
	r.wrapOv, r.blocksOv, r.srcMsg, r.msg = 0, 0, nil, nil
	r.msgOv, r.inMsg, r.wrapMsg, r.textOv, r.filesOv, r.attsOv = 0, nil, nil, nil, nil, nil
	r.srcFP, r.msgFP, r.wrapFP, r.inFP, r.textFP = 0, 0, 0, 0, 0
	// a row drawing the plugins' view of its message keeps drawing it, at
	// its height, until the view of the new revision comes (applyView), as
	// Slack's one commit of the store's patched message never shows it
	// without the patches; the rest draw the new source at once
	r.m = *r.base()
	r.setDoc()
	r.growPills()
}

// base is what the row's message draws over: the plugins' view of it
// (applyView), or its source.
func (r *row) base() *core.Message {
	if r.viewed && r.vmsg != nil {
		return r.vmsg
	}
	return &r.src
}

// recompose draws the base with the innermost override a patched
// component's tree handed back (Message's or ThreadReplyGeneric's, else
// MessageWrapper's): what its plugin changed in the msg the row sent, laid
// over the plugins' view of the message. Laid over the source, every tree
// JS delivered (a msg parsed afresh, never the map the row sent) left the
// row drawing the message without the view until it read the view again,
// up to 250 ms later: Karim's vote message, a thread root, "stripped and
// pushed down" at every vote.
func (r *row) recompose() {
	m := *r.base()
	if r.wrapMsg != nil {
		m = r.overlay(&m, r.wrapMsg, r.wrapFP, r.outSent)
	}
	if r.msgOv != 0 && r.inMsg != nil { // made from what wrapped gave: the wrapper's changes are in it
		m = r.overlay(&m, r.inMsg, r.inFP, r.inSent)
	}
	r.m = m
	r.msg, r.msgFP = nil, 0
	r.setDoc()
	r.growPills()
}

// overlay is base with what a plugin changed in msg (content fingerprint
// fp), a msg the row sent a component and the plugin passed on to
// <Original>. The sender is the plugin's where it isn't the source's.
// What the message says (text, blocks, attachments, files) is the
// plugin's only when msg says something the row never sent that level
// (sent): a tree JS hasn't drawn again since an update hands back the
// msg of a revision before, which changes nothing rather than bring its
// old text and blocks back, however many revisions ago that was.
func (r *row) overlay(base *core.Message, msg slackc.Props, fp uint64, sent sentFPs) core.Message {
	var app *core.App
	if r.rc != nil && r.rc.h != nil {
		app = r.rc.h.Core()
	}
	src := &r.src
	a := applySlackMessage(app, src, msg)
	m := *base
	if a.User != src.User || a.BotID != src.BotID || a.Subtype != src.Subtype || a.Username != src.Username ||
		!core.SameIcons(a.Icons, src.Icons) || a.Name != src.Name || a.Avatar != src.Avatar || a.IsBot != src.IsBot {
		m.User, m.BotID, m.Subtype, m.Username, m.Icons = a.User, a.BotID, a.Subtype, a.Username, a.Icons
		m.Name, m.Avatar, m.IsBot = a.Name, a.Avatar, a.IsBot
	}
	if !sent.has(fp) {
		// what the plugin changed, laid over the base: blocks the msg left
		// as the row sent them keep the base's (the view's: Censorship's
		// masks under ShowRealUser's rewrite of a forwarded message's
		// author), the rest are the plugin's
		if txt, ok := msg.Str("text"); ok && txt != src.Text {
			m.Text = txt
		}
		if blocks := docBlocks(app, base.Doc.Blocks, src.Blocks, overBlocks(base.Doc.Blocks, src.Doc.Blocks, src.Blocks, msg)); !sameSlice(blocks, base.Doc.Blocks) {
			m.Doc.Blocks = blocks
			if list, ok := msg["blocks"].([]any); ok && len(src.Blocks) > 0 && !sameBlocks(list, src.Blocks) {
				if b, err := json.Marshal(jsonable(list)); err == nil {
					m.Blocks = b // the parts inside get the plugin's blocks (Slack's msg.blocks)
				}
			}
		}
	}
	return m
}

// setDoc shows r.m's body (after set or a msg override).
func (r *row) setDoc() {
	opts := r.rvOpts()
	doc := r.m.Doc
	if r.find != "" {
		doc = richtext.FindHighlighted(doc, []string{r.find})
	}
	if r.rv == nil {
		r.rv = richview.New(doc, opts)
	} else {
		r.rv.Set(doc, opts)
	}
	r.uRev = 0
	r.blocksOv, r.tailOv = 0, [2]uintptr{}
	r.needChan = blocksNeedChan(r.m.Doc.Blocks)
	r.bk.done = false // the element host follows the blocks drawn (blockkit.go)
	r.hasFiles, r.hasAtts = docTail(r.m.Doc.Blocks)
	r.chansDoc = false
}

// rvOpts are the body's richview options.
func (r *row) rvOpts() richview.Options {
	own := r.rc != nil && r.rc.selfID != "" && r.m.User == r.rc.selfID && r.m.Subtype != "pinned_item" && !r.m.Pending
	// the list's view context (MESSAGE_PANE, THREAD): its previews'
	// expandables end with it (richview expander.go)
	vc := expandable.ViewChannel
	if r.truncate {
		vc = expandable.ViewThread
	}
	o := richview.Options{Edited: displaysEdited(&r.m), Muted: r.m.System, Dim: r.dimPending(), Channel: r.m.Channel, TS: r.m.TS, Truncate: r.truncate, Own: own,
		FindFocused: r.findFocused, CheckLists: true, Media: r.media, ViewContext: vc, Sender: r.m.User}
	if o.Edited {
		o.EditedTS = r.m.EditedTS // the "(edited)" label's tooltip: the edit's time
		o.EditedBy = r.editedBy()
	} else if r.m.Stopped { // insertMessageLabelIntoBlocks: "(stopped)" only without "(edited)"
		o.Stopped, o.StoppedBy = true, r.stoppedBy()
	}
	if own && !r.m.Failed {
		o.FileRemoves = r.fileRemovesOpt()
	}
	return o
}

// fileRemovesOpt is Options.FileRemoves for the row's message, rebuilt
// only when the message, its x_files or the gates change: FileGallery
// gives an x only under work_objects_rearrangement, never to a failed
// send (its uploads aren't the viewer's to delete from here).
func (r *row) fileRemovesOpt() string {
	if r.rc.h == nil {
		return ""
	}
	app := r.rc.h.Core()
	if app == nil || app.Experiment(core.ExpWORearrangement) != "on" {
		return ""
	}
	raw, set := app.TeamPref("disable_file_deleting")
	deleting := !set || string(raw) != "true"
	k := fileRemovesKey{blocks: len(r.m.Doc.Blocks), ts: r.m.TS, edited: r.m.EditedTS, xfiles: len(r.m.XFiles), deleting: deleting}
	if len(r.m.Doc.Blocks) > 0 {
		k.first = &r.m.Doc.Blocks[0]
	}
	if r.frKey != k || !r.frSet {
		r.frKey, r.frSet = k, true
		r.frVal = richview.FileRemovesOf(fileRemoves(&r.m, r.rc.selfID, deleting))
	}
	return r.frVal
}

// fileRemovesKey is what fileRemovesOpt's answer depends on.
type fileRemovesKey struct {
	first          *richtext.Block
	blocks, xfiles int
	ts, edited     string
	deleting       bool
}

// fileRemoves is the gallery's removableFileIds (FileGallery's ep, build
// 83aff18a boot-shared) for a message the viewer may delete
// (canDeleteMessageHelper): each file shown that is in x_files
// (getViewerRemovableFileIds) and each canvas or list shared in
// (fileIsSharedNotUploaded) that isn't the message's last content
// (isFileTheLastContent) is taken out of it (false); a file shared in
// that the viewer owns is deleted (true: deletableFileIds,
// DeleteFileDialog) unless the team turned file deleting off (deleting
// false). nil when no file has an x.
func fileRemoves(m *core.Message, self string, deleting bool) map[string]bool {
	var files []*richtext.File
	for i := range m.Doc.Blocks {
		if b := &m.Doc.Blocks[i]; b.Kind == richtext.FileBlock && b.File != nil && b.File.ID != "" {
			files = append(files, b.File)
		}
	}
	if len(files) == 0 {
		return nil
	}
	x := map[string]bool{}
	for _, id := range m.XFiles {
		x[id] = true
	}
	last := func(id string) bool { // isFileTheLastContent
		if strings.TrimSpace(m.Text) != "" || len(m.Blocks) > 0 && string(m.Blocks) != "null" && string(m.Blocks) != "[]" {
			return false
		}
		for _, f := range files {
			if f.ID != id {
				return false
			}
		}
		return true
	}
	out := map[string]bool{}
	for _, f := range files {
		shared := core.IsCanvasFile(f.Type, f.Mode, f.PrettyType) || core.IsListFile(f.Type, f.Mode, f.PrettyType)
		switch {
		case x[f.ID]:
			out[f.ID] = false
		case shared && !last(f.ID):
			out[f.ID] = false
		case !shared && deleting && f.User == self:
			out[f.ID] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// stoppedBy is the name in StoppedLabel's "(stopped by {name})" (J825):
// under agents_streaming_stop_button_fe, when someone other than the
// viewer stopped the stream; "" draws "(stopped)".
func (r *row) stoppedBy() string {
	id := r.m.StoppedBy
	if id == "" || r.rc == nil || r.rc.h == nil || id == r.rc.selfID {
		return ""
	}
	app := r.rc.h.Core()
	if app == nil || app.Experiment("agents_streaming_stop_button_fe") != "on" {
		return ""
	}
	if u, ok := app.User(id); ok && u.Name != "" {
		return u.Name
	}
	return "" // the lookup asked for the member; "names" draws it again
}

// displaysEdited is Slack's shouldDisplayAsEdited (core.Message.DisplaysEdited):
// no "(edited)" on a message with a bot_id. An app's reply that its bot
// edited (Karim, 2026-11-12: an app's thread reply edited by its own bot
// in the same second) shows none.
func displaysEdited(m *core.Message) bool { return m.DisplaysEdited() }

// editedBy is the name EditedLabel's tooltip adds ("{dateTime} by
// {name}"): getMessageLabelValues (boot-shared XSZB) passes
// editedByUserId only for a workflow message (workflow_id), as
// edited.user; the name is getMemberNameById's. "" otherwise, and while
// the member isn't known yet.
func (r *row) editedBy() string {
	id := r.m.EditedBy
	if id == "" || r.m.WorkflowID == "" || r.rc == nil || r.rc.h == nil {
		return ""
	}
	app := r.rc.h.Core()
	if app == nil {
		return ""
	}
	if u, ok := app.User(id); ok && u.Name != "" {
		return u.Name
	}
	return "" // the lookup asked for the member; "names" draws it again
}

// dimPending reports whether a pending row is drawn at .5. Slack's
// placeholder for a message with files (appendPlaceholderMessage, drawn by
// PendingFilesAtom) isn't faded: only the tiles of uploads still in
// flight are (richview), so the row doesn't flash when Slack confirms it.
func (r *row) dimPending() bool {
	if !r.m.Pending {
		return false
	}
	files, _ := docTail(r.m.Doc.Blocks) // not r.hasFiles: setDoc asks before it sets it
	return !files
}

func (r *row) growPills() {
	r.groups = groupReactions(r.groups, r.m.Reactions)
	if r.pillBy == nil {
		if len(r.groups) == 0 {
			r.pills = r.pills[:0]
			return // no reactions: no map (most rows)
		}
		r.pillBy = map[string]*reactPill{}
	}
	r.pills = r.pills[:0]
	for i := range r.groups {
		name := r.groups[i].name
		pl := r.pillBy[name]
		if pl == nil {
			pl = &reactPill{}
			r.pillBy[name] = pl
		}
		pl.r, pl.i = r, i
		r.pills = append(r.pills, pl)
	}
	if len(r.pillBy) > len(r.pills) { // a group went: its pill goes with it
		for name, pl := range r.pillBy {
			if pl.i >= len(r.groups) || r.groups[pl.i].name != name {
				pl.i = -1 // gone: a plugin's stale tree may still call its natives (group)
				delete(r.pillBy, name)
			}
		}
	}
}

func (r *row) resolve(rc *rowCtx) {
	t := tautOf()
	memPatched := t != nil && r.m.User != "" && t.SlicePatched("members")
	// a member view: again every viewRefresh, and at once when taut's
	// views changed since (ViewEpoch: the frame a new value asks for
	// came inside the 250 ms, and quiet frames lay nothing out)
	var ep uint64
	if memPatched {
		ep = t.ViewEpoch()
	}
	if r.uRev == rc.usersRev && r.uRev != 0 && !(memPatched && (rc.now.Sub(r.memAt) >= viewRefresh || r.memEpoch != ep)) {
		return
	}
	r.uRev, r.memAt, r.memEpoch = rc.usersRev, rc.now, ep
	m := &r.m
	if r.needChan {
		doc := m.Doc
		doc.Blocks = fixChannels(rc.h, doc.Blocks)
		r.needChan = blocksNeedChan(doc.Blocks)
		r.rv.Set(doc, r.rvOpts())
		r.blocksOv, r.tailOv = 0, [2]uintptr{}
	} else if m.Edited && m.WorkflowID != "" && m.EditedBy != "" {
		r.rv.SetOptions(r.rvOpts()) // EditedLabel's editor, named once core knows them
	}
	// Slack's sender: a message with a user is that member's (name,
	// picture, badge); m.Name/m.Avatar only name user-less senders
	// (core/sender.go).
	r.name, r.avatar, r.statusURL, r.bot = m.Name, m.Avatar, "", m.IsBot || (m.BotID != "" && m.User == "")
	r.statusText, r.statusName, r.statusExp = "", "", 0
	r.huddle, r.miss = "", core.MemberKnown
	if m.User != "" {
		r.name, r.avatar = "", ""
	}
	coreName := ""
	r.badge, r.extTeam = "", ""
	if rc.h.Core() != nil {
		r.extTeam = rc.h.Core().SenderTeam(m.User, "", nil)
		r.badge = rc.h.Core().SenderBadgeBP(m.User, m.BotID, m.BotProfile)
	} else if r.bot {
		r.badge = core.BadgeApp
	}
	if m.User != "" && rc.list != nil && rc.list.hb != nil {
		rc.list.hb.noteSender(m.User) // the row holds what it resolved: a change to them moves usersRev (hub.readMember)
	}
	if m.User != "" && rc.h.Core() != nil {
		if u, ok := rc.h.Core().User(m.User); ok {
			coreName = u.Name
			if coreName == "" {
				coreName = u.RealName
			}
			if r.name == "" {
				r.name = u.Name
				if r.name == "" {
					r.name = u.RealName
				}
			}
			// Messages & media > Names: "Full & display names"
			// (display_real_names_override) shows people's full names.
			if uipref.Get().DisplayRealNames && !u.IsBot && u.RealName != "" && (m.Name == "" || m.Name == coreName) {
				r.name = u.RealName
			}
			if r.avatar == "" {
				r.avatar = u.Avatar
			}
			r.statusURL = u.StatusEmojiURL
			r.statusText, r.statusName, r.statusExp = statusTipOf(&u)
			// qeNM: in_a_huddle with a channel and an unexpired state.
			if u.Huddle && u.HuddleChannel != "" && u.HuddleExpires > 0 && time.Unix(u.HuddleExpires, 0).After(rc.now) {
				r.huddle = u.HuddleChannel
			}
			if u.IsBot {
				r.bot = true
			}
		} else {
			// the lookup asked for the member: getMemberById's unknown stub
			// (BaseMissingMember's bar, never the id) until users/info
			// answers and "names" resolves the row again, or a member it
			// didn't return
			r.miss = rc.h.Core().MissingMember(m.User)
		}
	}
	// plugins' member patches (patchSlice('members'): Nicknames…), as
	// Slack's sender reads the member from the store; a message's own
	// username (bots) still wins.
	if memPatched && (m.Name == "" || m.Name == coreName) {
		if mf, ok := t.MemberView(m.User); ok {
			if mf.Name != "" {
				r.name, r.miss = mf.Name, core.MemberKnown // a member the plugin's slice has
			}
			if mf.Avatar != "" {
				r.avatar = mf.Avatar
			}
		}
	}
	if m.User == "" {
		// a sender with no member: the bot's state, or BaseMissingMember's
		// bar when nothing names it, never a word (missing_member.go)
		r.miss = userlessMiss(rc.h.Core(), m)
	}
	// getMsgSenderEntity's huddle sender: the status line, no badge, no
	// profile, no custom status (huddle_msg.go)
	r.hmName = false
	if hm, ok := r.huddleInfo(rc); ok && !m.System {
		r.name, r.avatar, r.badge, r.statusURL, r.huddle, r.hmName = hm.status, "", "", "", "", true
	}
}

// huddleInfo is the row's huddle message state (huddle_msg.go), cached
// per message revision and users generation.
func (r *row) huddleInfo(rc *rowCtx) (huddleMsg, bool) {
	if !isHuddleMsg(&r.m) {
		return huddleMsg{}, false
	}
	k := [2]uint64{uint64(r.rev), rc.usersRev}
	if k != r.hmKey || !r.hmOK {
		r.hm, r.hmOK = huddleOf(rc.h.Core(), &r.m)
		r.hmKey = k
	}
	return r.hm, r.hmOK
}

// layout draws the row at full width and returns its size.
func (r *row) layout(gtx layout.Context, rc *rowCtx) layout.Dimensions {
	r.rc = rc
	// Slack's sender reads its member through getMemberById on every
	// render, so the members cache keeps whoever is on screen
	// (store/members.go); the row resolved it earlier and only touches it
	if r.m.User != "" {
		if app := rc.h.Core(); app != nil {
			app.S.TouchMember(r.m.User)
		}
	}
	if rc.parent {
		return slackc.Component(gtx, "ThreadRootGeneric", r, (*row).wrapperProps, (*row).layoutWrapper)
	}
	if rc.thread {
		// Slack's thread pane renders a reply as ThreadReply →
		// ThreadReplyGeneric (modern.vendor), with no MessageWrapper:
		// that's BaseMessageList's alone (boot-shared EXGU), so a patch of
		// it (ShowRealUser's) never reached a thread's replies in Slack
		r.unwrapped(rc)
		return slackc.Component(gtx, "ThreadReplyGeneric", r, (*row).replyProps, (*row).layoutMessage)
	}
	return slackc.Component(gtx, "MessageWrapper", r, (*row).wrapperProps, (*row).layoutWrapper)
}

// unwrapped is what layoutWrapper does ahead of its child, for a row
// drawn with no MessageWrapper (a thread pane's reply): it has no wrapper
// override, and it resolves its sender and custom response.
func (r *row) unwrapped(rc *rowCtx) {
	if r.wrapOv != 0 {
		r.wrapOv, r.wrapMsg = 0, nil
		r.msgOv, r.inMsg = 0, nil // the inner override re-applies over the new base
		r.recompose()
	}
	r.resolve(rc)
	r.customResponse(rc)
}

// ---- props (patched path only) ----

func (r *row) viewContext() string {
	if r.rc.thread {
		return "threads_flexpane"
	}
	return "message_pane"
}

// message is the msg prop of the parts inside Message (ThreadReplyGeneric
// in a thread pane): the message as the wrapper's and Message's (possibly
// overridden) msgs left it. Message's own props take wrapped instead.
//
// It's what the row draws whenever that isn't the source, the plugins'
// view of the message included: a thread reply, drawn with no
// MessageWrapper (and so no wrapper's override), handed its Blocks and
// sender parts the source, and a pass-through Blocks patch (ShowRealUser,
// on by default) drew Censorship's masked words unmasked.
func (r *row) message() slackc.Props {
	if r.wrapOv == 0 && r.msgOv == 0 && !(r.viewed && r.vmsg != nil) {
		p := r.sourceMessage()
		r.msgSent.add(r.srcFP)
		return p
	}
	if r.msg == nil {
		r.msg = slackMessage(&r.m)
		r.msgFP = contentFP(r.msg)
	}
	r.msgSent.add(r.msgFP)
	return r.msg
}

func (r *row) sourceMessage() slackc.Props {
	if r.srcMsg == nil {
		r.srcMsg = slackMessage(&r.src)
		r.srcFP = contentFP(r.srcMsg)
	}
	return r.srcMsg
}

// wrapped is the msg MessageWrapper hands Message and ThreadReplyGeneric:
// the source, or the wrapper's override (ShowRealUser's) as its patch
// passed it to <Original>, the very object, as Slack's MessageWrapper
// renders Message with {...this.props}. Rebuilt from the row's message, it
// lost what Clack doesn't model (a plugin's own fields, a reply_count it
// set, a bot_profile it took out came back). Never the override their own
// patched tree hands back (msgOv), which message() carries for the parts
// inside them. Fed back into their own props, it
// made a loop: after an update the old tree's msg is the row's override
// until JS answers the new props, so the next frame sent JS that old
// revision as the props, its answer was the override again, and while JS
// answered each render before the next frame the root bounced between the
// two revisions every frame. Each bounce rebuilt the row's Block Kit host
// (a press went to buttons the release no longer found: the vote buttons'
// lost clicks), and two panes never drew the new revision in the same
// frame.
func (r *row) wrapped() slackc.Props {
	if r.wrapOv == 0 {
		p := r.sourceMessage()
		r.inSent.add(r.srcFP)
		return p
	}
	r.inSent.add(r.wrapFP)
	return r.wrapMsg
}

func (r *row) wrapperProps() slackc.Props {
	msg := r.sourceMessage()
	r.outSent.add(r.srcFP)
	p := slackc.Props{"$key": r.ts, "msg": msg, "channelId": r.src.Channel, "viewContext": r.viewContext()}
	if r.rc.parent {
		p["isSingleThread"], p["omitGutter"], p["omitSenderAndTimestamp"] = true, false, false
	}
	return r.pane(p)
}

// ownMsg reports whether msg is a msg prop the row hands its components
// (handed back unchanged, before JS answered): one it built, or the
// wrapper's that Message gets.
func (r *row) ownMsg(msg slackc.Props) bool {
	id := propsID(msg)
	return id == 0 || id == propsID(r.srcMsg) || id == propsID(r.msg) || id == propsID(r.wrapMsg)
}

func (r *row) messageProps() slackc.Props {
	return r.pane(slackc.Props{"$key": r.ts, "msg": r.wrapped(), "channelId": r.src.Channel, "viewContext": r.viewContext()})
}

// replyProps are ThreadReplyGeneric's (a reply in the thread pane): what
// Slack's ThreadReply hands it (modern.vendor ThreadReply, build
// 2c0d02ca130f) in the thread flexpane: messageContainerType THREAD
// ("Thread", 8L29 View.Thread), blocks in the "thread" context, a single
// thread, adjacent only under the Clean theme ("light"), its className
// (c-message_kit__message c-message_kit__thread_message, …--pending for
// a send on its way), and its no-op handlers.
func (r *row) replyProps() slackc.Props {
	cls := "c-message_kit__message c-message_kit__thread_message"
	if r.m.Pending {
		cls += " c-message_kit__thread_message--pending"
	}
	msg := r.sourceMessage()
	r.inSent.add(r.srcFP) // ThreadReplyGeneric is the reply's Message: it gets what wrapped would
	return r.pane(slackc.Props{"$key": r.ts, "msg": msg, "parentId": r.src.ThreadTS,
		"isMessagingMaxWidthEnabled": false, "isCompact": false, "isSingleThread": true, "messageContainerType": "Thread",
		"blocksContainerContext": "thread", "adjacent": !r.rc.header && !r.rc.dense, "className": cls,
		"focused": false, "isInView": true, "highlight": r.rc.highlight > 0, "hasContextMenu": true, "renderActionsOffscreen": false,
		"clearHighlight": replyNoop, "onBackgroundClick": replyNoop, "onMediaPlaybackInProgressChanged": replyNoop,
		"groupSenderAndBodyInIndent": false, "showShareButton": true, "hideAgentforceMessageActionButtons": false,
		"useCurrentUserMessageBubble": false, "useStandaloneMessagePresentation": false})
}

// replyNoop is ThreadReply's e_.noop for the handlers its list doesn't
// pass (clearHighlight, onMediaPlaybackInProgressChanged) and stands in
// for onBackgroundClick (its Alt-click Mark unread): one func, so the
// props hash the same each frame.
var replyNoop = func(...any) {}

// backgroundProps are MessageBackground's. None says whether the pointer is
// over the row: Slack's Message passes hover={true} (the row may show a
// hover) and its hovered class is MessageBackground's own state, which a
// patch never sees. The native adds the class itself (msgClass's mods).
// Sent as props, it rendered the row's plugins again for each row the
// pointer crossed.
func (r *row) backgroundProps() slackc.Props {
	cls := "c-message_kit__background c-message_kit__message"
	if r.rc.thread && !r.rc.parent {
		cls += " c-message_kit__thread_message" // ThreadReplyGeneric's className
	}
	return r.pane(slackc.Props{"$key": r.ts, "msg": r.message(), "className": cls, "hover": true,
		"highlight": r.rc.highlight > 0, "isEditing": r.edit != nil, "viewContext": r.viewContext(), "windowId": "main"})
}

func (r *row) gutterProps() slackc.Props {
	p := slackc.Props{"$key": r.ts, "msg": r.message()}
	switch {
	case r.rc.denseChan():
		// Message: under Compact every row's gutter is getCompactGutter
		// (the time; MessageKitGutter shows the compact slot for "dense")
		p["compact"] = slackc.Child("Timestamp", r.compactProps("c-timestamp p-message_pane_message__compact_timestamp"), r.layoutCompactTS)
	case r.rc.header:
		p["light"] = slackc.Child("MessageAvatar", r.avatarSlotProps(), r.layoutMessageAvatar)
	case r.rc.thread:
		p["compact"] = slackc.Child("ThreadCompactGutterGeneric", r.compactProps("p-thread_compact_gutter_generic"), r.layoutCompactTS)
	default:
		p["compact"] = slackc.Child("Timestamp", r.compactProps("c-timestamp p-message_pane_message__compact_timestamp"), r.layoutCompactTS)
	}
	return r.pane(p)
}

// avatarSlotProps are MessageAvatar's. Its child is BaseMessageAvatar,
// whose child is ConnectedBaseAvatar, so context either provides
// (ShowSendingBot's sender) reaches the avatar.
func (r *row) avatarSlotProps() slackc.Props {
	return r.pane(slackc.Props{"$key": r.ts, "msg": r.message(), "userId": r.m.User, "botId": r.m.BotID,
		"children": []any{slackc.Child("BaseMessageAvatar", r.baseAvatarProps(), r.layoutBaseMessageAvatar)}})
}

func (r *row) baseAvatarProps() slackc.Props {
	p := slackc.Props{"$key": r.ts, "msg": r.message(), "userId": r.m.User, "showCard": true, "isMpdm": false, "isAppOrBotJoiner": false,
		"children": []any{slackc.ChildBox("ConnectedBaseAvatar", r.avatarProps(), r.layoutAvatar)}}
	if r.m.BotID != "" {
		p["botId"] = r.m.BotID
	}
	return r.pane(p)
}

// compactProps are the compact gutter time's. It is always rendered, as in
// Slack, whose CSS hides it until the row is hovered (compactVisible).
func (r *row) compactProps(cls string) slackc.Props {
	return r.pane(slackc.Props{"$key": r.ts, "className": cls, "timestamp": r.m.TS, "clickable": true, "visible": true, "msg": r.message()})
}

// compactVisible: the gutter's time shows on a grouped row while it's
// hovered (.p-message_pane_message__compact_timestamp--adjacent is
// opacity 0 until .c-message_kit__hover--hovered); under Compact a row
// that starts a group always shows it.
func (r *row) compactVisible() bool {
	return r.rc.hovered || (r.rc.denseChan() && r.rc.header)
}

func (r *row) avatarProps() slackc.Props {
	p := slackc.Props{"$key": r.ts, "userId": r.m.User, "size": mt.avatar, "className": "c-message_kit__avatar",
		"isInteractive": true, "showCard": true, "messageTs": r.m.TS, "channelId": r.m.Channel}
	if r.m.BotID != "" {
		p["botId"] = r.m.BotID
		if r.m.Avatar != "" {
			p["botProfile"] = slackc.Props{"id": r.m.BotID, "name": r.m.Name, "icons": slackc.Props{"image_36": r.m.Avatar, "image_48": r.m.Avatar, "image_72": r.m.Avatar}}
		}
	}
	return r.pane(p)
}

func (r *row) preambleProps() slackc.Props {
	if r.rc.denseChan() { // getCompactMessageBody: the sender only, the time is the gutter's
		return r.pane(slackc.Props{"$key": r.ts, "msg": r.message(), "shouldRender": true, "children": []any{
			slackc.Child("MessageSender", r.senderProps(), r.layoutSender),
		}})
	}
	return r.pane(slackc.Props{"$key": r.ts, "msg": r.message(), "shouldRender": true, "children": []any{
		slackc.Child("MessageSender", r.senderProps(), r.layoutSender),
		slackc.Child("Timestamp", r.timestampProps(), r.layoutPreambleTimestamp),
	}})
}

// layoutPreambleTimestamp is the Timestamp slot of a patched
// BaseBroadcastPreamble: the plugin's tree lays the slots out inline, so the
// slot keeps nameLine's gap after the sender itself.
func (r *row) layoutPreambleTimestamp(gtx layout.Context, p slackc.Props) layout.Dimensions {
	gap := dp(gtx, mt.tsGap)
	g := gtx
	g.Constraints.Min.X = 0
	g.Constraints.Max.X = max(0, gtx.Constraints.Max.X-gap)
	t := op.Offset(image.Pt(gap, 0)).Push(gtx.Ops)
	d := r.layoutTimestamp(g, p)
	t.Pop()
	if d.Size.X == 0 {
		return d
	}
	d.Size.X += gap
	return d
}

func (r *row) threadSenderProps() slackc.Props {
	return r.pane(slackc.Props{"$key": r.ts, "msg": r.message(), "adjacent": false, "visible": true, "omitTimestamp": false,
		"omitLinebreak": false, "keepSenderAccessible": false, "timestampLabel": clock(tsTime(r.m.TS))})
}

func (r *row) senderProps() slackc.Props {
	return r.pane(slackc.Props{"$key": r.ts, "msg": r.message(), "isInteractive": true, "visible": true, "viewContext": r.viewContext()})
}

// baseSenderProps are the connected MessageSender's (JA+h) props for
// BaseMessageSender, the ones plugins patching it read: the sender's name
// (a user-less bot's username override first: xbeB), its member and bot,
// the bot_profile, and memberIsHuman (false for an app's or a user-less
// sender: the APP label's rule; a username or icons override is never a
// person's).
func (r *row) baseSenderProps() slackc.Props {
	p := slackc.Props{"$key": r.ts, "className": "c-message__sender c-message_kit__sender", "isInteractive": true, "msg": r.message(),
		"name": r.m.Name, "memberIsHuman": r.badge == ""}
	if r.extTeam != "" {
		p["memberIsExternal"], p["memberTeamId"] = true, r.extTeam
	}
	if r.m.User != "" {
		p["userId"] = r.m.User
	}
	if bot := r.senderBot(false); bot != "" {
		p["botId"] = bot
	}
	if bp := r.m.BotProfile; bp != nil {
		prof := slackc.Props{"id": bp.ID, "name": bp.Name}
		if bp.AppID != "" {
			prof["app_id"] = bp.AppID
		}
		if bp.UserID != "" {
			prof["user_id"] = bp.UserID
		}
		p["botProfile"] = prof
	}
	return r.pane(p)
}

func (r *row) timestampProps() slackc.Props {
	return r.pane(slackc.Props{"$key": r.ts, "timestamp": r.m.TS, "clickable": true, "visible": true, "className": "c-timestamp"})
}

// bodyMessage is the msg of the parts inside MessageText: its override,
// or the row's.
func (r *row) bodyMessage() slackc.Props {
	if r.textOv != nil {
		r.bodySent.add(r.textFP)
		return r.textOv
	}
	p := r.message()
	if propsID(p) == propsID(r.srcMsg) {
		r.bodySent.add(r.srcFP)
	} else {
		r.bodySent.add(r.msgFP)
	}
	return p
}

func (r *row) blocksProps() slackc.Props {
	return r.pane(slackc.Props{"$key": r.ts, "msg": r.bodyMessage(), "blocksContainerContext": "message", "inline": false, "streaming": false})
}

func (r *row) textProps() slackc.Props {
	return r.pane(slackc.Props{"$key": r.ts, "msg": r.message(), "isThreadRoot": r.rc.parent, "isSystemMessageRow": r.m.System,
		"inline": false, "viewContext": r.viewContext()})
}

func (r *row) hiddenTextProps() slackc.Props {
	return r.pane(slackc.Props{"$key": r.ts, "msg": r.message()})
}

func (r *row) tailProps() slackc.Props {
	return r.pane(slackc.Props{"$key": r.ts, "msg": r.bodyMessage(), "blocksContainerContext": "message", "viewContext": r.viewContext()})
}

func (r *row) repliesProps() slackc.Props {
	return r.pane(slackc.Props{"$key": r.ts, "msg": r.message(), "channelId": r.src.Channel, "messageContainerType": "message", "unreadThreadsCount": 0})
}

func (av *replyAv) props() slackc.Props {
	r := av.r
	return r.pane(slackc.Props{"$key": r.ts + "/" + av.id, "userId": av.id, "channelId": r.src.Channel, "threadTs": r.src.TS})
}

func (cc *chanCard) props() slackc.Props {
	r := cc.r
	return r.pane(slackc.Props{"$key": r.ts + "/" + cc.id, "channelId": cc.id, "borderless": false, "joinableFromChannelId": r.src.Channel})
}

func (r *row) reactionBarProps() slackc.Props {
	m := &r.m
	kids := make([]any, 0, len(r.groups)+1)
	for i := range r.groups {
		pl := r.pills[i]
		kids = append(kids, slackc.Child("Reaction", pl.props(), pl.layout))
	}
	can := r.canReact()
	if can { // addReactionButton "right" with canReact
		kids = append(kids, slackc.Child("ReactionAddButton", r.addButtonProps(), r.layoutAddButton))
	}
	return r.pane(slackc.Props{"$key": r.ts, "reactionKey": reactionKey(m), "reactions": slackReactions(m.Reactions),
		"currentUser": r.rc.selfID, "channelId": m.Channel, "className": "c-message_kit__reaction_bar c-reaction_bar",
		"canReact": can, "children": kids})
}

// canReact is ReactionBar's canReact: canAddReaction for the message
// (core.CanAddReaction).
func (r *row) canReact() bool {
	if r.rc == nil || r.rc.h == nil || r.rc.h.Core() == nil {
		return true
	}
	return r.rc.h.Core().CanAddReaction(&r.src)
}

func (r *row) addButtonProps() slackc.Props {
	return r.pane(slackc.Props{"$key": r.ts, "channelId": r.m.Channel, "shouldShowReacjiTriggers": false})
}

// props are Reaction's: ReactionBar hands each one its group's name,
// count, users and reactions (getReactionGroups).
// group is the pill's reaction group, nil once its group went: a plugin's
// ReactionBar tree from before the change may still call the dropped
// pill's natives, which then draw nothing.
func (pl *reactPill) group() *reactGroup {
	if pl.r == nil || pl.i < 0 || pl.i >= len(pl.r.groups) {
		return nil
	}
	return &pl.r.groups[pl.i]
}

func (pl *reactPill) props() slackc.Props {
	r := pl.r
	g := pl.group()
	if g == nil {
		return slackc.Props{}
	}
	rs := make([]any, len(g.idx))
	for k, i := range g.idx {
		rs[k] = slackReaction(&r.m.Reactions[i])
	}
	p := slackc.Props{"name": g.name, "count": g.count, "users": strList(groupUsers(r.m.Reactions, g)), "reactions": rs}
	p["$key"] = r.ts + ":" + g.name
	// handed back with a plugin's <Original {...props}>: what it changed is
	// measured against what it was given, not against a newer group
	p[reactSourceProp] = slackc.Props{"count": g.count, "users": p["users"]}
	p["currentUser"], p["reactionKey"], p["canReact"] = r.rc.selfID, reactionKey(&r.m), !r.reactOff
	// the pill button renders inside Reaction's React tree, so context a
	// Reaction patch provides (WhoReacted's reactors) reaches the button
	// its native draws the pill's box (fill, ring) itself: a rule a
	// plugin's className brings is painted once, round (slackc.ChildBox)
	p["children"] = []any{slackc.ChildBox("UnstyledButton", pl.buttonProps(), pl.layoutButton)}
	return pl.r.pane(p)
}

// buttonProps are the pill's UnstyledButton: Reaction's children are the
// group's emoji (the first ten), "…" past ten, and the count.
func (pl *reactPill) buttonProps() slackc.Props {
	r := pl.r
	g := pl.group()
	if g == nil {
		return slackc.Props{}
	}
	cls := "c-button-unstyled c-reaction"
	self := pl.reacted()
	if self {
		cls += " c-reaction--reacted"
	}
	kids := make([]any, 0, min(len(g.idx), reactEmojiMax)+2)
	for _, i := range g.idx[:min(len(g.idx), reactEmojiMax)] {
		kids = append(kids, slackc.Child("Emoji", slackc.Props{"emoji": r.m.Reactions[i].Name, "size": mt.reactEmoji}, pl.layoutEmoji))
	}
	if len(g.idx) > reactEmojiMax {
		kids = append(kids, slackc.Child("ReactionTruncation", slackc.Props{"data-qa": "reaction-truncation", "className": "c-reaction__truncation"}, pl.layoutTruncation))
	}
	kids = append(kids, slackc.Child("ReactionCount", slackc.Props{"count": g.count}, pl.layoutCount))
	return pl.r.pane(slackc.Props{"$key": r.ts + ":" + g.name, "data-qa": "reactji", "className": cls, "aria-pressed": self,
		"aria-label": reactionAria(&core.Reaction{Name: g.name, Count: g.count}), "children": kids})
}

// reactEmojiMax is how many of a group's emoji Reaction draws before its
// "…" (9FoR: d.length > 10).
const reactEmojiMax = 10

// ---- natives ----

// layoutWrapper is MessageWrapper / ThreadRootGeneric: a plugin's msg
// (ShowRealUser) replaces the sender, avatar, badge and blocks drawn.
func (r *row) layoutWrapper(gtx layout.Context, p slackc.Props) layout.Dimensions {
	rc := r.rc
	if msg := p.Map("msg"); propsID(msg) != r.wrapOv {
		r.wrapOv = propsID(msg)
		if r.wrapOv == propsID(r.srcMsg) { // our own props, before JS answered
			r.wrapOv = 0
		}
		r.wrapMsg, r.wrapFP = nil, 0
		if r.wrapOv != 0 {
			r.wrapMsg, r.wrapFP = msg, contentFP(msg) // what Message gets (wrapped)
		}
		r.msgOv, r.inMsg = 0, nil // the inner override re-applies over the new base
		r.recompose()
	}
	r.resolve(rc)
	r.customResponse(rc)
	switch {
	case rc.parent:
		return r.layoutMessage(gtx, nil)
	case rc.thread:
		return slackc.Component(gtx, "ThreadReplyGeneric", r, (*row).replyProps, (*row).layoutMessage)
	}
	return slackc.Component(gtx, "Message", r, (*row).messageProps, (*row).layoutMessage)
}

// layoutMessage is Message (a reply in a thread pane: ThreadReplyGeneric):
// a plugin's msg replaces what the row draws, like MessageWrapper's.
func (r *row) layoutMessage(gtx layout.Context, p slackc.Props) layout.Dimensions {
	rc := r.rc
	if p != nil || r.msgOv != 0 {
		msg := p.Map("msg")
		id := propsID(msg)
		if r.ownMsg(msg) {
			id = 0
		}
		if id != r.msgOv {
			r.msgOv, r.inMsg = id, nil
			if id != 0 {
				r.inMsg, r.inFP = msg, contentFP(msg)
			}
			r.recompose() // its msg, else the wrapper's, over the base
			r.resolve(rc)
		}
	}
	// MessageBackground wraps every row (Message's first child, b5pm), so
	// a tombstone and a canvas comment root get its fill too: the hover and
	// the jump highlight
	if r.m.Tombstone {
		return r.withRowFill(gtx, rc, func(gtx layout.Context) layout.Dimensions { return r.tombstoneLayout(gtx, rc) })
	}
	if rc.parent && rc.thread && r.m.IsCommentRoot() { // ThreadRootCanvas (thread_comment.go)
		return r.withRowFill(gtx, rc, func(gtx layout.Context) layout.Dimensions { return r.commentRootLayout(gtx, rc) })
	}
	if r.m.System && (!rc.parent || huddleSubtype(r.m.Subtype)) && !r.hiddenSystem(rc) {
		// ThreadRootGeneric draws a huddle root as a redesigned system
		// message too (huddle_msg.go)
		return r.systemLayout(gtx, rc)
	}
	return slackc.Component(gtx, "MessageBackground", r, (*row).backgroundProps, (*row).layoutBackground)
}

// layoutBackground is MessageBackground: the hover/pinned/editing/highlight
// fill under the labels and the gutter.
func (r *row) layoutBackground(gtx layout.Context, p slackc.Props) layout.Dimensions {
	rc := r.rc
	c := rc.c
	m := &r.m
	w := gtx.Constraints.Max.X
	cx := dp(gtx, rc.contentX())
	padTop := mt.padTop
	if rc.parent {
		padTop = 20
	}
	var mods uint64
	if rc.hovered {
		mods |= 1
	}
	if rc.thread {
		mods |= 2
		if rc.parent {
			mods |= 4
		}
	}
	if m.SlackbotCustomResponse() {
		mods |= 8
	}
	st := msgClass.EnterClass(gtx, hoverState(rc.hovered), mods, slackc.ExtraClass(p))
	defer st.Leave()
	if st.Hidden() {
		r.height = 0
		return layout.Dimensions{}
	}

	// The background first (the content's see-through fills blend over it:
	// prepareUnder), then the content, recorded: the fill depends on its
	// height. MessageLabels (boot-shared meLQ) draws one primary label:
	// ephemeral, then a broadcast, then pinned, then Later (a saved message
	// that isn't completed or archived, actions_rules.go laterLabelFor),
	// then a custom response.
	eph := ephemeral(rc, m)
	broadcast := rc.thread && !rc.parent && m.Broadcast
	ll, later := laterLabel{}, false
	if !eph && !broadcast && !m.Pinned {
		ll, later = laterLabelFor(rc.h.Core(), m, rc.now)
	}
	bg := c.Bg
	bg.A = 0
	switch {
	case r.edit != nil:
		bg = c.Editing
	case rc.activeThread: // .p-message_pane_message__active_thread, after the hover and label rules
		bg = c.ActiveThread
	// c-message_kit__background--labels: any primary label but ephemeral
	// and custom_response (which have their own) tints the row
	case (m.Pinned || broadcast) && rc.hovered:
		bg = c.PinnedHover
	case m.Pinned || broadcast:
		bg = c.Pinned
	// --labels--custom_response, --labels--later and --labels--later_todo
	// {background:#1d9bd11a} come after --hovered in Slack's stylesheet,
	// so the tint stays under the pointer
	case m.SlackbotCustomResponse() && !eph, later:
		bg = c.CustomTint
	case rc.hovered, eph: // ephemeral: rgba(29,28,29,.04) (c-message_kit__background--labels--ephemeral)
		bg = c.Hover
	}
	bg = st.Background(bg)
	r.prepareUnder(bg)

	rec := op.Record(gtx.Ops)
	var opac paint.OpacityStack
	dim := r.dimPending()
	if dim {
		opac = paint.PushOpacity(gtx.Ops, 0.5)
	}
	y := dp(gtx, padTop) - dp(gtx, 4)

	// Message (the channel row), ThreadRoot and ThreadReplyGeneric all wrap
	// the row in MessageLabels, so the thread pane shows pinned labels too;
	// only ThreadReplyGeneric passes showBroadcast. A custom response gets
	// no label line ("custom_response" === primaryLabelType renders none),
	// only the row's tint.
	switch {
	case eph:
		y += r.labelLine(gtx, rc, cx, y, "eye", "Only visible to you")
	case broadcast:
		y += r.broadcastLabel(gtx, rc, y)
	case m.Pinned:
		y += r.labelRuns(gtx, rc, y, "pin", r.pinnedRuns(gtx, rc, nil)...)
	default:
		if later {
			y += r.laterLabelLine(gtx, rc, y, ll)
		}
	}
	r.col = image.Pt(cx, y)
	g := at(gtx, 0, y, func(gtx layout.Context) layout.Dimensions {
		return slackc.Component(gtx, "ProgressiveDisclosureSuccessCoachmarkWrapper", r, (*row).coachmarkProps, (*row).layoutCoachmark)
	})
	y += g.Size.Y
	if dim {
		opac.Pop()
	}
	content := rec.Stop()

	h := y + dp(gtx, mt.padBottom) - dp(gtx, 8)
	if rc.header && !rc.noAvatar() {
		if mh := dp(gtx, padTop) + dp(gtx, mt.avatar) + dp(gtx, mt.padBottom); h < mh {
			h = mh
		}
	}
	size := image.Pt(w, h)
	r.height, r.bgDrawn = h, bg
	if st.Active() {
		return st.Wrap(gtx, func(gtx layout.Context) layout.Dimensions { return r.paintBackground(gtx, content, size, bg) })
	}
	return r.paintBackground(gtx, content, size, bg)
}

func (r *row) paintBackground(gtx layout.Context, content op.CallOp, size image.Point, bg color.NRGBA) layout.Dimensions {
	r.paintRowFill(gtx, size, bg)
	content.Add(gtx.Ops)
	return layout.Dimensions{Size: size}
}

// paintRowFill is MessageBackground's fill over a row of size: its own
// background bg (transparent for none), the jump highlight over it
// (c-message_kit__background--highlight: CSS animates the row's background
// to #f2c74433 and back, so each frame is the sRGB mix of the two, painted
// solid: Gio's linear-light blend of a scaled alpha drifts from it
// mid-fade, most on dark rows), then thread find's flash. Every row layout
// paints it, whatever it draws on top (a message, a tombstone, a system
// message, a huddle or canvas comment root).
func (r *row) paintRowFill(gtx layout.Context, size image.Point, bg color.NRGBA) {
	r.hlDrawn = r.rc.highlight
	if bg.A > 0 || r.rc.highlight > 0 {
		fill(gtx.Ops, image.Rectangle{Max: size}, r.fillOf(bg))
	}
	if fl := r.rc.findFlash; fl > 0 {
		f := r.rc.c.ActiveThread
		f.A = uint8(float32(f.A) * fl)
		fill(gtx.Ops, image.Rectangle{Max: size}, f)
	}
}

// fillOf is the opaque fill paintRowFill paints for the row's own
// background bg: bg (the pane when transparent), mixed with the jump
// highlight in sRGB.
func (r *row) fillOf(bg color.NRGBA) color.NRGBA {
	c := r.rc.c
	under := c.Bg
	switch {
	case bg.A == 255:
		under = bg
	case bg.A > 0:
		under = richview.Over(bg, c.Bg)
	}
	if hl := r.rc.highlight; hl > 0 {
		return srgbMix(under, c.Highlight, hl)
	}
	return under
}

// prepareUnder notes the fill the row paints this frame under its content
// (fillOf) before the content is laid out, so its see-through fills (code
// and mentions in the body, reaction pills, badges) blend over it: Slack's
// rgba fills show the row's background through them.
func (r *row) prepareUnder(bg color.NRGBA) {
	r.under = r.fillOf(bg)
	if r.rv != nil {
		u := r.under
		if u == r.rc.c.Bg {
			u = color.NRGBA{} // the pane: the palette's own blend
		}
		r.rv.SetUnder(u)
	}
}

// withRowFill lays out f, a row layout that paints no background of its
// own, over the row's fill (paintRowFill): the hover, then the highlight.
func (r *row) withRowFill(gtx layout.Context, rc *rowCtx, f layout.Widget) layout.Dimensions {
	var bg color.NRGBA
	if rc.hovered {
		bg = rc.c.Hover
	}
	r.prepareUnder(bg)
	rec := op.Record(gtx.Ops)
	d := f(gtx)
	call := rec.Stop()
	r.paintRowFill(gtx, d.Size, bg)
	call.Add(gtx.Ops)
	return d
}

// seeFill is fill x (one of c's, pre-blended over the pane) with raw, the
// rgba it's blended from (c.raw; zero for an opaque one), over the row's
// fill instead, when the row has one of its own (its hover, its jump
// highlight): Slack's rgba reaction pills and badges show the row's
// background through them.
func (r *row) seeFill(c *colors, x, raw color.NRGBA) color.NRGBA {
	if r.under.A != 255 || r.under == c.Bg || raw.A == 0 {
		return x
	}
	return richview.Over(raw, r.under)
}

// srgbMix is a and b mixed in sRGB, t of b (opaque).
func srgbMix(a, b color.NRGBA, t float32) color.NRGBA {
	m := func(x, y uint8) uint8 { return uint8(float32(x)*(1-t) + float32(y)*t + 0.5) }
	return color.NRGBA{R: m(a.R, b.R), G: m(a.G, b.G), B: m(a.B, b.B), A: 255}
}

// layoutGutter is the gutter memo (filter-matched by its source marker
// c-message_kit__gutter__left): the avatar column, from its light/compact
// slots, and the body column.
func (r *row) layoutGutter(gtx layout.Context, p slackc.Props) layout.Dimensions {
	w := gtx.Constraints.Max.X
	padX := dp(gtx, r.rc.padX())
	cx := dp(gtx, r.rc.contentX())
	// The column's right edge: the gutter's right padding less
	// gutter__right's -8px margin plus its padding-right (8 in a channel:
	// w-20; 0 in a thread, padding-right 24: w-16).
	cw := w - cx - padX
	if r.rc.thread {
		cw = w - cx - dp(gtx, 16)
	}
	cw -= r.rc.actionsPad(gtx)
	if cw < dp(gtx, 80) {
		cw = dp(gtx, 80)
	}
	gs := gutterClass.Enter(gtx, 0, 0)
	defer gs.Leave()
	if gs.Hidden() {
		return layout.Dimensions{}
	}
	// Compact in a thread: MessageKitGutter has no compact slot there, so
	// only gutter__right
	noLeft := r.rc.dense && r.rc.thread
	lw := dp(gtx, mt.avatar)
	if r.rc.denseChan() {
		lw = dp(gtx, mt.denseTS)
	}
	left := gutterLeftClass.Enter(gtx, 0, 0)
	if !left.Hidden() && !noLeft {
		at(gtx, padX, 0, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(lw, 1<<20)}
			if left.Active() {
				return left.Wrap(gtx, func(gtx layout.Context) layout.Dimensions { return r.layoutGutterLeft(gtx, p) })
			}
			return r.layoutGutterLeft(gtx, p)
		})
	}
	left.Leave()
	right := gutterRightClass.Enter(gtx, 0, 0)
	defer right.Leave()
	if right.Hidden() {
		return layout.Dimensions{}
	}
	d := at(gtx, cx, 0, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Constraints{Max: image.Pt(cw, 1<<20)}
		if right.Active() {
			return right.Wrap(gtx, func(gtx layout.Context) layout.Dimensions { return r.layoutColumn(gtx) })
		}
		return r.layoutColumn(gtx)
	})
	return layout.Dimensions{Size: image.Pt(w, d.Size.Y)}
}

func (r *row) layoutGutterLeft(gtx layout.Context, p slackc.Props) layout.Dimensions {
	if r.rc.header && !r.rc.denseChan() {
		return at(gtx, 0, dp(gtx, 4), func(gtx layout.Context) layout.Dimensions {
			if e, ok := p.Elem("light"); ok {
				return slackc.LayoutElement(gtx, e)
			}
			return slackc.Component(gtx, "MessageAvatar", r, (*row).avatarSlotProps, (*row).layoutMessageAvatar)
		})
	}
	if e, ok := p.Elem("compact"); ok {
		return slackc.LayoutElement(gtx, e)
	}
	return r.layoutCompactTS(gtx, nil)
}

// layoutMessageAvatar is MessageAvatar around BaseMessageAvatar (its
// child, rendered in its tree when patched).
func (r *row) layoutMessageAvatar(gtx layout.Context, p slackc.Props) layout.Dimensions {
	if e, ok := slackc.PropChildren(p); ok {
		return slackc.LayoutElement(gtx, e)
	}
	return slackc.Component(gtx, "BaseMessageAvatar", r, (*row).baseAvatarProps, (*row).layoutBaseMessageAvatar)
}

// layoutBaseMessageAvatar is BaseMessageAvatar around ConnectedBaseAvatar.
// A redesigned system message reaches it only from a hidden sender
// (hiddenSystem): BaseMessageAvatar (Pgsp) draws the system glyph for the
// subtype before it looks at the sender, so the row keeps its glyph over
// HiddenMessageBody.
func (r *row) layoutBaseMessageAvatar(gtx layout.Context, p slackc.Props) layout.Dimensions {
	if e, ok := slackc.PropChildren(p); ok {
		return slackc.LayoutElement(gtx, e)
	}
	if r.m.System {
		return r.systemGlyph(gtx, r.rc, 0)
	}
	// the avatar paints its own box (ComponentBox, ChildBox): painted by
	// the "@" box too, a rule's background was a square behind it
	return slackc.ComponentBox(gtx, "ConnectedBaseAvatar", r, (*row).avatarProps, (*row).layoutAvatar)
}

// layoutAvatar is the row's ConnectedBaseAvatar (className
// c-message_kit__avatar); a plugin may change userId/botId/size.
func (r *row) layoutAvatar(gtx layout.Context, p slackc.Props) layout.Dimensions {
	rc := r.rc
	s := dp(gtx, mt.avatar)
	url := r.avatar
	if p != nil {
		s = dp(gtx, float32(p.IntOr("size", int(mt.avatar))))
		url = avatarURL(rc.h, p, r.m.User, url)
	}
	if r.custom { // BaseMessageAvatar: the TeamIcon, no profile card
		return r.layoutTeamAvatar(gtx, p, s)
	}
	if r.hmName { // BaseMessageAvatar: HuddleMsgAvatar, no profile card
		return r.layoutHuddleAvatar(gtx, rc, s)
	}
	st := avatarClass.EnterClass(gtx, btnState(gtx, &r.avatarBtn), 0, slackc.ExtraClass(p))
	defer st.Leave()
	if st.Hidden() {
		return layout.Dimensions{}
	}
	// Slack's avatar is the element's picture, so a background-image rule
	// (CustomSlackbot's custom-response avatar) replaces it.
	url = st.BackgroundImage(url)
	r.avDrawn = url
	if a := rc.h.Core(); a != nil {
		r.avDrawn = a.AvatarAt(url, s) // the image for the device pixels drawAvatar draws (the 72px one while it loads)
	}
	// Clicked before Layout: Clickable.Layout consumes pending clicks.
	if ctxclick.Clicked(gtx, &r.avatarBtn) {
		r.openSender(rc)
	}
	size := image.Pt(s, s)
	gtx.Constraints = layout.Exact(size)
	var d layout.Dimensions
	if st.Active() {
		d = st.WrapPicture(gtx, avatarRadiusDp(gtx, s), func(gtx layout.Context) layout.Dimensions { return r.avatarButton(gtx, url, size) })
	} else {
		d = r.avatarButton(gtx, url, size)
	}
	r.teamBadge.OnAvatar(gtx, rc.h, rc.th, r.avatarTeam(p), s, rc.c.Bg)
	return d
}

// avatarTeam is the organization on the avatar's corner: the sender's, or
// the member's a plugin's props name instead.
func (r *row) avatarTeam(p slackc.Props) string {
	a := r.rc.h.Core()
	if a == nil || p.Has("showBadge") && !p.Bool("showBadge") {
		return ""
	}
	if id := p.StrOr("userId", r.m.User); id != r.m.User {
		return a.SenderTeam(id, "", nil)
	}
	if r.m.User == "" { // a bot alone: its team can arrive at any time
		return a.SenderTeam("", r.m.BotID, r.m.BotProfile)
	}
	return r.extTeam
}

func (r *row) avatarButton(gtx layout.Context, url string, size image.Point) layout.Dimensions {
	r.memberMenuOn(gtx, &r.avatarCtx)
	r.avHidden = r.rc.hiddenUser
	d := r.avatarBtn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		if r.avHidden { // BaseAvatar's isUserHidden: HiddenUserAvatar (hidden_msg.go)
			drawHiddenAvatar(gtx, image.Rectangle{Max: size}, r.rc.c)
		} else {
			drawAvatar(gtx, r.rc.h, url, image.Rectangle{Max: size}, r.rc.c)
		}
		return layout.Dimensions{Size: size}
	})
	contextArea(gtx, &r.avatarCtx, d.Size)
	r.avatarHov.LayoutBotFn(gtx, r.hoverUser(), r.askedBotFn(), d.Size)
	return d
}

// ctxTag is a right-click (context menu) event target.
type ctxTag struct{ _ byte }

// memberMenuOn opens Slack's member context menu (popups.NewMemberMenu,
// which plugins like Nicknames extend) when tag got a right-click (or a
// macOS Ctrl+click), and tells the list the press is taken so it doesn't
// open the message's menu as well.
func (r *row) memberMenuOn(gtx layout.Context, tag *ctxTag) {
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Press})
		if !ok {
			return
		}
		if e, ok := ev.(pointer.Event); ok && ctxclick.Press(e) && r.m.User != "" {
			h := r.rc.h
			if l := r.rc.list; l != nil {
				l.ctx.taken = true
			}
			h.ShowOverlay(popups.NewMemberMenu(h, r.rc.origin(image.Pt(int(e.Position.X), int(e.Position.Y))), r.m.User))
		}
	}
}

// contextArea registers tag for presses over size, passing them through
// to the button underneath.
func contextArea(gtx layout.Context, tag *ctxTag, size image.Point) {
	defer clip.Rect(image.Rectangle{Max: size}).Push(gtx.Ops).Pop()
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, tag)
}

// layoutCompactTS is the grouped row's hover time ("3:04"), right-aligned
// in the avatar column: the gutter's compact slot.
func (r *row) layoutCompactTS(gtx layout.Context, p slackc.Props) layout.Dimensions {
	rc := r.rc
	box := image.Pt(dp(gtx, mt.avatar), dp(gtx, 22))
	if rc.denseChan() {
		box.X = dp(gtx, mt.denseTS)
	}
	if !r.compactVisible() || p.Has("visible") && !p.Bool("visible") {
		r.compactTip.skip()
		return layout.Dimensions{Size: box}
	}
	def := compactTSClass
	if rc.thread {
		def = threadCompactTSClass
	}
	st := def.Enter(gtx, hoverState(rc.hovered), 0)
	defer st.Leave()
	if st.Hidden() {
		r.compactTip.skip()
		return layout.Dimensions{Size: box}
	}
	// getCompactGutter: renderTimestamp({meridiem: !(adjacent && light)}):
	// "3:04" on a grouped Clean row, "3:04 PM" under Compact
	ts := shortClock(tsTime(r.m.TS))
	if rc.denseChan() {
		ts = clock(tsTime(r.m.TS))
	}
	s := textStyle{size: float32(st.FontSize(12)), col: st.Color(rc.c.Text2), lineH: 22}
	sz := measure(gtx, rc.th, s, ts)
	// The 12px time is inline in a 15px/22px line (the timestamp div
	// inherits .c-message_kit__message's font, margin -4px 0 puts its line
	// where the body's is), so it sits on the body's baseline: the 15px
	// strut's, not a 12px line's.
	rec := op.Record(gtx.Ops)
	d := at(gtx, 0, 0, func(gtx layout.Context) layout.Dimensions {
		if st.Active() {
			return st.Wrap(gtx, func(gtx layout.Context) layout.Dimensions { return decoLabel(gtx, rc.th, st, s, ts) })
		}
		return label(gtx, rc.th, s, ts)
	})
	call := rec.Stop()
	dy := strutBaseline(gtx) - (d.Size.Y - d.Baseline)
	t := op.Offset(image.Pt(box.X-sz.X, dy)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	r.compactTip.layout(gtx, r, d, s.col)
	t.Pop()
	r.compactBL = dy + d.Size.Y - d.Baseline
	return layout.Dimensions{Size: box}
}

// strutBaseline is the baseline of a 15px/22px line (the message font)
// from its top.
func strutBaseline(gtx layout.Context) int { return cssBaseline(gtx, 15, 22) }

// layoutColumn is the gutter's right side: name line, body, reactions,
// thread bar. Returns its height.
func (r *row) layoutColumn(gtx layout.Context) layout.Dimensions {
	rc := r.rc
	m := &r.m
	if rc.hiddenUser && r.edit == nil {
		// a hidden sender (hidden_msg.go): HiddenMessageBody, or the
		// message shown anyway under "Name hidden"
		defer r.hideSender(rc)()
		if !rc.unhidden {
			return r.hiddenColumn(gtx)
		}
	}
	cw := gtx.Constraints.Max.X
	y := 0
	broadcast := m.Broadcast && !rc.thread && m.ThreadTS != "" && m.ThreadTS != m.TS
	// Compact: the sender recorded, put on the body's first line once the
	// body is laid out (inline), its x and baseline
	var name op.CallOp
	nameX, nameTop, inline := 0, 0, false
	r.nameX = 0
	lead := 0
	if rc.header {
		var d layout.Dimensions
		// The sender line is the column's first 15px/22px line (inline in
		// .c-message_kit__gutter__right, 4px below the row top), the body's
		// first line right under it: baselines at 4+16.8 and 26+16.8.
		switch {
		case rc.thread:
			d = slackc.Component(gtx, "ThreadSenderAndTimestampGeneric", r, (*row).threadSenderProps, (*row).layoutThreadSender)
			r.nameBL = d.Size.Y - d.Baseline
			y += max(d.Size.Y, dp(gtx, mt.nameLine))
		case rc.dense:
			// getCompactMessageBody: inside .c-message_kit__indent,
			// BaseBroadcastPreamble {the sender (margin-left -8px), a
			// no-break space}, then the text inline (CompactBlocks)
			rec := op.Record(gtx.Ops)
			d = slackc.Component(gtx, "BaseBroadcastPreamble", r, (*row).preambleProps, (*row).layoutPreamble)
			name = rec.Stop()
			nameX = -dp(gtx, mt.indent)
			r.nameX = nameX
			nameTop = d.Size.Y - d.Baseline
			r.nameBL = nameTop
			after := nameX + d.Size.X + nbspWidth(gtx, rc.th)
			switch {
			case broadcast:
				// .c-message_kit__broadcast_preamble--dense (display flex):
				// "replied to a thread" on the sender's line, the text under it
				placeCall(gtx, name, nameX, 0)
				r.broadcastLine(gtx, rc, after, 0)
				y += max(d.Size.Y, dp(gtx, mt.nameLine))
			case r.edit == nil && r.inlineBody():
				inline, lead = true, after
			default:
				placeCall(gtx, name, nameX, 0)
				y += max(d.Size.Y, dp(gtx, mt.nameLine))
			}
		default:
			d = slackc.Component(gtx, "BaseBroadcastPreamble", r, (*row).preambleProps, (*row).layoutPreamble)
			r.nameBL = d.Size.Y - d.Baseline
			y += max(d.Size.Y, dp(gtx, mt.nameLine))
		}
	}
	if broadcast && !rc.dense {
		y += r.broadcastLine(gtx, rc, 0, y)
	}
	r.rv.SetLead(lead)

	// body (or the inline edit composer)
	r.handler.h, r.handler.m = rc.h, m
	r.handler.anchor, r.handler.thread = rc.origin, rc.thread
	var body layout.Dimensions
	if r.edit != nil {
		ed := r.edit
		// The composer's first Focus can land before its editor registered
		// for input; ask again on the next frames so Escape/typing work.
		if r.editFrames < editFocusFrames {
			r.editFrames++
			ed.Focus()
		}
		ed.Origin = rc.winOrigin.Add(r.col).Add(image.Pt(-dp(gtx, 4), y))
		body = at(gtx, -dp(gtx, 4), y, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(cw+dp(gtx, 4), 1<<20)}
			return ed.Layout(gtx)
		})
		y += dp(gtx, 4)
	} else {
		hd := at(gtx, 0, y, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(cw, 1<<20)}
			return slackc.Component(gtx, "BaseVisuallyHiddenMessageText", r, (*row).hiddenTextProps, (*row).layoutNothing)
		})
		y += hd.Size.Y
		r.rv.SetWindow(r.bodyWindow(y))
		body = at(gtx, 0, y, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(cw, 1<<20)}
			return slackc.Component(gtx, "MessageText", r, (*row).textProps, (*row).layoutMessageText)
		})
	}
	r.bodyRect = image.Rectangle{Min: image.Pt(0, y), Max: image.Pt(body.Size.X, y+body.Size.Y)}.Add(r.col)
	r.selW = cw
	if inline {
		// the sender sits on the body's first line, baselines together
		dy := y
		if bl := r.rv.FirstBaseline(); bl >= 0 && body.Size.Y > 0 {
			dy = y + bl - nameTop
		}
		placeCall(gtx, name, nameX, dy)
		r.nameBL = dy + nameTop
		if body.Size.Y == 0 {
			y += dp(gtx, mt.nameLine)
		}
	}
	y += body.Size.Y
	if r.edit == nil && (r.hasFiles || r.hasAtts) {
		// the files and attachments are drawn in the body; these carry
		// their props (overrides filter the body) and what plugins add
		y += r.tailParts(gtx, y, cw)
	}
	if isFailed(m) {
		y += r.failedLine(gtx, rc, 0, y)
	}
	if body.Size.Y == 0 && !rc.header {
		y += dp(gtx, mt.nameLine)
	}
	if r.edit != nil || r.textMargin() {
		y += dp(gtx, mt.bodyMarginBottom)
	}

	// reactions
	if len(m.Reactions) > 0 {
		// ReactionBar (Ltiy): div.c-reaction_bar > span > the pills, each
		// .c-reaction { display: inline-flex; vertical-align: top;
		// height 24px; margin-bottom: 4px }, so every line of pills is a
		// 28px line box; then .c-message_kit__reaction_bar
		// { margin-bottom: 4px }
		y += dp(gtx, mt.reactTop) - dp(gtx, 4)
		y += r.reactionBar(gtx, image.Pt(0, y), r.col, cw)
		y += dp(gtx, mt.reactGap) + dp(gtx, mt.reactBottom)
	} else {
		r.reactRects = r.reactRects[:0]
		r.addRect = image.Rectangle{}
	}

	// a message shown anyway: HiddenMessageBody's "Hide message" under
	// the body, before MessageTombstoneContent's reply bar
	if rc.hiddenUser && r.edit == nil {
		y += r.hideMessageLink(gtx, y)
	}

	// thread bar
	if !rc.thread && (m.ThreadTS == "" || m.ThreadTS == m.TS) && r.replyBarWanted(m.ReplyCount) {
		d := at(gtx, 0, y, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(cw, 1<<20)}
			return slackc.Component(gtx, "ThreadReplies", r, (*row).repliesProps, (*row).layoutThreadReplies)
		})
		y += d.Size.Y
	}
	r.newerRect = image.Rectangle{}
	if broadcast && m.NewerReplies && !rc.hiddenUser && r.edit == nil {
		y += r.broadcastFooter(gtx, y, cw)
	}
	if slackc.Patched("CodeChannelEntityCard") {
		y += r.channelCards(gtx, y, cw)
	}
	return layout.Dimensions{Size: image.Pt(cw, y)}
}

// bodyWindow is where the row's text, at column y, is on screen
// (richview.Window): where the list is putting the row (rowCtx.edge) and
// the text's place in it. A row the list fills in upward from the one
// below knows its bottom only; the text's distance from it is last
// frame's. A message taller than three screens then records only what's
// within a screen of the screen (richview giant.go).
func (r *row) bodyWindow(y int) richview.Window {
	rc := r.rc
	if rc == nil || rc.viewH <= 0 {
		return richview.Window{}
	}
	if !rc.edgeBottom {
		return richview.Window{Edge: rc.edge + r.col.Y + y, Height: rc.viewH}
	}
	return richview.Window{Edge: rc.edge - max(0, r.height-r.bodyRect.Max.Y), Bottom: true, Height: rc.viewH}
}

// textMargin: the body ends with Slack's 4px. MessageBlocks (iGDn) adds
// c-message_kit__blocks--rich_text (margin-bottom 4px) only when the
// message's last block is rich_text, and a message without blocks is
// .c-message_kit__text (:after, 4px). After a Block Kit block (a section,
// context, actions…) the body ends at that block's own bottom margin,
// which richview already adds; .c-message_kit__blocks has none.
func (r *row) textMargin() bool {
	bs := r.m.Doc.Blocks
	return len(bs) == 0 || !bs[len(bs)-1].Kit
}

// layoutNothing is an empty native: a surface Clack doesn't draw
// (BaseVisuallyHiddenMessageText is screen-reader text), so what a
// plugin adds there still shows.
func (r *row) layoutNothing(gtx layout.Context, _ slackc.Props) layout.Dimensions {
	return layout.Dimensions{}
}

// layoutMessageText is MessageText around MessageBlocks: a plugin's msg
// (BetterBlock's filtered text) is what the body draws.
func (r *row) layoutMessageText(gtx layout.Context, p slackc.Props) layout.Dimensions {
	r.textOv, r.textFP = nil, 0
	// a msg the row sent (the current one or a revision's before it,
	// while JS hasn't drawn the new one) changes nothing; one that says
	// something else is the plugin's
	if msg := p.Map("msg"); !r.ownMsg(msg) {
		if fp := r.textMemo.of(msg); !r.msgSent.has(fp) {
			r.textOv, r.textFP = msg, fp
		}
	}
	return slackc.Component(gtx, "MessageBlocks", r, (*row).blocksProps, (*row).layoutMessageBlocks)
}

// tailParts lays out MessageFiles and MessageKitAttachments under the
// body; returns their height (0 unless a plugin adds something).
func (r *row) tailParts(gtx layout.Context, y, cw int) int {
	h := 0
	if r.hasFiles {
		d := at(gtx, 0, y, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(cw, 1<<20)}
			return slackc.Component(gtx, "MessageFiles", r, (*row).tailProps, (*row).layoutMessageFiles)
		})
		h += d.Size.Y
	}
	if r.hasAtts {
		d := at(gtx, 0, y+h, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(cw, 1<<20)}
			return slackc.Component(gtx, "MessageKitAttachments", r, (*row).tailProps, (*row).layoutMessageAttachments)
		})
		h += d.Size.Y
	}
	return h
}

// layoutMessageFiles is MessageFiles: the files are the body's file
// cards; a plugin's msg.files (BetterBlock) filters them.
func (r *row) layoutMessageFiles(gtx layout.Context, p slackc.Props) layout.Dimensions {
	r.tailOverride(gtx, &r.filesOv, &r.filesMemo, p)
	return layout.Dimensions{}
}

// layoutMessageAttachments is MessageKitAttachments: the attachments are
// the body's cards; a plugin's msg.attachments filters them.
func (r *row) layoutMessageAttachments(gtx layout.Context, p slackc.Props) layout.Dimensions {
	r.tailOverride(gtx, &r.attsOv, &r.attsMemo, p)
	return layout.Dimensions{}
}

func (r *row) tailOverride(gtx layout.Context, ov *slackc.Props, memo *fpMemo, p slackc.Props) {
	msg := p.Map("msg")
	switch fp := memo.of(msg); {
	case r.textOv != nil && (propsID(msg) == propsID(r.textOv) || fp == r.textFP):
		// MessageText's override, handed on (the parts get it as their
		// msg, a pass-through patch hands back its copy): its files and
		// attachments are the plugin's. bodySent holds its fingerprint,
		// so it read as one the row sent, and the files and attachments
		// BetterBlock's MessageText dropped stayed drawn
		msg = r.textOv
	case r.ownMsg(msg) || r.bodySent.has(fp) || r.msgSent.has(fp):
		msg = nil
	}
	if propsID(msg) != propsID(*ov) {
		*ov = msg
		gtx.Execute(op.InvalidateCmd{}) // the body applies it next frame
	}
}

// layoutThreadReplies is ThreadReplies, the reply bar. A plugin's msg
// (BetterBlock's) sets the count, the repliers and the last reply; a
// count of 0 hides the bar.
func (r *row) layoutThreadReplies(gtx layout.Context, p slackc.Props) layout.Dimensions {
	count, total, users, latest := replyBarData(&r.m, p.Map("msg"))
	if !r.replyBarWanted(count) {
		r.replyN, r.replyLink = 0, ""
		return layout.Dimensions{}
	}
	h := r.threadBar(gtx, r.rc, 0, 0, gtx.Constraints.Max.X, count, total, users, latest)
	return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, h+dp(gtx, 4))}
}

// replyBarData is what the reply bar draws of m: the reply count, how many
// people replied, the repliers and the last reply's ts, from the plugin's
// msg when it passed one (BetterBlock takes blocked repliers out of
// reply_users and reply_users_count).
func replyBarData(m *core.Message, msg slackc.Props) (count, total int, users []string, latest string) {
	if msg == nil {
		return m.ReplyCount, m.ReplyUsersN, m.ReplyUsers, m.LatestReply
	}
	for _, u := range msg.List("reply_users") {
		if s, ok := u.(string); ok {
			users = append(users, s)
		}
	}
	return msg.IntOr("reply_count", 0), msg.IntOr("reply_users_count", 0), users, msg.StrOr("latest_reply", "")
}

// layoutReplyAvatar is one ReplyBarAvatar (a replier's 24px avatar); a
// plugin may hide it (BetterBlock) or draw its own (CustomSlackbot).
func (av *replyAv) layout(gtx layout.Context, p slackc.Props) layout.Dimensions {
	rc := av.r.rc
	id := av.id
	if p != nil {
		id = p.StrOr("userId", id)
	}
	// ReplyBarAvatar (v8ac): Slackbot answering with one of the
	// workspace's custom responses in this thread (its loaded replies,
	// hasSlackbotCustomResponseInThread) shows as the team, a 24px TeamIcon
	// (data-qa reply_bar_team_avatar), like its custom responses do
	av.team = false
	if app := rc.h.Core(); app != nil && id == "USLACKBOT" {
		m := &av.r.m
		root := m.ThreadTS
		if root == "" {
			root = m.TS
		}
		if app.SlackbotCustomResponseInThread(m.Channel, root, id) {
			name, icon := app.CustomResponseTeam(int(mt.threadAvatar))
			av.drawn, av.team = icon, true
			drawTeamIcon(gtx, rc.h, icon, name, image.Rect(0, 0, av.sz, av.sz), rc.c)
			return layout.Dimensions{Size: image.Pt(av.sz, av.sz)}
		}
	}
	url := ""
	if app := rc.h.Core(); app != nil && app.UserHidden(id) {
		// ReplyBarAvatar's BaseAvatar: HiddenUserAvatar (hidden_msg.go)
		av.drawn = hiddenAvatarDrawn
		drawHiddenAvatar(gtx, image.Rect(0, 0, av.sz, av.sz), rc.c)
		return layout.Dimensions{Size: image.Pt(av.sz, av.sz)}
	}
	if app := rc.h.Core(); app != nil {
		switch u, ok := app.User(id); {
		case core.LooksLikeBotID(id): // ReplyBarAvatar's botId: reply_user_icons, agent_identity_overrides, the bot's icon
			url = app.ReplyBarBotAvatar(&av.r.m, id, 2*int(mt.threadAvatar))
		case ok:
			url = u.Avatar
		} // else asked for: the unknown avatar until "names"
	}
	av.drawn = url
	drawAvatar(gtx, rc.h, url, image.Rect(0, 0, av.sz, av.sz), rc.c)
	return layout.Dimensions{Size: image.Pt(av.sz, av.sz)}
}

// channelCards lays out a CodeChannelEntityCard (empty natively: Clack
// has no channel entity card) under the message for each channel it
// mentions, so what a plugin adds (QuickJoin's Join button) shows there.
// Only called while the name is patched.
func (r *row) channelCards(gtx layout.Context, y, cw int) int {
	if !r.chansDoc {
		r.chansDoc = true
		r.chans = r.chans[:0]
		for _, id := range docChannels(r.m.Doc.Blocks) {
			r.chans = append(r.chans, chanCard{r: r, id: id})
		}
	}
	h := 0
	for i := range r.chans {
		cc := &r.chans[i]
		d := at(gtx, 0, y+h, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(cw, 1<<20)}
			return slackc.Component(gtx, "CodeChannelEntityCard", cc, (*chanCard).props, (*chanCard).layout)
		})
		h += d.Size.Y
	}
	return h
}

func (cc *chanCard) layout(gtx layout.Context, _ slackc.Props) layout.Dimensions {
	return layout.Dimensions{}
}

// layoutMessageBlocks is MessageBlocks: the boundary around the body that
// plugins append siblings to (OwlMode's save button).
func (r *row) layoutMessageBlocks(gtx layout.Context, _ slackc.Props) layout.Dimensions {
	st := msgBlocksClass.Enter(gtx, 0, 0)
	defer st.Leave()
	if st.Hidden() {
		return layout.Dimensions{}
	}
	if st.Active() {
		return st.Wrap(gtx, func(gtx layout.Context) layout.Dimensions {
			return slackc.Component(gtx, "Blocks", r, (*row).blocksProps, (*row).layoutBlocks)
		})
	}
	return slackc.Component(gtx, "Blocks", r, (*row).blocksProps, (*row).layoutBlocks)
}

// layoutBlocks is Blocks: the rich body. A plugin's msg.blocks (filtered,
// reordered, or new Block Kit) is what gets drawn.
func (r *row) layoutBlocks(gtx layout.Context, p slackc.Props) layout.Dimensions {
	rc := r.rc
	msg := p.Map("msg")
	if fp := r.blocksMemo.of(msg); r.ownMsg(msg) || propsID(msg) == propsID(r.textOv) || r.bodySent.has(fp) || r.msgSent.has(fp) {
		// what the row sent (now, or before an update while JS hasn't drawn
		// the new one): MessageText's override, if any, else r.m's own body
		msg = r.textOv
	}
	id := propsID(msg)
	tail := [2]uintptr{propsID(r.filesOv), propsID(r.attsOv)}
	if id != r.blocksOv || tail != r.tailOv {
		doc := r.m.Doc
		if id != 0 {
			doc.Blocks = docBlocks(rc.h.Core(), doc.Blocks, r.m.Blocks, msg)
		}
		doc.Blocks = fixChannels(rc.h, doc.Blocks)
		doc.Blocks = filterTail(doc.Blocks, r.filesOv, r.attsOv)
		r.rv.Set(doc, r.rvOpts())
		r.blocksOv, r.tailOv = id, tail
	} else {
		// the row is made before its context knows the viewer (Own: the
		// link previews' remove buttons and "Remove preview")
		o := r.rvOpts()
		o.Elements = r.rv.Options().Elements // withElements' (blockkit.go)
		r.rv.SetOptions(o)
	}
	st := blocksClass.Enter(gtx, 0, 0)
	defer st.Leave()
	if st.Hidden() {
		return layout.Dimensions{}
	}
	r.withElementsFor(rc.h, msg)
	r.withMedia(rc)
	if st.Active() {
		return st.Wrap(gtx, func(gtx layout.Context) layout.Dimensions { return r.rv.Layout(gtx, rc.st, &r.handler) })
	}
	return r.rv.Layout(gtx, rc.st, &r.handler)
}

// layoutPreamble is BaseBroadcastPreamble, the channel message header.
// Its children are the MessageSender and Timestamp slots; a plugin may
// insert siblings between them (UserPronouns).
func (r *row) layoutPreamble(gtx layout.Context, p slackc.Props) layout.Dimensions {
	if e, ok := slackc.PropChildren(p); ok {
		return slackc.LayoutElement(gtx, e)
	}
	return r.nameLine(gtx, !r.rc.denseChan()) // Compact: the time is in the gutter
}

// layoutThreadSender is ThreadSenderAndTimestampGeneric (thread pane).
// Slack's (client-boot-shared 7aPN) renders inline content in a
// fragment: MessageSender, "\xa0\xa0", MeetingChannelRootTimeBadge, the
// Timestamp unless omitTimestamp, then a <br> unless omitLinebreak. The
// <br> is what ends the line, so the native takes the whole line only
// with it. Under omitLinebreak (UserPronouns renders <Original
// omitLinebreak/> and puts its pronouns after it), the native is as wide
// as what it drew, and the plugin's siblings carry on along the same line.
// The full-width box wrapped them onto a line of their own under the name.
func (r *row) layoutThreadSender(gtx layout.Context, p slackc.Props) layout.Dimensions {
	if p.Has("visible") && !p.Bool("visible") {
		return layout.Dimensions{}
	}
	withTS := !p.Bool("omitTimestamp")
	if !p.Bool("omitLinebreak") {
		return r.nameLine(gtx, withTS)
	}
	gap := dp(gtx, mt.tsGap)
	d, end := r.nameLineEnd(gtx, withTS, gap)
	if !withTS && end > 0 {
		end += gap // the two no-break spaces come before the (omitted) time
	}
	d.Size.X = min(end, gtx.Constraints.Max.X)
	return d
}

// nameLine draws "Name [APP] [status] 3:04 PM", baselines aligned.
func (r *row) nameLine(gtx layout.Context, withTS bool) layout.Dimensions {
	return r.nameLineGap(gtx, withTS, dp(gtx, mt.tsGap))
}

// nameLineGap is nameLine with gap px between the sender and the time.
func (r *row) nameLineGap(gtx layout.Context, withTS bool, gap int) layout.Dimensions {
	d, _ := r.nameLineEnd(gtx, withTS, gap)
	return d
}

// nameLineEnd is nameLineGap, and the x where what it drew ends (the
// time's right edge, or the sender's without one).
func (r *row) nameLineEnd(gtx layout.Context, withTS bool, gap int) (layout.Dimensions, int) {
	w := gtx.Constraints.Max.X
	lh := dp(gtx, mt.nameLine)
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(w*2/3, lh)}
	nd := slackc.Component(g, "MessageSender", r, (*row).senderProps, (*row).layoutSender)
	baseline := nd.Size.Y - nd.Baseline
	if nd.Size.Y == 0 {
		baseline = lh - dp(gtx, 5)
	}
	end := nd.Size.X
	if withTS {
		// Align baselines.
		m := op.Record(gtx.Ops)
		d := r.layoutTimestamp(gtx, nil)
		call := m.Stop()
		t := op.Offset(image.Pt(nd.Size.X+gap, baseline-(d.Size.Y-d.Baseline))).Push(gtx.Ops)
		call.Add(gtx.Ops)
		t.Pop()
		if d.Size.X > 0 {
			end = nd.Size.X + gap + d.Size.X
		}
	}
	if !withTS && r.rc.dense {
		w = nd.Size.X // inline before the text: its own width
	}
	return layout.Dimensions{Size: image.Pt(w, lh), Baseline: lh - baseline}, end
}

// layoutSender is MessageSender around BaseMessageSender.
func (r *row) layoutSender(gtx layout.Context, _ slackc.Props) layout.Dimensions {
	return slackc.Component(gtx, "BaseMessageSender", r, (*row).baseSenderProps, (*row).layoutBaseSender)
}

// layoutBaseSender is BaseMessageSender: the name button, APP badge and
// status emoji. Returns the width drawn and the name's baseline.
func (r *row) layoutBaseSender(gtx layout.Context, p slackc.Props) layout.Dimensions {
	if miss := r.senderMiss(); miss != core.MemberKnown {
		// BaseMissingMember in place of span.c-message__sender (its name,
		// button, badge and status), never the id (missing_member.go)
		return r.senderBar(gtx, miss)
	}
	rc := r.rc
	c := rc.c
	st := senderClass.EnterClass(gtx, 0, 0, slackc.ExtraClass(p))
	defer st.Leave()
	if st.Hidden() {
		return layout.Dimensions{}
	}
	lead := 0
	if rc.dense { // renderTeamIcon: 16px, 3px down, 4px before the name
		r.teamBadge.Reset()
		if r.extTeam != "" && !r.custom && !r.hmName {
			r.teamBadge.Icon(gtx, rc.h, rc.th, r.extTeam, image.Pt(0, dp(gtx, 3)))
			lead = dp(gtx, popups.TeamBadgeSize+4)
			gtx.Constraints.Max.X = max(gtx.Constraints.Max.X-lead, 0)
			defer op.Offset(image.Pt(lead, 0)).Push(gtx.Ops).Pop()
		}
	}
	span := r.custom || r.hmName // not interactive: a span, no button (custom_response.go, huddle_msg.go)
	if ctxclick.Clicked(gtx, &r.nameBtn) && !span {
		r.openSender(rc)
	}
	var bs slackc.Styled
	if span {
		bs = senderNameClass.Enter(gtx, 0, 0)
	} else {
		bs = senderBtnClass.Enter(gtx, btnState(gtx, &r.nameBtn), 0)
	}
	var nd layout.Dimensions
	if !bs.Hidden() {
		switch active := bs.Active(); {
		case active && span:
			nd = bs.Wrap(gtx, func(gtx layout.Context) layout.Dimensions { return r.nameSpan(gtx, bs) })
		case active:
			nd = bs.Wrap(gtx, func(gtx layout.Context) layout.Dimensions { return r.nameButton(gtx, bs) })
		case span:
			nd = r.nameSpan(gtx, bs)
		default:
			nd = r.nameButton(gtx, bs)
		}
	}
	// a plugin's text-decoration on the sender (IdvStatus' wavy underline)
	if nd.Size.X > 0 {
		ds := bs
		if s := ds.Style(); s == nil || s.TextDecoration.Lines() == 0 {
			ds = st
		}
		slackc.Decorate(gtx, ds, 0, nd.Size.Y-nd.Baseline, nd.Size.X, bs.Color(c.Text))
	}
	bs.Leave()
	if nd.Size.Y == 0 {
		nd.Size.Y, nd.Baseline = dp(gtx, mt.nameLine), dp(gtx, 5)
	}
	baseline := nd.Size.Y - nd.Baseline
	xx := nd.Size.X
	if r.custom {
		xx += r.customBadge(gtx, xx, nd.Size.Y)
	}
	if r.hmName { // renderStatusBadge: LIVE / MISSED
		xx += r.huddleBadge(gtx, rc, xx, baseline)
	}
	if badge := r.badge; badge != "" && !r.custom { // renderBotLabel: none for people, Slackbot, custom responses
		xx += dp(gtx, mt.badgeGap)
		s := textStyle{size: 10, weight: theme.Bold, col: c.BadgeText}
		sz := measure(gtx, rc.th, s, badge)
		bw := sz.X + dp(gtx, 6)
		bh := dp(gtx, 14)
		top := baseline - dp(gtx, 11)
		rrect(gtx.Ops, image.Rect(xx, top, xx+bw, top+bh), dp(gtx, 2), r.seeFill(c, c.BadgeBg, c.raw.BadgeBg))
		at(gtx, xx+dp(gtx, 3), top+(bh-sz.Y)/2, func(gtx layout.Context) layout.Dimensions { return label(gtx, rc.th, s, badge) })
		xx += bw
	}
	// Compact: .c-message_kit__sender--dense .c-custom_status { border:
	// 1px solid rgba(var(--sk_foreground_low), .13); border-radius: 5px;
	// padding: 1px 2px } around the huddle icon or status emoji
	dense := rc.dense && !rc.thread
	if r.huddle != "" {
		// BaseHuddleStatus in .c-custom_status (margin-left 4px): the 20px
		// p-huddle_status_icon (vertical-align top, margin-top 2px) with
		// the headphones glyph; a huddle in another channel gets the
		// --other --no_theme circle (#1d1c1d21).
		xx += dp(gtx, 4)
		bs := dp(gtx, 20)
		top := baseline - strutBaseline(gtx) + dp(gtx, 2)
		if dense {
			xx += statusBorder(gtx, c, image.Rect(xx, top, xx+bs, top+bs))
		}
		if r.huddle != r.m.Channel {
			bg := color.NRGBA{R: 0x1d, G: 0x1c, B: 0x1d, A: 0x21}
			if rc.th.Dark {
				bg = color.NRGBA{R: 0xe8, G: 0xe8, B: 0xe8, A: 0x21}
			}
			rrect(gtx.Ops, image.Rect(xx, top, xx+bs, top+bs), bs/2, bg)
		}
		r.statusArea(gtx, image.Rect(xx, top, xx+bs, top+bs))
		is := dp(gtx, 16)
		at(gtx, xx+(bs-is)/2, top+(bs-is)/2, func(gtx layout.Context) layout.Dimensions {
			return icons.Get(icons.Slack("headphones"))(gtx, unit.Dp(16), c.Text)
		})
		xx += bs
		if dense {
			xx += dp(gtx, 3)
		}
	} else if r.statusURL != "" && (r.statusExp <= 0 || gtx.Now.Unix() < r.statusExp) { // useMemberCustomStatusExpired: an expired status is gone
		s := dp(gtx, mt.statusEmoji)
		xx += dp(gtx, 4)
		top := baseline - s + dp(gtx, 3)
		if dense {
			xx += statusBorder(gtx, c, image.Rect(xx, top, xx+s, top+s))
		}
		drawEmoji(gtx, rc.h, r.statusURL, image.Rect(xx, top, xx+s, top+s))
		r.statusArea(gtx, image.Rect(xx, top, xx+s, top+s))
		if r.statusExp > 0 {
			// a frame when it expires, which takes it away
			gtx.Execute(op.InvalidateCmd{At: time.Unix(r.statusExp, 0)})
		}
		xx += s
		if dense {
			xx += dp(gtx, 3)
		}
	}
	return layout.Dimensions{Size: image.Pt(lead+xx, nd.Size.Y), Baseline: nd.Baseline}
}

// nameButton is .c-message__sender_button: the name, underlined on hover.
func (r *row) nameButton(gtx layout.Context, bs slackc.Styled) layout.Dimensions {
	c := r.rc.c
	nameS := textStyle{size: float32(bs.FontSize(15)), weight: theme.Black, col: bs.Color(c.Text), lineH: 22}
	before, after := bs.Generated()
	r.nameShown = before + after
	if nameS.size > 0 {
		r.nameShown = before + r.name + after
	}
	r.memberMenuOn(gtx, &r.nameCtx)
	d := r.nameBtn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		if nameS.size <= 0 { // font-size: 0, the name drawn by ::after (CustomSlackbot)
			h := dp(gtx, nameS.lineH)
			return layout.Dimensions{Size: image.Pt(0, h), Baseline: dp(gtx, 5)}
		}
		d := lineBox(gtx, nameS, func(gtx layout.Context) layout.Dimensions { return label(gtx, r.rc.th, nameS, r.name) })
		if r.nameBtn.Hovered() {
			base := d.Size.Y - d.Baseline
			fill(gtx.Ops, image.Rect(0, base+dp(gtx, 2), d.Size.X, base+dp(gtx, 3)), nameS.col)
		}
		return d
	})
	contextArea(gtx, &r.nameCtx, d.Size)
	r.nameHov.LayoutBotFn(gtx, r.hoverUser(), r.askedBotFn(), d.Size)
	return d
}

// hoverUser is the member whose hover card the sender's name and avatar
// open (the one their click opens; none for a custom-response sender).
func (r *row) hoverUser() string {
	if r.custom {
		return ""
	}
	return r.m.User
}

// hoverBot is the bot the sender's hover card asks for with the member:
// MessageSender (JA+h) hands BaseMessageSender botId = Od's bot (Emf2
// maybeGetBotAndMemberByIds: the message's bot_id, else its bot_profile's)
// with or without a user, and ProfileHoverTrigger passes it as serviceId.
// A bot user posting with its app's newer bot (Hack Club's #new-bots)
// opens that bot's app card, not the stale one its profile names; a
// human's card is the member's either way (useProfileHoverApp: no app for
// a human).
func (r *row) hoverBot() string {
	return r.senderBot(r.nameHov.Hovered() || r.avatarHov.Hovered())
}

// askedBot is the sender's bot as its hover trigger reports it, while
// the pointer is on the trigger (hovercard.LayoutBotFn): asking.
func (r *row) askedBot() string { return r.senderBot(true) }

// askedBotFn is askedBot as a func made once per row, not per frame.
func (r *row) askedBotFn() func() string {
	if r.askBot == nil {
		r.askBot = r.askedBot
	}
	return r.askBot
}

// senderBot is hoverBot; ask (the sender's trigger or click in use) lets
// core ask bots.info for a bot the pick waits on (core.App.SenderBot).
func (r *row) senderBot(ask bool) string {
	if r.custom {
		return ""
	}
	if r.rc != nil && r.rc.h != nil {
		if app := r.rc.h.Core(); app != nil {
			return app.SenderBot(&r.m, ask) // Od's bot (core app_card.go)
		}
	}
	if r.m.BotID != "" {
		return r.m.BotID
	}
	if bp := r.m.BotProfile; bp != nil {
		return bp.ID
	}
	return ""
}

// SenderOpener is optional on a Host: BaseMessageSender's click with the
// sender's member and its bot (the one its hover card asks for), which
// opens the member's profile, or App details for that bot when the member
// is an app's or there's no member.
type SenderOpener interface {
	OpenSender(anchor image.Point, userID, botID string)
}

// openSender is the sender's name and avatar click (BaseMessageSender
// onClick: openProfile with memberId and serviceId, the same bot the
// hover card opens).
func (r *row) openSender(rc *rowCtx) {
	user := r.m.User // a custom response's avatar opens its member too (its bot is none: hoverBot)
	if so, ok := rc.h.(SenderOpener); ok {
		if bot := r.senderBot(true); user != "" || bot != "" {
			so.OpenSender(rc.origin(image.Point{}), user, bot)
		}
		return
	}
	if user != "" {
		rc.h.OpenProfile(rc.origin(image.Point{}), user)
	}
}

// layoutTimestamp is the header's Timestamp ("3:04 PM").
func (r *row) layoutTimestamp(gtx layout.Context, p slackc.Props) layout.Dimensions {
	if p.Has("visible") && !p.Bool("visible") {
		r.tsTip.skip()
		return layout.Dimensions{}
	}
	st := tsClass.Enter(gtx, 0, 0)
	defer st.Leave()
	if st.Hidden() {
		r.tsTip.skip()
		return layout.Dimensions{}
	}
	tsS := textStyle{size: float32(st.FontSize(12)), col: st.Color(r.rc.c.Text2)}
	t := tsTime(r.m.TS)
	tsText := clock(t)
	if r.rc.thread {
		// ThreadSenderAndTimestampGeneric: customTimestampFormat
		// THREAD_DETAIL_VIEW, re-rendered every minute.
		now := r.rc.now
		tsText = threadTime(t, now)
		if age := now.Sub(t); age >= 0 && age < time.Hour {
			gtx.Execute(op.InvalidateCmd{At: now.Add(time.Minute - age%time.Minute)})
		}
	}
	var d layout.Dimensions
	if st.Active() {
		d = st.Wrap(gtx, func(gtx layout.Context) layout.Dimensions { return decoLabel(gtx, r.rc.th, st, tsS, tsText) })
	} else {
		d = label(gtx, r.rc.th, tsS, tsText)
	}
	r.tsTip.layout(gtx, r, d, tsS.col)
	return d
}

// labelLine draws a small gray label with an icon above the name ("Pinned").
func (r *row) labelLine(gtx layout.Context, rc *rowCtx, x, y int, icon, txt string) int {
	return r.labelWith(gtx, rc, y, icon, "", txt)
}

// labelGlyphs are the labels whose icon is a glyph of Slack's icon font
// (MessageLabels' legacy Icon, size "inherit": the label's 13px), drawn on
// the text's baseline (pin_icon.go), with the icon's CSS colour: pinned
// #e8912d, broadcast sk_highlight, ephemeral the label's own colour.
var labelGlyphs = map[string]func(gtx layout.Context, origin image.Point, em int, col color.NRGBA){
	"pin":             drawPin,
	"jump":            drawJump,
	"eye":             drawEye,
	"bookmark-filled": drawBookmark,
}

// laterIcons are the Later label's icons (meLQ ec: "later" the font's
// bookmark-filled, "later_todo" the SVG check-circle-filled), whose label
// is .c-message_kit__labels--later / --later_todo: the text and icon in
// sk_highlight, bold.
var laterIcons = map[string]bool{"bookmark-filled": true, "check-circle-filled": true}

// labelWith is labelLine with a link leading the text: Slack's
// ButtonLink (.c-message_kit__labels__link: the label's colour,
// underlined under the pointer), clicked through r.labelLink.
func (r *row) labelWith(gtx layout.Context, rc *rowCtx, y int, icon, link, txt string) int {
	return r.labelRuns(gtx, rc, y, icon, labelRun{text: link, btn: &r.labelLink}, labelRun{text: txt})
}

// labelRun is one run of a label's text: plain, or a ButtonLink in the
// label's colour (.c-message_kit__labels__link, underlined under the
// pointer); bold is MemberName's strong; hov, with user, the link's
// ProfileHoverTrigger (MemberLink, 25Rg).
type labelRun struct {
	text string
	btn  *widget.Clickable
	bold bool
	hov  *hovercard.Trigger
	user string
}

// labelRuns draws a label line: the icon, then the runs one after the
// other on one line.
func (r *row) labelRuns(gtx layout.Context, rc *rowCtx, y int, icon string, runs ...labelRun) int {
	c := rc.c
	lh := dp(gtx, 19)
	is := dp(gtx, 14)
	// icon right-aligned in the 36px box after the label's padding-left
	// (20 in a channel, .p-message_pane_message__message_label; 16 in the
	// thread pane, .c-message_kit__thread_message), 8px before the text
	iconR, textX := dp(gtx, rc.padX()+36), dp(gtx, rc.padX()+44)
	switch {
	case rc.denseChan():
		// .c-message_kit__labels--dense.p-message_pane_message__message_label
		// .c-message_kit__labels__icon { width: 56px }: under the time
		iconR, textX = dp(gtx, mt.chanPadX+mt.denseTS), dp(gtx, mt.chanPadX+mt.denseTS+8)
	case rc.dense:
		// a thread's dense label has no icon width: the icon, its 8px
		// margin, the text (padding-left 16)
		iconR = dp(gtx, mt.padX) + is
		textX = iconR + dp(gtx, 8)
	}
	ls := labelsClass.Enter(gtx, 0, 0)
	defer ls.Leave()
	if ls.Hidden() {
		return 0
	}
	glyph, isGlyph := labelGlyphs[icon]
	inlineSVG := icon == "check-circle-filled" // the later_todo label's SvgIcon (inline, 1em)
	if !isGlyph && !inlineSVG {
		at(gtx, iconR-is, y+(lh-is)/2, func(gtx layout.Context) layout.Dimensions {
			return icons.Get(icon)(gtx, unit.Dp(14), ls.Color(c.PinIcon))
		})
	}
	ts := labelsTextClass.Enter(gtx, 0, 0)
	defer ts.Leave()
	st0 := textStyle{size: 13, col: c.Muted70, lineH: 19}
	if laterIcons[icon] {
		st0.col, st0.weight = c.Link, theme.Bold
	}
	var td layout.Dimensions
	tx := textX
	for _, run := range runs {
		if run.text == "" {
			continue
		}
		st := st0
		if run.bold {
			st.weight = theme.Bold
		}
		if run.btn == nil {
			td = at(gtx, tx, y, func(gtx layout.Context) layout.Dimensions {
				return styledLabel(gtx, rc.th, ts, st, run.text)
			})
			tx += td.Size.X
			continue
		}
		td = at(gtx, tx, y, func(gtx layout.Context) layout.Dimensions {
			d := run.btn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				d := styledLabel(gtx, rc.th, ts, st, run.text)
				if run.btn.Hovered() && d.Size.X > 0 {
					slackc.DrawDecoration(gtx.Ops, css.DecoUnderline, cssText(ts, st).col, 0, float32(d.Size.Y-d.Baseline), float32(d.Size.X), 13*gtx.Metric.PxPerSp)
				}
				return d
			})
			if run.hov != nil {
				run.hov.Layout(gtx, run.user, d.Size)
			}
			return d
		})
		tx += td.Size.X
	}
	if isGlyph || inlineSVG {
		// right-aligned 8px before the text, on its baseline (pin_icon.go)
		em := dp(gtx, 13)
		base := y + lh*3/4
		if td.Size.Y > 0 {
			base = y + td.Size.Y - td.Baseline
		}
		col := c.PinIcon
		switch {
		case icon == "jump", laterIcons[icon]:
			col = c.Link
		case icon == "eye":
			col = cssText(ts, st0).col
		}
		if inlineSVG {
			// [data-crz] 1em square, .is-inline vertical-align -.125em
			at(gtx, iconR-em, base+em/8-em, func(gtx layout.Context) layout.Dimensions {
				return icons.Get(icon)(gtx, unit.Dp(13), ls.Color(col))
			})
		} else {
			glyph(gtx, image.Pt(iconR-em, base-em*glyphAscent/glyphUPM), em, ls.Color(col))
		}
	}
	return dp(gtx, 20)
}

// laterLabelLine draws LaterLabel (wRj5): the label, and with a link
// "{label} · {viewLink}" (or viewBookmarksLink). "View to-dos" opens the
// To-dos page, "View Saved" the Saved page. TodoDueLabel re-renders every
// minute (NLD/ useMinuteRefresh): a deadline at the next minute.
func (r *row) laterLabelLine(gtx layout.Context, rc *rowCtx, y int, ll laterLabel) int {
	if r.laterLink.Clicked(gtx) && ll.route != "" {
		// "View to-dos" (wRj5 f) also selects the to-do and opens its
		// message beside the page, on a host that can (ui App.ViewTodo):
		// in its thread when it has a thread_ts (MessageLabels meLQ
		// passes the message's, so a root with replies opens its thread
		// too), else in the conversation
		if vt, ok := rc.h.(interface{ ViewTodo(ch, ts, thread string) }); ok && ll.route == "later" {
			vt.ViewTodo(r.m.Channel, r.m.TS, r.m.ThreadTS)
		} else {
			rc.h.Navigate(ll.route)
		}
	}
	if ll.route == "later" {
		gtx.Execute(op.InvalidateCmd{At: rc.now.Truncate(time.Minute).Add(time.Minute)})
	}
	if ll.format == "" {
		return r.labelRuns(gtx, rc, y, ll.icon, labelRun{text: ll.text})
	}
	var runs []labelRun
	for _, p := range msgNS.RT(ll.format, "label", ll.text, ll.arg, "\x00") {
		if p.Arg == ll.arg {
			runs = append(runs, labelRun{text: ll.link, btn: &r.laterLink})
			continue
		}
		runs = append(runs, labelRun{text: p.Text})
	}
	return r.labelRuns(gtx, rc, y, ll.icon, runs...)
}

// broadcastLabel is MessageLabels' broadcast label, which only
// ThreadReplyGeneric asks for (showBroadcast): a thread reply also sent to
// the conversation. 2D+h's text is the link ("Also sent to the channel",
// "Also sent as direct message" in a DM, "Also sent to the group" in a
// group DM); onBroadcastClick opens the message in the conversation. A
// pinned broadcast reads "{broadcast} ∙ {pinned}".
func (r *row) broadcastLabel(gtx layout.Context, rc *rowCtx, y int) int {
	m := &r.m
	if r.labelLink.Clicked(gtx) {
		rc.h.Navigate("c/" + m.Channel + "/m/" + m.TS)
	}
	link := "Also sent to the channel"
	if app := rc.h.Core(); app != nil {
		if cv, ok := app.Conv(m.Channel); ok {
			switch cv.Kind {
			case "im":
				link = "Also sent as direct message"
			case "mpim":
				link = "Also sent to the group"
			}
		}
	}
	if !m.Pinned {
		return r.labelWith(gtx, rc, y, "jump", link, "")
	}
	// "{broadcast} \u2219 {pinned}" (the message I18n), the pinned part
	// with its MemberLink
	var runs []labelRun
	for _, p := range msgNS.RT("{broadcast} \u2219 {pinned}", "broadcast", link, "pinned", "\x00") {
		switch p.Arg {
		case "broadcast":
			runs = append(runs, labelRun{text: p.Text, btn: &r.labelLink})
		case "pinned":
			runs = r.pinnedRuns(gtx, rc, runs)
		default:
			runs = append(runs, labelRun{text: p.Text})
		}
	}
	return r.labelRuns(gtx, rc, y, "jump", runs...)
}

// broadcastLine draws Slack's broadcast preamble (ThreadBroadcastPreamble,
// boot-shared UsKL) for a thread reply also sent to the channel, 15px/22:
// when the root has previewable text (canRenderSimpleMessagePreview),
// "replied to a thread:" (.c-message__broadcast_preamble_meta,
// flex-shrink 0) and the root's SimpleMessagePreview in the bold
// .c-message__broadcast_preamble_link (margin 0 4px, one line, ellipsis);
// otherwise "replied to a thread" with "a thread" the link. The link opens
// the thread. .c-message__broadcast_preamble.c-message_kit__broadcast_preamble__inner
// has margin 0, so the line is 22px in both layouts.
func (r *row) broadcastLine(gtx layout.Context, rc *rowCtx, x, y int) int {
	c := rc.c
	h := dp(gtx, 22)
	if r.broadcastBtn.Clicked(gtx) {
		rc.h.OpenThread(r.m.Channel, r.m.ThreadTS)
	}
	ps := preambleClass.Enter(gtx, 0, 0)
	defer ps.Leave()
	if ps.Hidden() {
		return 0
	}
	link := func(x int, txt string, maxW int) int {
		ls := preambleLinkClass.Enter(gtx, btnState(gtx, &r.broadcastBtn), 0)
		defer ls.Leave()
		return at(gtx, x, y, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Max.X = max(maxW, 0)
			return r.broadcastBtn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return styledLabel(gtx, rc.th, ls, textStyle{size: 15, weight: theme.Bold, col: c.Link, lineH: 22, maxLines: 1}, txt)
			})
		}).Size.X
	}
	right := gtx.Constraints.Max.X
	if prev := r.rootPreview(rc); prev != "" {
		// `${getThreadPreambleMetaText()}:` (G7JM, the threads I18n)
		pd := at(gtx, x, y, func(gtx layout.Context) layout.Dimensions {
			return styledLabel(gtx, rc.th, ps, textStyle{size: 15, col: c.Text2, lineH: 22}, threadsNS.T("replied to a thread")+":")
		})
		lx := x + pd.Size.X + dp(gtx, 4)
		link(lx, prev, right-lx-dp(gtx, 4))
		return h
	}
	// rt("replied to <a>a thread</a>"): the <a> is the link, wherever the
	// locale puts it (ja-JP leads with it)
	lx := x
	for _, p := range threadsNS.RT("replied to <a>a thread</a>") {
		if p.Tag == "a" {
			lx += link(lx, p.Text, right-lx)
			continue
		}
		txt := p.Text
		pd := at(gtx, lx, y, func(gtx layout.Context) layout.Dimensions {
			return styledLabel(gtx, rc.th, ps, textStyle{size: 15, col: c.Text2, lineH: 22}, txt)
		})
		lx += pd.Size.X
	}
	return h
}

// rootPreview is the broadcast's root as SimpleMessagePreview shows it
// (one line: the text with its formatting and line breaks flattened), or
// "" when Clack has no root with text: the channel's loaded messages
// first, then the store (threads Clack has open). Slack's preamble reads
// the root from its store and draws nothing until it's there; Clack keeps
// "replied to a thread" so the row doesn't change height when the root
// loads.
func (r *row) rootPreview(rc *rowCtx) string {
	var rev uint64
	if rc.list != nil {
		rev = rc.list.snap.rev
	}
	// the root's mentions read as they draw (richview.MentionText): again
	// when the users revision moved, or when a mention it drew reads
	// otherwise now (a rename, a plugin's nickname), checked each frame as
	// Slack's mentions read their members on every render. The users
	// revision moves only for a member the hub thinks a list drew, and
	// the preview's members, read once and kept, often aren't (the old
	// @name stayed); touching them as it drew moved it for their every
	// status and huddle change too, redrawing every list
	if r.rootChecked && r.rootRev == rev && r.rootURev == rc.usersRev && !r.rootNamesMoved() {
		return r.rootPrev
	}
	r.rootChecked, r.rootRev, r.rootURev, r.rootPrev = true, rev, rc.usersRev, ""
	r.rootIDs, r.rootNames = r.rootIDs[:0], r.rootNames[:0]
	ts := r.m.ThreadTS
	var doc *richtext.Doc
	if rc.list != nil {
		ms := rc.list.snap.msgs
		i := sort.Search(len(ms), func(i int) bool { return !tsLess(ms[i].m.TS, ts) })
		if i < len(ms) && ms[i].m.TS == ts {
			doc = &ms[i].m.Doc
		}
	}
	if doc == nil && rc.h.Core() != nil && rc.h.Core().S != nil {
		if sm, ok := rc.h.Core().S.Find(r.m.Channel, ts); ok {
			cm := rc.h.Core().MessageFromSlack(r.m.Channel, &sm)
			doc = &cm.Doc
		}
	}
	if doc != nil {
		text := func(sp richtext.Span) (string, bool) {
			if sp.Kind == richtext.MessageMention {
				// the slug's label as it draws (its answer is a "names":
				// the users revision moves)
				return richview.SlugText(sp)
			}
			t, ok := richview.MentionText(sp)
			if sp.Kind == richtext.User && sp.ID != "" {
				r.rootIDs, r.rootNames = append(r.rootIDs, sp.ID), append(r.rootNames, t)
			}
			return t, ok
		}
		r.rootPrev = strings.Join(strings.Fields(richtext.PlainTextWith(*doc, text)), " ")
	}
	return r.rootPrev
}

// rootNamesMoved reports whether a member the root preview names draws
// otherwise now than when it read them.
func (r *row) rootNamesMoved() bool {
	for i, id := range r.rootIDs {
		if t, _ := richview.MentionTextPeek(richtext.Span{Kind: richtext.User, ID: id}); t != r.rootNames[i] {
			return true
		}
	}
	return false
}

// reactionBar lays out the ReactionBar at pos (origin is pos's frame in
// row-local coordinates), width w; returns its height.
func (r *row) reactionBar(gtx layout.Context, pos, origin image.Point, w int) int {
	r.growPills()
	r.reactAt = origin.Add(pos)
	d := at(gtx, pos.X, pos.Y, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Constraints{Max: image.Pt(w, 1<<20)}
		return slackc.Component(gtx, "ReactionBar", r, (*row).reactionBarProps, (*row).layoutReactionBar)
	})
	return d.Size.Y
}

// layoutReactionBar is ReactionBar: the pills and the add button, or the
// children a plugin passed (its own buttons beside Slack's).
func (r *row) layoutReactionBar(gtx layout.Context, p slackc.Props) layout.Dimensions {
	r.reactAs = p.StrOr("currentUser", "")
	r.reactOff = !r.canReact()
	r.reactRects = r.reactRects[:0]
	r.addRect = image.Rectangle{}
	// the className a plugin passes on (OwlMode's taut-owl-reactions, which
	// its .c-reaction_bar.taut-owl-reactions .c-reaction rules need)
	st := reactionBarClass.EnterClass(gtx, 0, 0, slackc.ExtraClass(p))
	defer st.Leave()
	if st.Hidden() {
		return layout.Dimensions{}
	}
	if e, ok := slackc.PropChildren(p); ok {
		// Slack's .c-reaction_bar is a flex-wrap row: the children (the
		// Reaction and add-button slots a plugin passed on, its own
		// buttons) are flex items, each placed like a pill
		items := slackc.Items(e)
		// each pill's place, for its ReactionTip as on the native path:
		// the child a Reaction slot was drawn in (a plugin may wrap it)
		r.reactRects = append(r.reactRects, make([]image.Rectangle, len(r.groups))...)
		lay := func(gtx layout.Context) layout.Dimensions {
			return r.flowPills(gtx, len(items), func(gtx layout.Context, i int) layout.Dimensions {
				r.laidPill, r.laidPills = -1, 0
				return slackc.LayoutElement(gtx, items[i])
			}, func(i int, rect image.Rectangle) {
				// a child holding one pill is its box; several, and
				// their tips go by the pointer (pillPointer)
				if k := r.laidPill; k >= 0 && k < len(r.reactRects) && r.laidPills == 1 {
					r.reactRects[k] = rect.Add(r.reactAt)
				}
			}, true)
		}
		if st.Active() {
			return st.Wrap(gtx, lay)
		}
		return lay(gtx)
	}
	if st.Active() {
		return st.Wrap(gtx, func(gtx layout.Context) layout.Dimensions { return r.reactionPills(gtx) })
	}
	return r.reactionPills(gtx)
}

// reactionPills flows the Reaction pills, ReactionBar's expand or collapse
// button (reactionCollapse) and the add button.
func (r *row) reactionPills(gtx layout.Context) layout.Dimensions {
	n := len(r.groups)
	shown, more, sel := r.reactionCollapse(gtx, gtx.Constraints.Max.X)
	extra := 0
	if more != 0 {
		extra = 1
	}
	add := 1 // the add button, with canReact (ReactionBar's y)
	if r.reactOff {
		add = 0
	}
	return r.flowPills(gtx, shown+extra+add, func(gtx layout.Context, i int) layout.Dimensions {
		switch {
		case i < shown:
			pl := r.pills[i]
			return slackc.Component(gtx, "Reaction", pl, (*reactPill).props, (*reactPill).layout)
		case i < shown+extra:
			return r.expandButton(gtx, more, n-shown, sel)
		}
		// add-reaction button
		return slackc.Component(gtx, "ReactionAddButton", r, (*row).addButtonProps, (*row).layoutAddButton)
	}, func(i int, rect image.Rectangle) {
		switch {
		case i < shown:
			r.reactRects = append(r.reactRects, rect.Add(r.reactAt))
		case i >= shown+extra:
			r.addRect = rect.Add(r.reactAt)
		}
	}, false)
}

// ReactionBar's buttons after the pills (reactionCollapse).
const (
	reactMore = 1 // ReactionExpandButton: "{n} more"
	reactLess = 2 // ReactionCollapseButton: "Show less"
)

// reactionCollapse is ReactionBar's collapse (boot-shared, build
// 2c4b2e38fc70: getDerivedStateFromProps and render), over the pills
// (getReactionGroups). With five reactions or more and a width, Slack
// estimates each pill (8px per digit of its count, 18 per emoji in it,
// 18) and, in the bar's width w, takes
// l = the pills that fit one line,
// collapseLimit = those that fit within the first line's pills plus w-38,
// and collapseTarget = the same less 64 more. Its state's collapsed
// starts as !isExpanded and is derived again on each render: while the
// bar isn't collapsed (or nothing passes the limit) it's !isExpanded once
// more, and while it is, a reaction of the viewer's among the hidden ones
// that wasn't theirs at the last derive (lodash difference against
// selectedReactionNames) opens it: your new reaction, hidden, shows. The
// render collapses past six pills and the limit: collapseTarget pills and
// "{n} more" while collapsed, else all of them and "Show less". sel: one
// of the hidden reactions is the viewer's ("N more" takes the reacted
// look). Clack derives again when what Slack's would re-render on
// changes: the reactions, isExpanded, the width.
func (r *row) reactionCollapse(gtx layout.Context, w int) (shown, more int, sel bool) {
	gs := r.groups
	n := len(gs)
	if !r.rxInit { // the constructor's state
		r.rxInit = true
		r.rxCollapsed = !r.reactionsExpanded()
		r.rxSel = r.ownReactions(0)
	}
	if len(r.m.Reactions) < 5 || w <= 0 {
		return n, 0, false // getDerivedStateFromProps keeps its state; nothing collapses (fewer than 6 pills)
	}
	bar := float64(w) / float64(max(gtx.Metric.PxPerDp, 0.01))
	est := func(i int) float64 {
		n := 0
		for _, k := range gs[i].idx {
			n += r.m.Reactions[k].Count
		}
		return 8*math.Floor(math.Log10(float64(max(n, 1)))+1) + 18*float64(len(gs[i].idx)) + 18
	}
	// fit is lodash sortedIndex over the running estimates: how many sums
	// stay under limit
	fit := func(limit float64) int {
		acc := 0.0
		for i := range gs {
			if acc += est(i); acc >= limit {
				return i
			}
		}
		return n
	}
	limit, target := n, n // r[l-1] undefined: NaN, which sortedIndex puts past the end
	if l := fit(bar); l > 0 {
		first := 0.0
		for i := 0; i < l; i++ {
			first += est(i)
		}
		limit, target = fit(first+bar-38), fit(first+bar-38-64)
	}
	if sig := r.reactionSig(w); sig != r.rxSig {
		r.rxSig = sig
		closed := !r.reactionsExpanded()
		if !r.rxCollapsed || n <= limit {
			r.rxCollapsed = closed
		} else {
			opened := false
			for _, name := range r.ownReactions(target) {
				opened = opened || !slices.Contains(r.rxSel, name)
			}
			r.rxCollapsed = !opened && closed
		}
		r.rxSel = r.ownReactions(0)
	}
	if n <= 5 || n <= limit {
		return n, 0, false
	}
	if !r.rxCollapsed {
		return n, reactLess, false
	}
	for i := target; i < n; i++ {
		if r.pills[i].reacted() {
			sel = true
			break
		}
	}
	return target, reactMore, sel
}

// reactionKey is the bar's reactionKey (KtEr J: makeReactionKey
// "message-<ts>-<channel>"): its isExpanded lives in the expandables
// store under it, the account's, so every view of the message (and the
// next start) keeps a bar "N more" opened.
func (r *row) reactionKey() string { return expandable.ReactionKey(r.m.TS, r.m.Channel) }

// reactionsExpanded is the bar's isExpanded: !!getObjectById(reactionKey).
func (r *row) reactionsExpanded() bool {
	on, _ := richview.Expandable(r.reactionKey())
	return on
}

// ownReactions is the names of the groups from index from on that hold
// the viewer's reaction (selectedReactionNames: users includes
// currentUser).
func (r *row) ownReactions(from int) []string {
	var out []string
	for i := from; i < len(r.groups) && i < len(r.pills); i++ {
		if r.pills[i].reacted() {
			out = append(out, r.groups[i].name)
		}
	}
	return out
}

// reactionSig is what ReactionBar re-renders on: its reactions (names,
// counts, the viewer's), isExpanded and its width.
func (r *row) reactionSig(w int) string {
	var b strings.Builder
	for i := range r.m.Reactions {
		re := &r.m.Reactions[i]
		b.WriteString(re.Name)
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(re.Count))
		if re.Self {
			b.WriteByte('*')
		}
		b.WriteByte(',')
	}
	b.WriteString(strconv.FormatBool(r.reactionsExpanded()))
	b.WriteByte('/')
	b.WriteString(strconv.Itoa(w))
	return b.String()
}

// expandButton is ReactionExpandButton ("{n} more", the tooltip "Show
// more reactions" after 300ms) or ReactionCollapseButton ("Show less"):
// .c-reaction_expand, the pill's box (24px, padding-inline 8, the 6%
// fill, the otl-pry ring under the pointer) with its 12px bold
// __overlay text; --reacted takes your reaction's colours.
func (r *row) expandButton(gtx layout.Context, kind, hidden int, sel bool) layout.Dimensions {
	rc := r.rc
	c := rc.c
	if r.reactExpand.Clicked(gtx) {
		// onExpand / onCollapse: setExpanded on the bar's reactionKey
		richview.SetExpandable(r.reactionKey(), kind == reactMore)
		// the bar's state as the click leaves it: "Show less" after your
		// own hidden reaction opened it (isExpanded still false, so
		// nothing re-derives) collapses it too, as Slack's remounted bar
		// starts collapsed
		r.rxCollapsed = kind != reactMore
		rc.h.Invalidate()
	}
	txt := "Show less"
	if kind == reactMore {
		txt = strconv.Itoa(hidden) + " more"
	}
	ts := textStyle{size: 12, weight: theme.Bold, col: c.Text, lineH: 16}
	if sel {
		ts.col = c.ReactSelfText
	}
	ph := dp(gtx, mt.reactH)
	size := image.Pt(dp(gtx, 8)+measure(gtx, rc.th, ts, txt).X+dp(gtx, 8), ph)
	gtx.Constraints = layout.Exact(size)
	d := r.reactExpand.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		rr := image.Rectangle{Max: size}
		pointerCursor(gtx, rr)
		rad := ph / 2
		switch {
		case sel:
			rrect(gtx.Ops, rr, rad, r.seeFill(c, c.ReactSelfBg, c.raw.ReactSelfBg))
			border(gtx.Ops, rr, rad, dp(gtx, 1), c.ReactSelfBorder)
		case r.reactExpand.Hovered():
			border(gtx.Ops, rr, rad, dp(gtx, 1), c.ReactHoverBorder)
		default:
			rrect(gtx.Ops, rr, rad, r.seeFill(c, c.ReactBg, c.raw.ReactBg))
		}
		at(gtx, dp(gtx, 8), (ph-dp(gtx, 16))/2, func(gtx layout.Context) layout.Dimensions { return label(gtx, rc.th, ts, txt) })
		return layout.Dimensions{Size: size}
	})
	if kind == reactMore {
		r.expandTip.Delay = 300 * time.Millisecond
		popups.Tooltip(gtx, rc.th, &r.expandTip, r.reactExpand.Hovered(), size, popups.Above, "Show more reactions", "")
	}
	return d
}

// flowPills places n items left to right in rows of pill height, wrapping
// at the bar's width (the reaction bar's flex-wrap). placed gets each
// item's rect (kept for overlays: the pills' tooltips). skipEmpty: a
// plugin's children, where a null child takes no place.
func (r *row) flowPills(gtx layout.Context, n int, item func(gtx layout.Context, i int) layout.Dimensions, placed func(i int, rect image.Rectangle), skipEmpty bool) layout.Dimensions {
	w := gtx.Constraints.Max.X
	ph := dp(gtx, mt.reactH)
	gap := dp(gtx, mt.reactGap)
	cx, cy := 0, 0
	place := func(call op.CallOp, sz image.Point) image.Rectangle {
		if cx > 0 && cx+sz.X > w {
			cx = 0
			cy += ph + gap
		}
		t := op.Offset(image.Pt(cx, cy)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		t.Pop()
		rect := image.Rect(cx, cy, cx+sz.X, cy+ph)
		cx += sz.X + gap
		return rect
	}
	g := gtx
	g.Constraints.Min = image.Point{}
	bottom := 0
	for i := 0; i < n; i++ {
		rec := op.Record(gtx.Ops)
		d := item(g, i)
		call := rec.Stop()
		if skipEmpty && d.Size.X == 0 && d.Size.Y == 0 {
			continue // a plugin's null child takes no place in the row
		}
		rect := place(call, d.Size)
		bottom = rect.Max.Y
		if placed != nil {
			placed(i, rect)
		}
	}
	return layout.Dimensions{Size: image.Pt(w, bottom)}
}

// layoutAddButton is ReactionAddButton (.c-reaction_add): drawn (with canReact)
// after the pills, like Slack (34×24, rgba(29,28,29,.06), not only on hover).
func (r *row) layoutAddButton(gtx layout.Context, _ slackc.Props) layout.Dimensions {
	rc := r.rc
	ph := dp(gtx, mt.reactH)
	size := image.Pt(dp(gtx, 34), ph)
	if r.addReact.Clicked(gtx) {
		// popups' reaction picker reacts through submitAddOrRemoveReaction
		// with this message's channel/ts (OwlMode may redirect it)
		h := rc.h
		h.ShowOverlay(popups.NewReactionPicker(h, rc.origin(image.Point{}), r.src.Channel, r.src.TS, r.src.ThreadTS, nil))
	}
	st := reactionAddClass.Enter(gtx, btnState(gtx, &r.addReact), 0)
	defer st.Leave()
	if st.Hidden() {
		return layout.Dimensions{Size: size}
	}
	gtx.Constraints = layout.Exact(size)
	var d layout.Dimensions
	if st.Active() {
		// .c-reaction_add is a 9999px pill: a rule's box-shadow rings it
		d = st.WrapRounded(gtx, unit.Dp(mt.reactH/2), func(gtx layout.Context) layout.Dimensions { return r.addButton(gtx, st, size) })
	} else {
		d = r.addButton(gtx, st, size)
	}
	// ReactionAddButton's Tooltip (BaseTooltip, top): "Add reaction…"
	// after 300 ms, as the button's aria-label says
	r.addTip.Delay = reactionAddTipDelay
	popups.Tooltip(gtx, rc.th, &r.addTip, r.addReact.Hovered(), size, popups.Above, reactionAddTip, "")
	return d
}

// ReactionAddButton's tip and its delay (boot-shared, CDN a09b625d90aa).
const (
	reactionAddTip      = "Add reaction…"
	reactionAddTipDelay = 300 * time.Millisecond
)

func (r *row) addButton(gtx layout.Context, st slackc.Styled, size image.Point) layout.Dimensions {
	c := r.rc.c
	ph := size.Y
	return r.addReact.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		rr := image.Rectangle{Max: size}
		pointerCursor(gtx, rr)
		col := c.Text
		if r.addReact.Hovered() {
			if !st.Has("box-shadow") { // Slack's hover ring is a box-shadow a rule replaces
				border(gtx.Ops, rr, ph/2, dp(gtx, 1), c.ReactHoverBorder)
			}
			col = rgb(0xecb22e)
		} else if !st.Has("background-color") { // a rule's fill WrapRounded paints, once
			rrect(gtx.Ops, rr, ph/2, r.seeFill(c, c.ReactBg, c.raw.ReactBg))
		}
		col = st.Color(col)
		is := dp(gtx, 18)
		at(gtx, (rr.Dx()-is)/2, (rr.Dy()-is)/2, func(gtx layout.Context) layout.Dimensions {
			return icons.Get("add-reaction")(gtx, unit.Dp(18), col)
		})
		return layout.Dimensions{Size: size}
	})
}

// reacted reports whether the bar's current user reacted with any of the
// group's reactions (the group's users include them; the viewer, unless
// a plugin set ReactionBar's currentUser).
func (pl *reactPill) reacted() bool {
	if pl.group() == nil {
		return false
	}
	r := pl.r
	self := ""
	if r.rc != nil {
		self = r.rc.selfID
	}
	as := r.reactAs
	if as == self {
		as = ""
	}
	for _, i := range r.groups[pl.i].idx {
		re := &r.m.Reactions[i]
		if as == "" && re.Self || as != "" && reactionHas(re, as, "") {
			return true
		}
	}
	return false
}

// reactSourceProp carries Reaction's count and users beside the props
// themselves, for override.
const reactSourceProp = "clackSource"

// override reads what a Reaction patch passed to <Original> against what
// it was given (BetterBlock takes blocked reactors out of users and
// count). A tree from before a change hands back an older group with its
// own source, so it cuts nothing from the new one.
func (pl *reactPill) override(p slackc.Props) {
	pl.cut, pl.hidden = 0, pl.hidden[:0]
	src := p.Map(reactSourceProp)
	if src == nil {
		return
	}
	if n, ok := p.Num("count"); ok {
		pl.cut = src.IntOr("count", 0) - int(n)
	}
	if !p.Has("users") {
		return
	}
	kept := p.List("users")
	for _, u := range src.List("users") {
		if s, ok := u.(string); ok && !slices.Contains(kept, u) {
			pl.hidden = append(pl.hidden, s)
		}
	}
}

// shownCount is the count the pill draws.
func (pl *reactPill) shownCount() int { return max(pl.r.groups[pl.i].count-pl.cut, 0) }

// shownGroup is pill k's group and the row's reactions as its tooltip
// names them: without the reactors a Reaction patch dropped.
func (r *row) shownGroup(k int) ([]core.Reaction, reactGroup) {
	rs, g := r.m.Reactions, r.groups[k]
	if k >= len(r.pills) || r.pills[k].cut == 0 && len(r.pills[k].hidden) == 0 {
		return rs, g
	}
	pl := r.pills[k]
	g.count = max(g.count-pl.cut, 0)
	rs = slices.Clone(rs)
	for _, i := range g.idx {
		users := slices.DeleteFunc(slices.Clone(rs[i].Users), func(u string) bool { return slices.Contains(pl.hidden, u) })
		rs[i].Count -= len(rs[i].Users) - len(users)
		rs[i].Users = users
	}
	return rs, g
}

// layout is Reaction around the UnstyledButton pill.
func (pl *reactPill) layout(gtx layout.Context, p slackc.Props) layout.Dimensions {
	if pl.group() == nil {
		return layout.Dimensions{}
	}
	// the bar child this slot is drawn in is this pill's: its group's
	// index now (pl.i follows the pill through regrouping)
	pl.r.laidPill = pl.i
	pl.r.laidPills++
	pl.override(p)
	var d layout.Dimensions
	if e, ok := slackc.PropChildren(p); ok {
		d = slackc.LayoutElement(gtx, e) // the button JS rendered in Reaction's tree
	} else {
		// the pill draws its box itself: under an UnstyledButton patch a
		// rule its className brings is painted once, round
		// (slackc.ComponentBox)
		d = slackc.ComponentBox(gtx, "UnstyledButton", pl, (*reactPill).buttonProps, (*reactPill).layoutButton)
	}
	pl.pillPointer(gtx, d.Size)
	return d
}

// pillPointer follows the pointer over the pill (size, at the current
// offset), letting it through: where it is on the pill places the
// pill's ReactionTip when the bar child it was drawn in held others too.
func (pl *reactPill) pillPointer(gtx layout.Context, size image.Point) {
	keepmove.Moves(gtx, &pl.ptTag, (*pillKeep)(pl))
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &pl.ptTag, Kinds: pointer.Enter | pointer.Move})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok {
			pl.pt = e.Position
		}
	}
	pl.ptSize = size
	a := clip.Rect{Max: size}.Push(gtx.Ops)
	pass := pointer.PassOp{}.Push(gtx.Ops)
	event.Op(gtx.Ops, &pl.ptTag)
	pass.Pop()
	a.Pop()
}

// pillKeep: a move over the pill changes only where on it the pointer is,
// which places the tip the same (keepmove).
type pillKeep reactPill

func (*pillKeep) KeepMove(e pointer.Event) bool { return e.Kind == pointer.Move }

// layoutButton is the pill: UnstyledButton data-qa="reactji", .c-reaction
// (--reacted for the viewer's own). Its children are the emoji and the
// count; a plugin may append to them (WhoReacted's avatars).
func (pl *reactPill) layoutButton(gtx layout.Context, p slackc.Props) layout.Dimensions {
	if pl.group() == nil {
		return layout.Dimensions{}
	}
	r := pl.r
	rc := r.rc
	// a macOS Ctrl+click is the pill's context click, not a toggle
	if !r.reactOff && ctxclick.Clicked(gtx, &pl.btn) && rc.onReactGroup != nil {
		rc.onReactGroup(r, r.groups[pl.i].name) // handleReactionClick (reaction_groups.go)
	}
	pl.emojiAt, pl.countAt = pl.emojiAt[:0], image.Rectangle{}
	var mods uint64
	if pl.reacted() {
		mods = 1
	}
	// the className the button was rendered with: a class a plugin adds
	// to it (an UnstyledButton or Reaction patch) is the pill's, and its
	// .<class> rules reach the pill as in Slack
	var bs css.State
	if !r.reactOff {
		bs = btnState(gtx, &pl.btn)
	}
	st := reactionClass.EnterClass(gtx, bs, mods, slackc.ExtraClass(p))
	defer st.Leave()
	if st.Hidden() {
		return layout.Dimensions{}
	}
	ph := dp(gtx, mt.reactH)
	rec := op.Record(gtx.Ops)
	var cd layout.Dimensions
	cy := 0
	if e, ok := slackc.PropChildren(p); ok {
		// the children JS rendered (the emoji, the count, a plugin's
		// own) as the button's: .c-reaction's centred inline-flex items
		cd = reactionClass.LayoutChildren(gtx, mods, e)
		cy = (ph - cd.Size.Y) / 2
	} else {
		cd = pl.content(gtx, st)
	}
	content := rec.Stop()
	size := image.Pt(dp(gtx, 8)+cd.Size.X+dp(gtx, 8), ph)
	gtx.Constraints = layout.Exact(size)
	if st.Active() {
		// .c-reaction is a 9999px pill: a rule's box-shadow (OwlMode's owl
		// ring) and background follow its round ends
		return st.WrapRounded(gtx, unit.Dp(mt.reactH/2), func(gtx layout.Context) layout.Dimensions { return pl.pill(gtx, st, content, size, cy) })
	}
	return pl.pill(gtx, st, content, size, cy)
}

func (pl *reactPill) pill(gtx layout.Context, st slackc.Styled, content op.CallOp, size image.Point, cy int) layout.Dimensions {
	c := pl.r.rc.c
	self := pl.reacted()
	off := pl.r.reactOff
	btn := func(gtx layout.Context, w layout.Widget) layout.Dimensions {
		if off {
			// disabled={!canReact}: .c-reaction:disabled is
			// pointer-events none, so no hover, cursor, tooltip or
			// click; the pointer is the message's under it
			return w(gtx)
		}
		return pl.btn.Layout(gtx, w)
	}
	return btn(gtx, func(gtx layout.Context) layout.Dimensions {
		rr := image.Rectangle{Max: size}
		if !off {
			pointerCursor(gtx, rr)
		}
		rad := size.Y / 2
		hov := !off && pl.btn.Hovered()
		// Slack's reacted and hover rings are box-shadows
		// (.c-reaction--reacted, .c-reaction:hover); a rule's box-shadow
		// replaces them (OwlMode rings every pill in its colour)
		ring := !st.Has("box-shadow")
		// and its fills the element's background: a rule's (OwlMode's
		// reacted and hover tints) WrapRounded paints, once, under the
		// pill; filled here again, a translucent one showed twice as
		// strong
		fill := func(col color.NRGBA) {
			if !st.Has("background-color") {
				rrect(gtx.Ops, rr, rad, col)
			}
		}
		switch {
		case self && hov:
			fill(c.ReactSelfHoverBg)
			if ring {
				border(gtx.Ops, rr, rad, dp(gtx, 1), c.ReactSelfBorder)
			}
		case self:
			fill(pl.r.seeFill(c, c.ReactSelfBg, c.raw.ReactSelfBg))
			if ring {
				border(gtx.Ops, rr, rad, dp(gtx, 1), c.ReactSelfBorder)
			}
		case hov:
			fill(colorNone)
			if ring {
				border(gtx.Ops, rr, rad, dp(gtx, 1), c.ReactHoverBorder)
			}
		default:
			fill(pl.r.seeFill(c, c.ReactBg, c.raw.ReactBg))
		}
		t := op.Offset(image.Pt(dp(gtx, 8), cy)).Push(gtx.Ops)
		content.Add(gtx.Ops)
		t.Pop()
		return layout.Dimensions{Size: size}
	})
}

// content is the pill's native children, .c-reaction's inline-flex with
// gap 4: the group's emoji (the first ten), "…" past ten, then the count.
func (pl *reactPill) content(gtx layout.Context, st slackc.Styled) layout.Dimensions {
	ph := dp(gtx, mt.reactH)
	es := dp(gtx, mt.reactEmoji)
	gap := dp(gtx, 4)
	g := &pl.r.groups[pl.i]
	x := 0
	// the content sits 8px in from the pill's left (layoutButton)
	in := image.Pt(dp(gtx, 8), 0)
	for k, i := range g.idx {
		if k == reactEmojiMax {
			break
		}
		re := &pl.r.m.Reactions[i]
		at(gtx, x, (ph-es)/2, func(gtx layout.Context) layout.Dimensions { return pl.emoji(gtx, re) })
		pl.emojiAt = append(pl.emojiAt, pillEmoji{r: image.Rect(x, (ph-es)/2, x+es, (ph-es)/2+es).Add(in), url: pl.emojiURL(re)})
		x += es + gap
	}
	if len(g.idx) > reactEmojiMax {
		d := at(gtx, x, (ph-dp(gtx, 16))/2, func(gtx layout.Context) layout.Dimensions { return pl.truncation(gtx, st) })
		x += d.Size.X + gap
	}
	cy := (ph - dp(gtx, 16)) / 2
	d := at(gtx, x, cy, func(gtx layout.Context) layout.Dimensions { return pl.count(gtx, st) })
	pl.countAt = image.Rect(x, cy, x+d.Size.X, cy+d.Size.Y).Add(in)
	return layout.Dimensions{Size: image.Pt(x+d.Size.X, ph)}
}

// layoutEmoji is one of the pill's Emoji children: the reaction its
// "emoji" prop names (the group's first without props).
func (pl *reactPill) layoutEmoji(gtx layout.Context, p slackc.Props) layout.Dimensions {
	r := pl.r
	g := pl.group()
	if g == nil || len(g.idx) == 0 {
		return layout.Dimensions{}
	}
	re := &r.m.Reactions[g.idx[0]]
	if name := p.StrOr("emoji", ""); name != "" {
		for _, i := range g.idx {
			if r.m.Reactions[i].Name == name {
				re = &r.m.Reactions[i]
				break
			}
		}
	}
	if pl.emojiTags == nil {
		pl.emojiTags = map[string]*ctxTag{}
	}
	tag := pl.emojiTags[re.Name]
	if tag == nil {
		tag = new(ctxTag)
		pl.emojiTags[re.Name] = tag
	}
	pl.notePart(gtx, tag, pillPart{on: true, url: pl.emojiURL(re)})
	d := pl.emoji(gtx, re)
	contextArea(gtx, tag, d.Size)
	return d
}

// notePart records a context press on a plugin-drawn pill's part (tag)
// for the list's menu, which the press reaches too (contextArea passes it
// on).
func (pl *reactPill) notePart(gtx layout.Context, tag *ctxTag, part pillPart) {
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Press})
		if !ok {
			return
		}
		if e, ok := ev.(pointer.Event); ok && ctxclick.Press(e) {
			pl.ctxPart = part
		}
	}
}

// layoutTruncation is the pill's "…" after ten emoji
// (span.c-reaction__truncation): its 16px line box, as content places
// it, in the colour CSS gives the pill's text, like the count.
func (pl *reactPill) layoutTruncation(gtx layout.Context, _ slackc.Props) layout.Dimensions {
	if pl.group() == nil {
		return layout.Dimensions{}
	}
	return pillLine(pl.truncation(gtx, slackc.CurrentScope().Child(reactionTruncClass, 0)), dp(gtx, 16))
}

// pillLine is a label's dims d as the box of its h-tall line, the label
// at the top: content draws the pill's count and "…" in the middle 16px
// of the pill, from their top, and the same parts handed back by a
// patched ReactionBar are flex items that size, centred the same way.
func pillLine(d layout.Dimensions, h int) layout.Dimensions {
	return layout.Dimensions{Size: image.Pt(d.Size.X, h), Baseline: h - (d.Size.Y - d.Baseline)}
}

func (pl *reactPill) truncation(gtx layout.Context, st slackc.Styled) layout.Dimensions {
	rc := pl.r.rc
	cs := textStyle{size: 12, col: rc.c.Text, lineH: 16}
	if pl.reacted() {
		cs.col, cs.weight = rc.c.ReactSelfText, theme.Bold
	}
	cs.col = st.Color(cs.col)
	return label(gtx, rc.th, cs, "\u2026")
}

// emojiURL is the image re's emoji draws: its custom emoji's, else the
// standard emoji's on Slack's CDN.
func (pl *reactPill) emojiURL(re *core.Reaction) string {
	if re.URL != "" || pl.r.rc.h.Core() == nil {
		return re.URL
	}
	u, _, _ := pl.r.rc.h.Core().Emoji(re.Name)
	return u
}

// emoji draws re's emoji (its alt text while the image loads).
func (pl *reactPill) emoji(gtx layout.Context, re *core.Reaction) layout.Dimensions {
	rc := pl.r.rc
	es := dp(gtx, mt.reactEmoji)
	url, alt := re.URL, ""
	if url == "" && rc.h.Core() != nil {
		url, alt, _ = rc.h.Core().Emoji(re.Name)
	}
	if !drawEmoji(gtx, rc.h, url, image.Rect(0, 0, es, es)) {
		if alt == "" {
			alt = ":" + re.Name + ":"
		}
		ph := dp(gtx, mt.reactH)
		at(gtx, 0, -(ph-es)/2, func(gtx layout.Context) layout.Dimensions {
			return label(gtx, rc.th, textStyle{size: 13, col: rc.c.Text, lineH: 24}, alt)
		})
	}
	return layout.Dimensions{Size: image.Pt(es, es)}
}

// layoutCount is the pill's count slot (span.c-reaction__count): its
// 16px line box, as content places it, in the colour CSS gives the pill's
// text (OwlMode's reacted pill: content-pry), as the native count takes
// it from the pill.
func (pl *reactPill) layoutCount(gtx layout.Context, _ slackc.Props) layout.Dimensions {
	if pl.group() == nil {
		return layout.Dimensions{}
	}
	pl.notePart(gtx, &pl.countTag, pillPart{on: true, count: true})
	d := pl.count(gtx, slackc.CurrentScope().Child(reactionCountClass, 0))
	contextArea(gtx, &pl.countTag, d.Size)
	return pillLine(d, dp(gtx, 16))
}

// ReactionDrawnHook, when set (tests: a reaction's frame,
// reactions_live_test.go), sees each reaction pill as it draws its count:
// the message, the reaction, the count drawn, whether it draws as the
// viewer's, and whether the row is a thread pane's. UI goroutine.
var ReactionDrawnHook func(ch, ts, name string, count int, self, thread bool)

func (pl *reactPill) count(gtx layout.Context, st slackc.Styled) layout.Dimensions {
	rc := pl.r.rc
	if h := ReactionDrawnHook; h != nil {
		h(pl.r.m.Channel, pl.r.m.TS, pl.r.groups[pl.i].name, pl.shownCount(), pl.reacted(), rc.thread)
	}
	cs := textStyle{size: 12, col: rc.c.Text, lineH: 16}
	if pl.reacted() {
		cs.col, cs.weight = rc.c.ReactSelfText, theme.Bold
	}
	cs.col = st.Color(cs.col)
	return label(gtx, rc.th, cs, reactionCount(pl.shownCount()))
}

// failedLine is "Message failed to send. Retry · Delete" under a failed
// optimistic send.
func (r *row) failedLine(gtx layout.Context, rc *rowCtx, x, y int) int {
	c := rc.c
	lh := dp(gtx, 20)
	is := dp(gtx, 14)
	at(gtx, x, y+(lh-is)/2+dp(gtx, 2), func(gtx layout.Context) layout.Dimensions {
		return icons.Get("warning")(gtx, unit.Dp(14), c.FailedText)
	})
	s := textStyle{size: 13, col: c.FailedText, lineH: 20}
	xx := x + is + dp(gtx, 4)
	d := at(gtx, xx, y+dp(gtx, 2), func(gtx layout.Context) layout.Dimensions { return label(gtx, rc.th, s, "Message failed to send.") })
	xx += d.Size.X + dp(gtx, 4)
	link := func(btn *widget.Clickable, txt string) {
		d := at(gtx, xx, y+dp(gtx, 2), func(gtx layout.Context) layout.Dimensions {
			return btn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				ls := textStyle{size: 13, weight: theme.Bold, col: c.Link, lineH: 20}
				dd := label(gtx, rc.th, ls, txt)
				if btn.Hovered() {
					base := dd.Size.Y - dd.Baseline
					fill(gtx.Ops, image.Rect(0, base+dp(gtx, 1), dd.Size.X, base+dp(gtx, 2)), c.Link)
				}
				return dd
			})
		})
		xx += d.Size.X
	}
	if r.retryBtn.Clicked(gtx) && rc.onRetry != nil {
		rc.onRetry(r)
	}
	if r.discardBtn.Clicked(gtx) && rc.onDiscard != nil {
		rc.onDiscard(r)
	}
	link(&r.retryBtn, "Retry")
	d = at(gtx, xx, y+dp(gtx, 2), func(gtx layout.Context) layout.Dimensions { return label(gtx, rc.th, s, " · ") })
	xx += d.Size.X
	link(&r.discardBtn, "Delete")
	return lh + dp(gtx, 4)
}

// systemLayout draws join/leave/topic messages: a 16px icon in the
// avatar column, 13px text and an inline 12px time.
func (r *row) systemLayout(gtx layout.Context, rc *rowCtx) layout.Dimensions {
	if rc.dense {
		return r.denseSystemLayout(gtx, rc)
	}
	// .textRow__DEPF9 / .text__nwvni: 13px, line-height 1.5 in both
	// layouts (richview's Compact text, 13px/19.5)
	o := r.rvOpts()
	o.Compact = true
	r.rv.SetOptions(o)
	c := rc.c
	var sysBg color.NRGBA // MessageBackground's own: the hover
	if rc.hovered {
		sysBg = c.Hover
	}
	r.prepareUnder(sysBg)
	m := &r.m
	w := gtx.Constraints.Max.X
	padX := dp(gtx, rc.padX())
	cx := dp(gtx, rc.contentX())
	cw := w - cx - padX - dp(gtx, 20) - rc.actionsPad(gtx)
	rec := op.Record(gtx.Ops)
	hm, huddle := r.huddleInfo(rc)
	at(gtx, padX, dp(gtx, mt.padTop), func(gtx layout.Context) layout.Dimensions { return r.systemGlyph(gtx, rc, 0) })
	r.handler.h, r.handler.m, r.handler.anchor = rc.h, m, rc.origin
	// the column's first line (4px under the row top) and .container__OsSxI
	// { padding: 4px 20px 4px 0 }
	y := dp(gtx, mt.padTop) - dp(gtx, 4) + dp(gtx, 4)
	body := at(gtx, cx, y, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Constraints{Max: image.Pt(cw, 1<<20)}
		return r.rv.Layout(gtx, rc.st, &r.handler)
	})
	r.bodyRect = image.Rectangle{Min: image.Pt(cx, y), Max: image.Pt(cx+body.Size.X, y+body.Size.Y)}
	r.selW = cw
	// <time class="timestamp__bfLC8">: 12px inline after the text
	// (margin-inline-end 8px), on its baseline
	ts := clock(tsTime(m.TS))
	tst := tsClass.Enter(gtx, 0, 0)
	tsS := cssText(tst, textStyle{size: 12, col: c.TimeSystem, lineH: 19.5})
	tsz := measure(gtx, rc.th, tsS, ts)
	if body.Size.Y <= dp(gtx, 20) && body.Size.X+dp(gtx, 8)+tsz.X <= cw {
		trec := op.Record(gtx.Ops)
		td := styledLabel(gtx, rc.th, tst, tsS, ts)
		call := trec.Stop()
		ty := y
		if bl := r.rv.FirstBaseline(); bl >= 0 && td.Size.Y > 0 {
			ty = y + bl - (td.Size.Y - td.Baseline)
		}
		placeCall(gtx, call, cx+body.Size.X+dp(gtx, 8), ty)
		y += max(body.Size.Y, dp(gtx, 19.5))
	} else {
		y += body.Size.Y
		at(gtx, cx, y, func(gtx layout.Context) layout.Dimensions { return styledLabel(gtx, rc.th, tst, tsS, ts) })
		y += tsz.Y
	}
	tst.Leave()
	if huddle && hm.room.Joinable {
		// .contentWithHugAttachment__sm2TO { gap: 4px }, then the button
		// (.attachment__e73SZ: align-self flex-start)
		y += dp(gtx, 4)
		y += r.huddleJoinButton(gtx, rc, hm, image.Pt(cx, y))
	}
	if rc.hiddenUser {
		// shown anyway (hiddenSystem): HiddenMessageBody's break and
		// "Hide message" under the system message
		y += r.systemHideLink(gtx, cx, y)
	}
	// .container__OsSxI's padding-bottom 4px, then
	// .c-message__body--automated:after's 4px block
	y += dp(gtx, 4) + dp(gtx, 4)
	if len(m.Reactions) > 0 {
		// .c-message_kit__reaction_bar--system_message { margin-top: -4px },
		// then the pills' and the bar's 4px bottom margins
		y -= dp(gtx, 4)
		y += r.reactionBar(gtx, image.Pt(cx, y), image.Point{}, cw)
		y += dp(gtx, mt.reactGap) + dp(gtx, mt.reactBottom)
	} else {
		r.reactRects = r.reactRects[:0]
	}
	if !rc.thread && (m.ThreadTS == "" || m.ThreadTS == m.TS) && r.replyBarWanted(m.ReplyCount) {
		d := at(gtx, cx, y, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(cw, 1<<20)}
			return slackc.Component(gtx, "ThreadReplies", r, (*row).repliesProps, (*row).layoutThreadReplies)
		})
		y += d.Size.Y
	}
	content := rec.Stop()
	// the gutter's bottom padding and the column's negative margin cancel
	h := y
	r.paintRowFill(gtx, image.Pt(w, h), sysBg) // MessageBackground's: the hover, the jump highlight
	content.Add(gtx.Ops)
	r.height = h
	return layout.Dimensions{Size: image.Pt(w, h)}
}

// hiddenSystem: a redesigned system message from someone the viewer hid
// and not shown anyway. MessageTombstoneContent (kzyb) swaps the body
// for HiddenMessageBody whatever the subtype, so the row is drawn as
// their other messages (layoutColumn's hiddenColumn), under the glyph
// (layoutBaseMessageAvatar). Shown anyway, it is the system message
// with "Hide message" under it (systemHideLink).
func (r *row) hiddenSystem(rc *rowCtx) bool {
	return rc.hiddenUser && !rc.unhidden && r.edit == nil
}

// systemGlyph is BaseMessageAvatar's system icon in the avatar's place:
// getRedesignedSystemMessageIcon (system.go), or HuddleSystemMessageIcon
// (headphones, content-hgl-2 while the huddle is live,
// .systemIconHuddleLive__sh4y9); .systemIcon__mZbDL is a 36px box (the
// avatar's) with the 16px glyph centred and padding-top 2px. y is the
// box's top.
func (r *row) systemGlyph(gtx layout.Context, rc *rowCtx, y int) layout.Dimensions {
	c := rc.c
	icon := redesignedIcon(rc.h.Core(), &r.m)
	iconCol := c.Text3
	if hm, huddle := r.huddleInfo(rc); huddle {
		icon = icons.Slack("headphones")
		if hm.room.Live {
			iconCol = c.HuddleLive
		}
	}
	av, is := dp(gtx, mt.avatar), dp(gtx, 16)
	at(gtx, (av-is)/2, y+dp(gtx, 2), func(gtx layout.Context) layout.Dimensions {
		return icons.Get(icon)(gtx, unit.Dp(16), iconCol)
	})
	return layout.Dimensions{Size: image.Pt(av, av)}
}

// systemHideLink is a shown-anyway system message's "Hide message" line
// (HiddenMessageBody's break, then the link: hideMessageLink) at the
// body column x; returns its height.
func (r *row) systemHideLink(gtx layout.Context, x, y int) int {
	var hh int
	at(gtx, x, 0, func(gtx layout.Context) layout.Dimensions {
		hh = r.hideMessageLink(gtx, y)
		return layout.Dimensions{}
	})
	return hh
}

// denseSystemLayout is a system message under Compact. In a channel,
// Message's gutter is getCompactGutter for every row, so the time sits
// in the 56px box where Clean has the icon, and SystemMessage drops its
// inline time ("dense" → no <time>) and puts its text in
// containerCompact (margin-top 2px, padding 0 0 4px) instead of
// container (padding 4px 20px 4px 0), the body's 4px :after under it.
// In a thread the gutter has no left side; ThreadReplyGeneric keeps the
// sender and time line over the text (it hides it only for "light").
func (r *row) denseSystemLayout(gtx layout.Context, rc *rowCtx) layout.Dimensions {
	c := rc.c
	var sysBg color.NRGBA // MessageBackground's own: the hover
	if rc.hovered {
		sysBg = c.Hover
	}
	r.prepareUnder(sysBg)
	m := &r.m
	w := gtx.Constraints.Max.X
	padX := dp(gtx, rc.padX())
	cx := dp(gtx, rc.contentX())
	cw := w - cx - padX
	if rc.thread {
		cw = w - cx - dp(gtx, 16)
	}
	cw = max(cw-rc.actionsPad(gtx), dp(gtx, 80))
	rec := op.Record(gtx.Ops)
	top := dp(gtx, mt.padTop) - dp(gtx, 4) // the gutter's first line
	y := top
	if rc.thread {
		d := at(gtx, cx, y, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(cw, 1<<20)}
			return slackc.Component(gtx, "ThreadSenderAndTimestampGeneric", r, (*row).threadSenderProps, (*row).layoutThreadSender)
		})
		y += max(d.Size.Y, dp(gtx, mt.nameLine))
	} else {
		at(gtx, padX, y, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(dp(gtx, mt.denseTS), 1<<20)}
			return r.layoutCompactTS(gtx, nil)
		})
	}
	y += dp(gtx, 2)
	r.handler.h, r.handler.m, r.handler.anchor = rc.h, m, rc.origin
	// .textRow__DEPF9 / .text__nwvni: 13px, line-height 1.5 (richview's
	// Compact text, 13px/19.5)
	o := r.rvOpts()
	o.Compact = true
	r.rv.SetOptions(o)
	body := at(gtx, cx, y, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Constraints{Max: image.Pt(cw, 1<<20)}
		return r.rv.Layout(gtx, rc.st, &r.handler)
	})
	r.bodyRect = image.Rectangle{Min: image.Pt(cx, y), Max: image.Pt(cx+body.Size.X, y+body.Size.Y)}
	r.selW = cw
	y += max(body.Size.Y, dp(gtx, 20)) + dp(gtx, 4) + dp(gtx, 4)
	if len(m.Reactions) > 0 {
		y += r.reactionBar(gtx, image.Pt(cx, y), image.Point{}, cw)
		y += dp(gtx, 4)
	} else {
		r.reactRects = r.reactRects[:0]
	}
	if rc.hiddenUser {
		y += r.systemHideLink(gtx, cx, y) // shown anyway (hiddenSystem)
	}
	content := rec.Stop()
	h := y
	r.paintRowFill(gtx, image.Pt(w, h), sysBg) // MessageBackground's: the hover, the jump highlight
	content.Add(gtx.Ops)
	r.height = h
	return layout.Dimensions{Size: image.Pt(w, h)}
}

// tombstoneLayout is Slack's MessageTombstone (boot-shared 2X8J): a
// deleted message that still has replies (subtype "tombstone", user
// USLACKBOT, hidden) draws c-message_kit__tombstone: the 36px placeholder
// with the trash icon where the avatar goes, "This message was deleted."
// in c-message_kit__tombstone__text, then the reply bar. No author, no
// timestamp, no hover actions. A plugin view (Message Logger's kept copy)
// replaces r.m and so draws as the message instead.
//
// The row's padding is the gutter's (client-boot-styles):
// .p-message_pane_message__message .c-message_kit__tombstone {padding: 8px
// 20px} in a channel, .c-message_kit__thread_message
// .c-message_kit__tombstone {padding: 8px 24px 8px 16px} in a thread, so
// the square lines up with the avatars (rc.padX) and the text with the
// bodies (the 36px icon's margin-right 8px: rc.contentX).
func (r *row) tombstoneLayout(gtx layout.Context, rc *rowCtx) layout.Dimensions {
	c := rc.c
	m := &r.m
	w := gtx.Constraints.Max.X
	padX := dp(gtx, rc.padX())
	cx := dp(gtx, rc.contentX())
	cw := w - cx - padX
	if rc.thread {
		cw = w - cx - dp(gtx, 24)
	}
	cw = max(cw, dp(gtx, 80))
	if rc.dense {
		return r.denseTombstoneLayout(gtx, rc)
	}
	rec := op.Record(gtx.Ops)
	top := dp(gtx, mt.padTop)
	av := dp(gtx, mt.avatar)
	sq := image.Rect(padX, top, padX+av, top+av)
	sqFill := r.seeFill(c, c.TombBg, c.raw.TombBg)
	rrect(gtx.Ops, sq, dp(gtx, 8), sqFill)
	is := dp(gtx, 20)
	at(gtx, padX+(av-is)/2, top+(av-is)/2, func(gtx layout.Context) layout.Dimensions {
		return icons.Get("trash")(gtx, unit.Dp(20), richview.Over(c.TombGlyph, sqFill))
	})
	r.handler.h, r.handler.m, r.handler.anchor = rc.h, m, rc.origin
	// .c-message_kit__tombstone__right { margin: -4px 0 }; its
	// .c-message_kit__tombstone__text { min-height: 44px; display: flex;
	// align-items: center } centres the line in 44px, the reply bar
	// right under it (margin -4px 0 4px, 34px)
	y := top - dp(gtx, 4)
	rec2 := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(cw, 1<<20)}
	body := r.rv.Layout(g, rc.st, &r.handler)
	call := rec2.Stop()
	box := max(body.Size.Y, dp(gtx, 44))
	ty := y + (box-body.Size.Y)/2
	placeCall(gtx, call, cx, ty)
	r.bodyRect = image.Rectangle{Min: image.Pt(cx, ty), Max: image.Pt(cx+body.Size.X, ty+body.Size.Y)}
	r.selW = cw
	y += box
	r.reactRects = r.reactRects[:0]
	r.addRect = image.Rectangle{}
	if !rc.thread && (m.ThreadTS == "" || m.ThreadTS == m.TS) && r.replyBarWanted(m.ReplyCount) {
		d := at(gtx, cx, y, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(cw, 1<<20)}
			return slackc.Component(gtx, "ThreadReplies", r, (*row).repliesProps, (*row).layoutThreadReplies)
		})
		y += d.Size.Y
	}
	y -= dp(gtx, 4)
	h := max(y, top+av) + dp(gtx, mt.padBottom)
	content := rec.Stop()
	content.Add(gtx.Ops)
	r.height = h
	return layout.Dimensions{Size: image.Pt(w, h)}
}

// denseTombstoneLayout is MessageTombstone under Compact
// (c-message_kit__tombstone--compact): no placeholder square ("light"
// draws it), so the text starts at the row's padding;
// .c-message_kit__tombstone__right { margin: -4px 0 } puts it 4px below
// the row top. .c-message_kit__tombstone__text--compact { height: auto;
// margin-bottom: 4px } keeps the base rule's min-height 44px, a flex box
// with align-items center: the line is centred in 44px, then 4px.
func (r *row) denseTombstoneLayout(gtx layout.Context, rc *rowCtx) layout.Dimensions {
	m := &r.m
	w := gtx.Constraints.Max.X
	x := dp(gtx, rc.padX())
	cw := w - 2*x
	if rc.thread {
		cw = w - x - dp(gtx, 24)
	}
	cw = max(cw, dp(gtx, 80))
	r.handler.h, r.handler.m, r.handler.anchor = rc.h, m, rc.origin
	y := dp(gtx, mt.padTop) - dp(gtx, 4)
	rec := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(cw, 1<<20)}
	body := r.rv.Layout(g, rc.st, &r.handler)
	call := rec.Stop()
	box := max(body.Size.Y, dp(gtx, 44))
	ty := y + (box-body.Size.Y)/2
	placeCall(gtx, call, x, ty)
	r.bodyRect = image.Rectangle{Min: image.Pt(x, ty), Max: image.Pt(x+body.Size.X, ty+body.Size.Y)}
	r.selW = cw
	y += box + dp(gtx, mt.bodyMarginBottom)
	r.reactRects = r.reactRects[:0]
	r.addRect = image.Rectangle{}
	if !rc.thread && (m.ThreadTS == "" || m.ThreadTS == m.TS) && r.replyBarWanted(m.ReplyCount) {
		d := at(gtx, x, y, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Max: image.Pt(cw, 1<<20)}
			return slackc.Component(gtx, "ThreadReplies", r, (*row).repliesProps, (*row).layoutThreadReplies)
		})
		y += d.Size.Y
	}
	h := y + dp(gtx, mt.padBottom) - dp(gtx, 4)
	r.height = h
	return layout.Dimensions{Size: image.Pt(w, h)}
}

// replyBarWanted is whether ThreadReplies draws a reply bar for a message
// with count replies: also for a thread with a draft or scheduled replies
// and none sent yet (reply_bar.go replyBarShown).
func (r *row) replyBarWanted(count int) bool {
	if count > 0 {
		return true
	}
	if r.rc == nil || r.m.Pending || r.m.Tombstone || r.m.System {
		return false
	}
	draft, sched := r.threadDrafts(r.rc.h.Core())
	return replyBarShown(count, draft, sched, r.threadOpen())
}

// threadBar draws the reply summary; returns its height.
func (r *row) threadBar(gtx layout.Context, rc *rowCtx, x, y, w, count, total int, users []string, latest string) int {
	c := rc.c
	m := &r.m
	bh := dp(gtx, mt.threadH)
	bw := w + dp(gtx, 5)
	if mx := dp(gtx, 600); bw > mx {
		bw = mx
	}
	bx := x - dp(gtx, 5)
	if r.threadBtn.Clicked(gtx) {
		// openThread (r0Yq.js:271-294): a split click (PQz7 shouldSplit)
		// opens the split view and returns before setFocusInput; otherwise
		// the thread opens with focusInput set, so its box focuses as it
		// mounts (an open thread's box mounts nothing: no focus)
		sc, ok := rc.h.(interface{ SplitClick() bool })
		split := ok && sc.SplitClick()
		rc.h.OpenThread(m.Channel, m.TS)
		if !split {
			popups.SetThreadFocusInput(rc.h, m.Channel, m.TS)
		}
	}
	r.logBarCancels(m.Channel, m.TS)
	bs := replyBarClass.Enter(gtx, btnState(gtx, &r.threadBtn), 0)
	defer bs.Leave()
	if bs.Hidden() {
		return 0
	}
	at(gtx, bx, y-dp(gtx, 4), func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints = layout.Exact(image.Pt(bw, bh))
		return r.threadBtn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			rr := image.Rectangle{Max: image.Pt(bw, bh)}
			pointerCursor(gtx, rr)
			hov := r.threadBtn.Hovered()
			if hov {
				rrect(gtx.Ops, rr, dp(gtx, 6), c.ThreadBg)
				border(gtx.Ops, rr, dp(gtx, 6), dp(gtx, 1), c.ThreadBorder)
			}
			pad := dp(gtx, 5)
			as := dp(gtx, mt.threadAvatar)
			ax := pad
			users, over := replyBarFaces(users, total) // renderFaces (reply_bar.go)
			if len(r.replyAvs) < len(users) {
				r.replyAvs = append(r.replyAvs, make([]replyAv, len(users)-len(r.replyAvs))...)
			}
			r.replyN = len(users)
			for i, id := range users {
				av := &r.replyAvs[i]
				av.r, av.id, av.sz = r, id, as
				g := gtx
				g.Constraints = layout.Constraints{Max: image.Pt(max(bw-ax, as), as)}
				t := op.Offset(image.Pt(ax, (bh-as)/2)).Push(gtx.Ops)
				d := slackc.Component(g, "ReplyBarAvatar", av, (*replyAv).props, (*replyAv).layout)
				if i == 4 && over > 0 && d.Size.X > 0 {
					replyOverlay(gtx, rc.th, over, as)
				}
				t.Pop()
				av.w = d.Size.X
				if d.Size.X > 0 {
					ax += d.Size.X + dp(gtx, 4)
				}
			}
			ax += dp(gtx, 3)
			draft, sched := r.threadDrafts(rc.h.Core())
			n, icon := replyBarLink(count, draft, sched, r.threadOpen()) // reply_bar.go
			r.replyLink = n
			ty := (bh - dp(gtx, 18)) / 2
			cs := replyCountClass.Enter(gtx, 0, 0)
			ls := textStyle{size: 13, weight: theme.Bold, col: c.Link, lineH: 18}
			if icon != "" {
				// the inline Icon (size inherit: the link's 13px), then a space
				em := dp(gtx, 13)
				at(gtx, ax, ty+(dp(gtx, 18)-em)/2, func(gtx layout.Context) layout.Dimensions {
					return icons.Get(icon+"-glyph")(gtx, unit.Dp(13), cs.Color(ls.col))
				})
				ax += em
				if n != "" {
					ax += measure(gtx, rc.th, ls, " ").X
				}
			}
			nd := at(gtx, ax, ty, func(gtx layout.Context) layout.Dimensions {
				return styledLabel(gtx, rc.th, cs, ls, n)
			})
			cs.Leave()
			ax += nd.Size.X + dp(gtx, 8)
			// ReplyBar's description: under
			// unread_thread_indication_in_replybar (on for the account) only
			// the last reply (getThreadLatestReplyText, util.go), in the
			// span that shows on hover (reply_bar_hover_last_reply), and at
			// rest the "Unread" mark while the thread has unread replies
			// (renderUnreadThreadsIndicator, unread_threads.go); without it
			// the last reply at rest and "View thread" on hover.
			desc := ""
			unread := 0
			switch app := rc.h.Core(); {
			case count == 0: // a draft or scheduled replies only (reply_bar.go)
				desc = r.replyBarNoReplies(rc.now, hov)
			case app != nil && app.Experiment("unread_thread_indication_in_replybar") == "on":
				if hov && latest != "" {
					desc = lastReply(tsTime(latest), rc.now, count)
				} else if !hov && rc.list != nil && !rc.thread {
					unread = app.UnreadThreadsFor(rc.list.ch, m.TS) // getUnreadThreadsCountForMessage (unread_threads.go)
					if f, ok := rc.h.(SecondaryThreadFocuser); ok && f.SecondaryThreadFocused(rc.list.ch, m.TS) {
						unread = 0 // MessageWrapper: the thread open in a focused secondary view counts none
					}
				}
			case hov:
				desc = threadsNS.T("View thread") // the threads I18n
			case latest != "":
				desc = lastReply(tsTime(latest), rc.now, count)
			}
			ds := replyDescClass.Enter(gtx, 0, 0)
			r.unreadMark = unread > 0
			if unread > 0 {
				// .c-message__reply_bar_unread_thread: the 8px dot
				// (icon-placeholder-filled, a circle of r 9 in 20), 4px,
				// "Unread", in content-imp
				col := ds.Color(c.Important)
				d := dp(gtx, 8)
				rad := float32(d) * 9 / 20
				cx, cy := float32(ax)+float32(d)/2, float32(ty)+float32(dp(gtx, 18))/2
				paint.FillShape(gtx.Ops, col, clip.Ellipse{Min: image.Pt(int(cx-rad+0.5), int(cy-rad+0.5)), Max: image.Pt(int(cx+rad+0.5), int(cy+rad+0.5))}.Op(gtx.Ops))
				at(gtx, ax+d+dp(gtx, 4), ty, func(gtx layout.Context) layout.Dimensions {
					return styledLabel(gtx, rc.th, ds, textStyle{size: 13, col: col, lineH: 18}, threadsNS.T("Unread")) // ReplyBar's (the threads I18n)
				})
			} else {
				at(gtx, ax, ty, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Max.X = bw - ax - dp(gtx, 28)
					return styledLabel(gtx, rc.th, ds, textStyle{size: 13, col: c.Text2, lineH: 18}, desc)
				})
			}
			ds.Leave()
			if hov {
				is := dp(gtx, 18)
				at(gtx, bw-pad-is, (bh-is)/2, func(gtx layout.Context) layout.Dimensions {
					return icons.Get("chevron-right")(gtx, unit.Dp(18), c.Edited)
				})
			}
			return layout.Dimensions{Size: rr.Size()}
		})
	})
	return bh - dp(gtx, 4)
}

// reactionTip is the reaction tooltip's text, Slack's getTip (boot-shared
// Qvn6, the reactions I18n): every reactor by name, the viewer as "You"
// first or "you" after (TooltipMemberName, channel_token), joined by
// listify ("A and B", "A, B, and C"; ja-JP "A、 B"), and "others" at the
// end once the count passes 50 (the API stops listing reactors); then
// "reacted with :name:" in the tooltip's regular-weight subtitle. Each is
// one of Slack's rich strings ("{users} <span className=
// "c-tooltip__subtitle">reacted with {emoji}</span>"), so the subtitle's
// words and their order are the locale's: ja-JP puts the name first and
// "さんが :tada: でリアクションしました" after it. The viewer alone reads
// "You (click to remove)" (showClickToRemove). The runs are marked with
// tipSubOn/tipSubOff (i18n.go).
func reactionTip(h TipHost, re *core.Reaction, selfID string) string {
	return reactionTipLine(h, re, selfID, false)
}

// reactionTipLine is getTip for one reaction of a pill's group; cut is
// ReactionTip's E (the group's count past 50 over several reactions):
// only the first ten users, and "others" once the reaction's count passes
// 10.
func reactionTipLine(h TipHost, re *core.Reaction, selfID string, cut bool) string {
	emoji := ":" + re.Name + ":"
	users, over := re.Users, re.Count > 50
	if cut {
		users, over = users[:min(len(users), 10)], re.Count > 10
	}
	if len(users) == 1 && users[0] == selfID {
		lastTip.txt, lastTip.count = reactionTipRuns(tipYouRemove, "emoji", emoji), re.Count
		return lastTip.txt
	}
	names := make([]string, 0, len(users)+1)
	self := false
	for i, id := range users {
		if id == selfID {
			self = true
			if i == 0 {
				names = append(names, tokenNS.T("You"))
			} else {
				names = append(names, tokenNS.T("you"))
			}
			continue
		}
		n := id // no core (tests): the id
		if app := h.Core(); app != nil {
			// TooltipMemberName (NZA6): the member's name, or the subtler
			// BaseMissingMember (flowTip's bar) for the unknown stub, which
			// the lookup asked for ("names" brings the name), and for a
			// member users/info didn't return; never the id
			switch u, ok := app.User(id); {
			case ok:
				// getPrefCompliantMemberNameById (R6Qy I): "Name
				// hidden" for someone hidden, else under
				// display_real_names getMemberRealName (hWCs wg:
				// profile.real_name || real_name), else the display
				// name; the sender line's rule (core.User.RealName,
				// trimmed, and none for a lone U+200B, where Slack
				// prints the invisible name)
				n = u.Name
				if app.UserHidden(id) {
					n = membersNS.T("Name hidden")
				} else if uipref.Get().DisplayRealNames && u.RealName != "" {
					n = u.RealName
				}
			case app.MissingMember(id) == core.MemberNonExistent:
				n = tipMissingGone
			default:
				n = tipMissing
			}
		}
		names = append(names, n)
	}
	if len(names) > 1 && over {
		names = append(names, reactionsNS.T("others"))
	}
	var txt string
	switch {
	case len(names) == 1 && !self:
		txt = reactionTipRuns(tipUser, "user", names[0], "emoji", emoji)
	case self:
		txt = reactionTipRuns(tipUsersAndYou, "users_and_you", listify(names), "emoji", emoji)
	default:
		txt = reactionTipRuns(tipUsers, "users", listify(names), "emoji", emoji)
	}
	lastTip.txt, lastTip.count = txt, re.Count
	return txt
}

// getTip's strings (the reactions I18n), as the pinned bundles key them.
const (
	tipYouRemove   = `You (click to remove) <span className="c-tooltip__subtitle">reacted with {emoji}</span>`
	tipUser        = `{user} <span className="c-tooltip__subtitle">reacted with {emoji}</span>`
	tipUsersAndYou = `{users_and_you} <span className="c-tooltip__subtitle">reacted with {emoji}</span>`
	tipUsers       = `{users} <span className="c-tooltip__subtitle">reacted with {emoji}</span>`
)

// reactionTipSubtitle starts an unmarked tooltip's subtitle run (a plain
// text tooltip: tests, plugins).
const reactionTipSubtitle = "reacted with"

// listify joins names as Slack's listify does in the locale: "A", "A and
// B", "A, B, and C" in en-US (the serial comma from three on).
func listify(names []string) string { return i18n.Listify(names, false) }

// reactionAria is the pill's aria-label (Reaction 9FoR): "{count}
// reaction(s), react with {name} emoji", the name's _ and - read as spaces.
func reactionAria(re *core.Reaction) string {
	word := "reactions"
	if re.Count == 1 {
		word = "reaction"
	}
	return strconv.Itoa(re.Count) + " " + word + ", react with " + emojiPhrase.Replace(re.Name) + " emoji"
}

// emojiPhrase reads an emoji name as words (Lf9r: _ and - become spaces).
var emojiPhrase = strings.NewReplacer("_", " ", "-", " ")

// reactionCount is the pill's count as formatNumber writes it (en-US
// grouping: 1,234).
func reactionCount(n int) string {
	s := strconv.Itoa(n)
	if n < 1000 && n > -1000 {
		return s
	}
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	for i, ch := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(ch)
	}
	return b.String()
}

// skeleton draws a loading placeholder row.
func skeleton(gtx layout.Context, c *colors, i int) layout.Dimensions {
	w := gtx.Constraints.Max.X
	h := dp(gtx, 60)
	padX := dp(gtx, mt.chanPadX)
	a := dp(gtx, mt.avatar)
	rrect(gtx.Ops, image.Rect(padX, dp(gtx, 8), padX+a, dp(gtx, 8)+a), avatarRadius(a), c.Skeleton)
	cx := dp(gtx, mt.chanContentX)
	widths := []int{120, 90, 160}
	nw := dp(gtx, float32(widths[i%3]))
	rrect(gtx.Ops, image.Rect(cx, dp(gtx, 10), cx+nw, dp(gtx, 22)), dp(gtx, 6), c.Skeleton)
	bw := (w - cx - padX) * (60 + (i*23)%35) / 100
	rrect(gtx.Ops, image.Rect(cx, dp(gtx, 30), cx+bw, dp(gtx, 42)), dp(gtx, 6), c.Skeleton)
	return layout.Dimensions{Size: image.Pt(w, h)}
}

// pinnedRuns appends PinnedLabel (boot-shared GSoE) to runs: "Pinned by
// you" for the viewer, "Pinned" without a pinner, else the message
// string "Pinned by {member}" whose member is renderPinnedBy's MemberLink
// (25Rg, class c-message_kit__labels__link): MemberName's bold name, a
// ButtonLink in the label's colour, underlined under the pointer; a
// click opens the member's profile (openProfile) and the pointer resting
// on it opens their hover card (ProfileHoverTrigger, QvaD). Until core
// knows the member the label reads "Pinned".
func (r *row) pinnedRuns(gtx layout.Context, rc *rowCtx, runs []labelRun) []labelRun {
	by := r.m.PinnedBy
	if r.pinnedLink.Clicked(gtx) && by != "" {
		rc.h.OpenProfile(rc.origin(image.Point{}), by)
	}
	name := ""
	if by != "" && by != rc.selfID {
		if app := rc.h.Core(); app != nil {
			if u, ok := app.User(by); ok && u.Name != "" {
				name = u.Name
			} // else asked for: "Pinned" until "names"
		}
	}
	if name == "" {
		return append(runs, labelRun{text: pinnedLabel(rc, by)})
	}
	for _, p := range msgNS.RT("Pinned by {member}", "member", "\x00") {
		if p.Arg == "member" {
			runs = append(runs, labelRun{text: name, btn: &r.pinnedLink, bold: true, hov: &r.pinnedHov, user: by})
			continue
		}
		runs = append(runs, labelRun{text: p.Text})
	}
	return runs
}

// pinnedLabel is PinnedLabel's text when it has no link: "Pinned by
// you", "Pinned" (and "Pinned by Name" in plain text, for callers that
// draw no link).
func pinnedLabel(rc *rowCtx, by string) string {
	switch {
	case by == "":
		return msgNS.T("Pinned")
	case by == rc.selfID:
		return msgNS.T("Pinned by you")
	}
	if app := rc.h.Core(); app != nil {
		if u, ok := app.User(by); ok && u.Name != "" {
			return msgNS.T("Pinned by {member}", "member", u.Name)
		} // else asked for: "Pinned" until "names"
	}
	return msgNS.T("Pinned")
}

// ProgressiveDisclosureSuccessCoachmarkWrapper wraps the message's gutter
// and content in Slack (props.msg); Clack has no coachmarks, so its native
// is the gutter. Plugins provide context here (ShowSendingBot's sender for
// grouped rows' compact gutters).
func (r *row) coachmarkProps() slackc.Props {
	return slackc.Props{"$key": r.ts, "msg": r.message(), "coachmarkName": "", "isOpen": false}
}

func (r *row) layoutCoachmark(gtx layout.Context, _ slackc.Props) layout.Dimensions {
	return slackc.Component(gtx, "MessageKitGutter", r, (*row).gutterProps, (*row).layoutGutter)
}

// placeCall replays a recorded layout at (x, y).
func placeCall(gtx layout.Context, c op.CallOp, x, y int) {
	t := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	c.Add(gtx.Ops)
	t.Pop()
}

// nbsps caches the message font's no-break space advance per scale.
var nbsps = map[float32]int{}

// nbspWidth is the advance of the " " getCompactMessageBody puts
// between the sender and the text (the 15px message font).
func nbspWidth(gtx layout.Context, th *theme.Theme) int {
	k := gtx.Metric.PxPerSp
	if w, ok := nbsps[k]; ok {
		return w
	}
	s := textStyle{size: 15}
	w := measure(gtx, th, s, "x x").X - measure(gtx, th, s, "xx").X
	nbsps[k] = max(w, 0)
	return nbsps[k]
}

// inlineBody reports whether, under Compact, the body's first line flows
// on from the sender: CompactBlocks renders the blocks inline only when
// every block is rich_text (a message without blocks is its inline
// text, MessageText inline), and inside them only the first
// .p-rich_text_section is inline (.p-rich_text_block--inline); a list, a
// quote, a code block, a file or a card starts on the next line.
func (r *row) inlineBody() bool {
	bs := r.rv.Doc().Blocks
	if len(bs) == 0 || bs[0].Kind != richtext.Paragraph {
		return false
	}
	raw := r.m.Blocks
	if len(raw) == 0 {
		return true
	}
	if len(r.richRaw) != len(raw) || &r.richRaw[0] != &raw[0] {
		r.richRaw, r.allRich = raw, allRichText(raw)
	}
	return r.allRich
}

// allRichText: msg.blocks is empty or only rich_text blocks.
func allRichText(raw []byte) bool {
	if len(raw) == 0 {
		return true
	}
	var bs []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &bs) != nil {
		return false
	}
	for _, b := range bs {
		if b.Type != "rich_text" {
			return false
		}
	}
	return true
}

// statusBorder strokes Compact's .c-custom_status box around content r
// (1px border, 1px 2px padding, radius 5) and returns the left inset (3px)
// content r moves by.
func statusBorder(gtx layout.Context, c *colors, r image.Rectangle) int {
	in := dp(gtx, 3)
	b := image.Rect(r.Min.X, r.Min.Y-dp(gtx, 2), r.Max.X+2*in, r.Max.Y+dp(gtx, 2))
	border(gtx.Ops, b, dp(gtx, 5), max(dp(gtx, 1), 1), c.HeaderBorder)
	return in
}

// logBarCancels logs a reply bar press that ended without a click: the
// release came off the bar, or Gio cancelled the press (a grab, the
// window losing the pointer). Karim had to click the bar twice
// (2026-12-19) and no test reproduced it; the log says which it was.
func (r *row) logBarCancels(ch, ts string) {
	for _, p := range r.threadBtn.History() {
		if !p.Cancelled || !p.Start.After(r.barCancelAt) {
			continue
		}
		r.barCancelAt = p.Start
		log.Printf("ui: reply bar press on %s %s ended without a click after %v (hovered %v at the end)",
			logtag.ID(ch), logtag.ID(ts), p.End.Sub(p.Start).Round(time.Millisecond), r.threadBtn.Hovered())
	}
}
