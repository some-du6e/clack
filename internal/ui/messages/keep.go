package messages

import (
	"time"

	"gioui.org/layout"

	"github.com/some-du6e/clack/internal/ui/uipref"
)

// A channel's list drawn again from its last ops (the shell's kept panes)
// while the mouse is all that moves, elsewhere in the window.

// KeepMax is how long a list is drawn again without a layout. What its rows
// do by the clock (plugins' views read again, idle rows let go, pages loaded
// ahead, the read mark) is then never later than in a list laid out for a
// blinking caret.
const KeepMax = viewRefresh

// KeepKey is what a channel's list draws from that can change without its
// host hearing an Invalidate.
type KeepKey struct {
	s                 *listState
	m                 *model
	rev, users, views uint64
	pos               layout.Position
	day               int
	prefs             uint32
	activeTS          string
	preview           bool
}

// Keepable is the list's KeepKey; ok is false while it has to be laid out in
// every frame: the pointer or the keyboard is in it, something in it moves or
// waits for its next Layout, or a row draws what counts the frames it is laid
// out in (players, Block Kit).
func (v *ChannelView) Keepable(now time.Time) (k KeepKey, ok bool) {
	s := v.s
	if !s.laidOut || !s.snap.loaded || s.built != s.snap.rev || s.pointerIn || s.held || s.opening ||
		s.sel.active || s.sel.dragging || s.sel.focused || s.kb.on || s.kb.focusReq || s.kb.want != "" || s.tbHold.open != nil ||
		s.edit != nil || s.pendingJump != "" || s.place.key != "" || s.sendCID != "" || s.highlight != "" || s.findFlash != "" ||
		!s.pendingDate.IsZero() || len(s.snap.typing) > 0 || s.snap.loading || s.snap.older || s.snap.newer {
		return KeepKey{}, false
	}
	for i := s.visible[0]; i < s.visible[1] && i < len(s.items); i++ {
		switch it := s.items[i]; it.kind {
		case itIntro:
			return KeepKey{}, false // a DM's foreword may hold a name's recording
		case itMsg:
			r := s.rows[it.key]
			if r == nil || r.edit != nil || r.bk.el != nil || r.rv != nil && r.rv.HasMedia() {
				return KeepKey{}, false
			}
		}
	}
	y, mo, d := now.Date()
	k = KeepKey{s: s, m: s.m, users: s.hb.usersRev(), pos: s.list.Position, day: y*10000 + int(mo)*100 + d, prefs: uipref.Gen(),
		activeTS: activeThreadIn(v.h, s.ch, s.thread), preview: v.Preview}
	s.m.mu.Lock()
	k.rev = s.m.rev
	s.m.mu.Unlock()
	if k.rev != s.snap.rev || k.users+1 != s.rc.usersRev {
		return KeepKey{}, false // a change came while the last layout ran: what it drew is behind
	}
	if s.viewsOn {
		k.views = tautOf().ViewEpoch()
	}
	return k, true
}

// Redrawn says the list was drawn again in gtx's frame, with no Layout: it is
// on screen, with the members its rows read as they were laid out.
func (v *ChannelView) Redrawn(gtx layout.Context) {
	s := v.s
	lastHost = v.h
	shown(&lastChannel, s)
	s.adopt(gtx.Now)
	s.noteShown(gtx.Now)
	s.hb.noteKept(s.m, s.keptFrom)
	s.laidAt = gtx.Now
}
