//go:build darwin && cgo

package ui

import "gioui.org/app/cocoatest"

// Carbon's key codes on a US layout.
var appCodes = map[rune]int{'a': 0, 's': 1, 'd': 2, 'f': 3, 'h': 4, 'g': 5, 'z': 6, 'x': 7, 'c': 8, 'v': 9, 'b': 11, 'q': 12, 'w': 13, 'e': 14, 'r': 15, 'y': 16, 't': 17,
	'o': 31, 'u': 32, 'i': 34, 'p': 35, 'l': 37, 'j': 38, 'k': 40, 'n': 45, 'm': 46, ' ': 49, '\b': 51}

func init() {
	appType = func(r rune) { onMain(func() { cocoatest.PostKey(realWindowView.Load(), appCodes[r], 0) }) }
}
