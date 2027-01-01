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

// GroupMiss is what the store has of group id as its mention renders
// (UserGroup's isUnknown and isNonExistent): MemberLoaded once it names the
// group. A mention converted before that holds the raw id, which Slack
// never draws. The ui root installs it; it must be cheap and never block.
type GroupMiss func(id string) MemberMiss

var groupMissRead atomic.Pointer[GroupMiss]

// SetGroupMiss installs (or with nil removes) the read.
func SetGroupMiss(f GroupMiss) {
	if f == nil {
		groupMissRead.Store(nil)
		return
	}
	groupMissRead.Store(&f)
}

// groupMissOf is how a user group mention that has only the group's id for
// its text stands; MemberLoaded for any other span.
func groupMissOf(sp *richtext.Span) MemberMiss {
	p := groupMissRead.Load()
	if p == nil || sp.Kind != richtext.Usergroup || sp.ID == "" || sp.Text != "@"+sp.ID {
		return MemberLoaded
	}
	return (*p)(sp.ID)
}

// groupBarWidth is the bar's width in dp: MissingUserGroup (boot-shared
// DuHD) passes size "random", one of MissingText's 80, 120 and 160 (Qo+v).
// The id picks it, so laying out again doesn't move the text.
func groupBarWidth(id string) int {
	n := 0
	for i := range len(id) {
		n = n*31 + int(id[i])
	}
	return [...]int{80, 120, 160}[uint(n)%3]
}

// groupUse is a user group mention a layout drew, whether it drew it as
// one of the viewer's groups, and what the store had of the group when the
// mention holds only its id (raw).
type groupUse struct {
	id   string
	self bool
	raw  bool
	miss MemberMiss
}

// groupSpan is sp with Self as the membership reads now, sp itself when
// that is what it says already (or nothing reads it). The use is recorded
// for groupsChanged. The doc's own span is never written: views share it.
func (l *lay) groupSpan(sp *richtext.Span) *richtext.Span {
	if sp.Kind != richtext.Usergroup || sp.ID == "" {
		return sp
	}
	use := groupUse{id: sp.ID, self: sp.Self, raw: sp.Text == "@"+sp.ID, miss: groupMissOf(sp)}
	if p := groupMember.Load(); p != nil {
		use.self = (*p)(sp.ID)
	}
	l.d.groups = append(l.d.groups, use)
	self := use.self
	if self == sp.Self {
		return sp
	}
	cp := *sp
	cp.Self = self
	return &cp
}

// groupsChanged reports a group mention the last layout drew whose
// highlight the viewer's membership no longer matches, or whose group the
// store has since named or found not to exist.
func (v *View) groupsChanged() bool {
	p, m := groupMember.Load(), groupMissRead.Load()
	for _, u := range v.d.groups {
		if p != nil && (*p)(u.id) != u.self || m != nil && u.raw && (*m)(u.id) != u.miss {
			return true
		}
	}
	return false
}
