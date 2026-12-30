//go:build stockgio

package keepmove

import (
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
)

// Stock Gio v0.10.3 draws a frame for every move a handler takes
// (keepmove.go; .github/scripts/gio-layer-fix.sh builds richview against
// it).

type Keeper interface {
	KeepMove(e pointer.Event) bool
}

func Moves(layout.Context, event.Tag, Keeper) {}
