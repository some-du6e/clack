package core

import (
	"testing"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/slack"
)

// A call nothing answers is connection trouble at once while no socket is
// up, not only after three failed connects spanning 30 s; an answer, an
// error included, ends it.
func TestUnansweredCallIsConnectionTrouble(t *testing.T) {
	fs := bootFS(t)
	a := bootApp(t, fs)
	a.SetRealtime(true) // no socket until a boot
	if a.ConnectionTrouble() {
		t.Fatal("trouble before any call")
	}
	fs.SetFault("team.info", fakeslack.Fault{HangUp: true})
	if err := a.C.Call(bgCtx(), "team.info", nil, nil); err == nil {
		t.Fatal("the call was answered")
	}
	if !a.ConnectionTrouble() {
		t.Error("an unanswered call is no trouble")
	}
	fs.SetFault("team.info", fakeslack.Fault{Error: "fatal_error"})
	_ = a.C.Call(slack.NoBackoff(bgCtx()), "team.info", nil, nil)
	if a.ConnectionTrouble() {
		t.Error("an answered call left the trouble")
	}
}
