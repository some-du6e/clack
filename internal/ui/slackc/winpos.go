//go:build !stockgio

package slackc

import (
	"image"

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
func WindowPos(gtx layout.Context, tag event.Tag) (image.Point, bool) {
	full, _, ok := gtx.Source.FollowArea(tag) // asks for a frame when it moves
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
