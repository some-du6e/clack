package popups

import (
	"encoding/json"
	"image"
	"net/url"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
)

// actCalls records the status modal's Slack calls against fakeslack and
// answers the ones fakeslack doesn't know.
type actCalls struct {
	mu    sync.Mutex
	calls []actCall
	dnd   map[string]any // dnd.info's answer
	sched []map[string]any
	reply string // users.profile.get ooo_message
}

type actCall struct {
	method string
	form   url.Values
}

func actHook(t *testing.T, fs *fakeslack.Server) *actCalls {
	t.Helper()
	c := &actCalls{dnd: map[string]any{"ok": true, "dnd_enabled": false, "snooze_enabled": false}}
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		c.mu.Lock()
		defer c.mu.Unlock()
		switch method {
		case "users.profile.set", "users.customStatus.schedule", "users.customStatus.deleteScheduled", "users.customStatus.list",
			"users.profile.get", "dnd.setSnooze", "dnd.endSnooze", "dnd.info":
			c.calls = append(c.calls, actCall{method, f})
		}
		switch method {
		case "dnd.info":
			return c.dnd, true
		case "users.customStatus.schedule":
			ds, _ := strconv.ParseInt(f.Get("date_scheduled"), 10, 64)
			return map[string]any{"ok": true, "scheduled_status": map[string]any{"id": "CS1", "date_scheduled": ds}}, true
		case "users.customStatus.list":
			return map[string]any{"ok": true, "statuses": c.sched, "custom_sections": []any{}}, true
		case "users.profile.get":
			return map[string]any{"ok": true, "profile": map[string]any{"ooo_message": c.reply}}, true
		case "users.profile.set", "users.customStatus.deleteScheduled", "dnd.setSnooze", "dnd.endSnooze":
			return map[string]any{"ok": true}, true
		}
		return nil, false
	})
	return c
}

func (c *actCalls) of(method string) []url.Values {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []url.Values
	for _, x := range c.calls {
		if x.method == method {
			out = append(out, x.form)
		}
	}
	return out
}

func (c *actCalls) reset() { c.mu.Lock(); c.calls = nil; c.mu.Unlock() }

func actProfileOf(t *testing.T, f url.Values) map[string]any {
	t.Helper()
	var p map[string]any
	if err := json.Unmarshal([]byte(f.Get("profile")), &p); err != nil {
		t.Fatalf("profile %q: %v", f.Get("profile"), err)
	}
	return p
}

func TestAvStatus(t *testing.T) {
	t.Run("actProfileSetFields", testActProfileSetFields)
	t.Run("actScheduleStatusCall", testActScheduleStatusCall)
	t.Run("actListAndDeleteScheduled", testActListAndDeleteScheduled)
	t.Run("actClearStatusCall", testActClearStatusCall)
	t.Run("actApplyDND", testActApplyDND)
	t.Run("actOOOBlocksRoundTrip", testActOOOBlocksRoundTrip)
	t.Run("actStatusModalSaves", testActStatusModalSaves)
	t.Run("actStatusModalScheduledSection", testActStatusModalScheduledSection)
	t.Run("actCalendarRules", testActCalendarRules)
	t.Run("actStatusNoCalendar", testActStatusNoCalendar)
	t.Run("actStatusCalendarStep", testActStatusCalendarStep)
	t.Run("actStatusTipPill", testActStatusTipPill)
	t.Run("actReminderDue", testActReminderDue)
	t.Run("actNextMonday9", testActNextMonday9)
	t.Run("actMinutesUntil", testActMinutesUntil)
	t.Run("actStatusExpiry", testActStatusExpiry)
	t.Run("actFuzzy", testActFuzzy)
	t.Run("actKeepLabel", testActKeepLabel)
	t.Run("actRangeDefaults", testActRangeDefaults)
	t.Run("actPresetDur", testActPresetDur)
	t.Run("actOOOReply", testActOOOReply)
	t.Run("avTimeOptions", testAvTimeOptions)
	t.Run("avChangesWriteWhatSlackWrites", testAvChangesWriteWhatSlackWrites)
	t.Run("avPageReadsAndWrites", testAvPageReadsAndWrites)
	t.Run("availabilityTimesShown", testAvailabilityTimesShown)
}

func testActProfileSetFields(t *testing.T) {
	h, fs := ccEnv(t)
	c := actHook(t, fs)
	ctx := t.Context()
	sv := actStatusSave{Emoji: "no_entry", Text: "Out of office", Canonical: actOOOCanonical, Exp: 1900000000,
		Duration: "custom", IsDnd: true, OOO: actOOOBlocks("Back Monday"), OOOSet: true}
	h.a.SetExperimentGroup("status_improvements", "off")
	if err := actProfileSet(ctx, h.a, sv); err != nil {
		t.Fatal(err)
	}
	p := actProfileOf(t, c.of("users.profile.set")[0])
	want := map[string]any{"status_emoji": ":no_entry:", "status_text": "Out of office", "status_text_canonical": "Out of office",
		"status_expiration": float64(1900000000), "status_duration": "custom", "ooo_message": actOOOBlocks("Back Monday")}
	for k, v := range want {
		if p[k] != v {
			t.Errorf("%s = %#v, want %#v", k, p[k], v)
		}
	}
	if _, ok := p["status_is_dnd"]; ok {
		t.Error("status_is_dnd sent without status_improvements")
	}
	// with the experiment on it is sent; a text-only status gets
	// :speech_balloon:, an edited preset text drops the canonical, an
	// unedited saved reply is left out
	h.a.SetExperimentGroup("status_improvements", "on")
	c.reset()
	if err := actProfileSet(ctx, h.a, actStatusSave{Text: "Lunch!", Canonical: "Commuting", Duration: "30_minutes", IsDnd: true}); err != nil {
		t.Fatal(err)
	}
	p = actProfileOf(t, c.of("users.profile.set")[0])
	if p["status_is_dnd"] != true || p["status_emoji"] != ":speech_balloon:" || p["status_text_canonical"] != "" {
		t.Errorf("profile %v", p)
	}
	if _, ok := p["ooo_message"]; ok {
		t.Error("ooo_message sent with OOOSet false")
	}
	if _, ok := p["status_expiration"]; ok {
		t.Error("status_expiration sent for 0")
	}
}

func testActScheduleStatusCall(t *testing.T) {
	h, fs := ccEnv(t)
	c := actHook(t, fs)
	sv := actStatusSave{Emoji: "palm_tree", Text: "Vacationing", Canonical: "Vacationing", Start: 1900000000, Exp: 1900086400,
		IsDnd: true, OOOSet: true}
	if err := actScheduleStatus(t.Context(), h.a, sv); err != nil {
		t.Fatal(err)
	}
	f := c.of("users.customStatus.schedule")[0]
	want := url.Values{"emoji": {":palm_tree:"}, "text": {"Vacationing"}, "text_canonical": {"Vacationing"}, "date_scheduled": {"1900000000"},
		"date_expire": {"1900086400"}, "is_dnd": {"true"}, "ooo_message": {""}, "duration": {"custom"}}
	for k, v := range want {
		if f.Get(k) != v[0] {
			t.Errorf("%s = %q, want %q", k, f.Get(k), v[0])
		}
	}
	if f.Has("custom_status_id") {
		t.Error("custom_status_id on a new one")
	}
	c.reset()
	sv.EditID = "CS9"
	if err := actScheduleStatus(t.Context(), h.a, sv); err != nil {
		t.Fatal(err)
	}
	if got := c.of("users.customStatus.schedule")[0].Get("custom_status_id"); got != "CS9" {
		t.Errorf("edit: custom_status_id %q", got)
	}
}

func testActListAndDeleteScheduled(t *testing.T) {
	h, fs := ccEnv(t)
	c := actHook(t, fs)
	now := int64(1900000000)
	c.sched = []map[string]any{
		{"id": "R1", "emoji": ":tada:", "text": "recent", "date_created": now - 100}, // a recent one
		{"id": "S2", "emoji": ":bus:", "text": "later", "date_scheduled": now + 7200, "date_expire": now + 9000},
		{"id": "S1", "emoji": ":no_entry:", "text": "Out of office", "text_canonical": "Out of office", "date_scheduled": now + 3600, "date_expire": now + 86400, "is_dnd": true},
		{"id": "S0", "emoji": ":bus:", "text": "started", "date_scheduled": now - 60},
	}
	l, err := actListScheduled(t.Context(), h.a, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 2 || l[0].ID != "S1" || l[1].ID != "S2" || !l[0].IsDnd || l[0].TextCanonical != actOOOCanonical {
		t.Fatalf("list %+v", l)
	}
	if got := c.of("users.customStatus.list")[0].Get("statuses_count_per_section"); got != "0" {
		t.Errorf("statuses_count_per_section %q", got)
	}
	if err := actDeleteScheduled(t.Context(), h.a, "S1"); err != nil {
		t.Fatal(err)
	}
	if got := c.of("users.customStatus.deleteScheduled")[0].Get("custom_status_id"); got != "S1" {
		t.Errorf("delete id %q", got)
	}
}

func testActClearStatusCall(t *testing.T) {
	h, fs := ccEnv(t)
	c := actHook(t, fs)
	exp := time.Now().Add(time.Hour).Unix()
	c.dnd = map[string]any{"ok": true, "snooze_enabled": true, "snooze_endtime": exp + 20}
	ended, err := actClearStatus(t.Context(), h.a, "", exp)
	if err != nil || !ended {
		t.Fatalf("ended %v err %v", ended, err)
	}
	p := actProfileOf(t, c.of("users.profile.set")[0])
	if v, ok := p["status_text_canonical"]; !ok || v != nil {
		t.Errorf("status_text_canonical %#v (want null)", v)
	}
	if p["status_text"] != "" || p["status_emoji"] != "" || p["status_expiration"] != float64(0) {
		t.Errorf("profile %v", p)
	}
	if len(c.of("dnd.endSnooze")) != 1 {
		t.Error("the matching snooze wasn't ended")
	}
	// a snooze that isn't the status's stays
	c.reset()
	if ended, _ := actClearStatus(t.Context(), h.a, "", exp-3600); ended || len(c.of("dnd.endSnooze")) != 0 {
		t.Error("an unrelated snooze was ended")
	}
}

func testActApplyDND(t *testing.T) {
	h, fs := ccEnv(t)
	c := actHook(t, fs)
	now := time.Unix(1900000000, 0)
	exp := now.Add(90 * time.Minute).Unix()
	off := core.DNDStatus{}
	on := core.DNDStatus{SnoozeEnabled: true, SnoozeEnd: now.Add(10 * time.Minute).Unix()}
	cases := []struct {
		name         string
		st           core.DNDStatus
		d            actDNDSave
		snooze       string // num_minutes, "" none
		end, stillOn bool
	}{
		{"pause", off, actDNDSave{Pause: true, Exp: exp}, "90", false, true},
		{"pause, no expiry", off, actDNDSave{Pause: true}, "60480", false, true},
		{"no pause, not snoozed", off, actDNDSave{Exp: exp}, "", false, false},
		{"no pause ends a snooze", on, actDNDSave{Exp: exp}, "", true, false},
		{"pause past the snooze extends it", on, actDNDSave{Pause: true, Exp: exp}, "90", false, true},
		{"pause inside the snooze keeps it", on, actDNDSave{Pause: true, Exp: now.Add(5 * time.Minute).Unix()}, "", false, true},
		{"Vacationing pauses by itself", off, actDNDSave{PresetDnd: true, Picked: true, Exp: exp}, "90", false, true},
	}
	for _, tc := range cases {
		c.reset()
		got, err := actApplyDND(t.Context(), h.a, tc.st, tc.d, now)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		sn := c.of("dnd.setSnooze")
		if tc.snooze == "" && len(sn) > 0 || tc.snooze != "" && (len(sn) != 1 || sn[0].Get("num_minutes") != tc.snooze) {
			t.Errorf("%s: setSnooze %v, want %q", tc.name, sn, tc.snooze)
		}
		if e := len(c.of("dnd.endSnooze")) > 0; e != tc.end {
			t.Errorf("%s: endSnooze %v, want %v", tc.name, e, tc.end)
		}
		if got != tc.stillOn {
			t.Errorf("%s: snoozed %v, want %v", tc.name, got, tc.stillOn)
		}
	}
}

func testActOOOBlocksRoundTrip(t *testing.T) {
	if actOOOBlocks("  ") != "" {
		t.Error("empty reply should clear")
	}
	raw := actOOOBlocks("Back on Monday.")
	if raw != `[{"elements":[{"elements":[{"text":"Back on Monday.","type":"text"}],"type":"rich_text_section"}],"type":"rich_text"}]` {
		t.Errorf("blocks %s", raw)
	}
	if got := actOOOPlain(raw); got != "Back on Monday." {
		t.Errorf("plain %q", got)
	}
	two := `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"Away "},{"type":"emoji","name":"palm_tree"}]},` +
		`{"type":"rich_text_section","elements":[{"type":"text","text":"Ask "},{"type":"user","user_id":"U1"}]}]}]`
	if got := actOOOPlain(two); got != "Away :palm_tree:\nAsk <@U1>" {
		t.Errorf("two sections %q", got)
	}
	if actCanonicalToSave("Commuting", "Commuting") != "Commuting" || actCanonicalToSave("Commuting", "Bus") != "" ||
		actCanonicalToSave(actOOOCanonical, "OOO till Mon") != actOOOCanonical {
		t.Error("resolveTextCanonicalToSave")
	}
}

// The modal end to end: Out of office starting later is scheduled with its
// automatic reply; one starting now goes through users.profile.set.
func testActStatusModalSaves(t *testing.T) {
	h, fs := ccEnv(t)
	c := actHook(t, fs)
	s := actNewStatusState(h, false)
	ccUntil(t, s.modal, "the loads", func() bool { return len(c.of("users.profile.get")) > 0 && len(c.of("users.customStatus.list")) > 0 })
	s.pickPreset("no_entry", "Out of office", actOOOCanonical, actDurCustom)
	if !s.ooo || s.dur != actDurCustom || s.replyText == "" {
		t.Fatalf("ooo %v dur %d reply %q", s.ooo, s.dur, s.replyText)
	}
	// start tomorrow
	start := time.Now().Add(24 * time.Hour).Truncate(time.Minute)
	end := start.Add(48 * time.Hour)
	s.sDay.Day, s.sTime.Mins = dtDay(start), dtMins(start)
	s.eDay.Day, s.eTime.Mins = dtDay(end), dtMins(end)
	s.rangeChanged()
	if !s.canSave() || !s.save() {
		t.Fatal("couldn't save")
	}
	ccUntil(t, s.modal, "the schedule call", func() bool { return len(c.of("users.customStatus.schedule")) > 0 })
	f := c.of("users.customStatus.schedule")[0]
	if f.Get("date_scheduled") != strconv.FormatInt(s.startTime().Unix(), 10) || f.Get("date_expire") != strconv.FormatInt(s.endTime().Unix(), 10) ||
		f.Get("text_canonical") != actOOOCanonical || f.Get("emoji") != ":no_entry:" {
		t.Errorf("schedule form %v", f)
	}
	if got := actOOOPlain(f.Get("ooo_message")); got != actOOOReply(s.endTime(), time.Now()) {
		t.Errorf("ooo_message %q", got)
	}
	ccUntil(t, s.modal, "the toast", func() bool {
		for _, x := range h.toastList() {
			if x == "Status scheduled." {
				return true
			}
		}
		return false
	})
	if len(c.of("users.profile.set")) != 0 {
		t.Error("a scheduled status also went through users.profile.set")
	}

	// starting now: users.profile.set, with an edited reply
	s = actNewStatusState(h, false)
	c.reset()
	s.pickPreset("no_entry", "Out of office", actOOOCanonical, actDurCustom)
	s.reply.SetText("Gone fishing")
	s.replyText = "Gone fishing"
	if !s.save() {
		t.Fatal("couldn't save now")
	}
	ccUntil(t, s.modal, "users.profile.set", func() bool { return len(c.of("users.profile.set")) > 0 })
	p := actProfileOf(t, c.of("users.profile.set")[0])
	if p["ooo_message"] != actOOOBlocks("Gone fishing") || p["status_duration"] != "custom" || p["status_expiration"] != float64(s.endTime().Unix()) {
		t.Errorf("profile %v", p)
	}
	if len(c.of("users.customStatus.schedule")) != 0 {
		t.Error("a status starting now was scheduled")
	}
}

// The Scheduled section loads, its rows edit (custom_status_id) and the
// limit of five blocks a sixth.
func testActStatusModalScheduledSection(t *testing.T) {
	h, fs := ccEnv(t)
	c := actHook(t, fs)
	now := time.Now().Unix()
	for i := 0; i < actMaxScheduled; i++ {
		c.sched = append(c.sched, map[string]any{"id": "S" + strconv.Itoa(i), "emoji": ":bus:", "text": "Trip " + strconv.Itoa(i),
			"date_scheduled": now + int64(3600*(i+1)), "date_expire": now + int64(3600*(i+2)), "duration": "custom"})
	}
	s := actNewStatusState(h, false)
	ccUntil(t, s.modal, "the scheduled list", func() bool { return len(s.sched) == actMaxScheduled })
	s.pickPreset("bus", "Commuting", "Commuting", actDurCustom)
	start := time.Now().Add(26 * time.Hour)
	s.sDay.Day, s.sTime.Mins = dtDay(start), dtMins(start)
	s.eDay.Day, s.eTime.Mins = dtDay(start.Add(time.Hour)), dtMins(start.Add(time.Hour))
	if s.canSave() {
		t.Error("a sixth scheduled status can be saved")
	}
	s.editScheduled(s.sched[2])
	if s.editID != "S2" || s.saveBtn.Label != "Update" || s.modal.o.TitleFunc() != "Edit status" {
		t.Fatalf("editing: id %q label %q", s.editID, s.saveBtn.Label)
	}
	if !s.canSave() || !s.save() {
		t.Fatal("couldn't update")
	}
	ccUntil(t, s.modal, "the edit call", func() bool { return len(c.of("users.customStatus.schedule")) > 0 })
	if got := c.of("users.customStatus.schedule")[0].Get("custom_status_id"); got != "S2" {
		t.Errorf("custom_status_id %q", got)
	}
	if got := actScheduledRange(now+3600, now+7200, time.Unix(now, 0)); got == "" {
		t.Error("empty range label")
	}
}

// calHook answers the calendar methods (fakeslack has no calendar apps)
// and records them; installed is calendar.getInstalledCalendars' reply,
// user calendar.user.info's cal_user (nil: none).
func calHook(t *testing.T, fs *fakeslack.Server, installed map[string]any, user map[string]any) *actCalls {
	t.Helper()
	old := [3]any{actCalInstalled, actCalCurrent, actCalUser0}
	actCalInstalled, actCalCurrent, actCalUser0 = nil, nil, nil
	t.Cleanup(func() {
		actCalInstalled, _ = old[0].(*actCals)
		actCalCurrent, _ = old[1].(*actCalendar)
		actCalUser0, _ = old[2].(*actCalUser)
	})
	c := &actCalls{}
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		c.mu.Lock()
		defer c.mu.Unlock()
		switch method {
		case "calendar.getInstalledCalendars":
			c.calls = append(c.calls, actCall{method, f})
			r := map[string]any{"ok": true}
			for k, v := range installed {
				r[k] = v
			}
			return r, true
		case "calendar.user.info":
			c.calls = append(c.calls, actCall{method, f})
			if user == nil {
				return map[string]any{"ok": true}, true
			}
			return map[string]any{"ok": true, "cal_user": user}, true
		case "calendar.user.toggleStatusSync":
			c.calls = append(c.calls, actCall{method, f})
			return map[string]any{"ok": true}, true
		case "users.customStatus.list":
			return map[string]any{"ok": true, "statuses": []any{}, "custom_sections": []any{}}, true
		}
		return nil, false
	})
	return c
}

func calApp(installed, manageable bool, id string) map[string]any {
	return map[string]any{"is_installed": installed, "is_manageable_by_user": manageable, "app_id": id}
}

// getUserMXCurrentCalendar, getAllCalendarPresets and the step's copy, as
// Slack's aq7I / 20cD / D72a have them.
func testActCalendarRules(t *testing.T) {
	if ps := actCalendarPresets(nil, nil); len(ps) != 0 {
		t.Errorf("rows before getInstalledCalendars answered: %v", ps)
	}
	none := &actCals{Gcal: actCalApp{IsManageable: true}, Ocal: actCalApp{}}
	if c := actCurrentCalendar(none, ""); c != nil {
		t.Errorf("current with nothing installed and no pref: %v", c)
	}
	if ps := actCalendarPresets(nil, none); len(ps) != 1 || ps[0].Name != "Google" || ps[0].AppID != actGcalAppID {
		t.Errorf("manageable Google only: %v", ps)
	}
	if ps := actCalendarPresets(nil, &actCals{}); len(ps) != 0 {
		t.Errorf("nothing installed or manageable: %v", ps)
	}
	g := &actCals{Gcal: actCalApp{IsInstalled: true, AppID: actGcalAppID}}
	cur := actCurrentCalendar(g, "OUTLOOK")
	if cur == nil || cur.Name != "Google" {
		t.Fatalf("one installed: %v", cur)
	}
	if ps := actCalendarPresets(cur, g); len(ps) != 1 || ps[0] != *cur {
		t.Errorf("installed current calendar: %v", ps)
	}
	both := &actCals{Gcal: actCalApp{IsInstalled: true, AppID: actGcalAppID}, Ocal: actCalApp{IsInstalled: true, AppID: actOcalAppID}}
	if c := actCurrentCalendar(both, "OUTLOOK"); c == nil || c.Name != "Outlook" {
		t.Errorf("both installed, pref OUTLOOK: %v", c)
	}
	if c := actCurrentCalendar(both, ""); c == nil || c.Name != "Google" {
		t.Errorf("both installed, no pref: %v", c)
	}
	// a current calendar that's neither installed nor manageable has no row
	if ps := actCalendarPresets(actMXCalendar("OUTLOOK"), none); len(ps) != 0 {
		t.Errorf("pref calendar not installed: %v", ps)
	}
	goog := actGoogle(actGcalAppID)
	if n := actCalendarNote(nil, goog); n != " — Based on your Google Calendar" {
		t.Errorf("note %q", n)
	}
	if n := actCalendarNote(&actCalUser{IsStatusSync: true}, goog); n != " — Google Calendar updates are on" {
		t.Errorf("syncing note %q", n)
	}
	for _, c := range []struct {
		u            *actCalUser
		bold, action string
	}{
		{nil, "Add Google Calendar", "Add"},
		{&actCalUser{}, "Connect your Google Calendar account", "Connect"},
		{&actCalUser{IsProviderConnected: true}, "Update your status with Google Calendar", "Turn On"},
		{&actCalUser{IsProviderConnected: true, IsStatusSync: true}, "Google Calendar updates are on", "Turn Off"},
	} {
		bold, rest := actCalendarText(goog, c.u)
		if bold != c.bold || rest != actCalendarBlurb || actCalendarAction(c.u) != c.action {
			t.Errorf("user %+v: %q / %q / %q", c.u, bold, rest, actCalendarAction(c.u))
		}
	}
	if actCalendarPicture(actGcalAppID, false) != actSlackImg+"google-calendar/lt-google-calendar-status-sync.png" ||
		actCalendarPicture(actOcalAppID, true) != actSlackImg+"outlook-calendar/dk-outlook-calendar-status-sync.png" {
		t.Error("status sync pictures")
	}
}

// No calendar app: no "Automatically updates" row, nothing to press, and
// no toast (the old stand-in said calendar sync isn't available).
func testActStatusNoCalendar(t *testing.T) {
	h, fs := ccEnv(t)
	c := calHook(t, fs, map[string]any{"gcal": calApp(false, false, actGcalAppID), "ocal": calApp(false, false, actOcalAppID)}, nil)
	s := actNewStatusState(h, false)
	ccUntil(t, s.modal, "calendar.getInstalledCalendars", func() bool { return actCalInstalled != nil })
	if ps := s.calPresets(); len(ps) != 0 {
		t.Errorf("rows %v", ps)
	}
	if len(c.of("calendar.user.info")) != 0 {
		t.Error("calendar.user.info without an installed calendar")
	}
	for _, x := range h.toastList() {
		t.Errorf("toast %q", x)
	}
}

// Google Calendar installed and connected but not syncing: the row says
// "Based on your Google Calendar", the step offers Turn On, which sets
// is_status_sync at once, calls calendar.user.toggleStatusSync and closes.
// Back returns to the form.
func testActStatusCalendarStep(t *testing.T) {
	h, fs := ccEnv(t)
	c := calHook(t, fs, map[string]any{"gcal": calApp(true, true, actGcalAppID), "ocal": calApp(false, false, actOcalAppID)},
		map[string]any{"id": "CU1", "app_type": "gcal", "is_provider_connected": true, "is_status_sync": false})
	s := actNewStatusState(h, false)
	ccUntil(t, s.modal, "the calendar user", func() bool { return actCalUser0 != nil })
	if got := c.of("calendar.user.info"); len(got) != 1 || got[0].Get("app_type") != "gcal" {
		t.Fatalf("calendar.user.info %v", got)
	}
	ps := s.calPresets()
	if len(ps) != 1 || ps[0].Name != "Google" || actCalendarNote(actCalUser0, ps[0]) != " — Based on your Google Calendar" {
		t.Fatalf("rows %v", ps)
	}
	s.cal.btns[0].Click()
	ccFrame(s.modal)
	if !s.cal.on || s.cal.picked.Name != "Google" {
		t.Fatal("the row didn't open the calendar step")
	}
	ccFrame(s.modal)
	if len(s.modal.o.Buttons) != 2 || s.modal.o.Buttons[0].Label != "Back" || s.modal.o.Buttons[1].Label != "Turn On" {
		t.Fatalf("footer %v", btnLabels(s.modal.o.Buttons))
	}
	// Back: the form again, with its own footer
	s.modal.press(s.modal.o.Buttons[0])
	ccFrame(s.modal)
	if s.cal.on || s.modal.Dismissed() || s.modal.o.Buttons[len(s.modal.o.Buttons)-1] != s.saveBtn {
		t.Fatalf("Back: on %v dismissed %v footer %v", s.cal.on, s.modal.Dismissed(), btnLabels(s.modal.o.Buttons))
	}
	s.cal.btns[0].Click()
	ccFrame(s.modal)
	ccFrame(s.modal)
	s.modal.press(s.modal.o.Buttons[1])
	if actCalUser0 == nil || !actCalUser0.IsStatusSync {
		t.Error("is_status_sync wasn't set at once")
	}
	ccUntil(t, s.modal, "the toggle", func() bool { return len(c.of("calendar.user.toggleStatusSync")) > 0 })
	f := c.of("calendar.user.toggleStatusSync")[0]
	if f.Get("calapp_user_id") != "CU1" || f.Get("enable") != "true" {
		t.Errorf("toggle form %v", f)
	}
	ccUntil(t, s.modal, "the modal to close", s.modal.Dismissed)
	if n := actCalendarNote(actCalUser0, ps[0]); n != " — Google Calendar updates are on" {
		t.Errorf("after Turn On the row says %q", n)
	}
}

func btnLabels(bs []*ModalButton) []string {
	var out []string
	for _, b := range bs {
		out = append(out, b.Label)
	}
	return out
}

// The "Tip:" pill follows used_custom_status_kb_shortcut, whatever opened
// the modal, and Mod+Shift+Y's modal never has it; it sits 50px under the
// modal's bottom edge, centered on it.
func testActStatusTipPill(t *testing.T) {
	h, fs := ccEnv(t)
	calHook(t, fs, map[string]any{}, nil)
	if s := actNewStatusState(h, false); !s.showTip {
		t.Error("no tip with the pref unset")
	}
	if s := actNewStatusState(h, true); s.showTip {
		t.Error("the shortcut's modal has the tip")
	}
	if err := h.a.SetPref(t.Context(), "used_custom_status_kb_shortcut", true); err != nil {
		t.Fatal(err)
	}
	if s := actNewStatusState(h, false); s.showTip {
		t.Error("tip after the shortcut was used")
	}
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	mr := image.Rect(460, 183, 980, 717)
	r := actTipRect(gtx, mr, 300)
	if r.Max.Y != 767 || r.Dy() != 34 || r.Min.X+r.Dx()/2 != 720 {
		t.Errorf("pill at %v", r)
	}
}

// TestStatusCalendarShots saves the modal with the "Automatically updates"
// row and the Tip pill under it, and the calendar step, light and dark
// (STATUS_SHOTS_DIR, status-shots.yml).
func TestStatusCalendarShots(t *testing.T) {
	dir := os.Getenv("STATUS_SHOTS_DIR")
	if dir == "" {
		t.Skip("STATUS_SHOTS_DIR not set")
	}
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		t.Run(mode, func(t *testing.T) {
			h, fs := stShotEnv(t, dark)
			calHook(t, fs, map[string]any{"gcal": calApp(true, true, actGcalAppID), "ocal": calApp(false, false, actOcalAppID)},
				map[string]any{"id": "CU1", "app_type": "gcal", "is_provider_connected": true, "is_status_sync": false})
			s := actNewStatusState(h, false)
			ccUntil(t, s.modal, "the calendar user", func() bool { return actCalUser0 != nil })
			win := image.Pt(1000*stShotScale, 860*stShotScale)
			draw := func(gtx layout.Context) {
				s.modal.Layout(gtx)
				if s.pill != nil {
					s.pill.Layout(gtx)
				}
			}
			img := stRender(t, h, win, draw)
			epSaveShot(t, dir, "status-calendar-row-"+mode, stCrop(img, s.modal.rect.Union(actTipRect(ccGtx(), s.modal.rect, 300*stShotScale)).Inset(-8*stShotScale)))
			s.cal.on, s.cal.picked = true, actGoogle(actGcalAppID)
			img = stRender(t, h, win, draw)
			epSaveShot(t, dir, "status-calendar-step-"+mode, stCrop(img, s.modal.rect.Inset(-8*stShotScale)))
		})
	}
}

// ccGtx is a context at the shots' scale for geometry helpers.
func ccGtx() layout.Context {
	return layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: stShotScale, PxPerSp: stShotScale}}
}
