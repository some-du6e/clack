// SPDX-License-Identifier: Unlicense OR MIT

package ops

// StatesFrom has o number the states it saves from id+1 (Clack patch 72).
func StatesFrom(o *Ops, id uint32) { o.nextStateID = id }

// Version counts o's Resets: the same Ops at the same version, and with the
// same end (PCFor), holds what it held (Clack patch 77).
func Version(o *Ops) uint32 { return o.version }
