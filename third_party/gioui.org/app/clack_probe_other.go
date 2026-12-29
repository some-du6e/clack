//go:build !darwin || ios

package app

import "time"

// ProbeThreadCPU is darwin's.
func ProbeThreadCPU() time.Duration { return 0 }

// ProbeUsage is darwin's.
func ProbeUsage() (ins, cyc uint64) { return 0, 0 }
