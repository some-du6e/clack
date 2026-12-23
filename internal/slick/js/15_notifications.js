// ---- api.notifications (src/app/api/notifications.ts, notificationSounds.ts) ----
// filter, transform and present run over Slack's notification thunks; sound
// swaps Slack's notification audio as an element plays it. All plugins share
// one set of patches, installed with the first hook and removed with the last.
//
// Clack differs in one place: Slick's present() rewrites the banner where it
// is made (Electron's notice.notify, or window.Notification). Clack's toast
// is native and reads the thunk's arguments, so the presentation is written
// into those: title, and message (a string is shown as it is). `silent` is
// passed on as args.silent, which Clack's sound doesn't read yet.

const NOTIFICATION_THUNKS = [
  'showNotification',
  'showSavedItemNotification',
  'showApprovalItemNotification',
  'showHuddleNotification',
  'showHuddleRecommendNotification',
  'showHuddleRequestEntryResultNotification',
  'showHuddleMissedNotification',
  'showJustInTimeCalendarNotification',
  'showActivitiesSummaryNotification',
  'showSeasonalJanuaryDelightWebPushNotification',
  'showOnboardingTasksReminderNotification',
  'showPrejoinDmWelcomePartyWebPushNotification',
  'showDesktopNotificationForUnjoinedChannelMention',
  'showDesktopNotificationForSlackSystemAlert',
  'playHuddleInviteSound',
  'playHuddleNewRequesterSound',
]

const firstID = (...values) => values.find((v) => typeof v === 'string' && !!v)

function notificationContext(name, payload) {
  let message = payload?.message && typeof payload.message === 'object' ? payload.message : undefined
  if (!message && name === 'showSavedItemNotification') {
    // reminders carry only the saved item; the message is in the store
    const item = payload?.savedItem
    if (item?.itemType === 'message' && typeof item.itemId === 'string' && typeof item.ts === 'string') {
      const saved = TA.redux.getRawState()?.messages?.[item.itemId]?.[item.ts]
      if (saved && typeof saved === 'object') message = { channel: item.itemId, ...saved }
    }
  }
  return {
    name,
    originalMessage: message,
    message,
    senderId: firstID(message?.user, message?.bot_id, message?.bot_profile?.id),
    channelId: firstID(message?.channel, payload?.modelObject?.id, payload?.channelId, payload?.channel_id, payload?.channel?.id, payload?.channel),
    teamId: firstID(payload?.teamId, payload?.team_id, payload?.team?.id, payload?.team, message?.team),
    isCall: !!payload?.options?.is_call_notification,
    payload,
  }
}

function presentArgs(args, presentation) {
  const next = { ...args }
  let { title, body } = presentation
  if (presentation.anonymous) {
    // Clack's title and body name the sender and conversation
    title ??= 'Slack'
    body ??= 'New message'
  }
  if (title !== undefined) next.title = title
  if (body !== undefined) next.message = next.body = body
  if (presentation.silent) next.silent = true
  return next
}

const notificationFilterHooks = new Set()
const notificationTransforms = new Set()
const notificationPresenters = new Set()
let notificationUnpatch = []

const suppressedNotification = () => Promise.resolve()

function installNotificationThunks() {
  notificationUnpatch = NOTIFICATION_THUNKS.map((name) =>
    TA.redux.patchThunk(
      name,
      (original) =>
        function (...args) {
          let ctx = notificationContext(name, args[0])
          let presentation
          try {
            for (const filter of notificationFilterHooks) if (!filter(ctx)) return suppressedNotification
            if (ctx.message) {
              for (const transform of notificationTransforms) {
                const message = transform(ctx)
                if (message && message !== ctx.message) ctx = { ...ctx, message }
              }
            }
            for (const present of notificationPresenters) {
              const next = present(ctx)
              if (next) {
                presentation = {
                  ...presentation,
                  ...next,
                  anonymous: !!(presentation?.anonymous || next.anonymous),
                  silent: !!(presentation?.silent || next.silent),
                }
              }
            }
          } catch (error) {
            // never fall through to an unredacted notification on a failed hook
            console.error('[slick] notification hook threw', error)
            return suppressedNotification
          }
          if (ctx.message !== ctx.originalMessage && args[0]?.message) args[0] = { ...args[0], message: ctx.message }
          if (presentation && args[0]) args[0] = presentArgs(args[0], presentation)
          return original.apply(this, args)
        },
    ),
  )
}

const registerNotificationHook = (set) => (handler) => {
  if (!notificationUnpatch.length) installNotificationThunks()
  set.add(handler)
  return () => {
    if (!set.delete(handler)) return
    if (notificationFilterHooks.size || notificationTransforms.size || notificationPresenters.size) return
    for (const unpatch of notificationUnpatch.splice(0)) unpatch()
  }
}

// Slack's notification sound names (notificationSounds.ts); the CDN adds a
// content hash, so the name is what survives a Slack redeploy
const SOUND_NAMES = new Set(
  'animal_stick b2 been_tree boop channel_message channel_message_2x complete_quest_requirement confirm_delivery flitterbug here_you_go_lighter hi_flowers_hit hummus item_pickup knock_brush save_and_checkout'.split(' '),
)
const SOUND_ASSET = /^([a-z0-9_]+?)(?:-[0-9a-f]{6,32})?\.(?:aac|m4a|mp3|oga|ogg|opus|wav)$/i

// only Slack's origins, so a user-sent boop.mp3 isn't replaced
function isNotificationSound(src, base) {
  let url
  try {
    url = new URL(src, base)
  } catch {
    return false
  }
  if (url.protocol !== 'https:' && url.protocol !== 'http:') return false
  if (!/(^|\.)slack-edge\.com$/i.test(url.hostname) && url.origin !== new URL(base).origin) return false
  const name = SOUND_ASSET.exec(url.pathname.slice(url.pathname.lastIndexOf('/') + 1))?.[1]
  return !!name && SOUND_NAMES.has(name.toLowerCase())
}

const soundListeners = new Set()
const swappedSounds = new Map() // element -> {source, replacement}
let restorePlay

function installSoundHook() {
  const prototype = G.HTMLMediaElement?.prototype
  const play = prototype?.play
  if (typeof play !== 'function' || !Object.getOwnPropertyDescriptor(prototype, 'play')?.configurable) return
  function patched() {
    const previous = swappedSounds.get(this)
    if (previous && previous.replacement !== this.src) swappedSounds.delete(this)
    const source = swappedSounds.get(this)?.source ?? (this.src || this.currentSrc)
    if (source && isNotificationSound(source, G.location.href)) {
      let next = source
      for (const listener of soundListeners) {
        try {
          next = listener(source) || next
        } catch (error) {
          console.error('[slick] notification sound hook threw', error)
        }
      }
      if (next !== source || swappedSounds.has(this)) {
        if (this.src !== next) this.src = next
        if (next === source) swappedSounds.delete(this)
        else swappedSounds.set(this, { source, replacement: this.src })
      }
    }
    return play.call(this)
  }
  prototype.play = patched
  return () => {
    if (prototype.play === patched) prototype.play = play
  }
}

function onNotificationSound(listener) {
  if (!soundListeners.size) restorePlay = installSoundHook()
  soundListeners.add(listener)
  return () => {
    if (!soundListeners.delete(listener)) return
    for (const [element, { source, replacement }] of swappedSounds) {
      if (element.src === replacement) element.src = source
    }
    swappedSounds.clear()
    if (!soundListeners.size) restorePlay?.()
  }
}
