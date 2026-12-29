//go:build darwin && cgo

package ui

import "gioui.org/app/cocoatest"

func init() {
	hotMove = func(x, y float64) { onMain(func() { cocoatest.PostMoved(realWindowView.Load(), x, y) }) }
	hotKey = func() { onMain(func() { cocoatest.PostKey(realWindowView.Load(), cocoatest.KeyA, 0) }) }
}
