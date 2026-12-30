package popups

import (
	"encoding/json"
	"image"
	"image/draw"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/theme/pixeltest"
	"github.com/some-du6e/clack/internal/ui/uipref"
)

func testAvTimeOptions(t *testing.T) {
	ts := avTimes()
	if len(ts) != 48 || ts[0] != "00:00" || ts[17] != "08:30" || ts[47] != "23:30" {
		t.Fatalf("times %v…", ts[:3])
	}
	st := avStartOpts("09:00", true)
	if st[0] != avAllDay || len(st) != 49 {
		t.Errorf("start with None: %d %q", len(st), st[0])
	}
	if st := avStartOpts("09:15", false); len(st) != 49 || st[18] != "09:00" || st[19] != "09:15" || st[20] != "09:30" {
		t.Errorf("a non-interval start is inserted in order: %v", st[17:21])
	}
	// generic end options wrap past midnight (but never list 00:00 itself);
	// Midnight closes the later ones
	end := avEndOpts("09:00", "17:00", true)
	if end[0] != "09:30" || end[len(end)-1] != "08:30" {
		t.Errorf("wrapped: first %q last %q", end[0], end[len(end)-1])
	}
	mid := -1
	for i, v := range end {
		if v == avMidnight {
			mid = i
		}
		if v == "00:00" {
			t.Error("00:00 offered as an end")
		}
	}
	if mid != 29 { // 09:30 … 23:30 is 29 slots
		t.Errorf("Midnight at %d", mid)
	}
	if e := avEndOpts("09:00", "17:00", false); e[len(e)-1] != avMidnight {
		t.Errorf("custom days don't wrap: %q", e[len(e)-1])
	}
	if avBump("17:00") != "17:30" || avBump("23:30") != avMidnight || avBump("08:15") != "08:30" {
		t.Error("getBumpedEndTimeValue")
	}
	if avLabel(avAllDay) != "None" || avLabel(avMidnight) != "Midnight" || avLabel("08:30") != dtTimeLabel(8*60+30) || avLabel("") != "--:--" {
		t.Error("labels")
	}
	if avPad("8:00") != "08:00" || avPad("22:00") != "22:00" {
		t.Error("padStart")
	}
}

func testAvChangesWriteWhatSlackWrites(t *testing.T) {
	hr := avHours{Enabled: true, Days: "every_day", Start: "17:00", End: "9:00"}
	if got := hr.avSetDays("custom"); !reflect.DeepEqual(got, map[string]any{"dnd_days": "custom", "dnd_enabled": true}) {
		t.Errorf("days %v", got)
	}
	if got := hr.avSetFrom("08:00"); !reflect.DeepEqual(got, map[string]any{"dnd_end_hour": "08:00", "dnd_enabled": true}) {
		t.Errorf("from %v", got)
	}
	// a start at or after the end bumps the end to the next half hour
	if got := hr.avSetFrom("17:00"); !reflect.DeepEqual(got, map[string]any{"dnd_end_hour": "17:00", "dnd_start_hour": "17:30", "dnd_enabled": true}) {
		t.Errorf("bumped %v", got)
	}
	if hr.Start != "17:30" || hr.End != "17:00" {
		t.Errorf("state %q %q", hr.Start, hr.End)
	}
	if got := hr.avSetTo("22:00"); !reflect.DeepEqual(got, map[string]any{"dnd_start_hour": "22:00", "dnd_enabled": true}) {
		t.Errorf("to %v", got)
	}
	hr.Week[2] = avDay{Enabled: avPartial, Before: "09:00", After: "17:00"}
	if got := hr.avSetDayFrom(2, avAllDay); !reflect.DeepEqual(got, map[string]any{"dnd_enabled_wednesday": avAllDay, "dnd_enabled": true}) {
		t.Errorf("None %v", got)
	}
	if got := hr.avSetDayFrom(2, "18:00"); !reflect.DeepEqual(got, map[string]any{"dnd_before_wednesday": "18:00", "dnd_after_wednesday": "18:30",
		"dnd_enabled_wednesday": avPartial, "dnd_enabled": true}) {
		t.Errorf("day bumped %v", got)
	}
	if got := hr.avSetDayTo(6, "20:00"); !reflect.DeepEqual(got, map[string]any{"dnd_after_sunday": "20:00", "dnd_enabled_sunday": avPartial, "dnd_enabled": true}) {
		t.Errorf("sunday to %v", got)
	}
	// DND off shows every day, 12:00 AM to Midnight; a disabled day too
	off := avHours{Days: "weekdays", Start: "17:00", End: "09:00"}
	if off.shownDays() != "every_day" || off.shownFrom() != "00:00" || off.shownTo() != avMidnight {
		t.Errorf("off: %q %q %q", off.shownDays(), off.shownFrom(), off.shownTo())
	}
	off.Week[0].Enabled = avDisabled
	if b, a := off.dayShown(0); b != "00:00" || a != avMidnight {
		t.Errorf("disabled day %q %q", b, a)
	}
	// automatic statuses keep the object's other fields
	if got := avToggleShow(map[string]any{"emoji": ":telescope:", "show": true}, true); !reflect.DeepEqual(got, map[string]any{"emoji": ":telescope:", "show": false}) {
		t.Errorf("toggle %v", got)
	}
	if !(avHours{}).FocusShown() || (avHours{}).OutsideShown() {
		t.Error("defaults: focus shown, outside hidden")
	}
}

// The page reads Slack's prefs (JSON prefs as strings), and its writes go
// through users.prefs.set: several at once as prefs=JSON, one alone as
// name/value.
func testAvPageReadsAndWrites(t *testing.T) {
	h, fs := ccEnv(t)
	var mu sync.Mutex
	var sets []url.Values
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		switch method {
		case "users.prefs.get":
			return map[string]any{"ok": true, "prefs": map[string]any{
				"dnd_enabled": true, "dnd_days": "custom", "dnd_start_hour": "17:00", "dnd_end_hour": "09:00",
				"dnd_enabled_monday": "partial", "dnd_before_monday": "08:00", "dnd_after_monday": "16:30",
				"dnd_enabled_saturday": "all_day", "dnd_enabled_sunday": "disabled",
				"huddles_set_status": false, "focus_mode_status": `{"show":false,"emoji":":telescope:"}`,
			}}, true
		case "users.prefs.set":
			mu.Lock()
			sets = append(sets, f)
			mu.Unlock()
			return map[string]any{"ok": true}, true
		}
		return nil, false
	})
	pg := NewAvailabilityPage(h)
	var nav []string
	pg.SetSectionNav(func(id string) { nav = append(nav, id) })
	o := avPageOverlay{pg}
	ccUntil(t, o, "the prefs", func() bool { return pg.p.loaded })
	hr := pg.p.hr
	if hr.Days != "custom" || hr.Week[0] != (avDay{avPartial, "08:00", "16:30"}) || hr.Week[5].Enabled != avAllDay || hr.Week[6].Enabled != avDisabled {
		t.Fatalf("read %+v", hr)
	}
	if hr.Huddle || hr.FocusShown() || hr.OutsideShown() || hr.Focus["emoji"] != ":telescope:" {
		t.Errorf("automatic statuses %v %v %v", hr.Huddle, hr.Focus, hr.Outside)
	}
	pg.p.write(pg.p.hr.avSetDayTo(0, "18:00"))
	pg.p.setPref("focus_mode_status", avToggleShow(pg.p.hr.Focus, pg.p.hr.FocusShown()))
	ccUntil(t, o, "the writes", func() bool { mu.Lock(); defer mu.Unlock(); return len(sets) == 2 })
	mu.Lock()
	defer mu.Unlock()
	// the two writes run concurrently: tell them apart by shape
	multiF, single := sets[0], sets[1]
	if multiF.Get("prefs") == "" {
		multiF, single = single, multiF
	}
	var multi map[string]any
	if err := json.Unmarshal([]byte(multiF.Get("prefs")), &multi); err != nil {
		t.Fatalf("prefs %q", multiF.Get("prefs"))
	}
	if !reflect.DeepEqual(multi, map[string]any{"dnd_after_monday": "18:00", "dnd_enabled_monday": "partial", "dnd_enabled": true}) {
		t.Errorf("multi %v", multi)
	}
	if single.Get("name") != "focus_mode_status" || single.Get("value") != `{"emoji":":telescope:","show":true}` {
		t.Errorf("single %v", single)
	}
	// the VIPs link switches the dialog's section
	pg.p.toSection("vip")
	if len(nav) != 1 || nav[0] != "vip" {
		t.Errorf("nav %v", nav)
	}
}

// avPageOverlay lays the page out as an Overlay for ccUntil.
type avPageOverlay struct{ p *AvailabilityPage }

func (o avPageOverlay) Layout(gtx layout.Context) layout.Dimensions { return o.p.Layout(gtx) }
func (o avPageOverlay) Dismissed() bool                             { return false }
func (o avPageOverlay) Dismiss()                                    {}

// Working hours' times as Slack shows them: unpadded "H:MM" prefs pad to
// the options' "HH:MM" and read "8:00 AM" ("08:00" with time24); an unset
// hour shows BaseDndTimeSelect's "--:--" placeholder and adds no option
// (the fakeslack shots had "00000": padStart's padding of "", shown as a
// label and inserted as an option).
func testAvailabilityTimesShown(t *testing.T) {
	t.Cleanup(uipref.Reset)
	hr := avHours{Enabled: true, Days: "every_day", Start: "22:00", End: "8:00"}
	if f, to := hr.shownFrom(), hr.shownTo(); f != "08:00" || to != "22:00" || avLabel(f) != "8:00 AM" || avLabel(to) != "10:00 PM" {
		t.Errorf("8:00–22:00: %q %q, %q %q", f, to, avLabel(f), avLabel(to))
	}
	uipref.Set(store.Prefs{Time24: true})
	if got := avLabel(hr.shownFrom()); got != "08:00" {
		t.Errorf("time24: %q", got)
	}
	uipref.Reset()
	unset := avHours{Enabled: true, Days: "every_day"}
	from, to := unset.shownFrom(), unset.shownTo()
	if from != "" || to != "" || avLabel(from) != "--:--" || avLabel(to) != "--:--" {
		t.Errorf("unset: %q %q, %q %q", from, to, avLabel(from), avLabel(to))
	}
	for _, o := range append(avStartOpts(from, false), avEndOpts(from, to, true)...) {
		if _, ok := avParseHM(o); !ok {
			t.Errorf("unset hours added option %q", o)
		}
	}
	if b, a := (avHours{Enabled: true, Days: "custom"}).dayShown(2); b != "" || a != "" {
		t.Errorf("unset custom day %q %q", b, a)
	}
}

// Screenshots of the status modal (its Scheduled section; Out of office
// scheduled for tomorrow with its automatic reply) and of Availability's
// custom working days, through Gio's GPU renderer, against fakeslack.
// STATUS_SHOTS_DIR selects where they go (status-shots.yml).

const stShotScale = 2

// stShotEnv is epShotEnv's host (emoji from Slack's public CDN with
// CLACK_EMOJI_CDN) over a hookable fakeslack.
func stShotEnv(t *testing.T, dark bool) (*tzHost, *fakeslack.Server) {
	t.Helper()
	h, fs := ccEnv(t)
	e := epShotEnv(t, dark)
	h.th, h.im = e.th, e.im
	return h, fs
}

func stHookShots(fs *fakeslack.Server, days bool) {
	now := time.Now().Unix()
	fs.SetHook(func(method string, f url.Values) (any, bool) {
		switch method {
		case "users.customStatus.list":
			return map[string]any{"ok": true, "statuses": []map[string]any{
				{"id": "S1", "emoji": ":no_entry:", "text": "Out of office", "text_canonical": "Out of office", "duration": "custom",
					"date_scheduled": now + 26*3600, "date_expire": now + 74*3600},
				{"id": "S2", "emoji": ":airplane:", "text": "Flying to the hackathon", "duration": "custom",
					"date_scheduled": now + 3*3600, "date_expire": now + 5*3600},
			}}, true
		case "users.profile.get":
			return map[string]any{"ok": true, "profile": map[string]any{}}, true
		case "users.prefs.get":
			if !days {
				return nil, false
			}
			return map[string]any{"ok": true, "prefs": map[string]any{
				"dnd_enabled": true, "dnd_days": "custom", "dnd_start_hour": "17:00", "dnd_end_hour": "09:00",
				"dnd_enabled_monday": "partial", "dnd_before_monday": "08:00", "dnd_after_monday": "16:30",
				"dnd_enabled_tuesday": "partial", "dnd_before_tuesday": "09:00", "dnd_after_tuesday": "17:00",
				"dnd_enabled_wednesday": "partial", "dnd_before_wednesday": "09:00", "dnd_after_wednesday": "17:00",
				"dnd_enabled_thursday": "partial", "dnd_before_thursday": "09:00", "dnd_after_thursday": "17:00",
				"dnd_enabled_friday": "partial", "dnd_before_friday": "09:00", "dnd_after_friday": "13:00",
				"dnd_enabled_saturday": "all_day", "dnd_enabled_sunday": "disabled", "huddles_set_status": true,
			}}, true
		}
		return nil, false
	})
}

func stRender(t *testing.T, h *tzHost, win image.Point, draw func(gtx layout.Context)) *image.RGBA {
	t.Helper()
	var ops op.Ops
	frame := func() {
		ops.Reset()
		paint.FillShape(&ops, colorsOf(h.th).Bg, clip.Rect{Max: win}.Op())
		gtx := layout.Context{Ops: &ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: stShotScale, PxPerSp: stShotScale}, Constraints: layout.Exact(win)}
		draw(gtx)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		frame()
		Pump()
		time.Sleep(40 * time.Millisecond)
		if time.Now().After(deadline.Add(-8 * time.Second)) {
			break
		}
	}
	frame()
	return pixeltest.Render(t, win.X, win.Y, &ops)
}

func stCrop(img *image.RGBA, r image.Rectangle) *image.RGBA {
	r = r.Intersect(img.Bounds())
	out := image.NewRGBA(image.Rectangle{Max: r.Size()})
	draw.Draw(out, out.Bounds(), img, r.Min, draw.Src)
	return out
}

func TestStatusShots(t *testing.T) {
	dir := os.Getenv("STATUS_SHOTS_DIR")
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		t.Run("scheduled-"+mode, func(t *testing.T) {
			h, fs := stShotEnv(t, dark)
			stHookShots(fs, false)
			s := stShotStatus(t, h, false)
			win := image.Pt(1000*stShotScale, 760*stShotScale)
			img := stRender(t, h, win, func(gtx layout.Context) { s.modal.Layout(gtx) })
			epSaveShot(t, dir, "status-scheduled-"+mode, stCrop(img, s.modal.rect.Inset(-8*stShotScale)))
		})
		t.Run("ooo-later-"+mode, func(t *testing.T) {
			h, fs := stShotEnv(t, dark)
			stHookShots(fs, false)
			s := stShotStatus(t, h, true)
			win := image.Pt(1000*stShotScale, 900*stShotScale)
			img := stRender(t, h, win, func(gtx layout.Context) { s.modal.Layout(gtx) })
			epSaveShot(t, dir, "status-ooo-later-"+mode, stCrop(img, s.modal.rect.Inset(-8*stShotScale)))
		})
	}
}

// stShotStatus opens the modal over the hooked fakeslack; ooo picks Out of
// office starting tomorrow at 9:00 AM.
func stShotStatus(t *testing.T, h *tzHost, ooo bool) *actStatus {
	t.Helper()
	s := actNewStatusState(h, false)
	ccUntil(t, s.modal, "the scheduled list", func() bool { return len(s.sched) == 2 })
	if ooo {
		s.pickPreset("no_entry", "Out of office", actOOOCanonical, actDurCustom)
		start := time.Now().AddDate(0, 0, 1)
		start = time.Date(start.Year(), start.Month(), start.Day(), 9, 0, 0, 0, start.Location())
		end := start.AddDate(0, 0, 3).Add(8 * time.Hour)
		s.sDay.Day, s.sTime.Mins = dtDay(start), dtMins(start)
		s.eDay.Day, s.eTime.Mins = dtDay(end), dtMins(end)
		s.eDay.Min = s.sDay.Day
		s.rangeChanged()
	}
	return s
}

func TestAvailabilityCustomDaysShots(t *testing.T) {
	dir := os.Getenv("STATUS_SHOTS_DIR")
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		t.Run(mode, func(t *testing.T) {
			h, fs := stShotEnv(t, dark)
			stHookShots(fs, true)
			pg := NewAvailabilityPage(h)
			ccUntil(t, avPageOverlay{pg}, "the prefs", func() bool { return pg.p.loaded })
			win := image.Pt(560*stShotScale, 1020*stShotScale)
			img := stRender(t, h, win, func(gtx layout.Context) {
				defer op.Offset(image.Pt(16*stShotScale, 0)).Push(gtx.Ops).Pop()
				gtx.Constraints = layout.Exact(image.Pt(528*stShotScale, 1000*stShotScale))
				pg.Layout(gtx)
			})
			epSaveShot(t, dir, "availability-custom-days-"+mode, img)
			if pg.p.hr.Days != "custom" || strconv.Itoa(pg.p.hr.avNoneCount()) != "1" {
				t.Errorf("prefs %+v", pg.p.hr)
			}
		})
	}
}
