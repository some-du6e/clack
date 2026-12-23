//go:build !stockgio

package theme

import (
	"gioui.org/op"
	"gioui.org/op/clip"
)

// PathBytes is roughly the memory an outline Shape or EmboldenedShape
// made holds (Gio patch 16, PathSpec.Size): the shaped-word and
// emboldened-run caches budget with it.
func PathBytes(p clip.PathSpec, glyphs int) int { return p.Size() }

// opsBytes is roughly the memory the ops list o holds.
func opsBytes(o *op.Ops) int { return o.Internal.Size() }
