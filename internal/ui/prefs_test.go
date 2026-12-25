package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/transfer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/logtag"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/spell"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/composer"
	"github.com/some-du6e/clack/internal/ui/huddleui"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/richview"
	"github.com/some-du6e/clack/internal/ui/slackc"
	"github.com/some-du6e/clack/internal/ui/slackc/css"
	"github.com/some-du6e/clack/internal/ui/theme"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

// soundLog records what huddleui.PlaySlackSound would play.
type soundLog struct {
	mu    sync.Mutex
	files []string
}

func (s *soundLog) hook(t *testing.T) {
	huddleui.PlayHook = func(f string) { s.mu.Lock(); s.files = append(s.files, f); s.mu.Unlock() }
	t.Cleanup(func() { huddleui.PlayHook = nil })
}

func (s *soundLog) got() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.files...)
}

// Notifications > Sounds & appearance: mute_sounds / desktop_sound decide
// the sound a message notification plays (canPlayMessageSound), and a
// pick in the select previews it; huddle sounds feed the invite ring.
func TestPrefsAuditAppliedRoundTripSounds(t *testing.T) {
	a, ca, fs := fakePrefsApp(t)
	t.Cleanup(uipref.Reset)
	uipref.Set(ca.Prefs())
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	var snd soundLog
	snd.hook(t)
	a.notify = &recNotifier{}
	ca.SetDNDStatus(core.DNDStatus{})

	p.setNotify("desktop_sound", "hummus.mp3")
	waitFor(t, a, "desktop_sound", func() bool {
		return fakeNotify(fs, "desktop_sound") == "hummus.mp3" && ca.GlobalNotifyString("desktop_sound") == "hummus.mp3"
	})
	a.notifyMessage("t", "b", nil)
	waitFor(t, a, "the message sound", func() bool { return reflect.DeepEqual(snd.got(), []string{"hummus.mp3"}) })

	p.setPref("mute_sounds", true)
	waitFor(t, a, "mute_sounds", func() bool { v, _ := fs.Pref("mute_sounds"); return v == true && ca.PrefBool("mute_sounds", false) })
	a.notifyMessage("t", "b", nil)
	time.Sleep(50 * time.Millisecond)
	if n := len(snd.got()); n != 1 {
		t.Fatalf("a sound played with mute_sounds on: %v", snd.got())
	}
	rows := pageRows(t, a, p, "notifications")
	for _, r := range rows {
		if r.Key == "sel.desktop_sound" {
			t.Fatal("the messages sound select shows with sounds muted")
		}
	}
	p.setPref("mute_sounds", false)
	waitFor(t, a, "unmuted", func() bool { return !ca.PrefBool("mute_sounds", true) })

	// DND holds the sound (canPlaySound)
	ca.SetDNDStatus(core.DNDStatus{SnoozeEnabled: true, SnoozeEnd: time.Now().Add(time.Hour).Unix()})
	a.notifyMessage("t", "b", nil)
	time.Sleep(50 * time.Millisecond)
	if n := len(snd.got()); n != 1 {
		t.Fatalf("a sound played under DND: %v", snd.got())
	}
	ca.SetDNDStatus(core.DNDStatus{})

	// the select: Slack's names in Slack's order, a pick plays and saves
	var items []MenuItem
	for _, s := range huddleui.MessageSounds {
		items = append(items, MenuItem{Label: s.Label})
	}
	if items[0].Label != "None" || items[1].Label != "Ding" || items[len(items)-1].Label != "Boop" {
		t.Fatalf("message sounds %v", huddleui.MessageSounds)
	}
	soundItems(huddleui.MessageSounds, func(v string) { p.setNotify("desktop_sound", v) })[2].Do() // Boing
	waitFor(t, a, "Boing", func() bool { return fakeNotify(fs, "desktop_sound") == "animal_stick.mp3" })
	if g := snd.got(); g[len(g)-1] != "animal_stick.mp3" {
		t.Fatalf("picking Boing didn't preview it: %v", g)
	}

	// huddle sounds: huddle_invite_sound_v2 and mute_huddle_sounds are
	// what the invite ring plays (huddleui.InviteSound)
	soundItems(huddleui.HuddleSounds, func(v string) { p.setPref("huddle_invite_sound_v2", v) })[len(huddleui.HuddleSounds)-1].Do()
	waitFor(t, a, "Boop Plus", func() bool {
		v, _ := fs.Pref("huddle_invite_sound_v2")
		return v == "boop_remix.mp3" && a.huddles().InviteSound() == "boop_remix.mp3"
	})
	p.setPref("mute_huddle_sounds", true)
	waitFor(t, a, "huddle sounds muted", func() bool {
		v, _ := fs.Pref("mute_huddle_sounds")
		return v == true && a.huddles().InviteSound() == ""
	})
}

func TestPrefsCases(t *testing.T) {
	t.Run("AuditAppliedRoundTripKeywords", testPrefsAuditAppliedRoundTripKeywords)
	t.Run("AuditAppliedRoundTripDock", testPrefsAuditAppliedRoundTripDock)
	t.Run("AuditAppliedRoundTripHome", testPrefsAuditAppliedRoundTripHome)
	t.Run("AuditAppliedRoundTripTime", testPrefsAuditAppliedRoundTripTime)
	t.Run("AuditAppliedRoundTripVIP", testPrefsAuditAppliedRoundTripVIP)
	t.Run("AuditAppliedRoundTripThemeButtons", testPrefsAuditAppliedRoundTripThemeButtons)
	t.Run("NoInventedNotes", testPrefsNoInventedNotes)
	t.Run("FormerlyGreyedWrite", testPrefsFormerlyGreyedWrite)
	t.Run("NavOrder", testPrefsNavOrder)
	t.Run("RoundTrip", testPrefsRoundTrip)
	t.Run("EventUpdatesSnapshot", testPrefsEventUpdatesSnapshot)
	t.Run("EventResnapshots", testPrefsEventResnapshots)
}

// Notifications > Channel keywords: the field writes global_keywords
// (setNotifications, ", " stripped); core reads them back as highlight
// words, which count as mentions and are highlighted in messages.
func testPrefsAuditAppliedRoundTripKeywords(t *testing.T) {
	a, ca, fs := fakePrefsApp(t)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	pageRows(t, a, p, "notifications")
	if p.ra.kw == nil {
		t.Fatal("no keywords field")
	}
	p.ra.kw.SetText("deploy, ship it")
	p.ra.kwDirty = true
	p.close() // unmount flushes the debounce, like Slack's
	waitFor(t, a, "global_keywords", func() bool {
		return fakeNotify(fs, "global_keywords") == "deploy,ship it" && reflect.DeepEqual(ca.Prefs().Keywords, []string{"deploy", "ship it"})
	})
	doc := richtext.FromMessage(ca.S, &slack.Message{Text: "time to Deploy the app"})
	var hl []string
	for _, sp := range doc.Blocks[0].Spans {
		if sp.Style&richtext.Highlight != 0 {
			hl = append(hl, sp.Text)
		}
	}
	if !reflect.DeepEqual(hl, []string{"Deploy"}) {
		t.Fatalf("highlighted %q", hl)
	}
	// more than 100: Slack's error, nothing saved
	p2 := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	pageRows(t, a, p2, "notifications")
	if got := p2.ra.kw.Text(); got != "deploy, ship it" {
		t.Fatalf("field shows %q", got)
	}
	if keywordCount(stripKeywordWhitespace("a, b, , c")) != 3 {
		t.Fatal("keyword count")
	}
}

// Sounds & appearance (macOS): mac_ssb_bullet decides the "•" badge for
// unreads without mentions; mac_ssb_bounce bounces the icon on each
// notification, once ("short") or until Clack is brought forward.
func testPrefsAuditAppliedRoundTripDock(t *testing.T) {
	a, ca, fs := fakePrefsApp(t)
	t.Cleanup(uipref.Reset)
	dockAnyOS = true
	var badge []string
	var bounces []bool
	oldB, oldN := dockBadge, dockBounce
	dockBadge = func(l string) { badge = append(badge, l) }
	dockBounce = func(c bool) { bounces = append(bounces, c) }
	t.Cleanup(func() { dockAnyOS, dockBadge, dockBounce = false, oldB, oldN })
	// the count without activity_inbox: the unread highlights (Home's)
	a.Core().SetExperimentGroup("activity_inbox", "off")
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	snap := func() { uipref.Set(ca.Prefs()) }
	m := a.model()
	m.HomeUnread, m.HomeCount = true, 0
	snap()
	a.updateDock()
	if badge[len(badge)-1] != "•" {
		t.Fatalf("badge %q, want •", badge)
	}
	p.setPref("mac_ssb_bullet", false)
	waitFor(t, a, "mac_ssb_bullet", func() bool { v, _ := fs.Pref("mac_ssb_bullet"); return v == false && ca.Prefs().NoMacBullet })
	snap()
	a.updateDock()
	if badge[len(badge)-1] != "" {
		t.Fatalf("badge %q with the bullet off", badge)
	}
	m.HomeCount = 3
	a.updateDock()
	if badge[len(badge)-1] != "3" {
		t.Fatalf("badge %q, want 3", badge)
	}

	a.notify = &recNotifier{}
	a.Notify("t", "b")
	if len(bounces) != 0 {
		t.Fatal("bounced with mac_ssb_bounce unset")
	}
	p.setPref("mac_ssb_bounce", "long")
	waitFor(t, a, "mac_ssb_bounce", func() bool { v, _ := fs.Pref("mac_ssb_bounce"); return v == "long" && ca.Prefs().MacBounce == "long" })
	snap()
	a.Notify("t", "b")
	p.setPref("mac_ssb_bounce", "short")
	waitFor(t, a, "short", func() bool { return ca.Prefs().MacBounce == "short" })
	snap()
	a.Notify("t", "b")
	if !reflect.DeepEqual(bounces, []bool{true, false}) {
		t.Fatalf("bounces %v", bounces)
	}
}

// Home: home_unread_dot off hides the Home tab's dot and badge;
// show_sidebar_avatars and should_show_connect_section round-trip to
// what the sidebar draws from (core's sections test covers the section).
func testPrefsAuditAppliedRoundTripHome(t *testing.T) {
	a, ca, fs := fakePrefsApp(t)
	t.Cleanup(uipref.Reset)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	snap := func() { uipref.Set(ca.Prefs()) }
	m := a.model()
	m.HomeUnread = true
	snap()
	if _, dot := a.railBadge("home"); !dot {
		t.Fatal("no Home dot for unreads")
	}
	p.setPref("home_unread_dot", false)
	waitFor(t, a, "home_unread_dot", func() bool { v, _ := fs.Pref("home_unread_dot"); return v == false && ca.Prefs().NoHomeDot })
	snap()
	if n, dot := a.railBadge("home"); dot || n != 0 {
		t.Fatalf("Home badge %d dot %v with home_unread_dot off", n, dot)
	}
	p.setPref("show_sidebar_avatars", false)
	waitFor(t, a, "show_sidebar_avatars", func() bool { v, _ := fs.Pref("show_sidebar_avatars"); return v == false && !ca.Prefs().SidebarAvatars })
	p.setPref("should_show_connect_section", false)
	waitFor(t, a, "should_show_connect_section", func() bool {
		v, _ := fs.Pref("should_show_connect_section")
		return v == false && !ca.PrefBool("should_show_connect_section", true)
	})
	p.setPref("disable_auto_channel_sort", true)
	waitFor(t, a, "disable_auto_channel_sort", func() bool { v, _ := fs.Pref("disable_auto_channel_sort"); return v == true })
}

// Messages & media > Emoji and Inline media: emoji_mode as_text turns
// emoji into their text (and convert_emoticons off, like EmojiPref);
// convert_emoticons is what the composer reads; obey_inline_img_limit
// decides whether a linked image over 20MB expands; one-click reactions
// write 1/0 and the custom slots.
func TestPrefsAuditAppliedRoundTripMessages(t *testing.T) {
	a, ca, fs := fakePrefsApp(t)
	t.Cleanup(uipref.Reset)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	click := func(page, key string) {
		t.Helper()
		pageRows(t, a, p, page)
		b, ok := p.clicks[key]
		if !ok {
			t.Fatalf("no %s on %s", key, page)
		}
		b.Click()
		pageRows(t, a, p, page)
	}
	click("messages_media", "pref.emoji_mode")
	waitFor(t, a, "emoji as text", func() bool {
		m, _ := fs.Pref("emoji_mode")
		e, _ := fs.Pref("convert_emoticons")
		return m == "as_text" && e == false && ca.Prefs().EmojiAsText && !ca.Prefs().ConvertEmoticons
	})
	doc := richtext.FromMessage(ca.S, &slack.Message{Text: "hi :wave::skin-tone-2: :tada:"})
	if got := richtext.SpansText(doc.Blocks[0].Spans); got != "hi :wave::skin-tone-2: :tada:" || doc.Jumbo {
		t.Fatalf("as text: %q jumbo=%v", got, doc.Jumbo)
	}
	for _, sp := range doc.Blocks[0].Spans {
		if sp.Kind == richtext.Emoji {
			t.Fatalf("an emoji span with emoji_mode as_text: %+v", sp)
		}
	}
	rows := pageRows(t, a, p, "messages_media")
	for _, r := range rows {
		if (r.Label == "Show JUMBOMOJI" || r.Label == "Convert my typed emoticons to emoji, so :D becomes 😃") && r.Enabled {
			t.Errorf("%q enabled with emoji as text", r.Label)
		}
	}
	click("messages_media", "pref.emoji_mode")
	waitFor(t, a, "emoji back", func() bool { m, _ := fs.Pref("emoji_mode"); return m == "default" && !ca.Prefs().EmojiAsText })
	click("messages_media", "pref.convert_emoticons")
	waitFor(t, a, "emoticons on", func() bool { return ca.Prefs().ConvertEmoticons })

	// obey_inline_img_limit: the box is its negation
	uipref.Set(ca.Prefs())
	big := &richtext.Image{URL: "https://x/big.png", Bytes: 0x1400000 + 1}
	if !richview.ImageTooLarge(big) {
		t.Fatal("a 20MB+ image expands with the limit on")
	}
	click("messages_media", "pref.obey_inline_img_limit")
	waitFor(t, a, "limit off", func() bool { v, _ := fs.Pref("obey_inline_img_limit"); return v == false && ca.Prefs().LargeImgs })
	uipref.Set(ca.Prefs())
	if richview.ImageTooLarge(big) {
		t.Fatal("a 20MB+ image held back with the limit off")
	}

	// one-click reactions
	click("messages_media", "pref.quick_reactions")
	waitFor(t, a, "quick reactions", func() bool {
		v, _ := fs.Pref("user_customized_quick_reactions_display_feature")
		return normNum(v) == float64(1) && ca.Prefs().QuickReactions
	})
	click("messages_media", "pref.quick_reactions=frequently_used_emoji_quick_reactions")
	waitFor(t, a, "frequent", func() bool {
		v, _ := fs.Pref("user_customized_quick_reactions_use_frequently_used_emoji")
		return v == true
	})
}

// Notifications > Reminders and Language & region > Time zone:
// reminder_notification_time is written as Slack's "H:mm"; the time zone
// select shows Slack's labels and writes tz; with set_tz_automatically
// the detected zone (mapped through Slack's tables) is written, at once
// and at sign-in (MaybeUpdateTimezone).
func testPrefsAuditAppliedRoundTripTime(t *testing.T) {
	a, ca, fs := fakePrefsApp(t)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	if reminderMinutes("") != 540 || reminderMinutes("13:30") != 810 || reminderMinutes("x") != 540 {
		t.Fatal("reminderMinutes")
	}
	p.setPref("reminder_notification_time", "13:30")
	waitFor(t, a, "reminder time", func() bool {
		v, _ := fs.Pref("reminder_notification_time")
		return v == "13:30" && ca.PrefString("reminder_notification_time") == "13:30"
	})
	found := false
	for _, r := range pageRows(t, a, p, "notifications") {
		if r.Key == "sel.reminder_notification_time" && r.Label == "1:30 PM" && r.Enabled {
			found = true
		}
	}
	if !found {
		t.Fatal("the reminder select doesn't show 1:30 PM")
	}

	old := core.TestSystemZone
	t.Cleanup(func() { core.TestSystemZone = old })
	core.TestSystemZone = "Asia/Calcutta" // Slack lists it as Asia/Kolkata
	if z := core.DetectTimezone(); z != "Asia/Kolkata" {
		t.Fatalf("detected %q", z)
	}
	if z, err := ca.MaybeUpdateTimezone(context.Background()); err != nil || z != "Asia/Kolkata" {
		t.Fatalf("MaybeUpdateTimezone %q %v", z, err)
	}
	waitFor(t, a, "tz detected", func() bool { v, _ := fs.Pref("tz"); return v == "Asia/Kolkata" })
	if _, err := ca.RefreshPrefs(context.Background()); err != nil {
		t.Fatal(err)
	}
	click := func(key string) {
		pageRows(t, a, p, "language_region")
		p.clicks[key].Click()
		pageRows(t, a, p, "language_region")
	}
	click("pref.set_tz_automatically") // off: the select opens
	waitFor(t, a, "auto off", func() bool { v, _ := fs.Pref("set_tz_automatically"); return v == false })
	var sel prefsDrawn
	for _, r := range pageRows(t, a, p, "language_region") {
		if r.Key == "sel.tz" {
			sel = r
		}
	}
	if !sel.Enabled || sel.Label != "(UTC+05:30) Chennai, Kolkata, Mumbai, New Delhi" {
		t.Fatalf("tz select %+v", sel)
	}
	p.setPref("tz", core.SlackTimezones[0].ID)
	waitFor(t, a, "tz picked", func() bool { v, _ := fs.Pref("tz"); return v == "Pacific/Midway" })
	if z, _ := ca.MaybeUpdateTimezone(context.Background()); z != "" {
		t.Fatalf("wrote %q with set_tz_automatically off", z)
	}
	core.TestSystemZone = "Europe/Paris"
	click("pref.set_tz_automatically") // on: the detected zone at once
	waitFor(t, a, "auto on", func() bool {
		v, _ := fs.Pref("set_tz_automatically")
		z, _ := fs.Pref("tz")
		return v == true && z == "Europe/Brussels" // intl_api_manual comes first
	})
}

// Messages & media > Default Skin Tone is six :hand: radios (Slack's
// EmojiSkinTonePickerRadioGroup); Appearance shows the Miles Davis group
// first only under miles_davis_themes.
func TestPrefsSkinToneHandsAndMilesDavis(t *testing.T) {
	a, ca, fs := fakePrefsApp(t)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	pageRows(t, a, p, "messages_media")
	p.clicks["pref.preferred_skin_tone=4"].Click()
	pageRows(t, a, p, "messages_media")
	waitFor(t, a, "tone 4", func() bool { v, _ := fs.Pref("preferred_skin_tone"); return v == "4" && ca.Prefs().SkinTone == "4" })
	has := func(rows []prefsDrawn, label string) bool {
		for _, r := range rows {
			if r.Label == label {
				return true
			}
		}
		return false
	}
	ca.SetExperimentGroup("miles_davis_themes", "") // unassigned first (core's defaults hold the account's on)
	if has(pageRows(t, a, p, "appearance"), theme.MilesDavisGroup) {
		t.Fatal("Miles Davis themes without the experiment")
	}
	ca.SetExperimentGroup("miles_davis_themes", "on")
	rows := pageRows(t, a, p, "appearance")
	if !has(rows, theme.MilesDavisGroup) || !has(rows, "Kind of Blue") {
		t.Fatalf("no Miles Davis group: %s", dumpRows(rows))
	}
	if id := theme.MilesDavisPresets[0].Theme.PresetID(); id != "miles-kind-of-blue" {
		t.Fatalf("PresetID %q", id)
	}
}

// VIP: Recommended comes from users.priority.getRecommendations (up to
// six who aren't VIPs, with Slack's reason line); Add and a search pick
// are users.priority.add, and the person joins "Added to your VIP list".
func testPrefsAuditAppliedRoundTripVIP(t *testing.T) {
	a, ca, fs := fakePrefsApp(t)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	pageRows(t, a, p, "vip")
	waitFor(t, a, "recommendations", func() bool { return len(p.ra.vipRecs) > 0 })
	rows := pageRows(t, a, p, "vip")
	var rec string
	sawReason := false
	for _, r := range rows {
		if strings.HasPrefix(r.Key, "row.vip_rec.") && rec == "" {
			rec = strings.TrimPrefix(r.Key, "row.vip_rec.")
		}
		if r.Kind == "text" && r.Label == "Your manager" {
			sawReason = true
		}
	}
	if rec == "" || !sawReason {
		t.Fatalf("no recommendation rows: %s", dumpRows(rows))
	}
	p.clicks["row.vip_rec."+rec].Click()
	pageRows(t, a, p, "vip")
	waitFor(t, a, "recommended VIP added", func() bool {
		v, _ := fs.Pref("vip_users")
		vs, _ := v.(string)
		return strings.Contains(vs, rec) && reflect.DeepEqual(ca.VIPs(), []string{rec})
	})
	rows = pageRows(t, a, p, "vip")
	added := false
	for _, r := range rows {
		if r.Key == "row.vip."+rec {
			added = true
		}
		if r.Key == "row.vip_rec."+rec {
			t.Fatal("a VIP still listed as recommended")
		}
	}
	if !added {
		t.Fatalf("not under Added: %s", dumpRows(rows))
	}
	// search: the fake's directory answers users/search
	p.ra.vipQ.SetText("a")
	p.searchVIPs("a")
	waitFor(t, a, "search hits", func() bool { return len(p.ra.vipHits) > 0 })
	rows = pageRows(t, a, p, "vip")
	var hit string
	for _, r := range rows {
		if strings.HasPrefix(r.Key, "row.vip_add.") {
			hit = strings.TrimPrefix(r.Key, "row.vip_add.")
			break
		}
	}
	if hit == "" || hit == rec {
		t.Fatalf("no search result row (or a VIP offered): %q %s", hit, dumpRows(rows))
	}
	p.clicks["row.vip_add."+hit].Click()
	pageRows(t, a, p, "vip")
	waitFor(t, a, "searched VIP added", func() bool { return len(ca.VIPs()) == 2 && ca.VIPs()[1] == hit })
}

// Messages & media > Bring emails into Slack: Get a Forwarding Address is
// users.emailtoken.create and shows the address; reopening reads it back
// (users.emailtoken.get); disabling deletes it.
func TestPrefsEmailForwarding(t *testing.T) {
	a, ca, _ := fakePrefsApp(t)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	pageRows(t, a, p, "messages_media")
	waitFor(t, a, "emailtoken.get", func() bool { return p.ra.emailsGot })
	p.clicks["button.email_forwarding"].Click()
	pageRows(t, a, p, "messages_media")
	waitFor(t, a, "an address", func() bool {
		return len(p.ra.emails) == 1 && strings.HasSuffix(p.ra.emails[0].Address, "@fake.slack.com")
	})
	if ts, err := ca.EmailTokens(context.Background()); err != nil || len(ts) != 1 {
		t.Fatalf("emailtoken.get: %v %v", ts, err)
	}
	p2 := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	pageRows(t, a, p2, "messages_media")
	waitFor(t, a, "read back", func() bool { return p2.ra.emailsGot && len(p2.ra.emails) == 1 })
	rows := pageRows(t, a, p2, "messages_media")
	found := false
	for _, r := range rows {
		if r.Kind == "button" && r.Label == "Copy" {
			found = true
		}
		if r.Label == "Get a Forwarding Address" {
			t.Fatal("the button shows with an address")
		}
	}
	if !found {
		t.Fatalf("no Copy: %s", dumpRows(rows))
	}
	if err := ca.DeleteEmailToken(context.Background(), p2.ra.emails[0].ID.String()); err != nil {
		t.Fatal(err)
	}
	if ts, err := ca.EmailTokens(context.Background()); err != nil || len(ts) != 0 {
		t.Fatalf("after delete %v %v", ts, err)
	}
}

// Appearance > Custom theme: Import applies a theme string to ia_theme
// and turns window gradients off; Surprise me writes a random palette
// theme (useCustomHex, Slack's randomizeTheme).
func testPrefsAuditAppliedRoundTripThemeButtons(t *testing.T) {
	a, _, fs := fakePrefsApp(t)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}, themeTab: "custom"}
	for _, r := range pageRows(t, a, p, "appearance") {
		if (r.Label == "Import" || r.Label == "Surprise me") && !r.Enabled {
			t.Fatalf("%s greyed", r.Label)
		}
	}
	if p.applyThemeString("nope") {
		t.Fatal("junk imported")
	}
	if !p.applyThemeString("#124426, #350D36, #EEB317, #392104") {
		t.Fatal("import refused")
	}
	iaTheme := func() theme.IATheme {
		v, _ := fs.Pref("ia_theme")
		s, _ := v.(string)
		th, _ := theme.ParseIATheme(s)
		return th
	}
	waitFor(t, a, "imported", func() bool {
		g, _ := fs.Pref("window_background_gradients")
		th := iaTheme()
		return th.UseCustomHex && th.Primary.Custom == "#124426" && th.Important.Custom == "#392104" && g == false
	})
	pageRows(t, a, p, "appearance")
	p.clicks["button.theme_surprise"].Click()
	pageRows(t, a, p, "appearance")
	waitFor(t, a, "surprise", func() bool {
		th := iaTheme()
		return th.UseCustomHex && th.Primary.Custom == "" && th.Primary.Palette != ""
	})
}

// Appearance > Custom theme: the pencil opens the colour popover; its
// square/slider and hex field set the role's colour (a custom primary
// also gets getBrightnessFromCustomHex's brightness).
func TestColorPopover(t *testing.T) {
	for _, hex := range []string{"#611F69", "#FF0000", "#00FF7F", "#123ABC", "#FFFFFF", "#000000"} {
		h, s, v := hexToHSV(hex)
		c := hsvToRGB(h, s, v)
		if got := strings.ToUpper(fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)); got != hex {
			t.Errorf("%s round-trips to %s", hex, got)
		}
	}
	a, _, fs := fakePrefsApp(t)
	pm := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}, themeTab: "custom"}
	var got []string
	p := newColorPopover(a, image.Pt(10, 10), "#611F69", func(h string) { got = append(got, h) })
	p.h, p.s, p.v = 0, 1, 1
	p.apply(p.hex())
	p.ed.SetText("123abc")
	p.commitText()
	p.ed.SetText("nope")
	p.commitText()
	if !reflect.DeepEqual(got, []string{"#FF0000", "#123ABC"}) || p.ed.Text() != "123ABC" {
		t.Fatalf("applied %v, field %q", got, p.ed.Text())
	}
	found := false
	for _, r := range pageRows(t, a, pm, "appearance") {
		if r.Key == "button.hexedit.primary" {
			found = true
		}
	}
	if !found {
		t.Fatal("no colour popover trigger")
	}
	pm.setRoleHex(0, "#F2F2F2") // a light primary: low brightness
	waitFor(t, a, "brightness", func() bool {
		v, _ := fs.Pref("ia_theme")
		s, _ := v.(string)
		th, _ := theme.ParseIATheme(s)
		return th.Primary.Custom == "#F2F2F2" && th.Brightness == theme.BrightnessFromCustomHex("#F2F2F2") && th.Brightness <= 2
	})
}

// No page says "Not available in Clack yet": each row is Slack's, live
// (writing Slack's pref, acting on it where Clack has the feature) or,
// where Clack truly lacks what it needs, greyed the way Slack greys a
// disabled row, without a note of Clack's own.
func testPrefsNoInventedNotes(t *testing.T) {
	a, _, _ := fakePrefsApp(t)
	ids := []string{clackTabID}
	for _, it := range prefsNav {
		ids = append(ids, it.id)
	}
	for _, id := range ids {
		p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
		for _, r := range pageRows(t, a, p, id) {
			if strings.Contains(r.Label, "Not available") {
				t.Errorf("%s: %s %q", id, r.Kind, r.Label)
			}
		}
		p.close()
	}
}

// Rows that used to be greyed write Slack's pref now: Show AI Agents in
// top bar (show_ai_apps), the Slack Connect file warning (its box is
// !hide_sc_files_sharing_speed_bump).
func testPrefsFormerlyGreyedWrite(t *testing.T) {
	a, _, fs := fakePrefsApp(t)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	defer p.close()
	for _, c := range []struct {
		page, key, pref string
		want            any
	}{
		{"navigation", "pref.show_ai_apps", "show_ai_apps", false},
		{"advanced", "pref.hide_sc_files_sharing_speed_bump", "hide_sc_files_sharing_speed_bump", true},
		{"accessibility", "pref.a11y_peeks_enabled_on_mouse_enter", "a11y_peeks_enabled_on_mouse_enter", false},
	} {
		pageRows(t, a, p, c.page)
		b, ok := p.clicks[c.key]
		if !ok {
			t.Fatalf("%s: no %s row", c.page, c.key)
		}
		b.Click()
		pageRows(t, a, p, c.page)
		waitFor(t, a, c.pref, func() bool { v, _ := fs.Pref(c.pref); return v == c.want })
	}
}

func TestHuddleMotionRowCases(t *testing.T) {
	t.Run("HuddleMotionRow", testHuddleMotionRow)
	t.Run("LaunchOnLoginRow", testLaunchOnLoginRow)
}

// Audio & video > Huddle motion is huddles_reaction_explosions, greyed and
// unticked while Allow animations is off, with Slack's line pointing at
// Accessibility.
func testHuddleMotionRow(t *testing.T) {
	a, _, fs := fakePrefsApp(t)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	defer p.close()
	row := func() (prefsDrawn, bool) {
		t.Helper()
		var r prefsDrawn
		note := false
		for _, x := range pageRows(t, a, p, "video_audio") {
			if x.Label == "Allow for reactions & effects" {
				r = x
			}
			note = note || strings.HasPrefix(x.Label, "Animations are turned off in")
		}
		return r, note
	}
	if r, note := row(); !r.On || !r.Enabled || note {
		t.Fatalf("animations on: %+v, note %v", r, note)
	}
	p.clicks["pref.huddles_reaction_explosions"].Click()
	row()
	waitFor(t, a, "huddles_reaction_explosions", func() bool { v, _ := fs.Pref("huddles_reaction_explosions"); return v == false })
	p.setPref("a11y_animations", false)
	waitFor(t, a, "animations off", func() bool { return !p.prefBool("a11y_animations", true) })
	if r, note := row(); r.On || r.Enabled || !note {
		t.Fatalf("animations off: %+v, note %v", r, note)
	}
}

// Advanced > Download location: the box asks each time (popups'
// ChooseDownloadDir says asked only while it's on), the folder is what
// popups saves into, Change… greys while the box is on.
func TestDownloadLocationPref(t *testing.T) {
	a, _, _ := fakePrefsApp(t)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	defer p.close()
	a.prefs.DownloadPath = "/tmp/clack-dl-test"
	a.syncDownloadPrefs()
	if got := popups.DownloadDir(); got != "/tmp/clack-dl-test" {
		t.Errorf("folder %q", got)
	}
	if _, asked, _ := a.chooseDownloadDir(); asked {
		t.Error("asked with the box off")
	}
	change := func() prefsDrawn {
		for _, r := range pageRows(t, a, p, "advanced") {
			if r.Kind == "button" && r.Label == "Change…" {
				return r
			}
		}
		t.Fatal("no Change… button")
		return prefsDrawn{}
	}
	if !change().Enabled {
		t.Error("Change… greyed with the box off")
	}
	p.clicks["download_ask"].Click()
	if c := change(); c.Enabled || !a.prefs.DownloadAsk || !a.dl.ask.Load() {
		t.Errorf("box on: Change… enabled %v, ask %v/%v", c.Enabled, a.prefs.DownloadAsk, a.dl.ask.Load())
	}
}

// Advanced > Launch app on login (Linux, Windows) goes through the shell's
// hooks, read once per dialog.
func testLaunchOnLoginRow(t *testing.T) {
	a, _, _ := fakePrefsApp(t)
	on, reads := false, 0
	a.opts.LaunchOnLogin = func() bool { reads++; return on }
	a.opts.SetLaunchOnLogin = func(v bool) error { on = v; return nil }
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	defer p.close()
	draw := func() {
		gtx := ttContext(new(op.Ops), image.Pt(523, 900))
		a.slackcFrame(gtx)
		p.launchOnLoginRow(p.form(gtx))
	}
	draw()
	p.clicks["launch_on_login"].Click()
	draw()
	draw()
	if !on || reads != 1 || !*p.launchOn {
		t.Errorf("after the click: on %v, %d reads, shown %v", on, reads, *p.launchOn)
	}
}

// TestFormatWithMarkupPref: Preferences > Advanced > "Format messages with
// markup" (Slack's plain_text_mode) draws, flips every composer's mode and
// survives a restart through ui.json.
func TestFormatWithMarkupPref(t *testing.T) {
	a, _ := ttApp(t, t.TempDir())
	t.Cleanup(func() { composer.SetPlainTextMode(false) })
	if a.plainTextOn() {
		t.Fatal("markup mode on by default (Slack formats live by default)")
	}
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}, section: "advanced"}
	gtx := ttContext(new(op.Ops), image.Pt(800, 560))
	a.slackcFrame(gtx)
	p.layout(gtx)
	if _, ok := p.clicks["plaintext"]; !ok {
		t.Fatal("Advanced has no Format messages with markup checkbox")
	}

	a.togglePlainText()
	a.dispatchWait()
	if !a.plainTextOn() || !composer.PlainTextMode(a.Core()) {
		t.Fatal("toggle didn't turn markup mode on")
	}
	a.flushPrefs() // ui.json is written in the background
	b, err := os.ReadFile(a.prefsPath())
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		PlainText *bool `json:"plain_text_mode"`
	}
	if json.Unmarshal(b, &saved) != nil || saved.PlainText == nil || !*saved.PlainText {
		t.Fatalf("ui.json = %s, want plain_text_mode true", b)
	}

	a.togglePlainText()
	a.dispatchWait()
	if a.plainTextOn() {
		t.Error("second toggle didn't turn it off")
	}
}

// pageRows draws one Preferences page against the fake account and
// returns every row it drew, in order.
func pageRows(t *testing.T, a *App, p *prefsModal, id string) []prefsDrawn {
	t.Helper()
	var rows []prefsDrawn
	p.rec = &rows
	p.section = id
	gtx := ttContext(new(op.Ops), image.Pt(800, 624))
	a.slackcFrame(gtx)
	p.layout(gtx)
	p.rec = nil
	return rows
}

// want is one expected row: kind and label (a trailing "*" matches a
// prefix). disabled marks a row Slack has that Clack draws greyed.
type want struct {
	kind, label string
	disabled    bool
}

func (w want) matches(r prefsDrawn) bool {
	if r.Kind != w.kind {
		return false
	}
	if p, ok := strings.CutSuffix(w.label, "*"); ok {
		return strings.HasPrefix(r.Label, p)
	}
	return r.Label == w.label
}

func h2(l string) want     { return want{"h2", l, false} }
func lg(l string) want     { return want{"legend", l, false} }
func ck(l string) want     { return want{"check", l, false} }
func ckOff(l string) want  { return want{"check", l, true} }
func rd(l string) want     { return want{"radio", l, false} }
func rdOff(l string) want  { return want{"radio", l, true} }
func sel(l string) want    { return want{"select", l, false} }
func selOff(l string) want { return want{"select", l, true} }
func btn(l string) want    { return want{"button", l, false} }
func btnOff(l string) want { return want{"button", l, true} }

// Each page's controls, labels, headings and order, as Slack's desktop
// client draws them (the live dialog, 2026-11-08, and its prefs-dialog
// chunk for the desktop-only rows). Rows match in order; text rows in
// between aren't listed.
var slackPages = map[string][]want{
	"notifications": {
		h2("Messaging defaults"), lg("How to notify you"), ck("Desktop notifications"), ck("Mobile notifications"),
		lg("What to notify you about"), sel("Mentions and direct messages"),
		lg("Also notify you about:"), ck("Thread replies"), ck("Messages from VIPs, even if notifications are paused"), ck("New huddles"),
		ck("Set up mobile overrides"),
		lg("Channel keywords"), {"input", "", false},
		h2("Reminders"), lg("Set a default time for reminder notifications:"), sel("9:00 AM"),
		lg("When you’re not active on desktop…"), sel("As soon as I’m inactive"),
		ck("If I’m not active for more than 2 weeks, send me a mobile notification, summarizing activity I’ve missed"),
		btn("Set Email Notifications"),
		h2("Sounds & appearance"), ck("Include a preview of the message in each notification"),
		ck("Mute all messaging sounds from Slack"), lg("Notification sound (messages)"), sel("Knock Brush"),
		ck("Mute all huddle sounds from Slack"), lg("Notification sound (huddles)"), sel("Boop Plus"),
	},
	"vip": {
		lg("VIP Notifications"), ck("Always allow notifications from VIPs"),
		lg("VIP List"), {"input", "", false}, lg("Added to your VIP list"),
	},
	"navigation": {
		lg("Configure these tabs in the navigation bar:"), ckOff("Home"), ck("DMs"), ckOff("Activity"), ck("Files"),
		btnOff("Move up"), btnOff("Move down"),
		lg("Navigation Tab Appearance"), rd("Icons & text"), rd("Icons only"),
		lg("App agents & assistants"), ck("Show AI Agents in top bar"), ck("Show Agents in direct messages"),
	},
	"sidebar": {
		lg("Channel organization"), ck("Show suggestions for getting started in new channels"), ck("Sort channels into sidebar sections automatically"),
		lg("Show activity"), ck("Show a dot on the Home icon when there is unread activity"),
		lg("Always show in the sidebar:"), ck("Unreads"), ck("Huddles"), ck("Threads"), ck("Saved"), ck("Drafts & sent"), ck("Directories"),
		lg("Filter conversations by:"), rd("Active only"), rd("Unreads"), rd("Mentions"), rd("All"),
		lg("Sort conversations by:"), rd("A–Z"), rd("Most recent"), rd("Priority"),
		lg("Sidebar Organization"), ck("Show profile photos next to DMs"), ck("Separate private channels from public ones in sidebar"),
		ck("Separate direct messages and apps from channels in sidebar"), ck("Move items with unread Mentions to top of sections"),
		ck("Organize external conversations into the External Connections section"), ck("Hide muted channels from your sidebar"),
	},
	"appearance": {
		lg("Font"), sel("Lato (Default)"), lg("Color Mode"), rd("Light"), rd("Dark"), rd("System"),
		ck("Always use dark color mode when in focus mode."),
		{"tab", "Slack themes", false}, {"tab", "Custom theme", false},
		lg("Single color"), rd("Aubergine"), rd("Clementine"), lg("Vision assistive"), rd("Tritanopia"),
		lg("Fun and new"), rd("Raspberry Beret"), lg("Updated classics"), rd("Choco Mint"), rd("Sweet Treat"),
	},
	"messages_media": {
		lg("Theme"), rd("Clean"), rd("Compact"), {"example-clean", "Slackbot", false},
		lg("Names"), rd("Full & display names"), rd("Just display names"), {"example-clean", "Meg", false}, {"link", "your profile", false},
		lg("Additional options"), ck("Display information about who is currently typing a message"), ck("Show times with 24-hour clock"),
		ck("Display color swatches next to hexadecimal values"),
		lg("Emoji"), lg("Default Skin Tone"), rd("No skin tone"), rd("light skin tone"), rd("medium-light skin tone"), rd("medium skin tone"),
		rd("medium-dark skin tone"), rd("dark skin tone"),
		ck("Display emoji as plain text"), ck("Show JUMBOMOJI"), ck("Convert my typed emoticons to emoji, so :D becomes 😃"),
		ck("Show one-click reactions on messages"),
		lg("Inline media & links"), ck("Show images and files uploaded to Slack"), ck("Show images and files from linked websites"),
		ck("Even if they’re larger than 20MB"), ck("Show text previews of linked websites"),
		lg("Bring emails into Slack"), btn("Get a Forwarding Address"),
	},
	"language_region": {
		lg("Language"), sel("English (US)"), lg("Time zone"), ck("Set time zone automatically"), selOff("(UTC-08:00) Pacific Time (US and Canada)"),
		lg("Keyboard layout"), selOff("English (US)"), lg("Spellcheck"), ck("Enable spellcheck on your messages and canvases"),
		{"select", spell.Labels[spell.DefaultLanguages()[0]], false}, // the languages (Windows, Linux)
	},
	"accessibility": {
		lg("Display"), lg("Simplified layout mode"), btn("Turn On"), lg("Alt text reminders"),
		ck("Remind me to add an image description on image uploads"), lg("Other display options"),
		ck("Show previews when hovering over tabs"), ck("Underline links to websites"), ck("Allow animations"),
		lg("Keyboard"), lg("Press ↑ in the empty message field to:"), rd("Move focus to the message list"),
		rd("Move focus to the message list, only if the message field is empty"), rd("Edit your last message"),
		lg("Lists keyboard interactions"), rd("Data entry mode (default)"), rd("Full keyboard mode (best for assistive technology)"),
		lg("Screen reader"), lg("Message verbosity"), lg("Screen reader announcements"),
		ck("Automatically read new messages in the current conversation"), ck("Read emoji reactions received in a huddle"),
		ck("Play a sound when an emoji is sent or received in a huddle"),
	},
	"mark_as_read": {
		lg("When I view a channel:"), rd("Start me where I left off, and mark the channel read"),
		rd("Start me at the newest message, and mark the channel read"), rd("Start me at the newest message, but leave unseen messages unread"),
		lg("When I mark everything as read:"), ck("Prompt to confirm"), lg("Keyboard shortcuts"),
	},
	"video_audio": {
		lg("Camera"), lg("Microphone"), ck("Enable automatic gain control"), ck("Enable noise suppression"),
		lg("When audio or video is playing…"), ck("Automatically dock to corner upon scroll or when navigating away"),
		lg("When joining a huddle…"), ck("Mute my microphone"), ck("Automatically turn on captions when you’re in a huddle"),
		ck("Send a warning if you’re starting a huddle in a channel with more than 150 members"),
		ck("Blur your video background when you’re in a huddle with your camera on"), ck("Show audio and video preview"),
		lg("When Slack is in the background:"), ck("Allow keyboard shortcut to mute"),
		lg("When your screen saver starts or computer locks…"), ck("Automatically leave huddles"),
		lg("Huddle motion"), ck("Allow for reactions & effects"), lg("When alone in a huddle…"), ck("Play music"),
	},
	"salesforce":         {h2("Salesforce orgs"), h2("No Salesforce org")},
	"connected_accounts": {h2("Connected accounts"), lg("Apps connected through workflows")},
	"privacy_visibility": {
		lg("Slack Connect discoverability"), rd("Anyone with your email address*"), rd("No one"),
		lg("Preferences only apply to this workspace"), btn("Find my workspaces"),
		lg("Contact sharing"), rd("All your contacts"), rd("Only people at *"), rd("No one"),
		lg("Invitations you’ve blocked"), lg("People you’ve hidden"),
	},
	"advanced": {
		lg("Input options"), ck("Enable smart quotes and symbols"), ck("When typing code with ```, Enter should not send the message."),
		ck("Format messages with markup"), ck("Shorten external links"),
		lg("When writing a message, press Enter to…"), rd("Send the message"), rd("Start a new line (use *"),
		lg("Search options"), lg("Exclude these channels from search results:"), {"select", "", false},
		lg("Sort option default:"), rd("Most relevant"), rd("Last used:"),
		lg("Download location"), ck("Choose location for each download"), btn("Change…"), lg("Confirmations and warnings"),
		ck("Show me a confirmation when I use *"), ck("Ask if I want to toggle my away status when I log in after having set myself away"),
		ck("Warn me about potentially malicious links"), ck("Warn me when sharing files with external organizations"),
		ck("Warn me when sharing canvases with external organizations"),
		lg("Other options"), ck("Send me occasional channel suggestions"), ck("Send me occasional surveys"),
	},
}

// Rows Clack used to show that Slack has no such control.
var invented = []string{
	"Show the sidebar", "Reset sidebar width", "Emoji set", "Apple", "Google", "Brightness", "Privacy Mode",
	"Enable auto-detection", "Limit message line length", "On this computer", "Show desktop notifications",
	"Display muted items outside of sidebar menus", "Set my status to “In a huddle”", "Turn off my video",
	"Copy message text as Markdown",
}

func TestPrefsPagesMatchSlack(t *testing.T) {
	a, _, _ := fakePrefsApp(t)
	for id, ws := range slackPages {
		p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
		rows := pageRows(t, a, p, id)
		i := 0
		for _, w := range ws {
			for i < len(rows) && !w.matches(rows[i]) {
				i++
			}
			if i == len(rows) {
				t.Errorf("%s: no %s %q (in order) in %s", id, w.kind, w.label, dumpRows(rows))
				break
			}
			if rows[i].Enabled == w.disabled {
				t.Errorf("%s: %s %q enabled=%v, want %v", id, w.kind, w.label, rows[i].Enabled, !w.disabled)
			}
			i++
		}
		for _, r := range rows {
			for _, bad := range invented {
				if r.Kind != "text" && r.Label == bad {
					t.Errorf("%s: %q isn't one of Slack's controls", id, bad)
				}
			}
		}
		p.close()
	}
	// Custom theme: the four colour fields with Slack's default hexes
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}, themeTab: "custom"}
	rows := pageRows(t, a, p, "appearance")
	var got []string
	for _, r := range rows {
		if r.Kind == "hex" || r.Kind == "check" || (r.Kind == "button" && strings.HasPrefix(r.Key, "button.theme_")) {
			got = append(got, r.Label)
		}
	}
	wantCustom := []string{"Always use dark color mode when in focus mode.", "Share", "Import", "Surprise me",
		"System navigation #611F69", "Selected items #F9EDFF", "Presence indication #4CC894", "Notifications #EABDFB",
		"Window gradient", "Darker sidebars"}
	if !reflect.DeepEqual(got, wantCustom) {
		t.Errorf("Custom theme rows %q,\nwant %q", got, wantCustom)
	}
}

func dumpRows(rows []prefsDrawn) string {
	var b strings.Builder
	for _, r := range rows {
		if r.Kind != "text" {
			b.WriteString("\n  " + r.Kind + " " + r.Label)
		}
	}
	return b.String()
}

// recNotifier counts desktop notifications.
type recNotifier struct {
	mu sync.Mutex
	n  int
}

func (r *recNotifier) Notify(string, string) error { r.mu.Lock(); r.n++; r.mu.Unlock(); return nil }
func (r *recNotifier) NotifyActions(t, b string, _ []string, _ func(string)) error {
	return r.Notify(t, b)
}
func (r *recNotifier) count() int { r.mu.Lock(); defer r.mu.Unlock(); return r.n }

// The prefs this audit started applying: each row writes Slack's key with
// Slack's value, core reads it back, and Clack acts on it.
func TestPrefsAuditAppliedRoundTrip(t *testing.T) {
	a, ca, fs := fakePrefsApp(t)
	t.Cleanup(uipref.Reset)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	snap := func() { uipref.Set(ca.Prefs()) }

	// Notifications > Desktop notifications: global_desktop_push_enabled
	rn := &recNotifier{}
	a.notify = rn
	p.setNotify("global_desktop_push_enabled", false)
	waitFor(t, a, "desktop push off", func() bool { return fakeNotify(fs, "global_desktop_push_enabled") == false && ca.Prefs().NoDesktopPush })
	snap()
	a.Notify("title", "body")
	time.Sleep(50 * time.Millisecond)
	if rn.count() != 0 {
		t.Fatal("a notification showed with Desktop notifications off")
	}
	p.setNotify("global_desktop_push_enabled", true)
	waitFor(t, a, "desktop push on", func() bool { return fakeNotify(fs, "global_desktop_push_enabled") == true && !ca.Prefs().NoDesktopPush })
	snap()
	a.Notify("title", "body")
	waitFor(t, a, "a notification", func() bool { return rn.count() == 1 })

	// What to notify you about: desktop and mobile in one setNotifications
	p.setNotifies(map[string]any{"global_desktop": "everything", "global_mobile": "everything"})
	waitFor(t, a, "both levels", func() bool {
		return fakeNotify(fs, "global_desktop") == "everything" && fakeNotify(fs, "global_mobile") == "everything" && ca.Prefs().GlobalDesktop == "everything"
	})
	p.setNotify("push_idle_wait", "5")
	waitFor(t, a, "push_idle_wait", func() bool { return normNum(fakeNotify(fs, "push_idle_wait")) == float64(5) })

	// Advanced > Enter starts a new line: msg_input_send_btn
	p.setPref("msg_input_send_btn", true)
	waitFor(t, a, "msg_input_send_btn", func() bool { v, _ := fs.Pref("msg_input_send_btn"); return v == true && ca.Prefs().SendOnModEnter })

	// Home > Always show in the sidebar: Threads off hides its link
	p.setPref("enable_threads_view", false)
	waitFor(t, a, "enable_threads_view", func() bool {
		v, _ := fs.Pref("enable_threads_view")
		return v == false && reflect.DeepEqual(ca.Prefs().HiddenViews, []string{"enable_unread_view", "enable_threads_view"})
	})
	snap()
	a.sidebar.rebuild(a.model())
	for _, r := range a.sidebar.rows {
		if r.kind == sbLink && r.key == "threads" {
			t.Fatal("Threads is still in the sidebar")
		}
	}
	if len(a.sidebar.rows) == 0 || a.sidebar.rows[0].key != "huddles" {
		t.Fatalf("sidebar starts with %+v", a.sidebar.rows[:1])
	}

	// Navigation: a tab off (tab_rail_customization + reasons), order, compact
	p.setRailTab(core.TabFiles, false)
	waitFor(t, a, "Files off", func() bool {
		v, _ := fs.Pref("tab_rail_customization")
		var m map[string]bool
		vs, _ := v.(string)
		_ = json.Unmarshal([]byte(vs), &m)
		r, _ := fs.Pref("tab_rail_customization_reasons")
		rs, _ := r.(string)
		return m != nil && !m[core.TabFiles] && m[core.TabHome] && strings.Contains(rs, `"unified-files":"manual"`) &&
			indexOf(ca.Rail().Rail, core.TabFiles) < 0 && indexOf(ca.Rail().Available, core.TabFiles) >= 0
	})
	shown := ca.Rail().Available
	i := indexOf(shown, core.TabDMs)
	p.nav.active = core.TabDMs // the listbox's active option (hovered or arrowed to)
	p.moveActive(p.navTabs(), -1)
	waitFor(t, a, "DMs moved up", func() bool {
		av := ca.Rail().Available
		return indexOf(av, core.TabDMs) == i-1 && ca.Prefs().TabRailOrderSet
	})
	p.setPref("ia4_compact_mode", true)
	waitFor(t, a, "compact", func() bool { return ca.Rail().Compact })

	// Messages & media > Theme: Compact writes messages_theme dense, Clean
	// light_with_avatars (MessageThemePref), and the list reads it
	p.setPref("messages_theme", "dense")
	waitFor(t, a, "Compact", func() bool { v, _ := fs.Pref("messages_theme"); return v == "dense" && ca.Prefs().Dense })
	snap()
	if !uipref.Get().Dense {
		t.Fatal("uipref doesn't see Compact")
	}
	p.setPref("messages_theme", "light_with_avatars")
	waitFor(t, a, "Clean", func() bool {
		v, _ := fs.Pref("messages_theme")
		return v == "light_with_avatars" && !ca.Prefs().Dense
	})
	snap()

	// Messages & media > Default Skin Tone
	p.setPref("preferred_skin_tone", "3")
	waitFor(t, a, "skin tone", func() bool { v, _ := fs.Pref("preferred_skin_tone"); return v == "3" && ca.Prefs().SkinTone == "3" })

	// Appearance > Custom theme: a typed hex makes a custom-hex ia_theme
	p.setRoleHex(0, "#123ABC")
	waitFor(t, a, "custom primary", func() bool {
		v, _ := fs.Pref("ia_theme")
		vs, _ := v.(string)
		th, ok := theme.ParseIATheme(vs)
		return ok && th.UseCustomHex && th.Primary.Custom == "#123ABC" && th.Highlight1.Custom == "#F9EDFF" &&
			a.accountTheme().Primary.Custom == "#123ABC"
	})
}

// "Set up mobile overrides" shows a mobile level select; turning it off
// puts mobile back on the desktop level.
func TestPrefsMobileOverrides(t *testing.T) {
	a, _, fs := fakePrefsApp(t)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	has := func(rows []prefsDrawn, key string) bool {
		for _, r := range rows {
			if r.Key == key {
				return true
			}
		}
		return false
	}
	if has(pageRows(t, a, p, "notifications"), "sel.global_mobile") {
		t.Fatal("mobile select shown with the levels in sync")
	}
	p.clicks["mobile_overrides"].Click()
	pageRows(t, a, p, "notifications")
	if !has(pageRows(t, a, p, "notifications"), "sel.global_mobile") {
		t.Fatal("no mobile select after Set up mobile overrides")
	}
	p.setNotify("global_mobile", "everything")
	waitFor(t, a, "mobile everything", func() bool { return fakeNotify(fs, "global_mobile") == "everything" })
	p.clicks["mobile_overrides"].Click()
	pageRows(t, a, p, "notifications")
	waitFor(t, a, "mobile back in sync", func() bool { return fakeNotify(fs, "global_mobile") == "mentions_dms" })
}

// Lists keyboard interactions: Data entry is checked while the pref is
// unset, a pick writes lists_tabbing_navigation_option_type, and the
// section is only there with the lists_tabbing_navigation experiment
// (ListsTabbingPref returns null without it).
func TestPrefsListsKeyboard(t *testing.T) {
	a, ca, fs := fakePrefsApp(t)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	state := func() (tab, arrow, shown bool) {
		for _, r := range pageRows(t, a, p, "accessibility") {
			switch r.Key {
			case "pref.lists_tab_nav":
				tab, shown = r.On && r.Enabled, true
			case "pref.lists_arrow_nav":
				arrow = r.On && r.Enabled
			}
		}
		return
	}
	if tab, arrow, shown := state(); !shown || !tab || arrow {
		t.Fatalf("unset: data entry %v, full keyboard %v, shown %v", tab, arrow, shown)
	}
	p.setPref("lists_tabbing_navigation_option_type", "arrow_nav")
	waitFor(t, a, "arrow_nav", func() bool {
		v, _ := fs.Pref("lists_tabbing_navigation_option_type")
		return v == "arrow_nav" && ca.PrefString("lists_tabbing_navigation_option_type") == "arrow_nav"
	})
	if tab, arrow, _ := state(); tab || !arrow {
		t.Fatalf("arrow_nav: data entry %v, full keyboard %v", tab, arrow)
	}
	ca.SetExperimentGroup("lists_tabbing_navigation", "off")
	if _, _, shown := state(); shown {
		t.Fatal("the section shows without the experiment")
	}
}

// callLog records the API calls a fakeslack hook answered.
type callLog struct {
	mu    sync.Mutex
	calls []string
	forms []url.Values
}

func (l *callLog) add(m string, f url.Values) {
	l.mu.Lock()
	l.calls = append(l.calls, m)
	l.forms = append(l.forms, f)
	l.mu.Unlock()
}

func (l *callLog) form(m string) (url.Values, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := len(l.calls) - 1; i >= 0; i-- {
		if l.calls[i] == m {
			return l.forms[i], true
		}
	}
	return nil, false
}

func topModal(a *App) (*popups.Modal, bool) {
	if len(a.overlays) == 0 {
		return nil, false
	}
	m, ok := a.overlays[len(a.overlays)-1].(*popups.Modal)
	return m, ok
}

func fakePrefStr(fs *fakeslack.Server, name string) string {
	v, _ := fs.Pref(name)
	s, _ := v.(string)
	return s
}

// Part B of the greyed-row work (Navigation, Accessibility, Audio & video,
// Connected accounts, Privacy & visibility, Advanced): each row writes
// Slack's key and value, core reads it back, and Clack acts on it.
func TestPrefsAuditAppliedRoundTripB(t *testing.T) {
	a, ca, fs := fakePrefsApp(t)
	ca.S.Self.ID = fakeslack.SelfID // what boot sets
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	var log callLog
	var hookMu sync.Mutex
	hooks := map[string]any{}
	fs.SetHook(func(m string, f url.Values) (any, bool) {
		log.add(m, f)
		hookMu.Lock()
		out, ok := hooks[m]
		hookMu.Unlock()
		return out, ok
	})
	answer := func(m string, out any) { hookMu.Lock(); hooks[m] = out; hookMu.Unlock() }

	// Navigation: a drag onto another row (onOptionReordered) writes the
	// listbox order as tab_rail_customization_order
	opts := p.navTabs()
	ids := reorderIDs(opts)
	if len(ids) < 3 {
		t.Fatalf("navigation lists %v", ids)
	}
	moved := reorderMove(ids, ids[len(ids)-1], ids[0])
	if moved[0] != ids[len(ids)-1] || len(moved) != len(ids) {
		t.Fatalf("reorderMove %v -> %v", ids, moved)
	}
	p.setRailOrder(moved)
	waitFor(t, a, "dragged order", func() bool {
		var got []string
		_ = json.Unmarshal([]byte(fakePrefStr(fs, "tab_rail_customization_order")), &got)
		return reflect.DeepEqual(got, moved) && reflect.DeepEqual(ca.Rail().Available, moved)
	})
	// Move down acts on the active (hovered or arrowed-to) option
	p.nav.active = moved[0]
	p.moveActive(p.navTabs(), 1)
	waitFor(t, a, "moved down", func() bool { return ca.Rail().Available[1] == moved[0] })

	// Navigation > Show Agents in direct messages: hide_agents_in_dm_list
	// is the box's negation (core.AgentInDMSidebar files agent DMs by it)
	p.setPref("hide_agents_in_dm_list", true)
	waitFor(t, a, "agents hidden", func() bool { v, _ := fs.Pref("hide_agents_in_dm_list"); return v == true && ca.HideAgentsInDMs() })
	p.setPref("hide_agents_in_dm_list", false)
	waitFor(t, a, "agents shown", func() bool { return !ca.HideAgentsInDMs() })

	// Advanced > Enable smart quotes and symbols: disable_smart_symbols
	p.setPref("disable_smart_symbols", true)
	waitFor(t, a, "smart symbols off", func() bool { v, _ := fs.Pref("disable_smart_symbols"); return v == true && !composer.SmartSymbols(ca) })
	p.setPref("disable_smart_symbols", false)
	waitFor(t, a, "smart symbols on", func() bool { return composer.SmartSymbols(ca) })
	// the pref alone decides: Slack dropped composer_smart_symbols (2026-11-21
	// drift), so the old gate forced off changes nothing
	ca.SetExperimentGroup("composer_smart_symbols", "off")
	if !composer.SmartSymbols(ca) {
		t.Error("composer_smart_symbols forced off turned smart symbols off")
	}
	ca.ClearExperimentGroup("composer_smart_symbols")

	// Advanced > Exclude these channels from search results
	m := a.model()
	if m.Convs == nil {
		m.Convs = map[string]*convInfo{}
	}
	chans := []pickerOption{{"C0EXCL0001", "random"}, {"C0EXCL0002", "offtopic"}}
	for _, c := range chans {
		m.Convs[c.id] = &convInfo{ID: c.id, Name: c.name, Kind: "channel"}
	}
	if ms := p.pickerMatches("off", nil); len(ms) != 1 || ms[0].id != "C0EXCL0002" {
		t.Fatalf("picker matches %v", ms)
	}
	p.setExcluded(chans)
	want := chans[0].id + "," + chans[1].id
	waitFor(t, a, "search_exclude_channels", func() bool {
		return fakePrefStr(fs, "search_exclude_channels") == want && ca.PrefString("search_exclude_channels") == want
	})
	if got := p.excludeOptions(); len(got) != 2 {
		t.Fatalf("picker tokens %v", got)
	}
	answer("search.modules.messages", map[string]any{"ok": true, "items": []any{}, "pagination": map[string]any{"total_count": 0, "page": 1, "page_count": 1},
		"filter_suggestions": map[string]any{"in": []any{map[string]any{"id": chans[0].id, "facet_count": 3}, map[string]any{"id": "C0KEEP", "facet_count": 1}}, "from": []any{}}})
	res, err := ca.SearchMessages(t.Context(), core.SearchOpts{Query: "x", Page: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.FilterIn) != 1 || res.FilterIn[0].ID != "C0KEEP" {
		t.Fatalf("In suggestions keep an excluded channel: %+v", res.FilterIn)
	}

	// Advanced > Sort option default: Last used (stick_user_sort)
	p.setPrefs(map[string]any{"stick_user_sort": true, "search_sort": "recentMessages"})
	waitFor(t, a, "sticky sort", func() bool {
		v, _ := fs.Pref("stick_user_sort")
		return v == true && popups.DefaultSearchSort(ca) == "timestamp"
	})
	p.setPref("stick_user_sort", false)
	waitFor(t, a, "most relevant", func() bool { return popups.DefaultSearchSort(ca) == "score" })

	// Advanced > Warn me about potentially malicious links (suppress_link_warning)
	n := len(a.overlays)
	if !popups.MaybeWarnLink(a, "paypal.com", "https://evil.test/login") {
		t.Fatal("no warning for a link naming another site")
	}
	if md, ok := topModal(a); !ok || len(a.overlays) != n+1 || md == nil {
		t.Fatal("no Double-check this link dialog")
	}
	p.setPref("suppress_link_warning", true)
	waitFor(t, a, "warning off", func() bool {
		v, _ := fs.Pref("suppress_link_warning")
		return v == true && ca.PrefBool("suppress_link_warning", false)
	})
	if popups.MaybeWarnLink(a, "paypal.com", "https://evil.test/login") {
		t.Fatal("warned with suppress_link_warning")
	}

	// Advanced > Show me a confirmation when I use Mod+Z to unsend
	ch := chans[0].id
	answer("conversations.history", map[string]any{"ok": true, "messages": []any{
		map[string]any{"type": "message", "ts": "1700000002.000100", "user": fakeslack.SelfID, "text": "oops typo"},
		map[string]any{"type": "message", "ts": "1700000001.000100", "user": "U0OTHER", "text": "hi"},
	}, "has_more": false})
	answer("chat.delete", map[string]any{"ok": true})
	p.setPref("should_show_unsend_message_confirmation", true)
	waitFor(t, a, "unsend confirmation on", func() bool { return ca.PrefBool("should_show_unsend_message_confirmation", false) })
	var put *composer.Doc
	n = len(a.overlays)
	a.UnsendLast(ch, "", func(d *composer.Doc) { put = d })
	waitFor(t, a, "Unsend message dialog", func() bool { return len(a.overlays) == n+1 })
	if _, ok := log.form("chat.delete"); ok || put != nil {
		t.Fatal("unsent before the dialog's Unsend")
	}
	p.setPref("should_show_unsend_message_confirmation", false)
	waitFor(t, a, "unsend confirmation off", func() bool {
		v, _ := fs.Pref("should_show_unsend_message_confirmation")
		return v == false && !ca.PrefBool("should_show_unsend_message_confirmation", true)
	})
	a.UnsendLast(ch, "", func(d *composer.Doc) { put = d })
	waitFor(t, a, "unsent", func() bool {
		f, ok := log.form("chat.delete")
		return ok && f.Get("ts") == "1700000002.000100" && f.Get("channel") == ch && put != nil && put.Text() == "oops typo"
	})

	// Advanced > Ask if I want to toggle my away status (confirm_user_marked_away)
	answer("users.getPresence", map[string]any{"ok": true, "presence": "away", "manual_away": true})
	p.setPref("confirm_user_marked_away", true)
	waitFor(t, a, "away prompt on", func() bool {
		v, _ := fs.Pref("confirm_user_marked_away")
		return v == true && ca.PrefBool("confirm_user_marked_away", false)
	})
	n = len(a.overlays)
	a.data.maybePresencePrompt(a)
	waitFor(t, a, "Set yourself to active?", func() bool { return len(a.overlays) == n+1 })
	p.setPref("confirm_user_marked_away", false)
	waitFor(t, a, "away prompt off", func() bool { return !ca.PrefBool("confirm_user_marked_away", true) })
	n = len(a.overlays)
	a.data.maybePresencePrompt(a)
	time.Sleep(100 * time.Millisecond)
	a.drain()
	if len(a.overlays) != n {
		t.Fatal("presence prompt with confirm_user_marked_away off")
	}

	// Accessibility > Press ↑ in the empty message field to: (this device, ui.json)
	p.clicks["up.2"] = &widget.Clickable{}
	a.setComposerUpArrow(2)
	if composer.UpArrowShortcut() != 2 || a.prefs.ComposerUpArrow != 2 {
		t.Fatal("up-arrow choice not applied")
	}
	a.flushPrefs()
	a2, _, _ := fakePrefsApp(t)
	a2.opts.ConfigDir = a.opts.ConfigDir
	a2.loadPrefs()
	if a2.prefs.ComposerUpArrow != 2 {
		t.Fatal("up-arrow choice not kept in ui.json")
	}
	composer.UpArrowShortcut = func() int { return a.prefs.ComposerUpArrow }

	// Connected accounts: apps.auth.external.userAuths.get
	answer("apps.auth.external.userAuths.get", map[string]any{"ok": true, "apps": map[string]any{
		"A0GDRIVE": map[string]any{"app_name": "Google Drive", "app_icon_url": ""}}})
	rows := pageRows(t, a, p, "connected_accounts")
	waitFor(t, a, "connected apps", func() bool { return p.lists.connDone })
	if f, ok := log.form("apps.auth.external.userAuths.get"); !ok || f.Get("reason") != "fetch_user_auth" {
		t.Fatal("no fetchUserAuth call")
	}
	rows = pageRows(t, a, p, "connected_accounts")
	if !hasRow(rows, "list", "Google Drive · Manage") {
		t.Fatalf("connected accounts rows %s", dumpRows(rows))
	}

	// Privacy & visibility: People you've hidden (hidden_users), Find my workspaces
	fs.SetPrefs(map[string]any{"hidden_users": fakeslack.ProfileID})
	if _, err := ca.RefreshPrefs(t.Context()); err != nil {
		t.Fatal(err)
	}
	answer("users.emailVerificationStatus.get", map[string]any{"ok": true, "is_verified": true})
	answer("users.listIgnoredUsers", map[string]any{"ok": true, "emails": []string{"spam@example.com"}})
	answer("users.removeUserBlock", map[string]any{"ok": true})
	pageRows(t, a, p, "privacy_visibility")
	waitFor(t, a, "blocked list", func() bool { return p.lists.blockDone })
	rows = pageRows(t, a, p, "privacy_visibility")
	if !hasRow(rows, "list", "spam@example.com · Unblock email") || !hasRowPrefix(rows, "list", "", "· Unhide user") {
		t.Fatalf("privacy rows %s", dumpRows(rows))
	}
	p.btn("row.hidden." + fakeslack.ProfileID).Click()
	pageRows(t, a, p, "privacy_visibility")
	waitFor(t, a, "unhidden", func() bool { return fakePrefStr(fs, "hidden_users") == "" && ca.PrefString("hidden_users") == "" })
	var opened []string
	prefsOpenURL = func(u string) { opened = append(opened, u) }
	t.Cleanup(func() { prefsOpenURL = openURL })
	p.btn("button.find_workspaces").Click()
	pageRows(t, a, p, "privacy_visibility")
	if len(opened) != 1 || opened[0] != findWorkspacesURL {
		t.Fatalf("Find my workspaces opened %v", opened)
	}
	p.confirmUnblock("spam@example.com")
	md, _ := topModal(a)
	md.PressDefault()
	waitFor(t, a, "unblocked", func() bool {
		f, ok := log.form("users.removeUserBlock")
		return ok && f.Get("email") == "spam@example.com" && len(p.lists.blocked) == 0
	})
}

func hasRow(rows []prefsDrawn, kind, label string) bool {
	for _, r := range rows {
		if r.Kind == kind && r.Label == label {
			return true
		}
	}
	return false
}

func hasRowPrefix(rows []prefsDrawn, kind, prefix, suffix string) bool {
	for _, r := range rows {
		if r.Kind == kind && strings.HasPrefix(r.Label, prefix) && strings.HasSuffix(r.Label, suffix) {
			return true
		}
	}
	return false
}

// Slack's Preferences sidebar, in order (2026 desktop client).
func testPrefsNavOrder(t *testing.T) {
	want := []struct{ id, label string }{
		{"availability", "Availability"}, {"notifications", "Notifications"}, {"vip", "VIP"},
		{"navigation", "Navigation"}, {"sidebar", "Home"}, {"appearance", "Appearance"},
		{"messages_media", "Messages & media"}, {"language_region", "Language & region"},
		{"accessibility", "Accessibility"}, {"mark_as_read", "Mark as read"}, {"video_audio", "Audio & video"},
		{"salesforce", "Salesforce"}, {"connected_accounts", "Connected accounts"},
		{"privacy_visibility", "Privacy & visibility"}, {"advanced", "Advanced"},
	}
	if len(prefsNav) != len(want) {
		t.Fatalf("%d sections, want %d", len(prefsNav), len(want))
	}
	for i, w := range want {
		if prefsNav[i].id != w.id || prefsNav[i].label != w.label {
			t.Errorf("section %d = %s %q, want %s %q", i, prefsNav[i].id, prefsNav[i].label, w.id, w.label)
		}
	}
	if prefsNav[len(prefsNav)-1].id != "advanced" {
		t.Error("Advanced must stay last (Taut appends its tabs after it)")
	}
	// Slack's ids for the two sections Clack named first.
	for in, out := range map[string]string{"tab_rail": "navigation", "themes": "appearance", "vip": "vip", "advanced": "advanced"} {
		if got := prefsSection(in); got != out {
			t.Errorf("prefsSection(%q) = %q, want %q", in, got, out)
		}
	}
	// every page but Availability (popups') and Appearance has a page func
	for _, it := range prefsNav {
		if it.id != "availability" && it.id != "appearance" && pageFns[it.id] == nil {
			t.Errorf("section %s has no page", it.id)
		}
	}
}

// fakePrefsApp is a ui.App whose core talks to fakeslack.
func fakePrefsApp(t *testing.T) (*App, *core.App, *fakeslack.Server) {
	t.Helper()
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Close() })
	ca := core.New(slack.New(fs.Creds()), store.New(t.TempDir()))
	if _, err := ca.RefreshPrefs(context.Background()); err != nil {
		t.Fatal(err)
	}
	images := imgcache.New(func(ctx context.Context, url string) ([]byte, error) { return nil, errors.New("offline") }, "", nil)
	a := New(Options{ConfigDir: t.TempDir(), NoRealtime: true}, images)
	sh := theme.NewShaper()
	a.th.SetShapers(sh, sh)
	a.data = &backend{core: ca, app: a}
	return a, ca, fs
}

// waitFor polls until ok, running posted UI work.
func waitFor(t *testing.T, a *App, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
		a.drain()
	}
	a.drain()
}

// fakeNotify reads a global notification pref from the fake's
// all_notifications_prefs.
func fakeNotify(fs *fakeslack.Server, name string) any {
	v, _ := fs.Pref("all_notifications_prefs")
	s, _ := v.(string)
	var n struct {
		Global map[string]any `json:"global"`
	}
	_ = json.Unmarshal([]byte(s), &n)
	return n.Global[name]
}

// Every wired setting writes Slack's key with Slack's value through the
// function its row calls, and core reads it back.
func testPrefsRoundTrip(t *testing.T) {
	a, ca, fs := fakePrefsApp(t)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	type rt struct {
		name  string
		set   func()
		fake  func() any // what Slack (the fake) stores
		want  any
		check func() bool // core's reading
	}
	user := func(name string, v any, check func() bool) rt {
		return rt{name: name, set: func() { p.setPref(name, v) }, fake: func() any { x, _ := fs.Pref(name); return x }, want: v, check: check}
	}
	notif := func(name string, v any, check func() bool) rt {
		return rt{name: "notify:" + name, set: func() { p.setNotify(name, v) }, fake: func() any { return fakeNotify(fs, name) }, want: v, check: check}
	}
	cases := []rt{
		user("time24", true, func() bool { return ca.PrefBool("time24", false) && ca.Prefs().Time24 }),
		user("display_real_names_override", 1, func() bool { return ca.PrefInt("display_real_names_override", 0) == 1 && ca.Prefs().DisplayRealNames }),
		user("show_typing", false, func() bool { return !ca.PrefBool("show_typing", true) && !ca.Prefs().ShowTyping }),
		user("hide_hex_swatch", true, func() bool { return ca.Prefs().HideHexSwatch }),
		user("jumbomoji", false, func() bool { return !ca.Prefs().Jumbomoji }),
		user("expand_internal_inline_imgs", false, func() bool { return ca.Prefs().NoInternalImgs }),
		user("expand_inline_imgs", false, func() bool { return ca.Prefs().NoInlineImgs }),
		user("expand_non_media_attachments", false, func() bool { return ca.Prefs().NoTextPreviews }),
		user("a11y_animations", false, func() bool { return ca.Prefs().NoAnimations }),
		user("underline_links", true, func() bool { return ca.Prefs().UnderlineLinks }),
		user("enter_is_special_in_tbt", true, func() bool { return ca.Prefs().EnterIsSpecial }),
		user("confirm_clear_all_unreads", false, func() bool { return !ca.PrefBool("confirm_clear_all_unreads", true) }),
		user("sidebar_behavior", "hide_read_channels", func() bool { return ca.Prefs().SidebarBehavior == "hide_read_channels" }),
		user("channel_sort", "recent", func() bool { return ca.Prefs().ChannelSort == "recent" }),
		user("separate_private_channels", true, func() bool { return ca.Prefs().SeparatePrivate }),
		user("undo_channel_intermix", true, func() bool { return ca.Prefs().UndoIntermix }),
		user("boost_mentions", true, func() bool { return ca.Prefs().BoostMentions }),
		user("show_muted_items_outside_sidebar_menus", true, func() bool { return ca.Prefs().ShowMutedOutside }),
		user("who_can_see_account_by_searching_email", "NO_ONE", func() bool { return ca.PrefString("who_can_see_account_by_searching_email") == "NO_ONE" }),
		user("who_can_share_contact_card", "TEAM_MEMBERS", func() bool { return ca.PrefString("who_can_share_contact_card") == "TEAM_MEMBERS" }),
		user("priority_dnd_override", true, func() bool { return ca.PrefBool("priority_dnd_override", false) }),
		user("huddles_mute_by_default", true, func() bool { return ca.PrefBool("huddles_mute_by_default", false) }),
		user("huddles_set_status", false, func() bool { return !ca.PrefBool("huddles_set_status", true) }),
		// Accessibility > Lists keyboard interactions (ListsTabbingPref)
		user("lists_tabbing_navigation_option_type", "arrow_nav", func() bool { return ca.PrefString("lists_tabbing_navigation_option_type") == "arrow_nav" }),
		notif("no_text_in_notifications", true, func() bool {
			return ca.GlobalNotifyBool("no_text_in_notifications", false) && ca.Prefs().NoTextInNotifications
		}),
		notif("global_desktop", "everything", func() bool { return ca.Prefs().GlobalDesktop == "everything" }),
		notif("global_mobile", "nothing", func() bool { return ca.GlobalNotifyString("global_mobile") == "nothing" }),
		notif("threads_everything", false, func() bool { return !ca.GlobalNotifyBool("threads_everything", true) }),
	}
	for _, c := range cases {
		c.set()
		waitFor(t, a, c.name, func() bool { return reflect.DeepEqual(normNum(c.fake()), normNum(c.want)) && c.check() })
		if _, held := p.pend[c.name]; held {
			t.Errorf("%s: pending value not cleared after the write", c.name)
		}
	}

	// Mark as read writes both read-state prefs in one users.prefs.set.
	p.setPrefs(map[string]any{"mark_msgs_read_immediately": true, "start_scroll_at_oldest": true})
	waitFor(t, a, "read state", func() bool {
		m, _ := fs.Pref("mark_msgs_read_immediately")
		o, _ := fs.Pref("start_scroll_at_oldest")
		pr := ca.Prefs()
		return m == true && o == true && pr.MarkReadImmediately && pr.StartAtOldest
	})

	// VIP: the list is vip_users; Remove is users.priority.remove.
	fs.SetPrefs(map[string]any{"vip_users": "U0VIP1,U0VIP2"})
	if _, err := ca.RefreshPrefs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := ca.VIPs(); !reflect.DeepEqual(got, []string{"U0VIP1", "U0VIP2"}) {
		t.Fatalf("VIPs %v", got)
	}
	a.removeVIP("U0VIP1", nil)
	waitFor(t, a, "VIP removed", func() bool {
		v, _ := fs.Pref("vip_users")
		return v == "U0VIP2" && reflect.DeepEqual(ca.VIPs(), []string{"U0VIP2"})
	})
}

// normNum makes 1 and 1.0 compare equal (the fake keeps ints, JSON floats).
func normNum(v any) any {
	switch x := v.(type) {
	case int:
		return float64(x)
	case int64:
		return float64(x)
	}
	return v
}

// The prefs snapshot render paths read follows core's "prefs" events.
func testPrefsEventUpdatesSnapshot(t *testing.T) {
	a, ca, _ := fakePrefsApp(t)
	t.Cleanup(uipref.Reset)
	uipref.Set(ca.Prefs())
	if uipref.Get().Time24 {
		t.Fatal("time24 on by default")
	}
	p := ca.Prefs()
	p.Time24 = true
	a.data.handle(a, core.Event{Type: "prefs", Prefs: &p})
	if !uipref.Get().Time24 {
		t.Fatal("a prefs event didn't reach uipref")
	}
}

// Notifications > Desktop notifications drives Clack's own notifications.
// A level of "nothing", the global's or the channel's, reads as
// mentions_dms (getCalculatedNotifySetting, getGlobalChannelNotifySetting:
// notify_dm.go); the desktop push switch turns notifications off.
func TestWantsNotify(t *testing.T) {
	s := store.New("")
	b := &backend{core: core.New(slack.New(slack.Creds{Token: "xoxc-test"}), s)}
	set := func(global, override string) {
		p := store.Prefs{GlobalDesktop: global}
		if override != "" {
			p.ChannelNotify = map[string]store.ChannelNotify{"C1": {Desktop: override}}
		}
		s.SetPrefs(p, nil)
	}
	for _, c := range []struct {
		global, override string
		mention, want    bool
	}{
		{"mentions_dms", "", true, true},
		{"mentions_dms", "", false, false},
		{"", "", true, true},
		{"everything", "", false, true},
		{"nothing", "", true, true},
		{"nothing", "", false, false},
		{"mentions_dms", "everything", false, true},
		{"everything", "nothing", true, true},
		{"everything", "nothing", false, false},
		{"nothing", "default", true, true},
		{"nothing", "default", false, false},
	} {
		set(c.global, c.override)
		if got := b.wantsNotify("C1", c.mention); got != c.want {
			t.Errorf("global %q override %q mention %v: %v, want %v", c.global, c.override, c.mention, got, c.want)
		}
	}
}

// Home's sidebar prefs (sidebar_behavior, channel_sort, boost_mentions…)
// are applied by core's sidebar rules (internal/core/sidebar_rules.go and
// its tests); a "prefs" event rebuilds the sidebar from a fresh snapshot.
func testPrefsEventResnapshots(t *testing.T) {
	a, ca, _ := fakePrefsApp(t)
	b := a.data
	b.handle(a, core.Event{Type: "prefs", Prefs: func() *core.Prefs { p := ca.Prefs(); return &p }()})
	b.snapMu.Lock()
	pending := b.snapPending
	b.snapMu.Unlock()
	if !pending {
		t.Fatal("a prefs event didn't rebuild the sidebar")
	}
}

// Every section lays out (Slack's sections with every pref absent and
// with the fake's values), and long pages scroll.
func TestPrefsSectionsDraw(t *testing.T) {
	a, ca, fs := fakePrefsApp(t)
	fs.SetPrefs(map[string]any{"vip_users": "U0VIP1"})
	_, _ = ca.RefreshPrefs(context.Background())
	for _, it := range prefsNav {
		if it.id == "availability" { // popups' page, tested there
			continue
		}
		p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}, section: it.id}
		gtx := ttContext(new(op.Ops), image.Pt(800, 624))
		a.slackcFrame(gtx)
		p.layout(gtx)
		p.close()
		if it.id != "appearance" && p.scroll.contentH <= 0 {
			t.Errorf("%s: empty page", it.id)
		}
	}
}

// Every Preferences page Slack has (Availability … Advanced), and Clack's
// own tab after them (Preferences > Clack), drawn over
// the whole client signed in to internal/fakeslack at 1440x900, light and
// dark, a shot per screenful of each page (prefs-audit-shots workflow).
// PREFS_AUDIT_SHOTS_DIR gets the PNGs; without it the test only lays the
// pages out. Synthetic data only: nothing reaches Slack.

func TestPrefsAuditShots(t *testing.T) {
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	fs.SetPrefs(map[string]any{"vip_users": "U0VIP1"})
	home := t.TempDir()
	t.Setenv("CLACK_HOME", home)
	// gap-w16: an app with workflow accounts (one domain-wide), an
	// unverified email and its code flow, all answered here
	w16 := newW16Hooks(fs)
	w16.answer("apps.auth.external.userAuths.get", gdriveAuths(tok("Et1", "me@example.com", "user_oauth"), tok("Et2", "it@example.com", "dwa_user")))
	w16.answer("users.emailVerificationStatus.get", map[string]any{"ok": true, "is_verified": false})
	w16.answer("signup.confirmEmail", map[string]any{"ok": true})
	w16.answer("signin.confirmCode", map[string]any{"ok": false, "error": "failed"})
	w16.answer("users.listIgnoredUsers", map[string]any{"ok": true, "emails": []string{"spam@example.com"}})
	t.Cleanup(func() { fs.SetHook(nil) })
	e := startEnv(t, fs, home)
	// gap-w18: Advanced's runFromTray row as Windows draws it (a tray
	// icon runs there; Linux has none and greys the row)
	e.a.SetTray(&fakeTray{})
	dir := os.Getenv("PREFS_AUDIT_SHOTS_DIR")
	if dir != "" && e.gpu == nil {
		w, err := headless.NewWindow(e.size.X, e.size.Y)
		if err != nil {
			t.Fatalf("headless window: %v", err)
		}
		e.gpu = w
	}
	e.waitReady()
	shot := func(name string) {
		e.settle(150 * time.Millisecond)
		if dir == "" || e.gpu == nil {
			return
		}
		img := image.NewRGBA(image.Rectangle{Max: e.size})
		if err := e.gpu.Screenshot(img); err != nil {
			t.Fatalf("screenshot: %v", err)
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
	var pm *prefsModal
	prefsTap = func(p *prefsModal) { pm = p }
	t.Cleanup(func() { prefsTap = nil })

	// a page's screenfuls: its own scroll, a screen (the page area is
	// 603dp high) at a time
	pages := func(name string) {
		shot(name)
		for i := 2; i <= 8; i++ {
			s := &pm.scroll
			vh := e.a.px(560)
			if s.contentH <= s.y+e.a.px(603) {
				return
			}
			s.y += vh
			shot(name + "-" + strconv.Itoa(i))
		}
	}
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		e.a.setDark(dark)
		e.settle(200 * time.Millisecond)
		tabs := append(append([]struct{ id, label, icon, slackIcon string }(nil), prefsNav...), struct{ id, label, icon, slackIcon string }{id: clackTabID})
		for _, it := range tabs {
			for e.a.dismissTop() {
			}
			pm = nil
			e.a.showPrefs(it.id)
			e.until("Preferences "+it.id, 5*time.Second, func() bool { return pm != nil })
			pages("prefs-" + it.id + "-" + mode)
			if it.id == "appearance" {
				pm.themeTab, pm.scroll.y = "custom", 0
				pages("prefs-appearance-custom-" + mode)
			}
			if it.id == "messages_media" {
				// Theme > Compact: the examples turn into CompactMessageExample
				pm.setPref("messages_theme", "dense")
				e.until("Compact", 5*time.Second, func() bool { return pm.prefStr("messages_theme") == "dense" })
				pm.scroll.y = 0
				shot("prefs-messages_media-compact-" + mode)
				pm.setPref("messages_theme", "light_with_avatars")
				e.until("Clean", 5*time.Second, func() bool { return pm.prefStr("messages_theme") == "light_with_avatars" })
			}
		}
		for e.a.dismissTop() {
		}
		// gap-w19: Notifications' Windows block (WindowsAppearancePref) as
		// Windows draws it, then with "Slack’s built-in notifications"
		// picked (Notification position and Display)
		winAppearanceAnyOS = true
		pm = nil
		e.a.showPrefs("notifications")
		e.until("Preferences notifications (Windows)", 5*time.Second, func() bool { return pm != nil })
		pm.scroll.y = 1 << 20 // the end; layout clamps it
		shot("prefs-notifications-windows-" + mode)
		e.a.Post(func() { e.a.setDesktopSetting(func(u *prefs) { u.NotificationMethod = "html" }) })
		e.settle(150 * time.Millisecond) // laid out with the position selects before the scroll clamps
		pm.scroll.y = 1 << 20
		shot("prefs-notifications-windows-html-" + mode)
		e.a.Post(func() { e.a.setDesktopSetting(func(u *prefs) { u.NotificationMethod = "" }) })
		e.settle(100 * time.Millisecond)
		winAppearanceAnyOS = false
		for e.a.dismissTop() {
		}
		w16Shots(t, e, shot, mode, func() *prefsModal { return pm })
		for e.a.dismissTop() {
		}
		// Linux and Windows: the app menu from the top nav's button
		// (appmenu.go), with Help's Troubleshooting submenu
		e.a.menu(image.Pt(e.a.px(8), e.a.px(38)), e.a.appMenuItems())
		shot("appmenu-" + mode)
		var help []MenuItem
		for _, it := range e.a.appMenuItems() {
			if it.Label == "Help" {
				help = it.Sub
			}
		}
		for e.a.dismissTop() {
		}
		e.a.menu(image.Pt(e.a.px(8), e.a.px(38)), help)
		shot("appmenu-help-" + mode)
		for e.a.dismissTop() {
		}
		for _, it := range help {
			if it.Label == "Troubleshooting" {
				e.a.menu(image.Pt(e.a.px(8), e.a.px(38)), it.Sub)
			}
		}
		shot("appmenu-troubleshooting-" + mode)
		for e.a.dismissTop() {
		}
	}
}

// w16Shots are Connected accounts' manage-accounts modal and its
// disconnect confirmation, and Privacy's VerifyEmailModal in each state.
func w16Shots(t *testing.T, e *perfEnv, shot func(string), mode string, pm func() *prefsModal) {
	t.Helper()
	e.a.showPrefs("connected_accounts")
	e.until("Connected accounts", 5*time.Second, func() bool { return pm() != nil && pm().lists.connDone })
	p := pm()
	m := p.openManageAccounts("A0GDRIVE")
	if m == nil {
		t.Fatal("no Google Drive row")
	}
	shot("prefs-connected-manage-" + mode)
	ap, _ := p.connectedApp("A0GDRIVE")
	p.confirmDisconnect(m, ap, "Google", core.WorkflowToken{ID: "Et1", ExternalUserID: "me@example.com", AuthModel: "user_oauth"}, false)
	shot("prefs-connected-disconnect-" + mode)
	for e.a.dismissTop() {
	}

	e.a.showPrefs("privacy_visibility")
	e.until("Privacy", 5*time.Second, func() bool { return pm() != nil && pm().lists.blockDone })
	p = pm()
	p.sendVerificationEmail("me@example.com")
	e.until("VerifyEmailModal", 5*time.Second, func() bool { return p.verify != nil && p.verify.modal != nil })
	v := p.verify
	shot("prefs-verify-email-" + mode)
	v.paste(0, "AB1")
	shot("prefs-verify-email-typing-" + mode)
	// the rest of the code, as typing the sixth cell submits it: fakeslack
	// answers signin.confirmCode with failed
	v.paste(3, "2CD")
	v.changed()
	e.until("the invalid code", 5*time.Second, func() bool { return v.status == codeError })
	shot("prefs-verify-email-invalid-" + mode)
	v.confirmed(&slack.Error{Code: "expired"})
	shot("prefs-verify-email-expired-" + mode)
	v.confirmed(&slack.Error{Code: "ratelimited"})
	shot("prefs-verify-email-ratelimited-" + mode)
	v.status = codeProcessing
	v.paste(0, "AB12CD")
	shot("prefs-verify-email-checking-" + mode)
	v.confirmed(nil)
	shot("prefs-verify-email-verified-" + mode)
	v.modal.Close() // Got It
	e.until("the blocked list", 5*time.Second, func() bool { return p.lists.blockDone })
	shot("prefs-privacy-after-verify-" + mode)
}

// w16Hooks answers the methods fakeslack doesn't serve and logs every call.
type w16Hooks struct {
	mu   sync.Mutex
	outs map[string][]any // answers in turn; the last one repeats
	log  callLog
}

func newW16Hooks(fs *fakeslack.Server) *w16Hooks {
	h := &w16Hooks{outs: map[string][]any{}}
	fs.SetHook(func(m string, f url.Values) (any, bool) {
		h.log.add(m, f)
		h.mu.Lock()
		defer h.mu.Unlock()
		q := h.outs[m]
		if len(q) == 0 {
			return nil, false
		}
		out := q[0]
		if len(q) > 1 {
			h.outs[m] = q[1:]
		}
		return out, true
	})
	return h
}

func (h *w16Hooks) answer(m string, outs ...any) {
	h.mu.Lock()
	h.outs[m] = outs
	h.mu.Unlock()
}

func (h *w16Hooks) count(m string) int {
	h.log.mu.Lock()
	defer h.log.mu.Unlock()
	n := 0
	for _, c := range h.log.calls {
		if c == m {
			n++
		}
	}
	return n
}

// layoutTop draws the top overlay once (its buttons' clicks run).
func layoutTop(t *testing.T, a *App) *popups.Modal {
	t.Helper()
	md, ok := topModal(a)
	if !ok {
		t.Fatal("no modal on top")
	}
	md.Layout(ttContext(new(op.Ops), image.Pt(1200, 900)))
	return md
}

// drawnBy collects every string Text draws while f runs.
func drawnBy(f func()) []string {
	var out []string
	prev := theme.DrawHook
	theme.DrawHook = func(s string) { out = append(out, s) }
	defer func() { theme.DrawHook = prev }()
	f()
	return out
}

// hasText reports whether sub was drawn, in one string or across the
// strings in order (richRuns draws a word at a time).
func hasText(ss []string, sub string) bool {
	for _, s := range ss {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return strings.Contains(strings.Join(ss, " "), sub)
}

func gdriveAuths(tokens ...map[string]any) map[string]any {
	toks := make([]any, len(tokens))
	for i, t := range tokens {
		toks[i] = t
	}
	return map[string]any{"ok": true, "apps": map[string]any{
		"A0GDRIVE": map[string]any{"app_name": "Google Drive", "app_icon_url": "", "providers": map[string]any{
			"google": map[string]any{"provider_name": "Google", "valid_tokens": toks},
		}}}}
}

func tok(id, user, model string) map[string]any {
	return map[string]any{"external_token_id": id, "external_user_id": user, "auth_model": model}
}

// Connected accounts: every app row has Slack's Manage button; it opens
// the manage-accounts modal (H7Jb) listing the provider's accounts, and a
// Disconnect there confirms (j8Vt) and calls apps.auth.external.delete,
// then fetches the auths again. A failed delete keeps the confirmation
// open with Slack's error.
func TestPrefsConnectedManage(t *testing.T) {
	a, ca, fs := fakePrefsApp(t)
	ca.S.Self.ID = fakeslack.SelfID
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	h := newW16Hooks(fs)
	h.answer("apps.auth.external.userAuths.get",
		gdriveAuths(tok("Et1", "me@example.com", "user_oauth"), tok("Et2", "it@example.com", "dwa_user")),
		gdriveAuths(tok("Et2", "it@example.com", "dwa_user")))
	pageRows(t, a, p, "connected_accounts")
	waitFor(t, a, "connected apps", func() bool { return p.lists.connDone })
	rows := pageRows(t, a, p, "connected_accounts")
	if !hasRow(rows, "list", "Google Drive · Manage") {
		t.Fatalf("connected accounts rows %s", dumpRows(rows))
	}
	ap, _ := p.connectedApp("A0GDRIVE")
	if len(ap.Providers) != 1 || ap.Providers[0].Name != "Google" || len(ap.Providers[0].Tokens) != 2 {
		t.Fatalf("providers %+v", ap.Providers)
	}

	n := len(a.overlays)
	p.btn("row.conn.A0GDRIVE").Click()
	pageRows(t, a, p, "connected_accounts")
	if len(a.overlays) != n+1 || p.manage == nil {
		t.Fatal("Manage didn't open the manage-accounts modal")
	}
	strs := drawnBy(func() { layoutTop(t, a) })
	for _, want := range []string{"Google Drive", "Connected Google Accounts", "it@example.com", "Added by your administrator", "me@example.com", "Disconnect", "Done"} {
		if !hasText(strs, want) {
			t.Errorf("manage modal didn't draw %q: %q", want, strs)
		}
	}

	// Disconnect me@example.com: the confirmation, then a failed delete
	h.answer("apps.auth.external.delete", map[string]any{"ok": false, "error": "internal_error"}, map[string]any{"ok": true})
	p.manage.btn("disconnect.Et1").Click()
	layoutTop(t, a)
	if len(a.overlays) != n+2 {
		t.Fatal("Disconnect didn't open the confirmation")
	}
	strs = drawnBy(func() { layoutTop(t, a) })
	for _, want := range []string{"Are you sure you want to disconnect this Google account?", "me@example.com", "What will change:",
		"If you’ve built a workflow using this account, those workflows will stop running.", "Note: This will not revoke existing tokens"} {
		if !hasText(strs, want) {
			t.Errorf("confirmation didn't draw %q: %q", want, strs)
		}
	}
	md, _ := topModal(a)
	md.PressDefault()
	waitFor(t, a, "the failed delete", func() bool { return h.count("apps.auth.external.delete") == 1 })
	waitFor(t, a, "the error", func() bool {
		return hasText(drawnBy(func() { layoutTop(t, a) }), "Something went wrong. Please try again.")
	})
	if len(a.overlays) != n+2 {
		t.Fatal("a failed delete closed the confirmation")
	}
	f, _ := h.log.form("apps.auth.external.delete")
	if f.Get("external_token_id") != "Et1" || f.Get("reason") != "delete-user-auth" {
		t.Fatalf("delete form %v", f)
	}

	// again: it goes through, the confirmation closes, the auths reload;
	// the manage modal stays (an administrator's account is left) and
	// lists only that one
	md, _ = topModal(a)
	md.PressDefault()
	for deadline := time.Now().Add(10 * time.Second); ; {
		ap, ok := p.connectedApp("A0GDRIVE")
		if h.count("apps.auth.external.delete") == 2 && h.count("apps.auth.external.userAuths.get") >= 2 &&
			ok && len(ap.Providers) == 1 && len(ap.Providers[0].Tokens) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the delete and the reload: %d deletes, %d userAuths.get, app %v %+v, lists %+v, overlays %d",
				h.count("apps.auth.external.delete"), h.count("apps.auth.external.userAuths.get"), ok, ap, p.lists, len(a.overlays))
		}
		time.Sleep(10 * time.Millisecond)
		a.drain()
	}
	if !md.Dismissed() || p.manage.modal.Dismissed() {
		t.Fatalf("after the delete: confirmation dismissed %v, manage modal dismissed %v (want true, false)", md.Dismissed(), p.manage.modal.Dismissed())
	}
	strs = drawnBy(func() { p.manage.modal.Layout(ttContext(new(op.Ops), image.Pt(1200, 900))) })
	if hasText(strs, "me@example.com") || !hasText(strs, "it@example.com") {
		t.Fatalf("manage modal after the delete drew %q", strs)
	}
}

// H7Jb's sections: domain-wide rows first in a provider, providers with a
// domain-wide row first, empty providers dropped, response order kept.
func TestPrefsManageSections(t *testing.T) {
	ap := core.WorkflowAppAuth{Providers: []core.WorkflowProvider{
		{Key: "a", Name: "A", Tokens: []core.WorkflowToken{{ID: "1", AuthModel: "user_oauth"}}},
		{Key: "e", Name: "Empty"},
		{Key: "b", Name: "B", Tokens: []core.WorkflowToken{{ID: "2", AuthModel: "user_oauth"}, {ID: "3", AuthModel: "dwa_app"}}},
	}}
	var got []string
	for _, s := range manageSections(ap) {
		ids := s.name + ":"
		for _, r := range s.rows {
			ids += r.tok.ID
		}
		got = append(got, ids)
	}
	if strings.Join(got, " ") != "B:32 A:1" {
		t.Fatalf("sections %v, want [B:32 A:1]", got)
	}
	ap.Providers[2].Tokens[1].AuthModel = "user_oauth"
	got = got[:0]
	for _, s := range manageSections(ap) {
		got = append(got, s.name)
	}
	if strings.Join(got, " ") != "A B" {
		t.Fatalf("without domain-wide auths: %v, want [A B]", got)
	}
}

// cellsEnv draws VerifyEmailModal's body through a real router.
type cellsEnv struct {
	t   *testing.T
	v   *verifyEmail
	r   input.Router
	now time.Time
}

func (e *cellsEnv) frame() {
	ops := new(op.Ops)
	e.now = e.now.Add(time.Second / 60)
	gtx := layout.Context{Ops: ops, Now: e.now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(464, 600)}, Source: e.r.Source()}
	e.v.body(gtx)
	e.r.Frame(ops)
}

func (e *cellsEnv) frames(n int) {
	for i := 0; i < n; i++ {
		e.frame()
	}
}

func (e *cellsEnv) typeIn(s string) {
	e.r.Queue(key.EditEvent{Range: key.Range{Start: 0, End: 0}, Text: s}, key.SelectionEvent{Start: 1, End: 1})
	e.frames(3)
}

func (e *cellsEnv) focused() int {
	for i := range e.v.cells {
		if e.r.Source().Focused(&e.v.cells[i]) {
			return i
		}
	}
	return -1
}

// Send Verification Email: Slack's section (a primary button now), the
// code request (signup.confirmEmail), VerifyEmailModal's six cells (typing
// moves right and uppercases, ← and Backspace in an empty cell move left,
// a paste fills from the focused cell), signin.confirmCode with the code,
// an invalid code clearing the cells, and success listing the blocked
// invitations.
func TestPrefsVerifyEmailFlow(t *testing.T) {
	a, ca, fs := fakePrefsApp(t)
	ca.S.Self.ID = fakeslack.SelfID
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	h := newW16Hooks(fs)
	h.answer("users.emailVerificationStatus.get", map[string]any{"ok": true, "is_verified": false})
	h.answer("signup.confirmEmail", map[string]any{"ok": true})
	h.answer("signin.confirmCode", map[string]any{"ok": false, "error": "failed"}, map[string]any{"ok": true})
	h.answer("users.listIgnoredUsers", map[string]any{"ok": true, "emails": []string{"spam@example.com"}})
	pageRows(t, a, p, "privacy_visibility")
	waitFor(t, a, "verification status", func() bool { return p.lists.blockDone })
	rows := pageRows(t, a, p, "privacy_visibility")
	var btn *prefsDrawn
	for i := range rows {
		if rows[i].Key == "button.verify_email" {
			btn = &rows[i]
		}
	}
	if btn == nil || !btn.Enabled || btn.Label != "Send Verification Email" {
		t.Fatalf("no enabled Send Verification Email: %s", dumpRows(rows))
	}
	if !hasRowPrefix(rows, "text", "To see whose invitations you’ve blocked, you’ll need to verify your email address", ".") {
		t.Fatalf("unverified copy missing: %s", dumpRows(rows))
	}

	n := len(a.overlays)
	p.sendVerificationEmail("me@example.com")
	waitFor(t, a, "the code request", func() bool { return h.count("signup.confirmEmail") == 1 && len(a.overlays) == n+1 })
	f, _ := h.log.form("signup.confirmEmail")
	if f.Get("email") != "me@example.com" || f.Get("reason") != "request-new-email-verification-code" || f.Get("locale") == "" ||
		f.Get("entry_point") != "use-email-verification-handlers" {
		t.Fatalf("signup.confirmEmail form %v", f)
	}
	strs := drawnBy(func() { layoutTop(t, a) })
	if !hasText(strs, "Enter the code we sent you") || !hasText(strs, "me@example.com") {
		t.Fatalf("modal drew %q", strs)
	}

	v := p.verify
	e := &cellsEnv{t: t, v: v, now: time.Now()}
	e.frames(4) // componentDidMount: the first cell takes the focus
	if e.focused() != 0 {
		t.Fatalf("focused cell %d, want 0", e.focused())
	}
	e.typeIn("a")
	if v.cells[0].Text() != "A" || e.focused() != 1 {
		t.Fatalf("after typing a: %q, focus %d", v.code(), e.focused())
	}
	e.typeIn("-") // not a letter or digit
	if v.cells[1].Text() != "" || e.focused() != 1 {
		t.Fatalf("a dash went in: %q", v.code())
	}
	e.r.Queue(key.Event{Name: key.NameDeleteBackward, State: key.Press})
	e.frames(3)
	if e.focused() != 0 {
		t.Fatalf("Backspace in an empty cell: focus %d, want 0", e.focused())
	}
	e.r.Queue(key.Event{Name: key.NameRightArrow, State: key.Press})
	e.frames(3)
	if e.focused() != 1 {
		t.Fatalf("→: focus %d, want 1", e.focused())
	}
	// a paste from the second cell fills the rest and submits
	e.r.Queue(key.Event{Name: "V", Modifiers: key.ModShortcut, State: key.Press})
	e.frames(2)
	if !e.r.ClipboardRequested() {
		t.Fatal("Ctrl+V in a cell didn't ask for the clipboard")
	}
	e.r.Queue(transfer.DataEvent{Type: "application/text", Open: func() io.ReadCloser { return io.NopCloser(strings.NewReader("b1-2 cd9")) }})
	e.frames(3)
	waitFor(t, a, "the first check", func() bool { return h.count("signin.confirmCode") == 1 })
	f, _ = h.log.form("signin.confirmCode")
	if f.Get("code") != "AB12CD" || f.Get("email") != "me@example.com" || f.Get("reason") != "verify email modal code confirmation" {
		t.Fatalf("signin.confirmCode form %v", f)
	}
	waitFor(t, a, "invalid code", func() bool { return v.status == codeError })
	e.frames(4)
	if v.code() != "" || e.focused() != 0 {
		t.Fatalf("after an invalid code: %q, focus %d", v.code(), e.focused())
	}
	if !hasText(drawnBy(func() { e.frame() }), "That code wasn't valid. Give it another go!") {
		t.Fatal("no invalid-code message")
	}

	for _, c := range "zz9yx8" {
		e.typeIn(string(c))
	}
	waitFor(t, a, "verified", func() bool { return v.verified })
	f, _ = h.log.form("signin.confirmCode")
	if f.Get("code") != "ZZ9YX8" {
		t.Fatalf("second code %q", f.Get("code"))
	}
	strs = drawnBy(func() { layoutTop(t, a) })
	if !hasText(strs, "Your email has been verified") || !hasText(strs, "You can now manage the Slack Connect invitations you’ve blocked.") {
		t.Fatalf("success drew %q", strs)
	}
	waitFor(t, a, "the blocked list", func() bool { return p.lists.blockDone && len(p.lists.blocked) == 1 })
	rows = pageRows(t, a, p, "privacy_visibility")
	if !hasRow(rows, "list", "spam@example.com · Unblock email") {
		t.Fatalf("after verifying: %s", dumpRows(rows))
	}
}

// VerifyEmailModal's error names (i0DY, wIr1.Mv) and CodeCheckStatus.
func TestPrefsVerifyEmailErrors(t *testing.T) {
	v := &verifyEmail{p: &prefsModal{a: &App{}}, focus: -1}
	for _, c := range []struct {
		code, status string
	}{
		{"failed", codeError}, {"invalid_code", codeError}, {"ratelimited", codeRateLimit},
		{"expired", codeNewCode}, {"ratelimited_blocked", codeBlocked}, {"something_else", codeError},
	} {
		v.cells[0].SetText("A")
		v.confirmed(&slack.Error{Method: "signin.confirmCode", Code: c.code})
		if v.status != c.status || v.code() != "" || v.disabled {
			t.Errorf("%s: status %q code %q disabled %v, want %q, cleared", c.code, v.status, v.code(), v.disabled, c.status)
		}
	}
}

// After a failed check the first cell takes the focus back, wherever it
// was (here an empty cell after a three-character paste).
func TestPrefsVerifyEmailRefocus(t *testing.T) {
	a, _, _ := fakePrefsApp(t)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	v := &verifyEmail{p: p, focus: -1, email: "me@example.com"}
	for i := range v.cells {
		v.cells[i] = widget.Editor{SingleLine: true, MaxLen: 1, Filter: codeChars, Alignment: text.Middle}
	}
	v.status, v.focus = codeEmpty, 0
	e := &cellsEnv{t: t, v: v, now: time.Now()}
	e.frames(4)
	v.paste(0, "AB1")
	e.frames(4)
	if e.focused() != 3 {
		t.Fatalf("after pasting AB1: focus %d, want 3", e.focused())
	}
	v.confirmed(&slack.Error{Code: "failed"})
	e.frames(6)
	if v.code() != "" || e.focused() != 0 {
		t.Fatalf("after a failed check: %q, focus %d, want empty and 0", v.code(), e.focused())
	}
}

// TestPrefsClackNavIcon draws Preferences > Clack's nav row (the
// monochrome clack-logo) between its neighbours, Advanced (settings, the
// last of Slack's tabs) and Plugins (apps), unselected and selected, in
// light and dark, at 2x, and checks that the logo is drawn in the colour
// the nav gives its other icons (its most-inked pixel matches theirs) and
// at their size (its ink box lies within theirs, give or take 2px).
// PREFS_AUDIT_SHOTS_DIR gets prefs-clack-nav-{light,dark}.png.
func TestPrefsClackNavIcon(t *testing.T) {
	a, _, _ := fakePrefsApp(t)
	p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
	defer p.close()
	if clackNav.icon != "clack-logo" {
		t.Fatalf("clackNav icon %q, want clack-logo", clackNav.icon)
	}
	const k = 2 // px per dp
	const navW = 220
	rows := []struct{ id, label, icon string }{
		{"advanced", "Advanced", "settings"},
		{clackTabID, AppName, clackNav.icon},
		{pluginsTabID, "Plugins", "apps"},
	}
	rowH := 29 * k
	size := image.Pt(navW*k, 2*len(rows)*rowH+8*k)
	dir := os.Getenv("PREFS_AUDIT_SHOTS_DIR")
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		a.th.Dark = dark
		a.th.Refresh()
		pc := p.colors()
		bg := pc.field // the dialog's background: white, #1a1d21
		// the rows unselected, then each selected (its own block)
		ops := new(op.Ops)
		gtx := layout.Context{Ops: ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: k, PxPerSp: k}, Constraints: layout.Exact(size)}
		a.slackcFrame(gtx)
		paint.FillShape(ops, bg, clip.Rect{Max: size}.Op())
		y := func(block, i int) int { return (block*len(rows)+i)*rowH + block*8*k }
		for block := range 2 {
			for i, r := range rows {
				p.navItem(gtx, y(block, i), navW*k, r.id, r.label, nil, r.icon, block == 1)
			}
		}
		img := pixeltest.Render(t, size.X, size.Y, ops)
		if dir != "" {
			f, err := os.Create(filepath.Join(dir, "prefs-clack-nav-"+mode+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			f.Close()
		}
		for block, sel := range []string{"unselected", "selected"} {
			type glyph struct {
				box  image.Rectangle
				peak color.RGBA
			}
			var gs []glyph
			for i, r := range rows {
				y0 := y(block, i)
				// the row's own background, left of the icon (9dp in)
				rbg := img.RGBAAt(4*k, y0+14*k)
				g := glyph{peak: rbg}
				best := 0
				cell := image.Rect(9*k, y0+7*k, 24*k, y0+22*k)
				for py := cell.Min.Y; py < cell.Max.Y; py++ {
					for px := cell.Min.X; px < cell.Max.X; px++ {
						c := img.RGBAAt(px, py)
						d := absDiff(c.R, rbg.R) + absDiff(c.G, rbg.G) + absDiff(c.B, rbg.B)
						if d > 60 {
							g.box = g.box.Union(image.Rect(px, py, px+1, py+1))
						}
						if d > best {
							best, g.peak = d, c
						}
					}
				}
				// nothing past the 15dp icon cell, above or below it
				for _, out := range []image.Rectangle{image.Rect(9*k-2, y0+7*k-2, 24*k+2, y0+7*k), image.Rect(9*k-2, y0+22*k, 24*k+2, y0+22*k+2)} {
					if pt, ok := navInkIn(img, out, rbg); ok {
						t.Errorf("%s %s %s: ink at %v, outside the icon cell", mode, sel, r.id, pt)
					}
				}
				if g.box.Empty() {
					t.Fatalf("%s %s %s: no icon drawn", mode, sel, r.id)
				}
				t.Logf("%s %s %-9s box %v (%dx%d) peak %v on %v", mode, sel, r.id, g.box, g.box.Dx(), g.box.Dy(), g.peak, rbg)
				gs = append(gs, g)
			}
			logo, nb := gs[1], []glyph{gs[0], gs[2]}
			for j, n := range nb {
				if d := absDiff(logo.peak.R, n.peak.R) + absDiff(logo.peak.G, n.peak.G) + absDiff(logo.peak.B, n.peak.B); d > 24 {
					t.Errorf("%s %s: the logo's ink %v, %s's %v", mode, sel, logo.peak, rows[[]int{0, 2}[j]].id, n.peak)
				}
			}
			lo := func(f func(image.Rectangle) int) int { return min(f(nb[0].box), f(nb[1].box)) - 2 }
			hi := func(f func(image.Rectangle) int) int { return max(f(nb[0].box), f(nb[1].box)) + 2 }
			dx := func(r image.Rectangle) int { return r.Dx() }
			dy := func(r image.Rectangle) int { return r.Dy() }
			if w := logo.box.Dx(); w < lo(dx) || w > hi(dx) {
				t.Errorf("%s %s: the logo is %dpx wide, its neighbours %d and %d", mode, sel, w, nb[0].box.Dx(), nb[1].box.Dx())
			}
			if h := logo.box.Dy(); h < lo(dy) || h > hi(dy) {
				t.Errorf("%s %s: the logo is %dpx tall, its neighbours %d and %d", mode, sel, h, nb[0].box.Dy(), nb[1].box.Dy())
			}
			// centred in the cell as they are (±1.5px of the cell's centre)
			cx, cy := logo.box.Min.X+logo.box.Max.X-2*16*k-k, logo.box.Min.Y+logo.box.Max.Y-2*(y(block, 1)+14*k)-k
			if cx < -3 || cx > 3 || cy < -3 || cy > 3 {
				t.Errorf("%s %s: the logo's ink box %v is off the icon cell's centre (2×offset %d,%d)", mode, sel, logo.box, cx, cy)
			}
		}
	}
	a.th.Dark = false
	a.th.Refresh()
}

// navInkIn reports the first pixel in r that isn't (near) bg.
func navInkIn(img *image.RGBA, r image.Rectangle, bg color.RGBA) (image.Point, bool) {
	for py := r.Min.Y; py < r.Max.Y; py++ {
		for px := r.Min.X; px < r.Max.X; px++ {
			c := img.RGBAAt(px, py)
			if absDiff(c.R, bg.R)+absDiff(c.G, bg.G)+absDiff(c.B, bg.B) > 60 {
				return image.Pt(px, py), true
			}
		}
	}
	return image.Point{}, false
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

// The Preferences dialog's colours against Slack's: the token values in
// slack-kit-gantry-v2-styles (.sk-client-theme--light / --dark), the
// browser's native checkbox, account themes leaving them alone (none of
// them is a --dt_color-theme-* token) and a stylesheet's token overrides
// recolouring them.

// pcCustomHex is a custom-hex ia_theme (Slack's red/yellow "hot dog"
// colours typed into Custom theme) with a dark, uninverted sidebar.
const pcCustomHex = `{"primary":{"palette":"aubergine","custom":"#D70000"},"highlight1":{"palette":"aubergine","custom":"#FFFF00"},"highlight2":{"palette":"jade","custom":"#00A000"},"important":{"palette":"aubergine","custom":"#FF8800"},"brightness":5,"sidebarInverted":false,"useCustomHex":true}`

func TestPrefsColorsMatchSlack(t *testing.T) {
	for _, dark := range []bool{false, true} {
		pc := prefsColorsOf(tkThemed(css.NewEngine(), dark))
		over := func(fg, bg uint32) color.NRGBA {
			return theme.Over(hex8(fg), hex8(bg))
		}
		want := []tkWant{
			// light: .sk-client-theme--light
			{"nav text (content-pry)", pc.tabText, tkHex(0x1d1c1d)},
			{"nav selected (base-inv-hgl-1)", pc.tabActive, tkHex(0x1264a3)},
			{"nav selected text (content-inv-pry)", pc.tabActiveText, tkHex(0xffffff)},
			{"nav hover (base-pry-hover over base-pry)", pc.tabHover, over(0x4544470f, 0xffffffff)},
			{"nav icon (sk_foreground_max .7)", pc.on(theme.Bare(false), pc.tabIcon), over(0x1d1c1db3, 0xffffffff)},
			{"link (content-hgl-1)", pc.link, tkHex(0x1264a3)},
			{"subtext (content-ter)", pc.subtext, tkHex(0x5e5d60)},
			{"select border (otl-pry)", pc.fieldBorder, tkHex(0x7c7a7f)},
			{"select fill (base-pry)", pc.field, tkHex(0xffffff)},
			{"primary (base-inv-hgl-2)", pc.primary, tkHex(0x007a5a)},
			{"hr (sk_foreground_low_solid)", pc.hr, tkHex(0xdddddd)},
			{"native checkbox", theme.NativeAccent(false), tkHex(0x0075ff)},
			{"surface (base-pry)", popups.BasePryOf(theme.Bare(false)), tkHex(0xffffff)},
		}
		if dark {
			want = []tkWant{
				{"nav text (content-pry)", pc.tabText, tkHex(0xf8f8f8)},
				{"nav selected (base-inv-hgl-1)", pc.tabActive, tkHex(0x0a77a7)},
				{"nav selected text (content-inv-pry)", pc.tabActiveText, tkHex(0xf8f8f8)},
				{"nav hover (base-pry-hover over base-pry)", pc.tabHover, over(0xf8f8f814, 0x1a1d21ff)},
				{"nav icon (sk_foreground_max .7)", pc.on(theme.Bare(true), pc.tabIcon), over(0xe8e8e8b3, 0x1a1d21ff)},
				{"link (content-hgl-1)", pc.link, tkHex(0x2ba5ce)},
				{"subtext (content-ter)", pc.subtext, tkHex(0x9a9b9e)},
				{"select border (otl-pry)", pc.fieldBorder, tkHex(0x797c81)},
				{"select fill (base-pry)", pc.field, tkHex(0x1a1d21)},
				{"primary (base-inv-hgl-2)", pc.primary, tkHex(0x177e56)},
				{"hr (sk_foreground_low_solid)", pc.hr, tkHex(0x35373b)},
				{"native checkbox", theme.NativeAccent(true), tkHex(0x99c8ff)},
				{"surface (base-pry)", popups.BasePryOf(theme.Bare(true)), tkHex(0x1a1d21)},
			}
		}
		t.Run(map[bool]string{false: "light", true: "dark"}[dark], func(t *testing.T) { tkCheck(t, want) })
	}
}

// Slack's account themes write only --dt_color-theme-* (getThemeVariables),
// so Aubergine, a dark uninverted sidebar and custom hexes give the same
// dialog; only Appearance's tab underline (--dt_color-theme-base-pry, Accent)
// follows them.
func TestPrefsColorsIgnoreAccountTheme(t *testing.T) {
	for _, dark := range []bool{false, true} {
		def := prefsColorsOf(tkThemed(css.NewEngine(), dark))
		for _, js := range []string{"", ochinJSON, pcCustomHex} {
			a, ca, _ := fakeApp(t, map[string]any{"ia_theme": js})
			a.th.SetDark(dark)
			a.applyAccountPrefs(ca.Prefs())
			if got := prefsColorsOf(a.th); got != def {
				t.Errorf("dark=%v ia_theme %.40q: prefs colours %+v, want Slack's untouched %+v", dark, js, got, def)
			}
		}
		a, ca, _ := fakeApp(t, map[string]any{"ia_theme": pcCustomHex})
		a.th.SetDark(dark)
		before := a.th.C.Accent
		a.applyAccountPrefs(ca.Prefs())
		if a.th.C.Accent == before {
			t.Errorf("dark=%v: the custom theme left Accent (Appearance's tab underline) at %v", dark, before)
		}
	}
}

// A stylesheet that overrides the tokens (Hot Dog Stand) recolours them,
// as in Slack.
func TestPrefsColorsFollowStylesheetTokens(t *testing.T) {
	for _, dark := range []bool{false, true} {
		eng := css.NewEngine()
		eng.Set("slick:theme", hotDogOverlayCSS+tkSlickRule("--dt_color-otl-pry", "#00ff00", "--dt_color-content-ter", "#ff00ff"))
		th := tkThemed(eng, dark)
		pc := prefsColorsOf(th)
		tkCheck(t, []tkWant{
			{"nav selected", pc.tabActive, tkHex(0xaa0000)},
			{"nav text", pc.tabText, tkHex(0xffff00)},
			{"link", pc.link, tkHex(0xffff00)},
			{"select border", pc.fieldBorder, tkHex(0x00ff00)},
			{"select fill", pc.field, tkHex(0xff0000)},
			{"subtext", pc.subtext, tkHex(0xff00ff)},
			{"surface", popups.BasePryOf(th), tkHex(0xff0000)},
		})
	}
}

// NativeCheck paints Chromium's colours: checked fill and check, the
// unchecked border and fill, sampled off the drawn box.
func TestNativeCheckPixels(t *testing.T) {
	w, err := headless.NewWindow(40, 20)
	if err != nil {
		t.Skipf("no GPU renderer: %v", err)
	}
	defer w.Release()
	for _, dark := range []bool{false, true} {
		ops := new(op.Ops)
		gtx := ttContext(ops, image.Pt(40, 20))
		theme.NativeCheck(gtx, dark, theme.NativeCheckState{On: true})
		off := op.Offset(image.Pt(20, 0)).Push(ops)
		theme.NativeCheck(gtx, dark, theme.NativeCheckState{})
		off.Pop()
		if err := w.Frame(ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, 40, 20))
		if err := w.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		at := func(x, y int) color.NRGBA {
			c := img.RGBAAt(x, y)
			return color.NRGBA{c.R, c.G, c.B, 0xff}
		}
		want := []tkWant{
			{"checked fill", at(6, 1), tkHex(0x0075ff)},
			{"unchecked border", at(20, 6), tkHex(0x767676)},
			{"unchecked fill", at(26, 6), tkHex(0xffffff)},
		}
		if dark {
			want = []tkWant{
				{"checked fill", at(6, 1), tkHex(0x99c8ff)},
				{"unchecked border", at(20, 6), tkHex(0x858585)},
				{"unchecked fill", at(26, 6), tkHex(0x3b3b3b)},
			}
		}
		tkCheck(t, want)
	}
}

// TestPrefsColorShots draws Preferences in light, dark, a custom-hex
// account theme (dark and light) and Hot Dog Stand, on the Availability,
// Notifications and Plugins pages, into PREFS_COLOR_SHOTS_DIR (the
// prefs-colors workflow). Synthetic data only.
func TestPrefsColorShots(t *testing.T) {
	dir := os.Getenv("PREFS_COLOR_SHOTS_DIR")
	if dir == "" {
		t.Skip("PREFS_COLOR_SHOTS_DIR unset")
	}
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	home := t.TempDir()
	t.Setenv("CLACK_HOME", home)
	e := startEnv(t, fs, home)
	if e.gpu == nil {
		w, err := headless.NewWindow(e.size.X, e.size.Y)
		if err != nil {
			t.Fatalf("headless window: %v", err)
		}
		e.gpu = w
	}
	e.waitReady()
	shot := func(name string) {
		e.settle(200 * time.Millisecond)
		img := image.NewRGBA(image.Rectangle{Max: e.size})
		if err := e.gpu.Screenshot(img); err != nil {
			t.Fatalf("screenshot: %v", err)
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
	var pm *prefsModal
	prefsTap = func(p *prefsModal) { pm = p }
	t.Cleanup(func() { prefsTap = nil })
	pages := func(variant string) {
		for _, sec := range []string{"availability", "notifications", "plugins"} {
			for e.a.dismissTop() {
			}
			pm = nil
			e.a.showPrefs(sec)
			e.until("Preferences "+sec, 5*time.Second, func() bool { return pm != nil })
			shot("prefs-colors-" + variant + "-" + sec)
		}
		for e.a.dismissTop() {
		}
	}
	for _, v := range []struct {
		name, ia string
		dark     bool
		sheet    string
	}{
		{"light", "", false, ""},
		{"dark", "", true, ""},
		{"custom-hex-light", pcCustomHex, false, ""},
		{"custom-hex-dark", pcCustomHex, true, ""},
		{"hotdog-light", "", false, hotDogOverlayCSS},
	} {
		e.a.applyAccountPrefs(core.Prefs{IATheme: v.ia})
		e.a.setDark(v.dark)
		if v.sheet != "" {
			slackc.SetStyle("slick:theme", v.sheet)
		} else {
			slackc.RemoveStyle("slick:theme")
		}
		e.settle(300 * time.Millisecond)
		pages(v.name)
	}
	slackc.RemoveStyle("slick:theme")
}

// A new member's first boot sets Slack's default accessibility prefs
// (a11y_defaults.go): on a Mac or Windows whose OS asks for reduced motion,
// Allow animations goes off (and the image cache draws stills); on Linux,
// or with full motion, it stays on; either way set_a11y_prefs_new_user goes
// off, so it happens once. An account that isn't new is left alone. On a
// Mac or Windows the OS setting is waited for: read after boot, it still
// counts; never read, nothing is written and the flag stays for the next
// boot (it was cleared, and the default lost for good). A missing
// a11y_animations isn't turned off (B0's n&&a). Synthetic data only.
func TestA11yNewUserDefaultsLikeSlack(t *testing.T) {
	saved, savedWait := a11yPlatform, a11yMotionWait
	t.Cleanup(func() {
		a11yPlatform, a11yMotionWait = saved, savedWait
		osMotion.Store(0)
	})
	const (
		known   = iota // the OS setting read before boot
		late           // read 300 ms after boot
		unknown        // never read
	)
	for _, tc := range []struct {
		name   string
		goos   string
		motion int
		reduce bool
		isNew  bool
		anim   any    // a11y_animations in the account before boot (nil: missing)
		want   string // a11y_animations after
		flag   string // set_a11y_prefs_new_user after
	}{
		{"mac, reduced motion", "darwin", known, true, true, true, "false", "false"},
		{"windows, reduced motion", "windows", known, true, true, true, "false", "false"},
		{"mac, full motion", "darwin", known, false, true, true, "true", "false"},
		{"linux, reduced motion", "linux", known, true, true, true, "true", "false"},
		{"mac, reduced motion, not new", "darwin", known, true, false, true, "true", "absent"},
		{"mac, reduced motion read after boot", "darwin", late, true, true, true, "false", "false"},
		{"mac, the OS setting never read", "darwin", unknown, true, true, true, "true", "true"},
		{"linux, the OS setting never read", "linux", unknown, false, true, true, "true", "false"},
		{"mac, reduced motion, no a11y_animations", "darwin", known, true, true, nil, "<nil>", "false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a11yPlatform, a11yMotionWait = tc.goos, time.Second
			osMotion.Store(0)
			if tc.motion == known {
				setOSReduceMotion(tc.reduce)
			}
			fs, err := fakeslack.Start(fakeslack.Small)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { fs.Close() })
			fs.SetPrefs(map[string]any{"a11y_animations": tc.anim})
			if tc.isNew {
				fs.SetPrefs(map[string]any{"set_a11y_prefs_new_user": true})
			}
			home := t.TempDir()
			t.Setenv("CLACK_HOME", home)
			e := startEnv(t, fs, home)
			e.waitReady()
			if tc.motion == late {
				time.AfterFunc(300*time.Millisecond, func() { setOSReduceMotion(tc.reduce) })
			}
			pref := func(n string) string {
				v, ok := fs.Pref(n)
				if !ok {
					return "absent"
				}
				return fmt.Sprint(v)
			}
			if tc.flag == "false" {
				e.until("set_a11y_prefs_new_user off", 10*time.Second, func() bool { return pref("set_a11y_prefs_new_user") == "false" })
			} else {
				e.settle(a11yMotionWait + time.Second)
			}
			if got := pref("set_a11y_prefs_new_user"); got != tc.flag {
				t.Errorf("set_a11y_prefs_new_user %s, want %s", got, tc.flag)
			}
			if got := pref("a11y_animations"); got != tc.want {
				t.Errorf("a11y_animations %s, want %s", got, tc.want)
			}
			switch tc.want {
			case "false":
				e.until("the image cache drawing stills", 5*time.Second, func() bool { return !e.a.images.Animating() })
			case "true":
				if !e.a.images.Animating() {
					t.Error("animations went off")
				}
			}
		})
	}
}

// notify-relatives round 2: the viewer's activity told to the realtime
// socket as Slack's client and desktop app tell it (presence_activity.go,
// core/tickle.go; docs/NOTIFY-RULES.md §10), against fakeslack's auto-away
// (the server marks the viewer away after a window without a tickle).
// Synthetic people and text only.

// A viewer who reads, clicks, types and comes back to the window for
// twice the server's auto-away window stays active (a tickle for each
// reason: mousedown, keydown, focus), and @here in a channel at Mentions
// still toasts and badges for them; a burst of presses within the
// throttle sends one tickle; with nothing done in Clack's window the
// desktop poll keeps them active while the system has input, and lets
// them go away once the screen is locked, when @here stops reaching them
// as Slack's rules have it. Clack sent no tickle: the server's auto-away
// marked the viewer away while they read, and @here stopped toasting.
func TestPresenceActivityLikeSlack(t *testing.T) {
	presenceTimers(t, 250*time.Millisecond, 150*time.Millisecond)
	setIdle := systemIdle(t, 60) // the system idle: no poll tickles yet
	setLocked := screenLocked(t, false)
	t.Setenv("CLACK_HOME", t.TempDir())
	fs, err := fakeslack.Start(fakeslack.Small)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	ch := fs.ChannelIDs()[2]
	prefs, _ := json.Marshal(map[string]any{"global": map[string]any{"global_desktop": "mentions_dms", "global_mpdm_desktop": "mentions_dms"}})
	fs.SetPrefs(map[string]any{"all_notifications_prefs": string(prefs)})
	e := startEnv(t, fs, t.TempDir())
	e.waitReady()
	c := e.a.data.core
	c.SetRealtime(true)
	e.until("the socket", 20*time.Second, func() bool { return c.RTM != nil && c.RTM.Connected() })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := c.RefreshPrefs(ctx); err != nil {
		t.Fatal(err)
	}
	rec := &timedNotes{}
	e.a.notify = rec
	logs := captureLog(t)
	away := func() bool {
		c.S.RLock()
		defer c.S.RUnlock()
		return c.S.Presence[fakeslack.SelfID] == "away"
	}
	const window = 1500 * time.Millisecond
	fs.AutoAway(window)
	pt := image.Pt(e.size.X/2, e.size.Y/2)
	// reading and clicking around for twice the window
	for i, start := 0, time.Now(); time.Since(start) < 2*window; i++ {
		switch i % 3 {
		case 0:
			e.click(pt)
		case 1:
			e.key(key.NameShift, 0)
		case 2:
			e.a.setFocused(false)
			e.a.setFocused(true)
		}
		e.frame()
		time.Sleep(300 * time.Millisecond)
	}
	reasons := fs.Tickles()
	for _, want := range []string{"mousedown", "keydown", "focus"} {
		if !slices.Contains(reasons, want) {
			t.Errorf("no tickle for %s (the gateway heard %q)", want, reasons)
		}
	}
	if away() {
		t.Fatalf("the viewer read and clicked in Clack for twice the server's auto-away window and went away (the gateway heard tickles %q)", reasons)
	}
	// @here in a channel at Mentions reaches them: a toast and a badge
	e.a.focused = false
	line := func(ts string) string {
		for _, l := range logs.matching("notify: ") {
			if strings.HasSuffix(l, " "+logtag.ID(ch)+"/"+logtag.ID(ts)) {
				return l
			}
		}
		return ""
	}
	before := c.Count(ch).Mentions
	ts, ev := fs.PostQuiet(ch, fs.UserIDs()[3], "<!here> a synthetic heads-up")
	fs.Push(ev)
	e.until("the @here's decision line", 10*time.Second, func() bool { return line(ts) != "" })
	if l := line(ts); !strings.HasPrefix(l, "notify: show ") {
		t.Errorf("@here for a viewer active in Clack: %q, want it shown", l)
	}
	if n := c.Count(ch).Mentions; n != before+1 {
		t.Errorf("@here for a viewer active in Clack: the channel's badge went from %d to %d, want one more", before, n)
	}
	// a burst of presses within the throttle: one tickle
	time.Sleep(300 * time.Millisecond)
	n := len(fs.Tickles())
	for range 5 {
		e.click(pt)
	}
	time.Sleep(150 * time.Millisecond)
	if got := len(fs.Tickles()) - n; got != 1 {
		t.Errorf("%d tickles for five presses within the throttle, want one", got)
	}
	// nothing done in Clack's window, the system in use: the desktop
	// poll's tickles keep the viewer active
	setIdle(0)
	time.Sleep(2 * window)
	if !slices.Contains(fs.Tickles(), "polling") {
		t.Errorf("no polling tickle while the system had input (the gateway heard %q)", fs.Tickles())
	}
	if away() {
		t.Error("the viewer went away while the system had input and the desktop poll ran")
	}
	// the screen locked: no tickle, and the server's auto-away comes
	setLocked(true)
	e.until("away while the screen is locked", 10*time.Second, away)
	ts2, ev2 := fs.PostQuiet(ch, fs.UserIDs()[3], "<!here> a synthetic heads-up while away")
	fs.Push(ev2)
	e.until("the away @here's decision line", 10*time.Second, func() bool { return line(ts2) != "" })
	if l := line(ts2); !strings.HasPrefix(l, "notify: skip 1 ") {
		t.Errorf("@here for a viewer the server marked away: %q, want skip 1 (NotifyMention: not while away)", l)
	}
}

// An activity entry that breaks through focus mode (is_breakthrough):
// handleActivityRTMEvent adds its conversation to the silent sidebar's
// DND overrides while focus mode is on (addDndOverrideChannel), so its
// sidebar row is bold and badged again (shouldSuppressUnreadEmphasis is
// false for it), and only until focus mode next turns on or off
// (setFocusModeActiveStartTs resets them). Synthetic data on
// internal/fakeslack.

func TestFocusModeBreakthrough(t *testing.T) {
	a, ca, _ := fakeApp(t, nil)
	ca.SetExperimentGroup("silent_sidebar", "on")
	const loud, quiet = "C0BREAK0001", "C0BREAK0002"
	// off: nothing to break through
	a.data.handle(a, core.Event{Type: "activity_breakthrough", Channel: loud})
	a.toggleFocusMode()
	if !a.focusModeActive() || !a.focusQuietIn(loud) || !a.focusQuietIn(quiet) {
		t.Fatalf("focus mode on: active %v, %s quiet %v, %s quiet %v (an override from before focus mode counted)",
			a.focusModeActive(), loud, a.focusQuietIn(loud), quiet, a.focusQuietIn(quiet))
	}
	a.focusChanged()
	a.data.handle(a, core.Event{Type: "activity_breakthrough", Channel: loud})
	if a.focusQuietIn(loud) {
		t.Errorf("after the breakthrough %s is still quiet", loud)
	}
	if !a.focusQuietIn(quiet) {
		t.Errorf("the breakthrough made %s loud too", quiet)
	}
	if !a.focusQuiet() {
		t.Error("the breakthrough made the sidebar's links loud (no conversation's)")
	}
	// off and on again: the overrides are gone
	a.toggleFocusMode()
	a.focusChanged()
	a.toggleFocusMode()
	a.focusChanged()
	if !a.focusQuietIn(loud) {
		t.Errorf("focus mode turned on again: %s still loud", loud)
	}
}

// Slack's mod+shift+y (boot-render PG1Q) is openCustomStatusDialog with
// fromKeyboardShortcut, the "Set a status" dialog; Slack has no dark mode
// shortcut. Pressing it opens the status modal.
func TestStatusShortcut(t *testing.T) {
	a := navTestApp(t)
	n, m := parseCombo("Mod+Shift+Y")
	var bound *keyBinding
	for i, b := range a.keys.list {
		if b.name == n && b.mods == m {
			bound = &a.keys.list[i]
		}
		if b.desc == "Toggle dark mode" {
			t.Errorf("a dark mode shortcut: %s", b.desc)
		}
	}
	if bound == nil || bound.desc != "Set a status" {
		t.Fatalf("Mod+Shift+Y is %+v", bound)
	}
	dark := a.th.Dark
	bound.do(a)
	if a.th.Dark != dark {
		t.Error("Mod+Shift+Y toggled dark mode")
	}
	found := false
	for _, o := range a.overlays {
		if md, ok := o.(*popups.Modal); ok && !md.Dismissed() {
			found = true
		}
	}
	if !found {
		t.Errorf("no status modal: overlays %d", len(a.overlays))
	}
}
