package ui

import (
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/some-du6e/clack/internal/logtag"
)

// The notification decision log (docs/INSPECT.md): one line per
// desktop_notification and per message the notification rules decide on,
// "notify: show ch:…/ts:…" or "notify: skip <reason> ch:…/ts:…". Slack's
// maybeShowNotification logs each decision's number the same way
// ("shouldShowNotificationForChannelMessage: '6'", and "Desktop
// notification shown" with the channel and timestamp; boot-render /+fI,
// build 35b42de8b870), so the reasons are Slack's numbers, as its rules
// return them (client-boot Fpyc rr, RM and gA) and
// messageForSuppressedNotification names them. A check Slack logs by text
// instead carries a word: "pref-disabled" (Slack's "Skip pref-disabled
// push notification"), and the few Clack has alone their own. Ids are
// tags (logtag: one salt per run, never written), never names or text
// (docs/SECURITY.md).

type noteSkip string

const (
	noteShow noteSkip = ""

	noteSkipNoMention noteSkip = "1"  // the level asks for mentions and there's none (NO_MENTIONS)
	noteSkipNotMember noteSkip = "2"  // a channel the viewer isn't in
	noteSkipNoModel   noteSkip = "3"  // no message, or no conversation for it
	noteSkipNoDisplay noteSkip = "4"  // no_display
	noteSkipNoNotify  noteSkip = "5"  // no_notifications
	noteSkipReply     noteSkip = "6"  // a reply that doesn't mention the viewer (any reply in a DM)
	noteSkipNotReply  noteSkip = "7"  // a desktop_notification that isn't a thread's reply
	noteSkipJoinLeave noteSkip = "8"  // a join or a leave
	noteSkipBot       noteSkip = "9"  // a bot's message without a mention, the level at Mentions
	noteSkipApp       noteSkip = "10" // an app's message without a mention, the level at Mentions
	noteSkipOwn       noteSkip = "11" // the viewer's own
	noteSkipMuted     noteSkip = "12"
	noteSkipDND       noteSkip = "13"
	noteSkipOnScreen  noteSkip = "16" // its conversation, or its thread, on screen in the focused window
	noteSkipTooNew    noteSkip = "19" // newer than the newest message the store took (notifications.maxTs)
	noteSkipRead      noteSkip = "20" // its thread read to it already
	noteSkipShown     noteSkip = "21" // shown already
	noteSkipEmail     noteSkip = "22" // an email forwarded to Slackbot, in the Slackbot DM
	noteSkipFileCmt   noteSkip = "25" // a canvas's or list's comment in its file channel
	noteSkipCanvasStb noteSkip = "26" // a canvas section's stub in its file channel
	noteSkipFileEph   noteSkip = "28" // an ephemeral message in a file channel
	noteSkipHidden    noteSkip = "29" // from a member the viewer hid
	noteSkipCanvasUpd noteSkip = "30" // a channel canvas's update
	noteSkipTabCanvas noteSkip = "31" // a tab canvas's update
	noteSkipAssistant noteSkip = "32" // an assistant thread's root or first message
	noteSkipStreaming noteSkip = "33" // a chat stream still in progress
	noteSkipTabAdded  noteSkip = "34" // a tab added
	noteSkipFolder    noteSkip = "35" // a folder's item added

	noteSkipPushOff   noteSkip = "pref-disabled" // the conversation's desktop push is off
	noteSkipEphemeral noteSkip = "ephemeral"     // a notice this client made (core LocalEphemeral: Slack's addEphemeralMessage, which never notifies)
	noteSkipDeleted   noteSkip = "deleted"       // deleted while the lookups it waited for ran (Clack's)
)

// noteDecided writes the decision line for the notification of message ts
// of ch.
func noteDecided(ch, ts string, why noteSkip) {
	at := logtag.ID(ch) + "/" + logtag.ID(ts)
	if why == noteShow {
		log.Printf("notify: show %s", at)
		return
	}
	if noteSkipThrottled(why, time.Now()) {
		return
	}
	log.Printf("notify: skip %s %s", why, at)
}

// The skip lines are throttled: a busy workspace skips a few notifications
// every second (bots' messages, replies, unmentioned channel messages), and
// a line for each one filled most of clack.log (2026-12-17: 61k of 120k
// lines), rotating out what a bug report needs within days. Each reason
// logs its first noteSkipCap lines a minute; the rest are counted and
// summed up in one line when the minute is over. Shown notifications are
// always logged.
var (
	noteSkipCap    = 5 // per reason a minute; 0 = every line (tests)
	noteSkipWindow = time.Minute

	noteSkipMu    sync.Mutex
	noteSkipStart time.Time
	noteSkipSeen  = map[noteSkip]int{}
)

// noteSkipThrottled reports whether the skip line for why is over this
// minute's cap, writing the summary of the minute before when a new one
// starts.
func noteSkipThrottled(why noteSkip, now time.Time) bool {
	if noteSkipCap <= 0 {
		return false
	}
	noteSkipMu.Lock()
	defer noteSkipMu.Unlock()
	if now.Sub(noteSkipStart) >= noteSkipWindow {
		if s := noteSkipSummaryLocked(); s != "" {
			log.Print(s)
		}
		noteSkipStart = now
		clear(noteSkipSeen)
	}
	noteSkipSeen[why]++
	return noteSkipSeen[why] > noteSkipCap
}

// noteSkipSummaryLocked is "notify: skipped 412 more in 1m0s (9: 300, 6: 112)"
// for the lines the minute held back, or "" when it held none back.
func noteSkipSummaryLocked() string {
	total, parts := 0, []string(nil)
	for why, n := range noteSkipSeen {
		if over := n - noteSkipCap; over > 0 {
			total += over
			parts = append(parts, fmt.Sprintf("%s: %d", why, over))
		}
	}
	if total == 0 {
		return ""
	}
	sort.Strings(parts)
	return fmt.Sprintf("notify: skipped %d more in %s (%s)", total, noteSkipWindow, strings.Join(parts, ", "))
}
