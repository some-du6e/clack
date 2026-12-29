//go:build !stockgio

// Package keepmove has a mouse move that changes nothing on screen draw no
// frame (Gio patch 70, third_party/gioui.org/CLACK_PATCHES.md). Every
// handler that takes pointer.Move says, before the move is delivered,
// whether it would change anything it draws; when all of those under the
// pointer keep it, it waits for the next frame, whatever asks for that.
//
// A handler that asks for Move and doesn't call Moves gets a frame for every
// one, as in Gio: that is safe, and what it costs is the whole window laid
// out at each pixel the pointer crosses.
package keepmove

import (
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
)

// Keeper says whether pointer event e, in its own coordinates, changes
// nothing its handler draws. The event still comes, with the next frame.
// It runs between frames on the window's thread, the program waiting for
// its next event: it must be quick, and may read what the last frame left.
type Keeper interface {
	KeepMove(e pointer.Event) bool
}

// Moves has k answer for tag's moves until the next frame: call it in every
// frame, where the handler reads its events.
func Moves(gtx layout.Context, tag event.Tag, k Keeper) { gtx.Source.KeepMoves(tag, k) }
