package richview

import (
	"sync/atomic"

	"github.com/some-du6e/clack/internal/richtext"
)

// GroupMember is Slack's isUserInGroup as a user group mention renders
// (UserGroup, boot-shared fg3x): whether the viewer is in group id. A
// span's Self is what that was when its message was converted, and the
// membership answers after the first messages (and Activity's rows) are,
// so the layout asks for every group mention it draws and runs again once
// the answer changes. The ui root installs it; it must be cheap and never
// block.
type GroupMember func(id string) bool

var groupMember atomic.Pointer[GroupMember]

// SetGroupMember installs (or with nil removes) the membership read.
func SetGroupMember(f GroupMember) {
	if f == nil {
		groupMember.Store(nil)
		return
	}
	groupMember.Store(&f)
}

// groupUse is a user group mention a layout drew and whether it drew it
// as one of the viewer's groups.
type groupUse struct {
	id   string
	self bool
}

// groupSpan is sp with Self as the membership reads now, sp itself when
// that is what it says already (or nothing reads it). The use is recorded
// for groupsChanged. The doc's own span is never written: views share it.
func (l *lay) groupSpan(sp *richtext.Span) *richtext.Span {
	p := groupMember.Load()
	if p == nil || sp.Kind != richtext.Usergroup || sp.ID == "" {
		return sp
	}
	self := (*p)(sp.ID)
	l.d.groups = append(l.d.groups, groupUse{id: sp.ID, self: self})
	if self == sp.Self {
		return sp
	}
	cp := *sp
	cp.Self = self
	return &cp
}

// groupsChanged reports a group mention the last layout drew whose
// highlight the viewer's membership no longer matches.
func (v *View) groupsChanged() bool {
	p := groupMember.Load()
	if p == nil {
		return false
	}
	for _, u := range v.d.groups {
		if (*p)(u.id) != u.self {
			return true
		}
	}
	return false
}
