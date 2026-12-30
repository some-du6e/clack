package messages

import (
	"image/color"

	"gioui.org/layout"
	"gioui.org/widget"

	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
)

// Slack's class names and attributes on the native widgets
// (docs/PLUGINS-components.md §2.3), so plugin and user CSS match them.
// Each Enter costs one atomic load while no CSS is installed.
var (
	paneClass   = slackc.Class("p-message_pane")
	threadClass = slackc.Class("p-flexpane p-threads_flexpane")
	listClass   = slackc.Class("c-message_list c-virtual_list", "role", "list", "data-qa", "slack_kit_list")
	itemClass   = slackc.Class("c-virtual_list__item", "role", "listitem")

	// MessageBackground; mods: hovered, thread message, thread root,
	// Slackbot custom response (core.Message.SlackbotCustomResponse).
	msgClass = slackc.Class("c-message_kit__background c-message_kit__message", "data-qa", "message_container").
			Mods("c-message_kit__background--hovered", "c-message_kit__thread_message", "c-message_kit__thread_message--root",
			"c-message_kit__background--labels--custom_response")
	gutterClass      = slackc.Class("c-message_kit__gutter")
	gutterLeftClass  = slackc.Class("c-message_kit__gutter__left")
	gutterRightClass = slackc.Class("c-message_kit__gutter__right")
	avatarClass      = slackc.Class("c-avatar c-base_icon c-message_kit__avatar").Tag("span")

	compactTSClass       = slackc.Class("c-link c-timestamp p-message_pane_message__compact_timestamp").Tag("a")
	threadCompactTSClass = slackc.Class("c-link c-timestamp p-thread_compact_gutter_generic").Tag("a")
	senderClass          = slackc.Class("c-message__sender c-message_kit__sender", "data-qa", "message_sender").Tag("span")
	senderBtnClass       = slackc.Class("c-link--button c-message__sender_button", "data-qa", "message_sender_name").Tag("button")
	tsClass              = slackc.Class("c-link c-timestamp").Tag("a")

	msgBlocksClass = slackc.Class("c-message__message_blocks", "data-qa", "message-text")
	blocksClass    = slackc.Class("c-message_kit__blocks c-message_kit__blocks--rich_text")

	reactionBarClass = slackc.Class("c-message_kit__reaction_bar c-reaction_bar", "data-qa", "reaction_bar")
	// mods: the viewer reacted.
	reactionClass    = slackc.Class("c-button-unstyled c-reaction", "data-qa", "reactji").Tag("button").Mods("c-reaction--reacted")
	reactionAddClass = slackc.Class("c-button-unstyled c-reaction_add", "data-qa", "add_reaction_button").Tag("button")
	// the pill's count and "…" (Reaction: span.c-reaction__count, the
	// truncation span), drawn inside the pill's button
	reactionCountClass = slackc.Class("c-reaction__count").Tag("span")
	reactionTruncClass = slackc.Class("c-reaction__truncation", "data-qa", "reaction-truncation").Tag("span")

	// MessageActions; mods: its position (actsDefault, actsAbove,
	// actsInside: list.go actionsAt)
	actionsClass = slackc.Class("c-message_kit__actions c-message_actions__container c-message__actions").
			Mods("c-message_kit__actions--default", "c-message_kit__actions--above", "c-message_kit__actions--inside")
	actionBtnClass = slackc.Class("c-button-unstyled c-icon_button c-icon_button--size_small c-message_actions__button c-icon_button--default").Tag("button")

	flexHeaderClass  = slackc.Class("p-flexpane_header")
	flexControlClass = slackc.Class("c-button-unstyled c-icon_button c-icon_button--size_medium c-icon_button--default p-flexpane_header__control", "aria-label", "Close").Tag("button")

	// the reply bar (ThreadReplies) and its parts
	replyBarClass   = slackc.Class("c-message__reply_bar c-message_kit__thread_replies")
	replyCountClass = slackc.Class("c-link--button c-message__reply_count", "data-qa", "reply_bar_count").Tag("button")
	replyDescClass  = slackc.Class("c-message__reply_bar_description").Tag("span")
	// the label line above the name ("Pinned by …", "Only visible to you")
	labelsClass     = slackc.Class("c-message_kit__labels")
	labelsTextClass = slackc.Class("c-message_kit__labels__text").Tag("span")
	// "replied to a thread" under a broadcast reply's name
	preambleClass     = slackc.Class("c-message__broadcast_preamble").Tag("span")
	preambleLinkClass = slackc.Class("c-link c-message__broadcast_preamble_link").Tag("a")
	// ThreadBroadcastFooter's "View newer replies" (a ButtonLink)
	broadcastFooterClass = slackc.Class("c-link--button c-message__broadcast_footer c-message_kit__broadcast_footer",
		"data-stringify-ignore", "true").Tag("button")

	mrkdwnClass        = slackc.Class("p-mrkdwn_element")
	memberLinkClass    = slackc.Class("c-link c-member_slug c-member_slug--link").Tag("button")
	channelEntityClass = slackc.Class("c-inline_channel_entity").Tag("span")

	// the header's row (XVla: .p-flexpane_header__primary, a flex row):
	// what a ThreadSearchButton patch renders (ThreadJump's button) is
	// one of its items
	flexPrimaryClass = slackc.Class("p-flexpane_header__primary").FlexItems()

	// the thread header's channel name (Slack's threads Header NCqL:
	// InlineChannelEntity className p-threads_flexpane__header_channel_name,
	// truncate)
	thrHeaderEntity = slackc.NewChannelEntity("p-threads_flexpane__header_channel_name", true)
)

// tbQA are the toolbar buttons' data-qa values (live client).
var tbQA = [tbCount]string{"add_reaction", "jump", "start_thread", "share_message", "save_message", "add_to_list", "more_message_actions"}

var colorNone color.NRGBA

// btnState is a button's CSS state (hover, keyboard focus, active); 0
// without asking anything while no CSS is installed.
func btnState(gtx layout.Context, b *widget.Clickable) css.State {
	if slackc.Styles.Empty() {
		return 0
	}
	var s css.State
	if b.Hovered() {
		s |= css.StateHover
	}
	if gtx.Focused(b) {
		s |= css.StateFocus | css.StateFocusVisible
	}
	if b.Pressed() {
		s |= css.StateActive
	}
	return s
}

func hoverState(hovered bool) css.State {
	if hovered {
		return css.StateHover
	}
	return 0
}
