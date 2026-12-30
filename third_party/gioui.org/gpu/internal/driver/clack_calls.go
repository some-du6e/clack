// SPDX-License-Identifier: Unlicense OR MIT

package driver

// Clack patch 36: what a frame costs the graphics API.

// CallCounter is a Device that counts the calls it makes into its
// graphics API: cgo calls into Metal, COM calls into Direct3D 11, calls
// into OpenGL. A call its state cache found unnecessary (the API already
// has that state) counts as skipped.
type CallCounter interface {
	ClackCalls() Calls
}

// Calls are a device's running counts. Crossings are the calls from Go
// into C (cgo) or the system (syscall) it took: Metal's render commands
// are batched into one per render pass (Clack patch 37); elsewhere each
// API call is one.
type Calls struct {
	API, Skipped, Crossings int64
	// Made are the buffers and textures the device allocated, Reused the
	// ones it made of released ones (Clack patch 73; Metal counts them).
	Made, Reused int64
	// Waits are the frames that stood still for the GPU to be through with
	// an earlier one (Clack patch 75; Metal counts them).
	Waits int64
}

// ClackFramesInFlight is how many frames the GPU may still be drawing when
// Metal's next one starts (Clack patch 75). Gio waited for the last one's
// every time: 0. Tests set it to compare, between frames.
var ClackFramesInFlight = 2

// ClackPool is a Device that keeps released buffers and textures for new
// ones (Clack patch 73); ClackTrim lets go of them.
type ClackPool interface{ ClackTrim() }

// ClackPoolResources has the Metal backend do that. Tests turn it off to
// compare; set it before the device is made.
var ClackPoolResources = true

// ClackBatchCommands makes the Metal backend record a render pass's
// commands and run them in one cgo call when the pass ends (Clack patch
// 37). Tests turn it off to compare; set it between frames.
var ClackBatchCommands = true

// ClackStateCache makes the Metal, Direct3D 11 and OpenGL backends leave
// out a call that sets state the API has already (Clack patch 37). Off,
// they make every call Gio made: the same draws in the same order, so a
// frame must come out the same either way, which tests check. The state
// is kept either way, so it can be set between any two frames.
var ClackStateCache = true
