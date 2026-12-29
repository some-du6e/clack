package jsrt

import (
	"runtime"
	"time"
)

// ProbeSpan (a throwaway probe) hears how long a named piece of a task took,
// and the CPU time its thread had meanwhile (JS thread; "go:" calls and "gc"
// are inside the pieces around them).
var ProbeSpan func(name string, d, cpu time.Duration)

// ProbeCPU is the calling thread's CPU time.
var ProbeCPU = func() time.Duration { return 0 }

// ProbeMounts hears the JSON of each batch of mounts.
var ProbeMounts func(b []byte)

var probeHostNames = map[uint32]string{}

// ProbeStart times a piece: call what it returns at the end.
func ProbeStart(name string) func() {
	f := ProbeSpan
	if f == nil {
		return func() {}
	}
	runtime.LockOSThread()
	t, c := time.Now(), ProbeCPU()
	return func() {
		d, u := time.Since(t), ProbeCPU()-c
		runtime.UnlockOSThread()
		f(name, d, u)
	}
}
