//go:build stockgio

package theme

import (
	"gioui.org/op"
	"gioui.org/op/clip"
)

// Stock Gio v0.10.3 can't size a path (gio_patch16.go): about 1 KB a
// glyph, a Lato outline's.
func PathBytes(p clip.PathSpec, glyphs int) int { return glyphs << 10 }

// Stock Gio can't size a list: a label's clip, transform and fill.
func opsBytes(o *op.Ops) int { return 512 }
