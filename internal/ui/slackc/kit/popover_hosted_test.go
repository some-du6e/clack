package kit

// An overlay opened from inside a plugin Popover is over it: ThreadJump's
// "Jump to date" calendar was drawn with the app's overlays, under the
// Popover's deferred layer, whose outside-click catcher took the press on
// a day and closed the panel before onDateChange. Synthetic data only.

import (
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/some-du6e/clack/internal/ui/slackc"
)

const (
	hostedClose = 51
	hostedDate  = 52
)

func (e *popEnv) click(x, y float32) {
	p := f32.Pt(x, y)
	at := time.Duration(e.now.UnixNano())
	e.r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p, Time: at},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p, Time: at + time.Millisecond},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p, Time: at + 2*time.Millisecond},
	)
	e.frames(4)
}

// openCalendar draws a Popover holding a DatePickerTrigger, clicks its
// button, and returns the env and where 10 March 2026 is in the calendar
// (under the button: 24px padding, 48px title, 30px weekdays, 43×41 cells).
func openCalendar(t *testing.T) (*popEnv, float32, float32) {
	t.Helper()
	e := newPopEnv(t)
	log := &popRects{callLog: e.log, rects: map[int64][4]float32{}}
	slackc.SetBridge(log)
	e.tree(`[{"t":"@","n":"Popover","k":2,"p":{"isOpen":true,"position":"bottom-left",` +
		`"targetBounds":{"x":40,"y":20,"width":36,"height":36},"onClose":{"$fn":51}},"c":[` +
		`{"t":"@","n":"DatePickerTrigger","k":7,"p":{"selectedDate":"2026-03-15","onDateChange":{"$fn":52}},"c":[` +
		`{"t":"@","n":"Button","k":8,"p":{"type":"outline","size":"small"},"c":[{"t":"#","v":"Jump to date"}]}]}]}]`)
	e.frames(5)
	b := log.rects[8]
	if b[2] == 0 {
		t.Fatalf("no button rect: %v", log.rects)
	}
	e.click(b[0]+b[2]/2, b[1]+b[3]/2)
	if calls := e.log.take(); len(calls) != 0 {
		t.Fatalf("opening the calendar called %v", calls)
	}
	return e, b[0] + 24 + 2*43 + 21, b[1] + b[3] + 4 + 102 + 41 + 20
}

func TestPopoverDatePickerPick(t *testing.T) {
	e, x, y := openCalendar(t)
	e.click(x, y)
	calls := e.log.take()
	picked, closed := false, false
	for _, fn := range calls {
		picked = picked || fn == hostedDate
		closed = closed || fn == hostedClose
	}
	if !picked || closed {
		t.Errorf("a click on a day called %v, want onDateChange and no onClose", calls)
	}
}

// A press outside the calendar, or Escape, closes the calendar alone: the
// next one is the Popover's.
func TestPopoverDatePickerCloses(t *testing.T) {
	for name, dismiss := range map[string]func(*popEnv){
		"outside click": func(e *popEnv) { e.click(780, 580) },
		"Escape":        func(e *popEnv) { e.key(key.NameEscape, 0) },
	} {
		t.Run(name, func(t *testing.T) {
			e, x, y := openCalendar(t)
			dismiss(e)
			if calls := e.log.take(); len(calls) != 0 {
				t.Fatalf("closing the calendar called %v", calls)
			}
			e.click(x, y) // where the day was: outside the Popover's content now
			if !e.called(hostedClose) {
				t.Error("the click after it didn't reach the Popover")
			}
		})
	}
}
