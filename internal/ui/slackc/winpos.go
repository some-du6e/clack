//go:build !stockgio

package slackc

import (
	"image"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op/clip"
)

// MarkOrigin registers tag on a 1px area at the current op origin, where
// WindowPos finds it in the next frame. It takes no input from what is
// under it.
func MarkOrigin(gtx layout.Context, tag event.Tag) {
	defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	defer clip.Rect{Max: image.Pt(1, 1)}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, tag)
}

// WindowPos is where MarkOrigin put tag in the last frame, in window px:
// the router knows every area's transform, so this holds before the
// pointer has been anywhere near it. False on a tag's first frame, and
// in a measure pass.
//
// A frame that moves tag asks for another at once, which sees where it
// went: what the caller places by it is never left behind. A caller that
// draws nothing by it uses WindowPosSettled.
func WindowPos(gtx layout.Context, tag event.Tag) (image.Point, bool) {
	full, _, ok := gtx.Source.FollowArea(tag)
	return fromFrame(gtx, full, ok)
}

// settleAfter is how long after a move WindowPosSettled's callers hear
// where it ended.
const settleAfter = 50 * time.Millisecond

// WindowPosSettled is WindowPos for a caller that only keeps the position
// for later (a rect JS may read, a click's anchor). Moved, tag asks for a
// frame settleAfter from now instead of the very next one: a list that
// scrolls moves every patched row in every frame, and each of those frames
// asked for one more, with nothing new to show.
func WindowPosSettled(gtx layout.Context, tag event.Tag) (image.Point, bool) {
	full, _, ok := gtx.Source.FollowAreaBy(tag, now(gtx).Add(settleAfter))
	return fromFrame(gtx, full, ok)
}

// windowPosNow is WindowPos asking for no frame.
func windowPosNow(gtx layout.Context, tag event.Tag) (image.Point, bool) {
	full, _, ok := gtx.Source.AreaBounds(tag)
	return fromFrame(gtx, full, ok)
}

func fromFrame(gtx layout.Context, full image.Rectangle, ok bool) (image.Point, bool) {
	if !ok {
		return image.Point{}, false
	}
	// the router's areas include what the window draws above the frame
	// (Gio's own title bar); the frame's own origin mark says how much
	if root, _, ok := gtx.Source.AreaBounds(&curClock.orgTag); ok {
		return full.Min.Sub(root.Min), true
	}
	return full.Min, true
}
