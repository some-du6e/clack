// SPDX-License-Identifier: Unlicense OR MIT

package ops

// StatesFrom has o number the states it saves from id+1 (Clack patch 72).
func StatesFrom(o *Ops, id uint32) { o.nextStateID = id }
