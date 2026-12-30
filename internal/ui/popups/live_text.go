package popups

import (
	"hash/fnv"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/richtext"
	"github.com/some-du6e/clack/internal/ui/richview"
)

// LiveText tells a surface that keeps parsed text (mrkdwn or Block Kit
// JSON) when to parse it again. A parse writes emoji images and channel,
// user group and member names into its spans, so one made before
// emoji.list or a lookup answered keeps ":shortcode:" and raw ids. Slack's
// components read those from the store on every render.
type LiveText struct {
	raw                  string
	known                bool
	emoji                bool
	users, chans, groups []string
	sig                  uint64
}

var (
	liveUserRe  = regexp.MustCompile(`(?:(?:<|\\u003c)@|"user_id"\s*:\s*")([UW][A-Z0-9]+)`)
	liveChanRe  = regexp.MustCompile(`(?:(?:<|\\u003c)#|"channel_id"\s*:\s*")([CGD][A-Z0-9]+)`)
	liveGroupRe = regexp.MustCompile(`(?:subteam\^|"usergroup_id"\s*:\s*")(S[A-Z0-9]+)`)
)

func liveIDs(re *regexp.Regexp, raw string) []string {
	var out []string
	for _, m := range re.FindAllStringSubmatch(raw, -1) {
		out = append(out, m[1])
	}
	return out
}

// Moved reports whether what raw names reads differently in a's store
// than at the last call. The first call for a raw only notes it: call it
// as the text is parsed.
func (l *LiveText) Moved(a *core.App, raw string) bool {
	if a == nil || a.S == nil {
		return false
	}
	fresh := !l.known || l.raw != raw
	if fresh {
		l.known, l.raw = true, raw
		l.emoji = strings.Contains(raw, ":")
		l.users, l.chans, l.groups = liveIDs(liveUserRe, raw), liveIDs(liveChanRe, raw), liveIDs(liveGroupRe, raw)
	}
	h := fnv.New64a()
	add := func(s string) { _, _ = io.WriteString(h, s); _, _ = h.Write([]byte{0}) }
	if l.emoji {
		add(strconv.FormatUint(a.EmojiVersion(), 10))
	}
	for _, id := range l.users {
		add(a.S.UserName(id))
	}
	for _, id := range l.chans {
		add(a.S.ChannelName(id))
		add(strconv.Itoa(int(a.S.ChannelAccess(id))))
	}
	for _, id := range l.groups {
		add(a.S.UsergroupName(id))
	}
	sig := h.Sum64()
	moved := !fresh && sig != l.sig
	l.sig = sig
	return moved
}

// Refresh gives v the document doc makes when raw's names or emoji moved.
// A parse that came out the same leaves v alone (its selection too): any
// emoji added to the workspace moves every text with a colon.
func (l *LiveText) Refresh(a *core.App, raw string, v *richview.View, doc func() richtext.Doc) bool {
	if !l.Moved(a, raw) || v == nil {
		return false
	}
	d := doc()
	if reflect.DeepEqual(d, v.Doc()) {
		return false
	}
	v.Set(d, v.Options())
	return true
}
