package app

import "time"

// ProbeStage (a throwaway probe) hears how long each step of a window's
// frame took, on the goroutine that ran it.
var ProbeStage func(stage string, d time.Duration)

func probeStage(s string, t0 time.Time) {
	if f := ProbeStage; f != nil {
		f(s, time.Since(t0))
	}
}
