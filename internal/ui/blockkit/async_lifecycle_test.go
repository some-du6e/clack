package blockkit

import (
	"testing"

	"github.com/some-du6e/clack/internal/core"
)

func TestModalSubmissionLifecycle(t *testing.T) {
	e := newBKEnv(t, false, false)
	s := newStack(e.h, &core.View{ID: "root"})
	root := s.beginSubmit()
	s.update(nil)
	if !s.busy {
		t.Fatal("empty update interrupted submission")
	}
	s.push(&core.View{ID: "child"})
	if s.finishSubmit(root) {
		t.Fatal("accepted root reply after push")
	}
	first := s.beginSubmit()
	s.update(&core.View{ID: "child", Hash: "new"})
	second := s.beginSubmit()
	if s.finishSubmit(first) || !s.busy {
		t.Fatal("old reply interrupted resubmission")
	}
	s.update(&core.View{ID: "root", Hash: "background"})
	if !s.finishSubmit(second) {
		t.Fatal("background update interrupted child submission")
	}
	pending := s.beginSubmit()
	s.close()
	if s.finishSubmit(pending) {
		t.Fatal("accepted reply after close")
	}
}

func TestSelectQueryResetAndDismiss(t *testing.T) {
	m := &selectMenu{w: &ew{o: &Surface{}, e: &Element{Type: "external_select"}, open: true}, busy: true, errMsg: "previous query failed", items: []item{{label: "old"}}}
	m.refresh()
	if m.busy || m.errMsg != "" || len(m.items) != 0 {
		t.Fatal("short query retained previous search state")
	}
	gen := m.gen.Load()
	m.Dismiss()
	if m.gen.Load() == gen || m.w.open {
		t.Fatal("dismiss left search active")
	}
}
