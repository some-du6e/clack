# Activity: Slack's model and Clack's port (2026-11-09, branch `activity-parity`)

Source: Slack's web client, build `a84662d2` (`_x_id` prefix), public CDN
chunks fetched without a cookie (`gantry-v2-async-client-activity-*` and the
webapp build's `gantry-v2-shared-boot-async`, which carries the Activity
components; `application.js` and `client-boot` for the fetchers and RTM
handlers). Module ids are the webapp build's unless marked "gantry". Nothing
was opened in a live Slack client for this pass; the layout measurements in
docs/FIDELITY.md (round 2) and docs/VIEWS-AUDIT.md still stand.

## Page

- **Route.** The rail's Activity tab is `ActivityInbox` when `activity_inbox`
  is on (gantry `5Ns/ Lh`); `client-activity-inbox-view` mounts it, and
  without the experiment falls back to the old `ActivityList` sidebar.
- **Header, tabs, filter bar, empty states, settings menu, "+" menu, bulk
  select.** Unchanged in this pass; see docs/VIEWS-AUDIT.md (ActivityPage,
  ActivityPageTabs, ActivityFilterBar, ActivityFilterByMenu,
  ActivityFilterBulkAction, getActivityEmptyStateData).
- **Row layout.** `ActivityRowContentMultiLine` (Detailed) and
  `ActivityRowContentSingleLine` (Dense) from the gantry build: see "Which
  build" below (an earlier pass of this doc described the webapp build's
  grouped `ActivityRowContentDetailed`, which Slack's CSS no longer
  styles).

## Feed

- **activity.feed** (fetcher params, unchanged): `limit 20`, `types`,
  `mode chrono_v1`, `archive_only`, `priority_only`, `is_activity_inbox`,
  `unread_only`, `only_salesforce_channels`, `exclude_automations`,
  `automations_only`, `cursor`. The "all" types are hgTi `j`: mentions
  (+ `unjoined_channel_mention` behind an experiment), threads, reactions,
  apps, dms (+ `prejoin_dm_welcome_party_alert`), invitations
  (+ `quietly_added_to_channel` behind an experiment; Ku1y `j` in build
  c07ab895506f never asks for `team_joiner_invite`, which only the
  Invitations filter requests),
  channel, reminders (when `global_reminders_in_activity`), and
  `list_record_edited`.
- **Writes.** `activity.markRead`, `activity.markUnread {entries}`,
  `activity.archive` / `activity.unarchive` (Clear / Restore),
  `activity.markAllRead`, and **`activity.clearBefore {before_ts, filters}`**
  (`activityClearBeforeFetcher`; `createApiMethodFetcher` snake-cases the
  args; the filters are uby+ `o`: `entry_types`, `channel_ids`,
  `unread_only`, `archive_only`, …). New in core: `ClearActivityBefore`.
- **Realtime** (gantry boot-render `handleActivityRTMEvent`): `activity`
  with subtype `activity_updated` (patch the entry), `activity_deleted`
  (drop it), `activity_invalidated` (refetch); also
  `activity_clear_all_completed` (an undo toast) and
  `activity_views_updated` (saved views). Clack now drops deleted entries;
  updated and invalidated were already handled.

## Each row (activity_slack.go)

**Destination** (hliv `gA`): list entries → List; `generic_system_alert` →
System; `saved_reminder` → by `item_type` (reminder → Later, file/canvas →
File, list_record → List, message → the channel's type); an app or bot DM →
App; channel invites (`internal_channel_invite`, `quietly_added_to_channel`,
external invites) → Invitation; `team_joiner_invite`,
`prejoin_dm_welcome_party_alert` → Workspace invitation; else channel /
DM / MPDM from the conversation.

**Which build.** The previous pass read the webapp build's components
(`gantry-v2-shared-boot-async`, SLUr/aJri). The rows Slack ships come from
the gantry build's `client-boot-render` (module U5s4:
`ActivityRowContentMultiLine`, `ActivityRowContentSingleLine`; Gjwd, VeYL,
QTZf, laKt), which is what `client-boot-styles.cf726c4f2eaecc74.min.css`
styles: that CSS has the multi-line and single-line rows' classes
(`activity_multi_line_row_content__entry_footerWithTypeIcon`, `__status`,
`activity_single_line_row_content__*`) and none of the grouped grid the
webapp build's `ActivityRowContentDetailed` uses. Both rows render when
`activity_entry_layout_revisions_2` (5Ns/ `xi`) is on, which also switches
the footer strings below. The live measurements (FIDELITY round 2: name at
+14, avatar at +18, footer 8px under the body, 97px for a one-line body;
the 5px/2px status column) are the multi-line row's CSS exactly.

**Detailed row** (`ActivityRowContentMultiLine`): container
`--grouped --detailed --multi-line`, padding 12px 20px 12px 16px in the
bordered-separators list, 1px `otl-ter` bottom border; read rows
`--read-fill` (`base-sec`), unread `base-pry`, selected `base-hgl-3`,
hovered `base-pry` under `base-pry-hover`. Grid gap 8px: the avatar
(padding-top 6px, opacity .8 until unread), the stack (padding-top 2px):
the name row (22px, gap 8px: the sender, `content-sec` 400 / unread
`content-pry` 900; the timestamp, 13px, 54px wide, `content-ter`), the
body (15px/22px, `content-sec` / unread `content-pry`, 2 lines), the
footer (padding-top 8px, 13px/18px `content-ter`); then the status column
(padding 5px 0 2px).

**Footer** (VeYL `getFooterContent`, revisions on): the 16px type icon
when the item's icon kind is a standalone one (Gjwd `PJ`: thread,
at_mention, invite, list, canvas, file, reminder, later), 4px, then the
text, shown for the destinations in 0S4w `bi` (channel, mpdm, dm, app,
list, invite, workspace_invite, file). The destination is bold
(`activity_row_content__footer_name`, 700):

| item | footer |
|---|---|
| mentions (keyword too) | Mention in **#channel** (+ " thread" in a thread) |
| thread_v2 | Thread in **#channel** |
| message_reaction | **#channel** |
| channel post | **#channel** |
| dm / mpdm / app | **Direct message** / **the group's names** / **App** |
| invitations / joiner, prejoin | Invitation / Workspace invitation |
| saved_reminder | Reminder from **#channel** (message, file, canvas, list item), else Reminder |
| list items with an item | Mention in **▤ {list}** |

The channel in the footer and the Dense location is VeYL's destination,
an `InlineChannelEntity` (client-boot X3qV; `internal/ui/chanent`): the
hash and the name for a public channel (Clack draws `#name` as text), the
lock-filled icon and the bare name for a private one (no `#`), archive /
archive-filled and "name (archived)" for an archived one. A channel the
store can't name (not loaded, or a stub named by its id) is Slack's
unknown stub: the hash and MissingText's loading bar (8px, base-ter, 80,
120 or 160px) while core looks it up (`core.LookupConv`, getChannelById's
fetch), then the row is described again with the name on core's "names";
one conversations.info doesn't know is BaseMissingChannel's chip, the lock
and "Private channel". The raw id never shows. An invite's text
("invited you to <#C|label>") takes getDisplayNameForChannel's label:
`#name`, a private channel's bare name, `unknown-channel`.

Icon kinds (Gjwd `getActivityIconType`): mentions and code review →
at_mention (`mentions`), bot DMs → app, dm/mpdm → dm, threads → thread,
invitations and joiners → invite (`paper-plane`), reactions → reaction,
reminders → their item (`file`, `lists`, `canvas`, else later:
`bookmark`), channel posts → channel, alerts and prejoin → notification,
anything else at_mention.

**Dense row** (`ActivityRowContentSingleLine`): container `--dense
--design-v3 --grouped`, 50px (padding 10px, the sides 20px), the same
backgrounds and border. One line, gap 8px: the leading block (200px;
100px in a container 300px or narrower) with the user (the 20px avatar,
opacity .8 until unread; the sender, 15px, `content-sec` 400 / unread
`content-pry` 700) and the status (the unread badge, then the 20px type
icon in `content-ter`, the reaction's emoji for reactions, for any item
whose destination is known); then the centre (gap 16px, 4px at 625px or
narrower): the message (15px, one line), the location (13px, 100px, 224px
from 800px; the destination's label, bold when unread) and the timestamp
(13px, 54px, right-aligned, hidden while the row is hovered). The hover
actions sit centred on the row's right edge (-4px).

**Unread badge** (`ActivityRowContentStatusIndicatorWithResolvedReply`):
`c-badge--themed --circle` with the standalone override: 20px tall, min
20px, padding 0 8px, 10px 700, `theme-base-imp` / `theme-content-imp`.

**Sender** (laKt `ActivityRowContentSenderName`; both rows pass density
"dense"): an external invite's
"{user} from {team}" (the team name after the user in Detailed; "Slack
Connect Invitation" before the invite loads); "Slack" for system alerts;
"Reminder" for reminders; the app for app messages; reactions
(`ReactionSender`): the reactor, "{name} +{n}" when other people reacted
too; threads (`ThreadSender`): the reply's author, "+{n}" for the root's
other participants (not you, not Slackbot); "Slackbot"; else the person.
A sender the store can't name yet (getMemberById's unknown stub while
users/info runs) or one it didn't return is `BaseMissingMember` with no
type, so its default "unknown": MissingText's filled 120×8 bar on the
name's line and "Loading…", never the id. `ReactionSender` draws it while
the reactor's name is "" (no "+{n}"), `ThreadSender` while any other
participant's is (getPrefCompliantMemberNameById, else getBotNameById); an
external invite's inviter without a name is blank next to the team
(`BaseInviteSenderName`). A group DM's destination is
getMpimDisplayNameAlphabetical: the members the store can name, sorted
(QJub), the rest left out. The row is described again on the "names"
event that lists a member it drew without a name
(`internal/ui/views/missing_member.go`; `TestActivityUnknownMembersNeverIDs`).

**Body** (w4rX `ActivityRowContentDetails`): the message (2 lines Detailed,
1 Dense) with "You: " when you wrote it; reactions (QTZf `ReactionContent`): "Reacted {emoji} to:" (Detailed) or
"Reacted to:" (Dense) and your message on one line; reminders: "{author}: " and the message,
the reminder's text, or "You set a reminder about this file"; internal
invites: "invited you to #channel"; external: "invited you to #channel" /
"invited you to direct message" / "You received an invitation that has been
ignored, expired, or is no longer available for another reason."; joiner:
"Accepted your invitation to join Slack — take a second to say hello." or,
for the reminder, "Joined your workspace. A welcome from you will help them
get started."; prejoin: "Was invited to join {team} — take a second to say
hello."; lists (`ListContent`, for entries with an item; approvals have none):
"@mention • {column} • {item}", "Edited {item}: {column}", "Assigned to
you: {item}", "List update: {item}", where {item} is Hi+d `ListItemName`:
the list-item icon (not in "List update:") and the item's title, "Untitled
item" until the list loads; an unknown message is Slack's loading shimmer.
The to-do and approval entries have no sender (hliv `EM` falls back to the
message author, which they don't have): Slack's shimmer.

**Status** (Gh4i `getStatusIndicator`, hliv `g_`): unread rows show a count
badge; the count is the bundle's for dm, mpdm, bot DMs, channel posts and
threads (sGb0 `oY`), else 1.

**Hover actions** (Gh4i `ActivityRowContentActions`): Mark as read
(`mark-as-read`) while unread; Mark as unread (`mark-as-unread`) once read,
never for reactions; Clear (`eraser`), or in Cleared items Restore
notification (`eraser-filled`); More actions (`ellipsis-vertical-filled`).
The bar is as wide as its buttons.

**Item menu** (HGmO `getActivityItemMenuTemplate`, the same template for
More actions and the row's context menu): Mark as read / Mark as unread
(U), Add to-do / Remove to-do (A; Save for later / Remove from Later without
`later_todos`); Remind me about this ▸ In 20 minutes, In 1 hour, In 3 hours,
Tomorrow, Next week; Get notified about new replies / Turn off notifications
for replies (threads); Mute channel / Mute conversation (at_user,
at_user_group, channel invites); Copy link (the message's; see "Row
actions" for the rows added since); Clear all
before… (`ClearAllBeforeDialog`: "Clear all before this?", "This will clear
all notifications older than this one from your activity feed." or "…
matching your current filters …", Cancel / Clear); Open in home.

**Click** (DKeS `handleOnClickActivityItem`): marks read
(`activity.markRead`), selects the row and opens the conversation, a thread
reply in its thread; lists open the item, invites the invite. Unchanged.

**Loading.** First page: shimmer rows (`ActivityItemLoading`). Next pages:
`ActivityRowLoader`, a spinner (Clack drew two skeleton rows: now a
spinner).

## Layout setting (Dense / Detailed)

- **Where Slack keeps it.** Not in localStorage or users.prefs: the
  Activity store is created with `persistenceEnabled: !1`. Slack's
  `fetchActivityViews` reads `activity.views`, which answers the saved
  views (each with `density`) and global `prefs {sort, density}`;
  `formatFilterViewState` lays `prefs.density` over every view when
  `activity_global_settings` (5Ns/ `XW`) is on, and maps the API value
  with `getDensityFromApiDensity` ("dense", else Detailed/"compact").
- **Where it writes.** With `XW` on the toggle sits in the page header
  (`ActivityFilterLayoutToggle` with entry point HEADER, as on the
  audited account) and calls `updateAllActivityViewsByApi`:
  `activity.prefs.update {density: "dense"|"compact"}`. With `XW` off the
  toggle is in the filter bar and `updateActivityViewsByApi` saves a
  custom view's density through `activity.views.update`, but for the All
  view only changes the page's state, so it doesn't survive a reload.
- **Clack.** core `ActivityDensity` / `SetActivityDensity` do the same;
  the view loads it on first open and saves on every toggle (a failed
  write switches back). The toggle's icons are Slack's `table` (Detailed)
  and `menu` (Dense).

## Colours

The row, page and text colours above are Slack's tokens, light and dark,
as Clack already carries them (internal/ui/slackc/css/slackvars.go, read
from the web client): `base-pry` #fff / #1a1d21, `base-sec` #f8f8f8 /
#1a1d21, `base-hgl-3` #fffae0 / #2f1e00, `base-pry-hover` #4544470f /
#f8f8f814, `otl-ter` #5e5d6021 / #797c814d, `content-pry` #1d1c1d /
#f8f8f8, `content-sec` #454447 / #b9babd, `content-ter` #5e5d60 /
#9a9b9e. Fixed this round:

- The pressed Unreads filter (`p-activity_ia4_page__filter_bar--active`)
  is `light-dark()`: light `base-hgl-1` #e3f8ff with an `otl-hgl-1-sec`
  border and `content-hgl-1` #1264a3 text; dark `base-hgl-2` #05241b with
  a `plt-jade-10` #083f2e border and `plt-jade-80` #8dd2b5 text (green,
  not blue); hovered, `base-hgl-1` with a `content-hgl-1` border and text.
- The `theme-*` tokens follow the account's Slack theme (ia_theme), as in
  Slack: the selected tab's underline (`theme-base-pry`), the unread dots
  and count badges (`theme-base-imp` / `theme-content-imp`). Clack's views
  had Aubergine's fixed; they now take the theme's when it isn't the
  default.

## Tests and fixtures

- `internal/core/testdata/activity_feed.json`: one entry per type (38),
  now with reactions by several people, a busy thread, a group DM, a
  joiner reminder, a revoked Slack Connect invite, a file reminder and a
  message of your own.
- `internal/fakeslack/activity.go` (Size.Views): `activity.feed` with one
  entry per rendered type about ViewsChannel's messages, filtered by
  `types`, `unread_only`, `archive_only`, with read and cleared state;
  `messages.list` for them; every write recorded.
- `TestActivityFakeslackFeed`, `TestActivityFakeslackFiltersAndReads`,
  `TestActivityClearBefore` (core); `TestActivityEveryItemTypeRenders`
  (each row's sender, footer, icons, body, subtext), `TestActivityHoverButtonsLikeSlack`,
  `TestActivityItemMenuLikeSlack`, `TestActivityClicksMarkRead`,
  `TestActivityRowContextMenu`, `TestActivityRealtimeDelete`,
  `TestActivityParityShots` (views).
- Screenshots: the activity-shots workflow's artifact (Detailed and Dense,
  light and dark; hover bar, item menu, Clear all before, light and dark),
  and `side-{detailed,dense}-{light,dark}.png`: Clack's rows next to the
  same rows in Slack's markup under Slack's shipping CSS and tokens
  (.github/scripts/activity_ref.py; avatars are grey squares and messages
  plain text on the Slack side).
- `TestActivityDensityRoundTrip` (core, fakeslack's `activity.views` /
  `activity.prefs.update`), `TestActivityDensityPersists`,
  `TestActivityDenseRowLikeSlack` (views).

## Row actions (2026-11-10, branch `activity-rows`)

Read from the same gantry build (`client-boot-render.777e711847af270a`,
`client-boot-shared.4f8632cd9602d1fa`, `client-boot.bac7c893b49156a7`,
`modern.vendor.99445d7c5cf41877`; public CDN, no cookie). Nothing was
opened in a live Slack client and no write reached the real account: every
call below is tested against internal/fakeslack (`ActivityWrites`).

**Read rows' marks** (U5s4 `ActivityRowContentStatusIndicatorWithResolvedReply`,
inline, as both shipping rows use it). After the unread badge, in order:
the completed to-do (a saved reminder whose saved item isn't incomplete,
rZx3 E8: `check-filled`, "You completed this to-do" + "On {date_slash}"),
Draft (a draft in the conversation or thread, for thread_v2 / dm / channel
/ bot_dm_bundle: `edit-filled`, 'Draft: "{60 chars}"'), You replied (rZx3
`getYouRepliedMessageTs`: a thread whose latest_ts isn't the feed_ts; a
mention whose thread or channel's latest message is yours and newer; a DM,
group DM, app DM or channel post whose latest message is yours and newer
than the entry; svza `RepliedBadge` compact, `check-filled`), You reacted
(rZx3 jW: your reactions on the feed_ts message, svza `ReactedBadge`
compact, `check-filled`, "You reacted: :a: :b: :c: +n more"); none
otherwise. All are `status_icon --circle --compact`: a 20px `plt-gray-10`
circle, the 12px glyph in `content-pry`, in the 24px status slot, the
tooltip below. Agent status and typing come first (see "Experiments"
and "Leftovers").

**Badges.** The text badges (Draft `lagoon`, Replied `grass`, Incomplete
`honeycomb` / Completed `lagoon`) are Pck2
`ActivityRowContentTimestampAndActionsWithResolvedReply`'s, drawn only
with `activity_inbox` off (`!A &&`) and only by the old
`ActivityRowContentDense` / `ActivityRowContentDetailed`; the shipping
multi-line and single-line rows pass `hideTimestamp` and
`hideStatusIndicator`, so they never show. Clack draws the inbox rows, so
they're left out. There is no "Needs reply" string anywhere in the build,
and no VIP badge on a row (VIP is a filter view, `filterVipSelected`).

**Reminders.** Mark Complete (xSv9 `ActivityItemMarkCompleteButton`,
shown while E8 says incomplete): in Detailed a small button (28px,
`margin-top: 12px`, the `check` icon then "Mark Complete") under
ReminderMessage / ReminderText's body (not under the file reminder's "You
set a reminder about this file"); in Dense the hover bar's first button
(`markCompleteIconButton`: `base-inv-hgl-2` under `content-inv-pry`, 12px
and a rule after). It calls CCch `onToggleComplete` →
`saved.update {item_type, item_id, [ts], mark: completed, todo_state:
completed, date_due: 0}` (mheF toggle*Complete). Reschedule (Pck2
`ActivityItemRescheduleButton`, `clock`, after Mark Complete; hidden when
the saved item doesn't exist or is completed, disabled while it loads)
opens SP97 `RemindMenu` / ccoC `ReminderTimeMenu` (240px): In 30 mins, In
1 hour, In 3 hours (under "Snooze…" as "30 mins"… when overdue), Tomorrow
at {reminder_notification_time}, Monday at {…} (2a23 calculateDueDateTs:
9:00, the DND end when later, the pref), Custom… (the Reminder dialog),
then Clear reminder with a due date; each `saved.update {date_due}` (mheF
updateSavedMessage / File / Reminder). The saved items come from
`saved.get {items: [{item_id, item_type, ts, item_detail}]}` (YeRq
`getMaybeUnknownSavedItemById` → 2ar2, modern.vendor `savedGetFetcher`),
keyed by Gjwd qy. Not in Clack: the "{date} at {time}" recent custom time
(`lastSavedCustomDateReminderTs`, Later's store).

**Slack Connect invites** (Qt0R `ActivityRowContentInviteActions`, Detailed
only, in `entry_extras`; only external invites, Gjwd bL: an internal
channel invite has no buttons). 3Oc+ `SlackConnectInviteActions` lists
v+N2 FI's text actions for a received invite: Ignore (small outline) then
Accept (small primary), `margin-left: 4px`, 4px apart. Ignore opens rPCk
`IgnoreForkedModal` ("What would you like to do?": "Ignore this
invitation" and "Block invitations from this person", the icon font's
times-circle-medium / disable / chevron-medium-right, extracted into
iconfont.go); the first opens `IgnoreThisModal` (Cancel / Ignore
Invitation, danger) → `conversations.ignoreInvite {invite}` (channel) or
`sharedInvites.ignoreInvite` (DM); the second hCGE `IgnoreAllModal`
(Cancel / Block Invitations) → `conversations.ignoreUser` /
`sharedInvites.ignoreUser`, then "You won’t hear from {name} again".
Accept on a DM invite (`SlackConnectAcceptDmInviteAction`):
`sharedInvites.canAccept {sig}`; eligible and from a verified organisation
(Cfiv), `sharedInvites.accept {sig, invite}` and the DM opens; eligible
otherwise, `SlackConnectConfirmTrustModal` ("Before you accept this
invitation…", the inviter, "{name} from {team}.", the email, "This
organization has used Slack since {MMM YYYY}", Ignore / Accept
Invitation). **Left out:** Accept on a channel invite: it opens Slack's
multi-step accept modal (workspace, channel name, privacy, "Accept and
Join Channel"), which Clack doesn't have; the trust modal's 48px header
illustration (a CDN image Clack doesn't carry) and its "new account"
variant (the invite's trust level isn't in the feed).

**Sender, footer.** laKt `BaseInviteSenderName`: the inviter, the
inviting organisation's TeamIcon (16px, `margin_right_25`; the invite's
`inviting_team.icon`), and in Detailed the team's name. VeYL: an app
destination that's your Slackbot DM reads "Slackbot" when
`slackbot_unread_v2` is on (rZx3 AN), else "App"; a file destination is
`FileName` (the `file` icon and the file's title from files.info; nothing
until it loads), so a file reminder's footer is "Reminder from [file]
**title**".

**Item menu** (gantry wrqs `getActivityItemMenuTemplate`, activity inbox,
not the DMs tab): mark_as_read / mark_as_unread, save_for_later,
change_notifications | remind_submenu, notify_broadcast_mentions,
toggle_notifications_replies, mute_conversation, move_to_section,
toggle_vip_user, copy_link | summarize_thread | clear_all_before |
open_in_home, open_in_split_view, open_in_new_window. New in Clack:
- Remind ▸ Custom… (`onAddReminder` "Custom" → the Reminder dialog).
- Edit notifications (channel posts and channel invites): the
  ChannelNotificationPrefMenu as its submenu, its description the channel's
  setting ("Muted", "All new posts", "Just mentions", "Nothing").
- Move channel ▸ the sections (with a custom section), else "Move to new
  section" (Create a section with the channel).
- "Don’t notify for @here and @channel" / "Notify for @here and
  @channel" (at_channel, not muted): the channel's `suppress_at_channel`
  through `users.prefs.setNotifications`.
- Add to VIP / Remove from VIP (a DM with someone who can be one, on a
  paid team): `users.priority.add` / `remove`, "Added {name} to VIPs".
- Copy link: in the inbox it's the message's link. Clack showed the DMs
  tab's Copy ▸ Copy name / Copy link submenu; that and its Copy huddle
  link are the DMs tab's, which Clack's Activity isn't.
- Open in split view (after Open in home, not in Simplified layout
  mode): the thread or the channel in the split view, with the "Ctrl Alt
  Click" / "⌘ Opt Click" hint; that modifier click on a row does the same
  (GMkG maybeOpenInSurface). See docs/SPLIT-VIEW.md.
- **Left out:** Summarize thread (needs
  `ACCESS_SLACK_AI_CHANNEL_THREAD_SUMMARIES`, Slack AI, which the account
  lacks); Open in new window (Clack has no second window).

**Clear all, offline, saved views.** `activity_clear_all_completed` with
an undo_key raises `ActivityClearAllToast` (bottom right):
"Notifications cleared. Undo"; Undo calls `activity.clearAll {undo_key}`
(Wy3r) and says "We brought back your notifications", or "There was an
issue clearing some notifications". `ActivityRowLoader` offline shows DXqe
`InlineOfflineIndicator` (96px, 13px: `cloud-offline`, **No
connection.** "Go online to load more activity."); Slack's signal is
`connectivity.clientOnline`, Clack's a next page that failed for want of
a network. With `activity_global_settings` off the layout toggle sits in
the filter bar and each tab is its saved view with its own density
(`activity.views`); 9Gp `updateActivityViewsByApi {density, isAutoSave}`
writes `activity.views.update {view_id, sort, density}` for any view but
All, which only changes the page.

**Tests and screenshots.** `TestActivityInviteActionsLikeSlack`,
`TestActivityInviteWrites`, `TestActivityReminderWrites`,
`TestActivityClearAllViewsAndSuppress`, `TestActivityRepliedReacted`
(core, fakeslack); `TestActivityReadMarksLikeSlack`,
`TestActivityReminderActionsLikeSlack`, `TestActivityInviteButtonsLikeSlack`,
`TestActivityFooterLabelsLikeSlack`, `TestActivityItemMenuNewRows`,
`TestActivityClearAllToast`, `TestActivityOfflineFooter`,
`TestActivitySavedViewDensity` (views). The activity-shots artifact adds
`side-rows-{detailed,dense}-{light,dark}.png` (these rows next to Slack's
markup under its shipping CSS) and the toast, offline footer, invite
modals and new menu rows.

## Bulk select, saved views, sort, keys, live updates (2026-11-10, branch `activity-rest`)

Read from the gantry build (`client-boot-render.777e711847af270a`,
`client-boot-shared.4f8632cd9602d1fa`, `client-boot-vendors.a7070832025a6dd7`,
`client-boot.bac7c893b49156a7`; public CDN, no cookie) and the shipping CSS
(`client-boot-styles`, `helper-gantry-v2-styles` for the spacing helpers).
Nothing was opened in a live Slack client; every write below is tested
against internal/fakeslack only.

**Triage mode** (3x6A `$Y`: bulk action mode, P0K2 `m1`, or anything in
`bulkItems`). In it the filter bar is ActivityFilterBulkAction alone
(m+ho: Unreads, the filters, search and the right side are `!L &&`);
under it ActivityBulkSelectionBanner (i9bp: margin 0 16px 8px, padding
8px, radius 8, `light-dark(base-sec, base-ter)`, 13px/22px): "{n} items
selected on page." and, with no search, at least one row and more
loadable or not all picked, "Select everything in **{view}**" (or
"Select everything matching these filters." when the type filters
differ from the view's saved ones). That link picks every loaded row and
turns on server-side select-all (`Ro`): "Everything in **{view}** is
selected.", rows loaded later join it (eP2o), "Mark selected as read" /
"as unread" go and Clear is "Clear everything": ClearAllFilteredDialog
("Are you sure you want to clear everything matching this filter?",
'Use the "Cleared items" filter to access these once cleared.', Cancel /
Yes) → `activity.clearAll {reason: server-side-select-all-clear,
filters}` (FtTX `oe` with `read_state: reads_and_unreads`; `PK` drops
`saved_reminder` while reminders are off in Activity). Each row leads
with its checkbox (O6z2 RowCheckbox: the triage grid's 22px, the 16px
checkbox centred, the row card 10px after it and 16px short of the
right, `activity_row_content_margin_triage`); a checkbox toggles the row,
Shift toggles the range from the last pick (0lkN onSelectRow; unpicking
hands "last" to the next picked row below); a click on the row still
opens it. A picked unread row is `--bulk-selected` (base-hgl-1); a read
one keeps `--read-fill` (Slack's cascade: `.grouped.read-fill` is the
more specific rule). The select checkbox is indeterminate while only
some rows are picked. The buttons write once (`activity.markRead` /
`archive` with `{reason: bulk_mark_read | bulk_archive, entries: [{type,
key, feed_ts}]}`, `markUnread` with `bulk_mark_unread` and `ts`), are
icon-only under 415px (isSmallWidth), 8px apart (`margin_left_50`), and
disabled base-ter under content-sec without a border. "Mark selected as
unread" needs `activity_bulk_unread_tool` (5Ns/ Yw); Clear has no toast
with the activity inbox (`_ ||`); Custom select (BulkActionsSelect,
inbox only) is bulk action mode with nothing picked.

**Saved views** (GuYW ActivityInboxSavedViewTabs, rsjQ fetchActivityViews,
birT / +9Gp / r23F / dWbk, RY04). activity.views gives the views, the
global prefs and, by omission, the hidden default types. The tabs: All,
the defaults not hidden (DMs while DMs show in Activity, Vn), then the
custom views by position, each "{emoji or BGxe icon} {name}" (QIkC, 16px,
4px gap). Each view keeps its own filters while the page is open (P0K2
views[]); a custom view starts from its saved ones (formatFilterViewState:
entry_types back to the rows, unread_only, archive_only, priority_only,
channel_section_ids, channel_ids), and the feed gets them
(`priority_only`, `channel_ids`, `channel_section_ids`). Switching views
ends the bulk selection and closes the detail pane (handleViewChange). A
custom tab's context menu is Rename view / Delete view
(ActivityFilterSaveViewConfirmationModal: "Are you sure you want to delete
“{view}”?", "This view will be removed from Activity.", Delete), a
default one's (not All) Hide view (ActivityHideViewConfirmationModal,
"This tab will be hidden from Activity.", Hide). The "+"
(ActivitySuggestedTabsMenu 9av4, 280px) lists Hidden views (unhide),
Default suggestions (vzS1 cv: Unreads, Mentions, Threads, Reactions,
VIP with VIPs, minus any a view has by name or filters), Suggestions from
your sidebar (Starred, the custom sections, up to ten), Create a custom
view (`plus-filled`); with nothing to suggest it opens the modal straight
away, and past 15 views it's off. A suggestion is a view
(`activity.views.create {name, sort: newest, density: compact, filters}`)
shown at once; the view the user was on loses its unsaved filters
(`Lr("clearAllTab")`). ActivityFilterSaveViewModal (fNIs, 520px): "Create
a new view" ("View name (required)", the input container: 38px, 4px
radius, the emoji picker, placeholder "New view", "Remove emoji"; then
ActivityAddTabContent: Layout's two 76px cards without
activity_global_settings, "Only include unreads" with its switch, "Filter
by" and the rows in two columns, Sort by with VIPs), "Save this view"
(the filter menu's primary "Create Custom View", enabled with unsaved
filters; in a custom view "Save as …" ▸ New view / Current view and
"Delete View") and "Rename this view"; Slack's errors (RY04 `U_`: "There’s
already a view with this name.", "View name is required.", …) under the
input; '"{name}" has been saved successfully.' after. Realtime
`activity_views_updated {views}` replaces the views (sD/F
activityViewsUpdated).

**VIP and sort.** The filter menu's VIP row is filterVipSelected →
`priority_only=true`. Sort (1p6b G3): "Newest" and, with VIPs, "VIP
unreads on top": the header's sort button (KJvs HEADER, with
activity_global_settings on and the prototype off) and ActivitySettingsMenu's
"Sort by" and "Density" sections (vzfm, behind `activity_in_home_prototype`,
6rqO j; Density's "Multi-line rows" / "Single-line rows"). Both write
`activity.prefs.update {sort | density}` (UykM updateAllActivityViewsByApi,
every view takes it); VIP unreads on top asks for
`priority_unreads_first_v1` (TfjX w) and lists the unread VIP rows
(`entry.priority`, /29I isPriority) under "VIP unreads", then "Everything
else" (U5s4 ActivityList rows, oDbF ActivitySectionHeader: 42px, the 20px
tiles mark-as-important-filled on campfire-0/30 and notifications-filled
on base-ter, 13px/18px bold content-sec), without day dividers in the
first group or on the first row after the second header.

**Keyboard** (U5s4 ActivityList's virtual list, WbG1
useActivityItemShortcuts, N8Zu ClientKeyboardShortcutsActivity): a press
on the list focuses it; Up / Down move the focused row (items only), Enter
or Right opens it; the focused row shows its actions and, after a key, the
bordered list's focus ring (4px in, square; the Dense row's bottom 0).
U read/unread, C clear (restore in Cleared items), X pick, Space pick in
triage mode, A Save for later / Add to-do, M the custom reminder, F
forward; in triage mode Alt+U marks the picked rows read and Alt+C marks
them read and clears them. Alt+Up / Down open the previous / next row,
Shift+Alt the previous / next unread, ⌘. closes the detail pane, ⌘Z undoes
the last clear or read change.

**Order and live updates** (activity_order.go; build 35b42de8b870:
boot-shared Gfjq handleActivityRTMEvent with the inbox, activityUpdatedV2 →
client-boot PY/r pushActivityItemToStore → tsND upsertActivityRtmItem /
upsertActivityItems). Every list is sorted by um/L Y: feed_ts newest first,
then the key (localeCompare), whatever the entry's type. `activity_updated`
takes a listed entry out and puts the new copy back at its feed_ts
(getUpsertedActivityRtmItems' binary insert): the server sends a thread's
thread_v2 bundle again, same key, with each new reply's ts as its feed_ts,
so the thread goes to the top (Karim, 2026-11-21: Clack replaced it in
place, "Just now" on the last row). A new entry goes in at its feed_ts,
the end too, unless the view can't show it (reminders / DMs off in
Activity, cleared vs Cleared items, a reaction under Unreads, a non-VIP
under VIP, another type than the view's, a conversation outside its
channels and sections); a cleared one leaves. The thread_reply entries the
server pushes next to each bundle are dropped (Gfjq's allow-list), as
Clack logs. Both upserts deduplicate with 1Cyf v first: a thread_v2 whose
feed_ts is a mention's, and a dm or channel entry whose latest_ts is one,
stay out (the mention stands for them). Feed pages are merged into the
list as it is when they land, the page's copies winning (but a copy a
realtime entry brought while the request was out, when its read state
differs or its feed_ts is newer), and the list sorted, with the page's
cursor. Slack's reloads keep every row of the plain list and
getItemsRetainedOnRefresh's of a filtered one, and take rows out locally
(removeBulkItems, the invitations' tombstones, wJvP's restore); Clack's
flows read the reload instead (the peek, Undo and ⌘Z after a Clear, the
invitation answers, Clear all before this, which also marks the rows it
took), so a reload keeps ui's rows (actReloadKeeps): the page's span is
the page's (a row it no longer lists is gone, the newest too), what came
in or changed on the socket meanwhile stays, and but under Unreads the
later pages loaded stay with their cursor when the page reaches them
(the page's last row the list can hold, past a thread twin the mention
dedupe keeps out); under the VIP sort, read in the feed's order (VIP
unreads first), a row that moved down sends paging back to the page.
`activity_invalidated` fetches the feed again;
`activity_deleted` drops the entry. An unread entry newer than the last
one while scrolled down, a thread's new reply included, raises "New
activity ↑" (ActivityUnreadsBanner: 28px `#1264a3` pill 12px from the
top). Clack no longer reloads the feed on mention and count events (Slack
doesn't). Tests: TestActivityOrderLikeSlack (Karim's sequence over the
socket, then a reload and a restart), TestActivityOrderMatchesSlacksReducer
(the port against Slack's own upserts), TestActivityPlainReload,
TestActivityMergeKeepsLaterPagesOutOfTimeOrder and the reload tests in
activity_order_reload_test.go / activity_order_reload_live_test.go.

**Tests and screenshots.** `TestActivityViewsRoundTrip`,
`TestActivityViewsEvent`, `TestActivityBulkAndFilters` (core, fakeslack);
`TestActivityTriageLikeSlack`, `TestActivityBulkWritesLikeSlack`,
`TestActivityCustomViewsLikeSlack`, `TestActivityVIPAndSortLikeSlack`,
`TestActivityKeyboardLikeSlack`, `TestActivityLiveUpdatesLikeSlack`
(views). The activity-shots artifact adds activity-triage(-dense),
activity-select-everything, activity-clear-everything,
activity-plus-menu, activity-custom-tab, activity-create-view,
activity-filter-create-view, activity-settings-sections,
activity-vip-sort, activity-keyboard-focus and activity-new-activity.
The `section` and `mark-as-important-filled` glyphs are Slack's own paths
(internal/ui/icons/activity.go).

## Experiments, filters and tabs (2026-11-10, branch `exp-activity`)

Read from Slack's public CDN build `4d0c78085232` (the experiments
inventory's: `client-boot.cfcc6393f5167d58`, `gantry-v2-async-client-boot-render.8874b058602593e9`,
`gantry-v2-async-client-boot-shared.0af4dc31fb50c53b`, the inbox and empty
view chunks, `client-boot-styles`), no cookie. Nothing was opened in a
live Slack client and no experiment was overridden on the account; every
group below is tested by forcing it in core over internal/fakeslack.
The account has all six `on` (experiments.getByUser, 2026-11-10), which
are Clack's defaults too (core/sidebar_rules.go).

**The getters** (client-boot 5Ns/, core/activity_agent.go). Every one is
behind `activity_inbox`; unassigned reads as off (getGroupForUser null):
`xi` activity_entry_layout_revisions_2, `Bb`
activity_inbox_remove_persistent_detail_panel (also needs kl02 W7
isNestedSecondaryViewEnabled: nested_secondary_view on, agentic_ia off,
not the BBM mode), `zK` activity_bot_item_type_reads, `LS`
activity_automations_only, `UK` exclude_automations_filter;
agent_status_in_activity is M/qt `ji`, not behind the inbox.

**Filter menu** (vQqF useActivityFilterOptions, lCwf ActivityFilterByMenu,
g7lN labels, sTqq lists, /7yB icons). The types are Unreads, DMs (while
DMs show in Activity), Mentions, Threads, Channels set to "all new posts",
Reactions, Invitations, Apps, Reminders (while reminders do); the
additional filters VIP, Cleared items, "Exclude automations" (`apps`, with
zK), "Automations only" (`apps`, with LS), "Specific channel or section".
With UK the two automation rows go and Unreads leads the additional
filters. On the All tab and the default views (their bar has the Unreads
button) Unreads isn't listed. Rules: after Unreads and before the
additional filters (with UK only between the types and the additional
filters); "Filter by entry type" over the first type when Unreads is in
the list (13px content-ter, 16px in, 8px under), "Additional Filters" under
the last rule. The list is ceil((entries + 1, or 1.85 with Unreads) ×
28)px, clipping. With UK the menu's top has "Notifications from" (13px
content-ter) over a BasicSelect (medium, the menu's width): People, apps,
and agents / People only / Apps and agents only (lCwf ep, m+ho
onSourceChange): filterExcludeAutomationsSelected /
filterAutomationsOnlySelected, so activity.feed gets exclude_automations /
automations_only (eP2o); People only disables Apps, Apps and agents only
DMs and Reminders (sTqq pP / Fe: content-ter, the checkbox base-ter, no
clicks), and choosing one drops those types and widens a partial mention
pick to all four. The 2026-11-09 live audit (docs/VIEWS-AUDIT.md) didn't
record the select; the current build draws it in the account's group.

**Mention sub-filters** (sTqq o$). Mentions' caret ("Toggle mention
sub-filters", 2px padding, the 20px caret turned over while open) lists
@{your name}, @channel, @user-group, keyword under it, 44px in, without an
icon; not under Apps and agents only (eI). Mentions checks all four (or
none), a sub-filter flips alone, Mentions shows the dash while some are
on; the "Filters (n)" count counts each (3x6A ug). The feed's types are
Ku1y's: at_user and unjoined_channel_mention, at_channel and at_everyone,
at_user_group, keyword; a saved view keeps RmAw's entry types (at_user;
at_channel, at_everyone; at_user_group; keyword) and comes back through
sTqq G$ as sub-filters. A suggested Mentions view stores the whole type
(the list mentions too) until a reload maps it.

**"In" picker** (IKpm ActivityFilterBySpecific, ActivityFilterSearchSelect;
m+ho tn / ts). "Specific channel or section" turns on the view's
showFilterIn: the In pill after the filter button (p-refine_button
c-filter-pill: 32px, 8px in, up to 109px, 13px bold, a caret) opens at
once. It reads "In", "In: {section}" after the section's emoji or icon,
"In: {conversation}", or "In {n} places"; pressed on the All tab while it
names any. Its popover (280px, the "Ex. #project-unicorn" search, 32px rows
with checkboxes, 25px headings) lists what's picked, "Clear all" past one,
"Recent" (the conversation last open and its section, wv6G PA / YE) and,
for a query, the matching sections and conversations (up to 150). A pick
toggles channel_ids / channel_section_ids; closing it with nothing picked
turns the picker off. A saved view naming channels or sections starts
with it on (RY04). In "Create a new view" it is the full-width "Channel or
section…" field under "In" (fNIs).

**Create a new view** (fNIs ActivityAddTabContent, lCwf ADD_TAB). With UK
"Notifications from" and the select over "Filter by"; the grid lists the
sub-filters after Mentions (29px in, no icon) unless Apps and agents only;
rows the source disables are content-ter.

**Tabs** (GuYW, E/Yw DraggableDroppableTabs, 4gYA, P0K2's reducer).
Every view, the default ones too, sorts by position as strings (All
first; ties in activity.views' order). Badges are the tabs' unread counts
(3x6A cR) from client.counts' and badge_counts_updated's activity_v2
(core/activity_badges.go): with xi only All, a themed dot (the 16px circle
scaled to .4445, 8px after); without, All's themed pill (18px, 0 9px, 12px
bold) and the default views' counts (13px content-ter). Without xi the
DMs, Mentions and Threads tabs turn to their icons below 60 + 90 per
default view shown + 80 with any custom one + 36px (20px more to return),
the name or "{n} unread DMs" in their tooltips. Every tab but All drags:
half opacity, a copy at the pointer (1px otl-ter, radius 6, base-pry, 0 4px
12px theme-surf-sec), a 2px base-inv-hgl-1 bar on the left of the tab it
goes before (the last tab: its right over its right 40%). The drop is
calculateDropIndex and 4gYA R on the views list (the tabs' indexes applied
to it, as Slack does), every position numbered again, then
activity.views.update {view_id, sort, density, next_view_id} (+9Gp
isAutoSave; "" when it went last).

**Layout revisions** (xi). On: the multi-line and single-line rows and
their status slot (ActivityRowContentStatusIndicatorWithResolvedReply), no
day divider over the first row (Eojr eX v), the VIP boundary's divider
gone, a 16px spacer before "Everything else" (e0), the toggle's tooltips
"Multi-line view" / "Single-line view" above it (FgHy; with
activity_global_settings off and xi off "View as detailed / dense", with
it "Detailed / Dense view", below), ReactionContent "Reacted {emoji} to:" /
"Reacted to:". Off: "You:" before a reacted message (QTZf), one-line
messages (/ad9), a divider over a first row from another day and at the
VIP boundary (unless today), the tab badges and icon-only strip above.

**Detail panel** (Bb; ui/views/activity_panel.go). On: the inbox is Primary at
the full width and an opened item a secondary view beside it. Off: the
whole page sits in the Sidebar container (the DMs tab's column: 38%, 300
to 640px) with its own colours, and Primary always shows something: the
item, or ActivityEmptyView "Select a notification to view the details."
(15px/22px content-ter, centred, up to 320px).

**Agent status** (aEhj useAgentActivityStatus, j9ba, Opxd, j9If, BZ5B).
Channel posts, threads, DMs and app DMs of a conversation with an
agent_session or code_channel, or of a thread, show the session's status
ahead of everything in the status slot: Processing is the 16px spinner
("Working"), Suspended needs-attention ("Needs attention"). A thread's is
its root message's agent_session, a conversation's its properties'; Processing
lapses at date_status_processing_expire. Slack's live busy signals
(assistant status, streaming messages) and the Slackbot DM's sessions
aren't in Clack.

**Live updates** (sD/F activityUpdatedV2): with zK an automation's entry
(entry.is_bot) doesn't join a view that excludes automations; with LS a
person's doesn't join one limited to automations.

**Tests.** Core: TestActivityAutomationFilters, TestActivityExperimentGroups,
TestActivityAgentStatusLikeSlack, TestActivityMoveView. Views:
TestActivityFilterMenuGroups, TestActivityFilterSourceLikeSlack,
TestActivityMentionSubFiltersLikeSlack, TestActivityInPickerLikeSlack,
TestActivityTabsLikeSlack, TestActivityDetailPanelGroups,
TestActivityAgentStatusRowsLikeSlack, TestActivityLiveAutomationFilters,
TestActivityAddTabRowsLikeSlack, TestActivityDayDividersGroups. The
activity-shots artifact adds activity-filter-source, -people-only,
-mentions, activity-in-open / -picked, activity-tabs-badges /
-icon-only, activity-tab-drag, activity-detail-panel-empty / -item,
activity-agent-status, activity-create-view-source, activity-no-revisions.

## Leftovers (2026-11-12, branch `gap-w15`)

Read from Slack's public CDN build `d3de3a487b1c` (slack-datamine-plus
`build/meta.json`, captured 2026-11-12; `client-boot.1dda789952479959`,
`gantry-v2-async-client-boot-shared.f0cb243a3139a62a`,
`gantry-v2-async-client-boot-vendors.01d5fef3c8cd6893`), no cookie, and
the `client-boot-styles` CSS. Nothing was opened in a live Slack client;
every write below is tested against internal/fakeslack only.

**Where the code went.** In this build the Activity list and rows
(`ActivityList`, `ActivityRowContentMultiLine`, `ActivityRowContentSingleLine`,
`ActivityRowContentStatusIndicatorWithResolvedReply`,
`useHideActionsBehindStickyHeader`) are one boot-shared module, `5465`.
Build 4d0c78085232 had them in boot-render `Eojr`, and the 2026-11-10
passes cite them as boot-render `U5s4`. The helpers (rZx3, QTZf, laKt,
VeYL, Gjwd, oDbF, Qt0R, SKIQ) keep their ids. There is no
`reaction_bundle` type or "reaction bundle" anywhere in either build, so
that "Not done" entry was wrong. What Slack draws for reactions that Clack
didn't is below.

**Typing** (rZx3 `z8`, HCiS `rg` / `Oc`, +SIc `BaseChannelPrefixTyping`).
The status slot's order is: agent status, then typing, then the unread
badge, then the read marks. So a row whose conversation someone is typing
in shows the dots instead of its badge. Typing counts for DM and
channel-post entries when someone types in the conversation (not in a
thread), and for thread_v2 entries when someone types in that thread. It
never counts your own typing (`memberIsSelf`) or a group DM. A record
lasts 6 s, and a message from the typist ends it. The dots are +SIc's
24-unit SVG at 15px (`.status_indicators .typing_status`) in
`content-sec`: circles r 3 at x 4 / 12 / 20, resting at opacity 1, .4 and
.3. Each one ramps 1 → .2 over .75 s, starting .15 s after the one before,
on a .8 s cycle. The slot is the inline, standalone one (20px tall, at
least 20px wide). The tooltip "Typing…" (`activity`) shows below. Clack
asks for frames only while a row shows the dots. Not in Clack: z8's
thread-subscription check (the store doesn't keep "unsubscribed" apart
from "unknown") and the agent command center's assistant status.

**A reaction row's reactions** (rZx3 `GY`, SKIQ `ActivityRowContentReactions`).
A reaction entry whose message has reactions shows the message's
MessageReactionBar in `entry_extras`, every reaction expanded
(`alwaysExpand`). The add button is hidden (`--add_button_hidden`). The bar
has `margin-top: 8px` and the multi-line row's `margin-bottom: -4px`;
`entry_extras` is a column with 12px between its children. Detailed only.
The pills are views' ReactionBar (reactions_slack.go), which also renders
Unreads' and Threads' reactions.

**Subtext** (/ad9 `ActivityMessage`). The subtext span
(`p-activity_ia4_page__item__activity_subtext`, 15px under
`--threads_v2`) sits inside the line-clamped message, before its text.
Clack now runs it into the first paragraph's spans, so a second line
starts at the left edge. Before any other first block (a list, a quote, a
code block, an attachment) it takes its own line, as an inline span before
a block element does in the browser. It covers "You: " and the reminders'
"{author}: ".

**Sticky section headers** (5465 `ActivityList` `stickyItems` `e5`, RIad
`BaseStickyList`, oDbF `ActivitySectionHeader`). With the layout revisions
on, the VIP sort's "VIP unreads" / "Everything else" headers are sticky
items (`stickyZIndex` 199). The header of the section at the top of the
list stays there until the next header pushes it up (its sticky container
ends where the next one starts). While stuck it shows oDbF's `--stuck`
mark: the inset `otl-ter` line over its 1px border ("Leftovers 2": the
container's `contain: paint` clips the `0 2px 4px` drop shadow). A wheel over
it still scrolls the list (gesture.Scroll, added to the list's position),
and the rows under it get no presses. A row under it hides its hover
actions (`useHideActionsBehindStickyHeader`: the row's top above the
header's bottom less 2px). Without the revisions `e5` is empty and nothing
sticks.

**Accept on a Slack Connect channel invite** (boot-shared dcZX; Clack's
core/connect_accept.go, popups/sc_accept.go). The channel invite now has
Accept after Ignore. `SlackConnectAcceptChannelInviteAction` calls Me1V,
vendors tkxP `conversations.sharedInviteAcceptanceEligibility {sig,
include_eligible_alternative_actions: true, reason
fetch-and-upsert-channel-acceptance-eligibility}`. On
`grid_workspace_required` it asks again with `team_id`: the workspace the
user accepted on, or the only suggested one. Then:

| answer | next |
|---|---|
| eligible, `requirements.upgrade`, or `upgrade_required_but_user_cannot` | SlackConnectUpgradeModal: "Upgrade to join this channel", Not Now / See Upgrade Options (kzxh getPlansPageUrl: `/plans?entry_point=slack_connect_received_invite&invite_id=…` on the team's domain, in the browser) |
| eligible | SlackConnectAcceptChannelInviteMultiPaneModal (below) |
| `alternative_actions.join_channel` | vendors WlHm `conversations.joinConnectedShared {reason slack-connect-accept-channel-invite-join-channel, sig, invite_id}`, then the welcome modal |
| anything else | the row's error ("Hmm, something went wrong", hasConnectInviteAcceptanceFailed) |

The multi-pane modal is three panes, each under AcceptInvitationModalHeader
("Accept your invitation", "#channel" under it: ZuZy formatChannelName),
with FooterSteps ("Step {currentStep} of {totalSteps}", `#1d1c1db3`) at the
footer's left. All strings are in `slack_connect`.

1. WorkspaceSelectionPane: "Workspace where this channel will live:" and
   the workspace's name. Off Grid (jDlU r7) the escape hatch follows: "You
   can also sign into a different workspace or create a new workspace."
   Both links are redirectToGetStartedPage
   (`app.slack.com/get-started?sig&invite_id&redir=/share/{sig}`,
   `#/createnew` for a new one) in a new window, and the modal closes.
   Then Next.
2. ChannelNamePane: "Name this channel for your team", the 45Rv name input
   (36px, no prefix), validated on load and after each edit
   (`conversations.validateName`, 500 ms). A name_taken error on the
   invite's own name doesn't count. The hint reads "This won’t impact the
   channel name for {invitingTeamName}." until an error replaces it. Back,
   and Next, which is disabled while the name is checking or invalid.
3. ChannelPrivacyPane: "Should this channel be public or private?", then
   "Public - Anyone in {selectedWorkspace} can join" and "Private - Only
   specific people can join" ("Requires an invitation"). The option that
   `requirements.channel_privacy` rules out is disabled. Then "{invitingTeamName}
   may have different privacy settings for their team.", and Back and
   "Accept and Join Channel" ("Accept and Start Trial" with a trial, plus
   FreeTrialNote under the footer). The accept is vendors I6kl
   `conversations.acceptSharedInvite {reason slack-connect-accept-channel-invite,
   sig, invite_id, channel_name, is_private, free_trial_accepted}`. A
   failure shows AcceptInvitationErrorModalContent ("Something went
   wrong", "If the problem persists, please drop us a line"), and the
   footer becomes a danger Close.

After the accept, g7VB acceptSharedInviteAndMaybeOpenWelcomeModal calls
nZov `connectInvites.list {invite_ids, invite_types: ["channel"], reason
open-welcome-modal}`. An approved acceptance opens the channel. Then
SBlm SharedInviteCreatorWelcomeModal (`setup_page`) appears, with Got It:

- Connected: "Welcome to the channel!" and "**#channel** is where you’ll
  work with {invitingMember} and others from **{invitingTeam}**."
- Pending: "All set — admins are taking a look". The body depends on which
  organisations still have to review the acceptance (Vd/3: neither side's
  review → "…admins from your organization and {invitingTeam} need to
  approve it…"; one side → that side's copy; none → "All organizations
  will need the approval of their admins…").

The feed reloads, and the accepted invite leaves it. **Left out**
(Clack signs in to one workspace): the suggested-workspaces select and
SlackConnectConfirmWorkspaceModal (Grid's "accept on another workspace"),
SlackConnectStartFreeTrialModal before a trial's accept (Clack opens the
accept modal with the trial's note and button), the join-when-connected
and join-workspace alternatives, Sponsored Connections' modal, the
welcome modal's trial, SCDM-prompt and error variants, and the
`conversations.info` membership refresh before opening the channel
(Navigate loads it).

**Tests and screenshots.** `TestConnectChannelAcceptRoundTrip` (core,
fakeslack: every arg above, the Grid retry, pending and approved
read-backs); `TestActivityTypingStatusLikeSlack`,
`TestActivityReactionRowReactionsLikeSlack`,
`TestActivitySubtextInlineLikeSlack`,
`TestActivityStickySectionHeadersLikeSlack`,
`TestActivityAcceptChannelInviteLikeSlack` (views, light and dark).
The activity-shots artifact adds activity-typing(-dense),
activity-reaction-row, activity-subtext-inline, activity-sticky-vip,
activity-sticky-push, activity-channel-invite-row,
activity-accept-workspace / -name / -privacy / -welcome / -upgrade,
each `-light` and `-dark`.

## Leftovers 2 (2026-11-14, branch `activity-leftovers`)

Read from Slack's public CDN build `2c0d02ca130f` (`client-boot.bbd3a8c1f7bb6f10`,
`gantry-v2-async-client-boot-shared.54b29d3cf4bf04bc`,
`gantry-v2-async-client-boot-render.ffcc7d4c4df423eb`,
`gantry-v2-vendors.35f66ae0b68a99f2`) and fa938a086569's
`client-boot-styles`, no cookie. In this build the Activity list and rows
are boot-shared module `mMdU` (5465 in d3de3a487b1c). Nothing was opened
in a live Slack client; every write is tested against internal/fakeslack.

**The lead-in.** mMdU's list always starts with a `top-anchor-hack` item,
a 1px transparent border (`p-activity_page__top_anchor_hack_item`). Above
it the scroll child has `padding-top: var(--activity-first-item-lead-in,
4px)`, which `--refreshed_separators` (layout revisions) sets to 8px and
`--unified_global_triage` to 0. The peek (`p-activity_ia4_page--peek`)
gets no padding. With the account's groups the first row sits 9px down at
scroll 0, and a press in those 9px is on no row. The first row's hover bar
is `actions_toggleFirstEntry` (top 4px, no transform), 16px into the row,
because the lead-in would clip it above the row. In the peek every row's
bar is `--peek` (top -4px, right 0). Clack used to keep the first visible
row's bar inside the list; Slack's scroller clips it, and now Clack's does
too.

**The stuck mark.** oDbF watches each section header with an
IntersectionObserver on the scroller (rootMargin -1px at the top,
threshold 1) and marks it `--stuck` while less than all of it is inside.
A header at y=0 counts, and that's what the lead-in prevents at scroll 0:
"VIP unreads" starts 9px down and only sticks once the list has scrolled
9px. The `--stuck:after` box-shadow has three parts, but the bordered
container is `contain: paint`, which clips the :after's outer shadows to
its padding box. What shows is the inset `0 -1px 0 otl-ter` line right
above the header's own 1px border, so the bottom line doubles; it fades
in and out over 80ms (cubic-bezier(.36,.19,.29,1)). Clack drew the clipped
`0 2px 4px` drop shadow before. It draws the inset line now.

**The importance icon.** Neither build (2c0d02ca130f, fa938a086569) has a
per-row importance mark: no priority or importance glyph in mMdU's rows,
their status column or footer, and none in the item menu template either
(`aiCatchUp`'s ai-sparkle is "Catch up available"). The importance icon is
ActivitySectionHeader's. A header whose key is in agdG `Im`
(`vip_collapsible_header`, `priority_collapsible_header`) gets
`mark-as-important-filled` on the campfire tile, and only with layout
revisions (`F = A && …`). Its label is `score_entries_header`, 20px in.
"Everything else" is 20px in, 16px in Dense (the label's
`:has(section_header_title--dense)`), and the title's gap is 12px, 4px in
Dense. Clack used the Detailed metrics in Dense. Without the revisions
there's no tile and no line: 8px above and below the 13px/18px label,
24px in.

**Agent entries' actions.** rZx3 `Rq` is behind `agent_command_center`
(HLQ9 `Lq`, not behind the inbox; the account isn't assigned, which reads
as off). When the row's message is the entry's own (no feed_ts, or the
message's ts is it) and has exactly one actions block, every element a
button whose value is at most 50 characters (JavaScript's length, UTF-16
units), the Detailed row shows that block alone in entry_extras, after
the reactions and the invite actions. x48o renders it with
`blocksContainerContext: "activity_actions"`, which isn't one of the
contexts that disable elements (the body's "activity" is), so the buttons
are live and send blocks.actions for the message. The wrapper's
onClickCapture marks an unread row read, and ActivityItem's
ControlledClick doesn't open the row when the click lands on a BUTTON.
Dense rows don't have it. Clack draws the block through richview with
blockkit's element host for the message and skips the row's own click on
the buttons (`blockkit.Message.RunRects`).

**The In picker's suggestions.** With no query IKpm lists what's picked,
"Clear all" past one, "Recent", then "Suggestions": yLIV `Gb(state,
window).in`, the window's search filter suggestions. Every new search
(A+yj: fetchSuggestions defaults to true) runs rZ6M parseSuggestions on the
messages answer. The request's own in: and from: go first, checked, then
the five with the most results among the answer's and the last ones, one
per id. getChannelOrMemberById drops ids the store doesn't know, and
picked ones are left out. While a messages search runs and there are none
yet, the group is three loading rows (BaseMissingChannel: the hash and
MissingText's bar). A person picked filters by their DM (WJ+z
addFilterChannelId). The new view's "In" is the same component and lists
the same rows. Clack's core keeps the suggestions (`SearchSuggestions`,
`SearchMessagesLoading`; the search view's page-1 messages searches set
`SearchOpts.FetchSuggestions`). Clack's loading rows take no clicks;
Slack's would add their dummy value as a filter.

**The tab strip's More.** 6IMW DraggableDroppableTabs measures after each
resize (measureVisibleTabs). When every tab button fits (its right edge
within the strip plus 1px) all of them show; otherwise only those whose
right edge is 80px clear, the first at least. More and the "+" follow the
last one shown and the hidden tabs sit after them (visibility hidden, no
pointer events), so showing everything again takes the More and "+"
widths more room. Each tab button keeps `margin-right: 4px`; All's
doesn't, because its wrapper also holds the children div. Clack's strip
had no such margin. More is a `c-tabs__tab c-tabs__tab_overflow`: margin-left
8px, "More" (tabbed-channel) and caret-down at 1em (13px) inside 8px of
padding, content-sec, content-pry with the top-rounded `theme-surf-sec`
fill while hovered, and the shown tab's underline while that tab is in
its menu. The menu (useTabsOverflowMenuRenderer,
`c-channel_tabs_overflow_menu`, 200px, bottom-left) lists the hidden tabs
as radio rows with their labels (`.c-menu_item__label
.p-activity_ia4_page__tab_label`: the 16px icon or emoji, 4px, the name;
without layout revisions a default view's count after it), checked when
shown. With `channel_tab_overflow_right_click` a right-click on a row
opens that tab's context menu.

**"Discard changes?"** fNIs sets `forceSpeedBumpEnabled` while the modal
has changes (`Z`): a new view whose state isn't sTqq `wn` (its filters,
unreads, layout, sort, name or emoji), a name changed from the view's own,
or a changed emoji. Every close then shows ModalSpeedBump in the footer
instead: the close button, Escape, a click outside and the footer's Cancel
(a ModalCloseButton). It reads "Discard changes?" (18px black) over "If
you close without saving, you’ll lose all the changes you’ve made.", with
Keep Editing (outline, focused) and Discard (danger). Keep Editing goes
back, and so does Escape on it; Discard closes without saving. A save
closes with `{force: true}`, so no speed bump after it. popups'
`SpeedBump` draws it, and Edit profile's speed bump now shares its sheet.

**The sort button's new badge.** KJvs useActivitySortNewBadge needs
`activity_global_settings` and `activity_sort_new_badge` in the
megaphone's generic_new_badge space (NWiV ap). Then the header's sort
trigger is `sortTriggerGlow`: a 1px otl-education border, a `0 0 2px`
plt-indigo-30 glow, padding 0 8px, content-pry, no hover fill, the 20px
sort icon, 4px, and EducationTag's micro inverse "New" (Tag jF6I isMicro:
20px tall, 12px). Its menu's close runs recordAndClearNewBadge: the badge
leaves the list and `megaphone.setNotificationAsSeen {notification:
new_badge_generic, action: dismiss, step: activity_sort_new_badge, reason:
record-notification-event}` goes out (a4xD `NEW_BADGE_GENERIC`). Without
the badge the trigger is 28px square, base-ter while hovered or open
(`sortTriggerActive`). Its tooltip is "Sort by", below.

**Tooltips.** ActivityFilterBulkAction's buttons have theirs on top. With
the activity inbox, Mark selected as read shows "Alt+U" and Clear selected
"Alt+C" ("Option" on a Mac); both show their labels when they're icons
alone (under 415px). Clear everything and Mark selected as unread show
their labels. CustomAddTabItem's "+" says "Add new view", or "You can only
save up to 15 tabs. Delete one to save a new tab." at the limit, on top.

**Tests and screenshots.** Core: `TestSearch/SuggestionsMergeLikeSlack`,
`TestSearchSuggestionsAgainstFake`. Views: `TestActivityLeadInLikeSlack`,
`TestActivityVIPHeaderNotStuckAtTopLikeSlack`,
`TestActivityImportanceIconLikeSlack`, `TestActivityAgentActionsRulesLikeSlack`,
`TestActivityAgentActionsLikeSlack`, `TestActivityInPickerSuggestionsLikeSlack`,
`TestActivityStripMeasureLikeSlack`, `TestActivityTabsMoreLikeSlack`,
`TestActivityDiscardChangesLikeSlack`, `TestActivitySortNewBadgeLikeSlack`,
`TestActivityBulkTooltipsLikeSlack`. fakeslack's `SetActivityAgentActions`
adds an agent's DM entry (fa-agent) whose message has one actions block of
two buttons. The activity-shots artifact adds activity-lead-in(-hover),
activity-vip-top / -stuck, activity-importance(-dense),
activity-agent-actions(-read), activity-in-loading / -suggestions,
activity-create-view-in-suggestions, activity-tabs-more / -menu /
-selected, activity-discard and activity-sort-new / -open / -after, each
`-light` and `-dark`, plus activity-bulk-tooltip-light and
activity-plus-tooltip-light.

## Live messages (2026-11-17, branch `activity-live-msg`)

Slack's Activity rows keep no copy of their message. Each row reads it
from the messages store as it renders: getMessageFromActivityItem
(boot-shared Gjwd `uU`) calls getMessageByTimestamp (client-boot iR00
`Ld`) with the entry's channel and feed_ts, a reaction's message_ts or a
reminder's message, and ActivityThread, ActivityDM, ActivityMention and
ActivityReaction call `Ld` the same way. activity.feed only names the
messages. messages.list fetches them by id into that store
(fetchObjectWithId), the store the channel list and the thread pane read,
so a socket change shows in all three in one commit. Nothing fetches the
feed again for it.

- message_changed (boot-render messageChanged, replaceMessages) replaces
  the copy. When the new copy is a tombstone, a moderated or a
  thread_hidden message, messageChanged removes the entries about it
  ("ActivityIA4: Remove activity item" {channelId, messageTs} in P0K2). An
  edit that takes the viewer's mention out does the same
  (checkForMentionInMessage, c+16, on previous_message and the new copy).
- reaction_added and reaction_removed change the stored message's
  reactions.
- message_deleted removes the message and dispatches the same Remove
  activity item. A row about another message that only drew this one (a
  thread's latest reply) keeps its header and draws no body:
  ActivityRowContentDetails draws nothing for a missing message and the
  shimmer only while one is still being fetched.

Clack kept the copy the feed was hydrated with until the next load. It
also cached a row's body layout on the text's length, and an app's
chat.update keeps the length, so a reloaded vote could still show its old
counts. Round 1 drew the socket's copies, but a mix of feed, socket and
list copies drifted from Slack's single store: closing the thread pane
put a row back a revision (Karim's "up and down"), a reload no longer
refreshed a row that had changed once, an entry pushed while the page was
off screen missed the changes before it was drawn, and a busy socket
overflowed the 256-entry log the page read. Now:

- core keeps each message's latest change in a table (msg_changes.go):
  its place in core's order of changes, whether it was deleted, and
  whether it removed the Activity entries about it. Every "update" and
  "delete" carries its place (Event.Seq). A view asks what changed since
  its last frame (MessageChangedSince) and looks a message up by key
  (MessageChange), however many changes went by. Activity items carry the
  place they were read at (ActivityItem.MsgSeq, before the feed request
  or the realtime entry's lookups), so an item that lands late takes what
  changed after it was read, and an entry removed meanwhile stays out.
- Slack's removal rules run where Slack runs them: on message_changed
  (activity_removes.go), with c+16's default options on the event's
  previous_message and the new copy, and on message_deleted. Rich text
  keywords follow lxEU's processChunk (one text per section, a line per
  list item, link text or URL, a space for other elements, color and
  emoji matches). A message with a blocks list, even an empty one, is
  read from its blocks alone.
- Activity keeps one copy per message, the newest by that order:
  the feed's, a change core made later, or the store's copy when a
  message list stops drawing it (activity_msgs.go). While a list on
  screen draws the message, the row draws the list's revision, so the
  two never show two revisions in one frame. No source going away puts a
  row on an older revision. A message messages.list doesn't have draws no
  body and no shimmer (isNonExistent: MsgGone).
- The store keeps what messages.list fetched for Activity and Saved, and
  what getView brought for the Threads view (store/fetched.go), also for a
  message a window holds, since core evicts windows Activity still
  draws. The copies are evicted by last use, within 2048 messages and
  4 MB. A fetch merges with what the socket changed meanwhile, the way
  SetLatestSince merges a window: a message the socket changed keeps the
  held copy, and the reactions the socket brought are replayed on the
  answer (store/reacts.go), each person counted once.
- A patched component's tree that JS hasn't drawn since the message
  changed hands back an older revision's props. The row tells them apart
  by content: the fingerprints of the last 16 msgs it sent each level
  (actRow.itemSent for ActivityItem, threadSent for ActivityThread, as
  the message lists' row.sentFor keeps a set per level). A plugin's
  rewrite in ActivityItem (Slick Censorship's mask) is then never taken
  for props the row sent, also when another plugin patches the components
  inside it (BetterBlock). Under a patch of the messages slice (Message
  Logger's text mark, Censorship's mask, ShowRealUser's sender), the
  views drawn from viewMsg (Activity, Threads, Saved, Pins, Unreads) take
  the plugins' view as the lists' applyView does (views/taut.go). A
  revision JS hasn't answered draws core's copy only when the plugins'
  last view drew the same (viewDraws: the text, the sender's fields, the
  edited stamp, the reply fields, the blocks' text); a view that rewrote
  any of them stands until JS answers, so a reaction's or a reply's mark
  never brings the relay bot's name or the masked word back. The
  plugins' messages slice holds the messages fetched by id too
  (Activity's and Saved's hydration, the Threads view's getView), as
  Slack's one messages store does (taut/mirror.go bucket), so those
  views' messages get the plugins' view at all. One the store held no
  copy of is marked for the plugins as it lands (core SetFetchedHook),
  so its view comes a JS round trip later, not at the mirror's next
  sweep; and none of them is a message a plugin injected: a
  conversation's list draws its history, which a message fetched by id
  never joins (store MessageKeys, Held).
- The Threads view and the Saved page take each change into their data
  once (threads_live.go, later_live.go), with no per-frame copies, and a
  load that lands takes what changed after its request went out. A
  thread's stamp is the point its load was current at, and each message
  the batch names takes its latest change against it, so a later change
  to one message never hides an earlier change to another. While they're
  off screen a change draws no frame.
- msgVer is worked out once per message copy (msgVerOf), and a Threads
  card's older and latest replies stay one slice until they change.

Round 3 (2026-11-17) closed what was left of Slack's single store:

- Every read writes one revision for all copies (store/read_revisions.go,
  core/read_changes.go). A window page, a replies answer, messages.list
  or a card's older replies that bring a revision of a message the store
  held another of give it to the window's, the cached threads' and the
  fetched copies, and core announces it as an "update". After a socket
  gap a thread read for the first time had its root's new revision while
  the window kept the old one, and closing the pane put an Activity row
  back on it; now the change table has the read's revision too.
- Activity describes a row from the list copy it will draw (the last
  frame's until it polls), and a search redraws only when a row's text
  changed: with search open and an item beside the page, the window no
  longer drew every frame.
- A reaction and its note for the fetches are one write
  (ApplyReactionNoted), and a deletion is noted before the copies go.
  Window pages replay the reactions the socket brought while they were
  out. The replay and the reducer follow Slack's (8o8l, 6Dm2): a person a
  reaction doesn't list changes nothing (a big reaction's answer lists
  only some), and a reaction goes once nobody it lists is left.
- A failed messages.list group leaves its messages as the store has them,
  and an item with no copy no longer outranks one Activity holds. Drawn
  messages count as uses in the fetched store, a change whose copy the
  store let go is fetched again by id, and past the change table's floor
  Activity takes the store's copies on every page.

Round 4 (2026-11-17) fixed what round 3's read announcements broke, and
Karim's deleted-reply report:

- A read's revision of a message an open channel list never loaded (an
  Activity row's copy, a Threads root, a refetch, message_replied for a
  root fetched by id) changes the list only where it holds the message,
  or inside the range it loaded. Taken in above the oldest loaded
  message, it moved load-older's cursor past the days between. A model
  that hasn't loaded (its first load, or the first after a whole
  eviction) keeps nothing from before it and takes hasMore from its page,
  and an update during that load lands on the page's copy alone
  (ui/messages/hub.go).
- A window read keeps what the socket changed or deleted while the page
  was out, before its hooks run (store liveReadLocked, readWindowLocked):
  a vote's chat.update during History no longer spread the older count to
  every copy. Older pages go through the same hooks (PrependOlderSince).
  message_replied, a broadcast's root merge, message_locked and the
  optimistic writes note the write under the lock that makes it
  (store.MutateNoted), so a thread read that went out before them keeps
  them, and message_changed and message_deleted note with theirs.
- A read's revision goes out as the store holds the message at that
  moment, checked against its live stamp under the subscribers' lock
  (core announceHeld, emitIf). A later edit, reaction or deletion whose
  update went out first is never undone.
- A message fetched again by id asks once per channel a frame, waits
  after a failure (2 s doubling to a minute, past the client's own refusal
  of an identical failed request), then core asks again by itself, up to
  five times, and it settles on "gone" when Slack answers without it: the
  row draws no body (isNonExistent) and no entry is removed. A row whose
  messages.list group failed fetches again the same way instead of
  shimmering until the next load.
- Activity polls each message once a frame, with the thread its drawn copy
  names, and a lookup that misses doesn't let go of the copy another
  row's found (expireLists does, a frame later). A mention of a root
  hydrated before its first reply, beside the thread_v2 row of that
  thread with the pane open, redrew the window every frame. Past the
  change table's floor each row takes the store's copy when it draws.
- An ActivityThread tree rendered from earlier props (its `$rev` prop) is
  no projection: with JS busy a new reply drew the previous one, and its
  sender. BetterBlock's projection rewrites messageTs, so the row tells
  them apart by the revision of the props it sent.
- Threads and Saved fetch again a change whose copy is gone and keep their
  messages in the store. Past the floor Threads takes the store's copies
  on every page it loaded, with no getView. Threads' unread count leaves
  out a reply deleted while getView was out.
- A reply's deletion takes out the thread_v2 entry whose messageTs it was
  (min_unread_ts, else latest_ts: Slack's /29I), as messageDeleted's
  "Remove activity item" does, and so does an edit that drops the
  viewer's mention. badge_counts_updated with activity_v2 summing to 0
  marks the loaded unread rows read here only (VxbD
  handleBadgeCountsUpdatedRTMEvent through Japw m$ isLocalOnlyUpdate),
  leaving a row whose message the store doesn't hold.
- The content fingerprints moved to slackc (ContentFP, SentFPs, FPMemo)
  for the message lists to share, and msgVer is memoed per revision, not
  per copy.

Round 5 (2026-11-18):

- A message_changed of a message no window or cached thread holds (one
  Activity, Threads or Saved fetched by id: a poll's vote 80 messages
  back, a root's count after one of its replies is deleted) goes into the
  window only inside the range it holds (store.UpsertInRange, core
  putChanged): taken in above a HasMore window's oldest message, the open
  list drew it right above the newest page at its next load, and
  load-older read from it, skipping everything between. Slack's invH keeps
  such a ts a slice of its own. The live note and the fetched copies keep
  every view current all the same.
- The hub's range starts at the list's oldest message from Slack, not at a
  local copy (a kept failed send), and an answer that starts the list over
  takes back only the noted changes it holds or covers (keepLive).
- A messages.list answer that leaves out a message it was asked for drops
  the store's fetched copy in the same write (PutFetchedAsked): an older
  copy drew the deleted message again past the floor.
- Refetches by id go out in rounds, one at a time across every channel,
  200 ms apart (Slack's UnknownFetchManager), so messages.list's own split
  (ten channels a call, two at a time) bounds them; after a rate limit the
  next try waits its Retry-After.
- The badges' zero marks rows read in the page Activity holds, stamped
  with the loads started by then: the answer of a load that went out after
  it brings the server's state for the rows it lists, which wins, while
  rows it doesn't list (older pages a refresh keeps) and the answer of a
  load out when the zero came keep the mark. It's queued with the realtime entries, in socket order, once
  however many come between draws. Without the inbox, Slack's rule over
  counts and alerts (all present and 0) marks the rows the same way.
- A thread tree from earlier props that projected away from what the row
  sent with its revision (BetterBlock hiding a blocked person's reply)
  keeps its projection until JS draws the new revision; a pass-through's
  draws the new reply at once. Revisions are unique across rows, and a
  fresh load keeps what each row sent its components, so a tree slackc
  kept across the reset is judged right.
- Past the floor, a rebuild describes undrawn rows from the copies
  Activity holds; only drawing converts (unless the search filters on
  text). A list's copy expiring (a row scrolled away) becomes the same lazy
  store adoption, with no conversion and no page re-describe.
- Read revisions are announced after SyncPins and SyncSubs, a new reply is
  added and noted under one lock (AddReplyNoted), and History hands the
  list the older page's kept copies as the window holds them.

Merging msg-latency (each with the test that fails if it's dropped):

- SetLatestSince and RefreshRange call `s.readWindowLocked(ch, out,
  since)` once their merge has built `out`, before the window is
  replaced: msg-latency's empty `mergedLocked(ch, out, since)` hook in
  store/live.go is that place. store TestRefreshRangeRead (fails if
  SetLatestSince lands without RefreshRange) and
  TestWindowReadKeepsFetchedRevision (by reflection), core
  TestWindowReadAnnouncesRevision and TestWindowReadKeepsReactions.
- fetchLatest and fetchThread announce (`a.announceReads()`) after
  SetLatestSince or SetThreadSince and after SyncPins and SyncSubs;
  refreshOlder announces after each RefreshRange, before any return: core
  TestReadsAnnounce (its list has PrependOlderAt and RefreshRange),
  TestReadRevisionKeepsPinDuringRead.
- History's older pages: PrependOlderAt (msg-latency's epoch and before
  guard) runs liveKeepLocked and readWindowLocked over the page and
  returns what it kept, and keeps nothing without a window (msg-latency's
  rule wins over PrependOlderSince's); History hands the list those copies
  as the window holds them, and in the gapView case runs the same live
  merge without writing the window: core TestOlderPageRead checks the page
  History returns.
- The reaction handler keeps ApplyReactionNoted alone: msg-latency's
  NoteLive after it auto-merges and must go (a live record makes a read
  keep the held copy, older text and all): core
  TestWindowReadKeepsPageRevisionWithReaction, TestOlderPageRead.
- onMessageReplied keeps MutateNoted, message_changed keeps NoteMutate and
  putChanged (msg-latency's events.go still calls putLocal there): core
  TestThreadReadKeepsSocketWrites, TestChangedOldMessageStaysOutOfWindow.
- hub.go: startPastGap first, then the inRange switch; covers is
  msg-latency's oldestFromSlack rule already, and keepLive's covers check
  applies after takeNewest: messages TestHubUpdateAfterLocalCopyAtTop,
  TestHubKeepLiveAfterStartOver (both by hand; landNewest's order is
  takeLive, takeNewest, keepLive).
- SetLatestRead goes.

Merging plugin-render-3: Event.Seq is the change table's position (update,
delete and gone only); plugin-render-3's count of every event becomes
Event.EmitSeq. emit returns the Event, emitIf returns (Event, bool) and
stamps EmitSeq after its check, hub.apply passes ev.EmitSeq to upsert, and
notePlace keeps the update's EmitSeq for keepLive's place upsert (never 0).
core TestMessageChangeTable and the build guard it.

Slack's Saved rows read `Ld` too (LaterItemRow), and its Threads viewSlack's Saved rows read `Ld` too (LaterItemRow), and its Threads view
draws its threads with the thread pane's components over the same store.
A deleted saved message draws Later's "no longer available", and a
deleted reply leaves its card. Search results keep the search answer's
body, as Slack's do: SearchResult draws the result's text and reads only
its actions and reactions from the store.

Left as is: a reaction that lands before a message's first fetch is
replayed on the answer here, where Slack's slurpReactions would lose it.
Clack still asks messages.list again for a message it holds only as a
fetched copy, where Slack never fetches a message its store has; without
the socket nothing else would bring the change.

**Tests.** TestActivityLiveVoteCounts (native, patched with a text-preview
vote, patched in lockstep, patched blocks, then a reload after an unheard
change), TestActivityLiveVoteJSHeld, TestActivityLiveEditsJSHeld,
TestActivityLiveThreadEditsJSHeld, TestActivityLiveMaskedWithInnerPatches,
TestActivityLiveSlicePatchNoReconvert, TestActivityLiveRootVoteAfterGap,
TestActivityLiveSearchIdle, TestActivityLiveFailedGroup,
TestActivityLiveEvictedRefetch,
TestActivityLiveVoteSlicePatch, TestActivityLiveVoteBesideThread (in step,
then the pane closing), TestActivityLiveEdit (the edit, and the removals:
an edited-out mention, @channel, @here, a tombstone, moderated,
thread_hidden), TestActivityLiveDelete, TestActivityLiveMissingMessage,
TestActivityLiveReaction, TestActivityLiveWindowEvicted,
TestActivityLiveEntryWhileHidden, TestActivityLiveManyChangesHidden,
TestActivityLiveRemovedDuringLoad, TestActivityLivePreview,
TestActivityLiveRootRowsBesidePane, TestActivityLiveCopylessRefetch,
TestActivityLiveThreadNewReplyJSHeld,
TestActivityLiveMaskedThreadWithInnerPatches,
TestActivityThreadLeavesWithItsDeletedReply,
TestActivityThreadLeavesWhenItsReplyDropsTheMention,
TestActivityBadgesZeroReadLocally, TestActivityBadgesZeroThenLoad,
TestActivityBadgesZeroInSocketOrder, TestActivityBadgesZeroClassic,
TestActivityLiveThreadProjectionJSHeld,
TestActivityLiveThreadNewReplyFreshJSHeld,
TestActivityFloorConvertsDrawnRows, TestThreadsLiveMessages,
TestThreadsLiveVote, TestThreadsLiveBatch (older replies too),
TestThreadsLiveEvictedRefetch, TestThreadsLiveFloor,
TestSavedLiveMessages, TestSavedLiveBotUpdate and
TestSavedLiveEvictedRefetch (views, fakeslack);
TestHubUpdateOutsideLoadedHistory, TestHubUpdateAfterWholeEviction,
TestHubUpdateDuringFirstLoad, TestHubUpdateAfterLocalCopyAtTop,
TestHubKeepLiveAfterStartOver and TestHubReloadKeepsRangeAfterOldChange
(messages);
TestFetchedMessagesTakeSocketChanges, TestFetchedMessagesKeepReactions,
TestFetchedMessagesBounded, TestFetchedReplayTruncatedUsers,
TestApplyReactionLastListed, TestFetchedSizeAfterMutate,
TestRefreshRangeRead and TestWindowReadKeepsFetchedRevision (store); TestMessageChangeTable,
TestMessageChangeTableForgets, TestReactionReachesFetchedMessage,
TestHydrateKeepsReactionsDuringFetch, TestMessageChangedRemoves,
TestMentionsViewerRichKeywords, TestFetchedRootAnnounced,
TestReadRevisionAnnounced, TestWindowReadKeepsReactions,
TestOlderRepliesStored, TestRemovesNotTakenByReactions,
TestWindowReadKeepsSocketRevision, TestWindowReadAnnouncesRevision,
TestThreadReadKeepsSocketWrites, TestReadRevisionOrderedWithSocket,
TestOlderPageRead, TestThreadsUnreadLeavesDeleted, TestReadsAnnounce,
TestRefetchBatch, TestRefetchGone, TestRefetchBackoff,
TestRefetchRetriesByItself, TestChangedOldMessageStaysOutOfWindow,
TestHydrateDropsMissingFetched, TestReadRevisionKeepsPinDuringRead,
TestWindowReadKeepsPageRevisionWithReaction and TestClassicBadgesZero
(core).
flake-check's activity-live-msg job runs them COUNT times, then three
times under -race. TestIdleFrames has Activity on the views fixtures'
feed with its search open and an item open beside it.

## Canvas mentions (2026-11-18, branch `canvas-mention`)

Karim (α.102): "kinda messed up on canvas pings". The Dense row's location read "🔒 :pet-i10: :pet-tyson-final:…", and a click "put me in a limbo esque channel where the canvas contents are messages??". Builds 2c0d02ca130f and 548618a2169f2a90, read from the public CDN chunks:

- **What the item is.** An `at_user` entry whose message (subtype `document_mention`, `document_mention {file_id, section_id, mentioning_user_ids}`) sits in the canvas's hidden file channel: the file id with F swapped for C, `is_file`, private, named after the title with its :shortcodes:. A list has one too, holding its records' comment threads (a record's root carries `slack_list {list_id, list_record_id}`).
- **Its destination, in every layout** (ActivityRowContentDense and -Detailed with `activity_entry_layout_revisions_2` off, ActivityRowContentSingleLine and -MultiLine with it on; all draw VeYL's destination): the file channel's InlineChannelEntity (X3qV). Its icon is getChannelIconType's file channel case (/HhV: `canvas` for a canvas, `lists` for a list, `file` while the file is unknown), and its name ChannelName's swap (g5tH: `renderQuipTitle` over the canvas's title_blocks at caption size, 13px with 16px emoji, `p-quip_title__blocks_simple` making mentions plain text). No lock, no shortcode. Clack: `chanent.Canvas` from the canvas's files.info (core `CanvasTitleOf`, the store's CanvasRef; a row waiting for it is described again when "names" brings the file id).
- **Slack's two rules for a file channel** (`ui/canvas_open.go`, core `FileChannelKind`):
  - **Direct navigations** go through RedirectFileChannel (client-boot AOkh `aW`, a navigation middleware over every container: Sidebar, Primary, Secondary, Split). It rewrites a Channel view of a file channel whose file is in the store (Tac1 `uz(getFileById)`). A Thread view (toThread) is never touched.

    | Navigation | Canvas | List |
    |---|---|---|
    | toMessage (Activity's inbox click, LaterLabel's View to-dos, Later's menu's Open in Home and Open in split view, the split view's `c/<C>/m/<ts>`) | toQuipCommentThreadFromThreadIds: the thread view on the message (below) | toListRecordByThreadTs: the list at the record whose thread the message is |
    | toChannel (the column, the split view, the main view's `c/<C>`) | toCanvas | toList |

    Clack: the column's `OpenMessageSecondary` and `OpenChannelSecondary`, `OpenSplit`, and Navigate's plain `c/<C>` route (`redirectInstead`).
  - **Jumps** are jumpToMessage (wc0P: a link, a search result, a notification's click on a reply, the persistent panel's click). They open in the container the click came from: getTargetContainer (client-boot jWzy) keeps a split-eligible view (Canvas, QuipCommentThread, List, ListRecordDetails) in the split view when the jump starts there. So from the split view a comment root's thread goes on the split view's back stack, and a canvas or a list goes in the side panel, Clack's split stand-in (`views.FileInSplit`, `jumpWhere`). The split modifier click on such a link is the same plain jump: openPermalinkInClient's "message" case doesn't pass shouldOpenInSplitView on. For a canvas (`isSpaceship`) it reads the message at the jump's thread, else at its message. A mention opens the canvas at its section (zsuR openDoc's focusSection). A comment root with replies opens the canvas with its comment thread beside it (`commentThreadId` → showQuipCommentThread; a root without replies opens just the canvas). Anything else opens just the canvas. For a list (`isList`) it opens the list at the record its thread's root names. A message the store doesn't hold is fetched first (fetchMessagesByIds, messages.list, reason `quip-root-comment-not-loaded`; the List view's `load-list-record-root-message`). Without it, nothing opens for a canvas, as in Slack, and the list opens without a record. Clack: Navigate's `c/<C>/m|t/<ts>` routes and `jumpToMessage` (`jumpInstead`). A list reply's own thread_ts names the record's thread (getThreadTsToOpen's isReply), so a link to it opens the record.
  - **A notification's click** on a canvas's file channel message without a thread opens the canvas itself, unfocused: notificationClickedInVisitOrigin calls openDoc with no section before any jumpToMessage (boot-shared ~2073252). A reply's click is the jump above. A list's goes the jump's way too: openDoc there is the canvas viewer's.
- **Later** (`views/later_beside.go`, `later_peek.go`, `later_menu.go`; client-boot 548 and boot-shared 1ea0c0b850226339).
  - **Rows:** a To-dos or Saved row and the rail peek's row run jumpToSavedMessage (vh7T: openDocWithThreadTs for a document comment root, else jumpToMessage), a jump. For a file channel's message that's the canvas, at a mention's section or with a comment's thread, or the list at the record. It lands beside the list: getTargetContainer (jWzy) puts it in the Secondary on the Later tab, and from the Saved page under hq. Without hq it takes the page's place. The peek opens the To-dos tab first. Clack: `SavedJumper.JumpToSaved`.
  - **The direct toMessages:** only LaterLabel's View to-dos (wRj5 R9) and the menu are direct, so they get the thread view. Open in Home (e6) is R9 toMessage with forceTab Home, a file channel's reply too: the Home tab with the thread view beside it, or the list at the record (`OpenSavedInHome`). Open in split view (ta) is openInSplitView of the message's R9: the thread view in the split view. For any other channel Open in Home now opens the conversation at the message (R9), and a reply's thread as before.
- **The thread view on a mention.** Slack draws the ordinary threads flexpane (EpRl → W5jpp QuipCommentThreadView → qhQX QuipPopoutThread → A23K ThreadsFlexpane) on (file channel, mention ts): the title "Thread", the canvas as its subtitle, the mention as the highlighted root, its replies and the reply composer. "Thread for {title}" is only its aria label, single-column breadcrumb and child-window title (0wmm getLabelForQuipCommentThreadView). A document_mention root has no `document_comment.thread_id`, so this isn't a comment thread (n1tk isQuipCommentThread). Clack opens the thread pane on the mention, its root highlighted (`openFileThread`, and `openSplitFileThread` in the split view).
- **A file channel's thread header** (A23K ThreadSubtitle → O+gL Header; `messages/thread_file.go`).
  - **A canvas's file channel, its file known** (`canvasFileId`): ku69 SmallFileEntity with `useLeadingEmojiAsIcon`, no detail text and no emoji tooltips. That's the title's leading emoji as its icon (16px, c-emoji__small), else `canvas-content` at 1em of the subtitle's 13px (SvgIcon's size inherit) (a deleted canvas `trash`, one the viewer can't see `eye-closed`), in the 20px `c-file_entity__icon` box with 8px after it, then the title in bold 13px on a 20px line (`c-base_entity--small`, `c-file_entity__text`). It links to the canvas at the thread (getFilePermalink with `focus_thread_ts`) once the file is known, the root needn't be: Clack's `c/<C>/m/<root>` jump.
  - **Any other file channel**: the channel entity with the file channel icon (`lists`, or `file` while the file is unknown), never a lock, and ChannelName's name with its emoji (FormatText, 16px).
  - **When nothing is drawn**: hideChannelName hides the subtitle beside a canvas in Primary, for any thread: the full view, or the persistent panel's pane showing one (`PrimaryCanvas`). The split view never hides it.
- **The click** (GMkG handleOnClickActivityItem).
  - **In the inbox** (`activity_inbox_remove_persistent_detail_panel`) a mention dispatches toMessage (jpad R9) to the column: the thread view above. The row stays the opened one while the column shows it, including a view that opened late or the conversation a wait gave up on (`secondaryShows`, `followSecondary`).
  - **A comment's items** keep their thread: a thread_v2 opens its comment thread (toQuipCommentThread) and an @-mention in a reply its thread (toThread), in the column as any thread does.
  - **A reply in a list record's thread** whose root names its record (`slack_list`) opens the record with its thread, before any thread rule (GMkG's `el.C`, `defaultContentType: "thread"`; Clack: the record's item pane, `selListRecord`).
  - **With the persistent detail panel** every other item jumps to its message, which opens the canvas (or the list at the record) in Primary while the inbox stays in the Sidebar. Clack draws it in the Activity view's own pane (`views.FileInPane`): the canvas at the mention's section or with the comment's thread beside it, or the list record's details (Slack's `itemDetailsInPrimary`). While the jump resolves, the pane keeps what it drew, as Slack's Primary does until openDoc runs (ActivityEmptyView for a first click). A thread_v2 opens its comment thread in the pane.
- **The item menu** (ITY6 renderMenuPlaceholderItem): a file channel's items, a canvas's or a list's (`isCanvasRelated`, gxWy isFileChannelById: core `IsFileChannelID`), have neither Remind me about this (`remind_submenu: if(f||k)return[]`) nor Open in home (`open_in_home: if(!s||f||k)return[]`).
- **The split view.** Open in split view and the ⌘⌥ row click open toThread, or toChannel without a thread, in the split view, with no isSpaceship check. There RedirectFileChannel turns toChannel into the canvas or the list, toMessage into the thread view, and leaves a Thread view alone. A navigation that waited for files.info ends in the split view it started in, on top of its back stack (`inSplitIf`).
- **The file must be known.**
  - **Slack doesn't wait.** Both rules read the file from Slack's store, which has it by then (the row's entity fetch, boot-render maybePrefetchCanvasFromNotification). With no file, the middleware mounts the conversation.
  - **Clack waits.** Its store may not have files.info yet (canvas refs live in memory). Then a navigation waits for the "names" with the file id, at most `canvasWaitLimit` (4 s, Clack's own: a transport error brings none). After that it opens the conversation, as Slack would without the file, and as Clack does for a file that's gone or of another kind. A held message's own document_mention names its canvas before files.info.
  - **What drops a wait.** Any navigation drops one still waiting: Navigate, Back and Forward, a view opened in the column, the split view and its back button, the column's back button, a canvas, list, record or comment thread opened, another Activity item, and the Activity item let go (a deselect, a tab switch). One that started in a split view closed since is dropped, never reopening it.
  - **Errors are known files.** files.info's errors keep a known file, as fetchFileById's catch does (client-boot 548 20Mt), so nothing waits on it again:
    - file_not_found, file_deleted: gone, the conversation.
    - access_denied, not_visible: a hidden canvas or list by the error's filetype (not_visible's title too, make_not_visible), which the redirect and the jumps open.
    - hidden_by_limit, a list's Slack Connect blocks: no canvas, the conversation.
    - A canvas Slack Connect blocks (slack_connect_team_blocked, slack_connect_canvas_sharing_blocked): a jump opens it (isBlockedExternalCanvas), the redirect doesn't (fileIsCanvas).
  - **One file store.** The sidebar's own files.info answer goes in the same store (Slack's one store), so a row's click doesn't ask again.
- **A file channel's entity everywhere** (core InlineChannel's Doc and Spans, chanent.Of): Activity's rows, the Threads view's card headers, the channel entities. It's getChannelIconType's file channel case (the canvas icon and title, the lists icon, `file` while the file is unknown; archived first) and ChannelName's emoji, never a private channel's lock.
- **The sidebar.** A file channel's document row opens its document (core sidebar_docs.go). A canvas that stays a private channel row (`lists_pin_to_sidebar` without `programmable_sidebar`) opens the canvas too once its file is known: the row's toChannel goes through RedirectFileChannel.
- **Divergences from Slack** (Karim's α.102 report: "kinda messed up on canvas pings", then "it put me in a limbo esque channel where the canvas contents are messages??"; Clack showed the file channel's messages, which Slack never shows once it has the file): the split view's canvas and list (toChannel there, and a list's toMessage) go in the side panel, because Clack's split view holds conversations only. Slack shows them in the split view.
- **Known differences.**
  - **Lists.** A list record's details are Clack's item pane in the side panel. Slack's jump puts them in Primary (`itemDetailsInPrimary`), so Clack opens the list's full view with the item pane beside it. Neither the item pane nor the list highlights the reply (`highlightTs`). A record whose root can't be had opens the list alone.
  - **Comments.** A comment's jump doesn't scroll the canvas to the commented section (openDoc's `scroll_to_section`: Clack's canvas document has no comment anchors), and the comment thread doesn't highlight the reply (`replyTs`).
  - **The header.** A thread share file's thread (fileIsThreadShare) still names its file: Clack's files.info read doesn't keep that flag.
  - **Later.** Open in Home on a reply in a file channel opens the thread at its root with the reply highlighted; Slack's QuipCommentThread is keyed on the reply's own ts.
  - **Slack Connect blocks.** Clack maps only the four Slack Connect error codes the bundle spells out; IqFK lists three more canvas codes (globally disabled, disabled for the user's or the file's team) by enum name only, and those still count as a failed lookup.
  - **Joining.** Clack doesn't join the viewer to the file channel first (lFpV's `s.ND`).
- **Tests.**
  - **views:** `TestActivityCanvasMentionRow` (Dense and Detailed, revisions_2 on and off, native and under a pass-through ActivityItem patch; the drawn canvas icon and the emoji drawn at 16px through `iconDrawn` / `emojiDrawn`, and in the shots run its pixels), `-RowLateFilesInfo`, `-ClickInbox` (toMessage, the row following the thread view), `-ClickPersistent`, `-TitleSpans`, `TestActivityCanvasItemMenu` (a list's item too), `TestActivityCanvasCommentItems`, `TestActivityCanvasTitleHiddenEmoji`, `TestActivityFileItemFollowsLateView`, `TestActivityListCommentOpensRecord` (the row's lists icon too), `TestLaterFileChannelRowsJumpLikeSlack`, `TestLaterFileChannelMenuLikeSlack`, `TestThreadsFileChannelCardsLikeSlack`.
  - **ui:** `TestActivityCanvasMentionOpensThread` (the thread view, its root highlighted, the canvas as its subtitle, whose click opens the canvas at the mention's section), `TestActivityCanvasMentionThreadCloses`, `TestCanvasMentionMessageOpensThread` (LaterLabel, Open in Home, the split view), `TestLaterRowOpensSavedCanvasMention`, `TestFileChannelThreadHeader`, `TestFileChannelThreadHeaderLeadingEmoji`, `TestCommentThreadBesidePaneCanvas`, `TestListFileChannelOpensList` (a reply's link too), `TestFileLinkInSplitStaysInSplit`, `TestSplitFileWaitKeepsBackStack`, `TestNotificationOpensCanvasUnfocused`, `TestNavigationWaitDropped`, `TestHiddenFilesDontWait`, `TestFileChannelOpeners`, `TestActivityPaneKeepsViewWhileJumpResolves`, `TestActivityPaneJumpDropped`, `TestActivityPaneKeepsListWhileJumpWaits`, `TestActivityCanvasMentionPersistentPane`, `TestActivityCanvasCommentClicks`, `TestCanvasMentionMessageJumpOpensCanvas`, `TestCanvasMentionSplitClickOpensCanvas`, `TestCanvasCommentSplitOpensThread`, `TestCanvasJumpWaitsForFilesInfo`, `TestCanvasJumpWaitEnds`, `TestCanvasJumpFetchFailureOpensNothing`, `TestCanvasJumpDroppedByAnotherOpen`, `TestCanvasCommentJumpOpensCanvas`, `TestSidebarDocsListsPinOnly`, `TestCanvasTabTitleEmojiLate` (with a leading emoji), `TestResolveEmojiKeepsHiddenEmoji`.
  - **Other packages:** popups `TestSearchCanvasTitleEmojiLate`; canvasview `TestHeaderTitleEmojiLate` (section focus: `canvasview.Focus`); core `TestCanvasJumpOf`, `TestCanvasOfJumpAndCanvasJump`, `TestFileChannelKind`.
  - **Fixtures:** fakeslack `AddCanvasMention` (a canvas long enough that the mention sits below the fold), `AddCanvasCommentActivity` and `AddListCommentActivity`.
  - **Shots (activity-shots):** `activity-canvas-mention-*` (views, drawn with the fake's pictures: the harness's own host has no image cache; the title's emoji is a solid magenta fixture image), `shell-canvas-mention-thread-light.png` (the thread view beside the inbox) and `shell-canvas-mention-pane-light.png` (the persistent panel's pane, scrolled to the mention).

## Read state (2026-11-23, branch `activity-read-state`)

Slack's code, build 66e72b57ade1: client-boot `tsND` (the activity reducer), `pErv` (pending marks), `9OWn` (the badge selectors), `Ht6b` and `mQZs` (the silent sidebar); boot-shared `Gfjq` (handleActivityRTMEvent).

- **A thread or a conversation read marks its rows read at once.** `updateUnreadActivityItemByThreadKey` (thread_marked, the viewer's subscriptions.thread.mark) and the channel read (`getChannelReadUpdatesByTimestamp`: channel_marked, conversations.mark) mark the thread's (the conversation's, outside threads) unread items whose message is at or before the new last read read, across the lists, and take them off the badge counts by type (`getOptimisticUpdates`, `decrementBadgeCounts`), under the activity inbox only. Clack's rows waited for the activity_updated the server sends after. Now core emits `thread_read` (and `marked` as before), and the view reads the rows locally (`readUpTo`, activity_marks.go: no activity.markRead; a load started after it brings the server's state, as the badges' zero's local read does), and `core.DecActivityBadges` takes them off. A dm, channel or mpdm bundle follows its conversation's read whatever its latest message's thread (YfTA formats them with no threadTs). The view applies a read when it next draws, which can be well after it (Activity not on screen); each read carries core's server badge set at the time (`Event.BadgesGen`, `ActivityBadgesGen`), and the decrement is skipped when a set came in between (a badge_counts_updated or a client.counts answer counts the read already). Without that check a read taken off a set that had it twice. The by-type channel read (`getChannelReadUpdatesByType`, behind `notifications_read_state`) isn't ported: the account isn't in it. `TestActivityThreadReadMarksRows`, `TestActivityChannelReadMarksRows`, `TestActivityUndrawnReadKeepsServerBadges`.
- **Pending marks.** A mark from this client is recorded until its write answers (`recordPendingActivityMark`, five minutes at most), and each activity_updated is reconciled with it first (`applyPendingMarkToActivityUpdate`): a newer feed_ts ends the mark and stands, an update that agrees ends it, one that disagrees takes the mark's state. Bulk marks, Mark all as read and the keyboard's Alt+U/Alt+C record one per row (`ph`). The entry keeps the server's state and the row the mark's, so a write that fails reverts to the server's; the write's answer (the revert, the mark's end) applies in order with the realtime entries, so an entry that came before the answer still meets the mark. Clack dropped the row's local state on any realtime copy, so an update from before the mark (activity.markRead has taken 4.3 s) put a read row back to unread. Slack also reconciles a feed page that was out across a mark (`requestMarkSeq`); Clack's pages keep the row's local state until they land, so that half isn't needed. `TestActivityPendingMarkBeatsStaleUpdate`.
- **is_breakthrough.** An entry that breaks through focus mode, while the silent sidebar is active, adds its conversation to `dndOverrideChannelIds` (`addDndOverrideChannel`): `shouldSuppressUnreadEmphasis` is false for it, so its sidebar row is bold and badged again, until focus mode next turns on or off (`setFocusModeActiveStartTs` resets the set). The check follows the update whatever the allow-list did, and reads the conversation off the entry as the formatter does (YfTA `W`, no fetch): types it formats without a channel (lists, saved reminders, invites from outside) or doesn't format (`mpdm`, `bot_dm`, `thread_reply`, unknown) break nothing through. Core emits `activity_breakthrough`; ui/focus_mode.go's `focusQuietIn` is the per-conversation check. Slack persists the set; Clack keeps it in memory. `TestActivityBreakthrough`, `TestActivityFormatChannel`, `TestFocusModeBreakthrough`.
- **The V1 allow-list.** Without the activity inbox, handleActivityRTMEvent runs `activityUpdatedV1`, whose list (`et`) is V2's (`ee`) without `dm`, `channel` and `mpdm`; Clack used V2's always. The rest of V1 (its per-filter lists) is the classic Activity page's, which Clack draws from the feed. `TestActivityV1AllowList`.
- **The All badge's kinds** (`9OWn` j): `list_todo_notification` under `lists_monster_step`, `list_approval_request` and `list_approval_reviewed` under `approvals_in_todos`, `generic_system_alert` under `generic_system_user_alert` (the account has it on, so system alerts count now). The dock and taskbar count read the same sum. `TestActivityBadgeKinds`.

Not ported: `refreshCodeReviewRequestedChannel` (a code review request's channel refreshed once per entry), which needs code channels' review state.

## Links in a row's preview (2026-11-23, branch `activity-preview-inert`)

Karim (α.161, Windows): "u sure u can click from here", over a mention row whose #channel chip opened the channel hover card. Under activity_inbox Slack's ActivityList (`n17J`, build 66e72b57ade1) draws every dense row with ActivityRowContentSingleLine and every multi-line one with ActivityRowContentMultiLine, before its per-type rows, so for every item type, DMs and threads included. Both bodies call ActivityMessage (`69nH`) with `withFormat` left at its default of true, so the mentions and links are drawn as links (`c-link`), and make the whole message inert with CSS: `pointer-events:none` on `.activity_single_line_row_content__message` and `.activity_multi_line_row_content__entry_body` (client-boot-styles). Nothing in the preview takes the pointer: no hover card, no click, no emoji tooltip, no hand; a press is the row's. The per-type rows' dense `withFormat: false` branches (ActivityMentionWrapped, ActivityReaction, ActivityThread) sit behind the same activity_inbox flag, so they never run; without the inbox Slack's older rows keep the preview live. The Threads view draws whole messages and Saved's rows (`wviZ`) call ActivityMessage with the default outside those containers, so theirs stay links. Clack: `actRow.inertPreview` is the inbox; `richview.Options.NoLinking` takes the pointer from mentions, links and dates (their hit boxes and the hand too) and `NoEmojiTips` the emoji's tooltips; an inert preview is cached apart from a live one of the same message. `TestActivityDenseMentionPreviewIsInert`, `TestActivityPreviewInertUnderTheInbox`, `TestActivityPreviewInertKeyedApart`, `TestNoLinkingMentionsAreInert`, `TestNoLinkingTakesNoHand`.

## Not done

- The channel accept's other workspaces, start-trial modal and other
  alternatives (see "Leftovers"); the trust modal's illustration.
- Summarize thread, Open in new window (see above).
- With activity_entry_layout_revisions_2 off Slack draws its older rows
  (Pck2 ActivityRowContentDense / ActivityRowContentDetailed, with
  ActivityRowContentTimestampAndActionsWithResolvedReply's text badges);
  Clack keeps the revised rows in that group (the tabs, dividers,
  tooltips, reactions and line caps do follow it).
- Dragging tabs onto More, into its menu and out of it (DroppableOverflowMenuTab
  opens its menu after 500ms under a drag).
- The stuck mark's fade under `prefers-reduced-motion` (Slack drops the
  transition; views can't read the OS setting).
- The "+" tab itself: Slack draws `plus-filled` in a 32px tab with a
  28px hover circle that turns 135° while its menu is open; Clack keeps
  its 24px icon button (only the tooltip is new).
- `s` (snooze) and the other keys that act on snoozable items: Clack has
  no snooze.
- The rest of activity_in_home_prototype (Activity moved into Home, the
  settings menu in the filter bar): only its Sort and Density sections.
