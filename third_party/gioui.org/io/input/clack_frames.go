// SPDX-License-Identifier: Unlicense OR MIT

package input

import "sync/atomic"

// Clack patch 76 (CLACK_PATCHES.md §76).
var clackFrames atomic.Uint64

// ClackFrames counts the frames the program's routers ended: what is laid out
// between two ends has the same count.
func ClackFrames() uint64 { return clackFrames.Load() }
