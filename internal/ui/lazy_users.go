package ui

import (
	"sync"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/ui/richview"
)

// The members a message mentions are fetched when a view draws the
// mention, as Slack's MemberSlug reads its member through getMemberById
// on render (core/lazy_users.go): richview's MemberRead reads the store
// for every mention it draws, asking for a missing member, draws
// BaseMissingMember's bar until it is known (never its id), and lays the
// text out again once the name arrives. A message slug's label is read
// the same way (SlugRead: the linked message and its sender, each asked
// for when the store lacks it, as MessageMention's
// getMessageSlugAttributes reads them on render).

var memberReadOwner struct {
	mu sync.Mutex
	c  *core.App
}

// installMemberRead points richview's mentions at c's store.
func installMemberRead(c *core.App) {
	if c == nil {
		return
	}
	memberReadOwner.mu.Lock()
	defer memberReadOwner.mu.Unlock()
	memberReadOwner.c = c
	richview.SetMemberRead(func(id string) (string, richview.MemberMiss) {
		u, ok := c.S.User(id) // getMemberById: a miss is asked for, a hit is an access
		switch {
		case ok:
			// MemberSlug's name: the real name under forceRealNames
			// (shouldDisplayRealNamesInMentions), else getMemberMentionName
			return core.MentionName(u, c.RealNamesInMentions()), richview.MemberLoaded
		case !core.LooksLikeMemberID(id):
			// getMemberById makes any other id a non-existent member at
			// once, which MemberSlug draws as "@id": the parsed text
			return "", richview.MemberLoaded
		case c.MissingMember(id) == core.MemberNonExistent:
			return "", richview.MemberGone // BaseMissingMember "non-existent"
		}
		return "", richview.MemberLoading // the unknown stub until "names"
	})
	// a group mention's highlight, read as it draws (UserGroup's
	// isUserInGroup): usergroups.membership answers after messages convert
	richview.SetGroupMember(c.S.InUsergroup)
	// and a group the store can't name yet, or at all: MissingUserGroup's
	// bar instead of its id (core/resolve_groups.go)
	richview.SetGroupMiss(func(id string) richview.MemberMiss {
		switch unknown, gone := c.S.UsergroupMiss(id); {
		case unknown:
			return richview.MemberLoading
		case gone:
			return richview.MemberGone
		}
		return richview.MemberLoaded
	})
	// message slugs read their label as they draw, asking for the linked
	// message and its sender (core/msg_slug.go)
	richview.SetSlugRead(func(ch, ts string) (string, bool, int, bool) { return c.MessageSlugLabel(ch, ts, true) })
	richview.SetMemberPeek(func(id string) (string, richview.MemberMiss) {
		u, ok := c.S.RawUser(id) // getRawMemberById: no access, nothing asked for
		switch {
		case ok && u != nil:
			return core.MentionName(u, c.RealNamesInMentions()), richview.MemberLoaded
		case !core.LooksLikeMemberID(id):
			return "", richview.MemberLoaded
		case c.MissingMember(id) == core.MemberNonExistent:
			return "", richview.MemberGone
		}
		return "", richview.MemberLoading
	})
}

// uninstallMemberRead removes the hook if c's backend installed it last.
func uninstallMemberRead(c *core.App) {
	memberReadOwner.mu.Lock()
	defer memberReadOwner.mu.Unlock()
	if memberReadOwner.c == c {
		memberReadOwner.c = nil
		richview.SetMemberRead(nil)
		richview.SetMemberPeek(nil)
		richview.SetSlugRead(nil)
		richview.SetGroupMember(nil)
		richview.SetGroupMiss(nil)
	}
}
