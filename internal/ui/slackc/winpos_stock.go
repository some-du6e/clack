//go:build stockgio

package slackc

import (
	"image"

	"gioui.org/io/event"
	"gioui.org/layout"
)

// Stock Gio v0.10.3 has no FollowArea or AreaBounds (Gio patches 53 and
// 57; .github/scripts/gio-layer-fix.sh builds richview, which imports
// slackc, against it).
func MarkOrigin(layout.Context, event.Tag) {}

func WindowPos(layout.Context, event.Tag) (image.Point, bool) { return image.Point{}, false }

func WindowPosSettled(layout.Context, event.Tag) (image.Point, bool) { return image.Point{}, false }

func windowPosNow(layout.Context, event.Tag) (image.Point, bool) { return image.Point{}, false }
