package messages

import (
	"image"
	"time"

	"gioui.org/layout"
	"gioui.org/op"

	"github.com/some-du6e/clack/internal/ui/slackc"
)

// A conversation's rows ask JS for their plugins' output as they are first
// laid out: the patched components' trees (slackc), the messages slice's
// views (applyView) and what a channelHistory patch hides. Until it came
// they drew as unpatched, so opening a channel went skeleton, messages
// without plugins, messages with them. Slack renders patched components in
// one React commit and never shows the middle state. A channel list that
// just opened therefore lays its rows out (which mounts them in JS) under
// the skeleton until a layout has nothing outstanding, openHoldMax at most:
// with JS slow or stalled the rows then show unpatched, as before. Rows
// that come later (scrolled in, new messages) hold nothing, and with no
// plugin patching what the rows draw nothing is ever outstanding.

// openHoldMax bounds the hold, from the first layout of the list's
// messages. A JS round trip is ~35 ms, and a patched component inside
// another's tree takes one more. A var for the tests.
var openHoldMax = 250 * time.Millisecond

// openHold is a list's open hold.
type openHold struct {
	opening   bool      // the list opened, and its messages haven't shown yet
	held      bool      // the last layout drew the skeleton over its rows
	holdTil   time.Time // the hold's end (zero: no message laid out yet)
	viewWaits int       // rows this layout drew from their source, their view still out
	wasShown  bool      // the list has drawn before
	shownAt   time.Time // the last frame the list was drawn in (gtx.Now) …
	shownSeq  uint64    // … and slackc's count of it
}

// noteShown notes that the list draws in the frame at, and starts an open
// when it wasn't in the frame before. After adopt, which moves the hub's
// frames on. The hub counts only frames some list drew in; slackc's count
// also sees the list come back from a view without one (Activity).
func (s *listState) noteShown(at time.Time) {
	seq := slackc.FrameSeq()
	latest, before := s.hb.latestFrames()
	if !s.wasShown || !s.shownAt.Equal(latest) && !s.shownAt.Equal(before) || seq-s.shownSeq > 1 {
		s.opening, s.holdTil = !s.thread, time.Time{}
	}
	s.wasShown, s.shownAt, s.shownSeq = true, at, seq
}

// holdOpen reports whether the rows just laid out stay under the skeleton
// (held): the list is opening and some of them lack their plugins' output
// (trees: a patched component's first tree is out).
func (s *listState) holdOpen(gtx layout.Context, now time.Time, trees bool) bool {
	was := s.held
	first := s.opening && s.holdTil.IsZero()
	defer func() {
		if ProbeHold != nil && (first || was || s.held) {
			ProbeHold(first, s.held, trees, s.viewWaits, s.histOK, len(s.items), s.visible)
		}
	}()
	s.held = false
	if !s.opening {
		return false
	}
	if s.holdTil.IsZero() {
		s.holdTil = now.Add(openHoldMax)
	}
	if (trees || s.viewWaits > 0 || !s.histOK) && now.Before(s.holdTil) {
		s.held = true
		gtx.Execute(op.InvalidateCmd{At: s.holdTil}) // JS's answers ask for their own frames
		return true
	}
	if s.snap.loaded {
		s.opening = false
	}
	return false
}

// skeletonRows fills size with loading rows, from the bottom up.
func skeletonRows(gtx layout.Context, c *colors, size image.Point) {
	h := dp(gtx, 60)
	for i, y := 0, size.Y-h; y > -h; i, y = i+1, y-h {
		gg := gtx
		gg.Constraints = layout.Exact(image.Pt(size.X, h))
		at(gtx, 0, y, func(layout.Context) layout.Dimensions { return skeleton(gg, c, i) })
	}
}

// ProbeHold (a throwaway probe) hears each layout of a list that opens.
var ProbeHold func(first, held, trees bool, views int, hist bool, items int, vis [2]int)
