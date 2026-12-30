// SPDX-License-Identifier: Unlicense OR MIT

package op

import "gioui.org/internal/ops"

// StatesFrom has o, just Reset, number the states its Defers save from id+1
// (Clack patch 72). The states of every Ops a frame calls share one table:
// ops of their own added to a window's need numbers the window's don't use,
// or a deferred tooltip of one is drawn at the other's place.
func (o *Ops) StatesFrom(id uint32) { ops.StatesFrom(&o.Internal, id) }
