package slack

import "time"

// SetReconnectTimers sets RTM.Run's backoff (1 s doubling to 30 s, then
// 60 s) and returns the undo: for test hosts, which can't wait that long.
// Call it before Run.
func SetReconnectTimers(base, limit, long time.Duration) (restore func()) {
	b, c, l := rtmBackoffBase, rtmBackoffCap, rtmBackoffLong
	rtmBackoffBase, rtmBackoffCap, rtmBackoffLong = base, limit, long
	return func() { rtmBackoffBase, rtmBackoffCap, rtmBackoffLong = b, c, l }
}

// SetProbeTimeout sets how long Probe's ping has to be answered (5 s): for
// test hosts. Call it before Run.
func (r *RTM) SetProbeTimeout(d time.Duration) { r.probeTimeout = d }

// SetTroubleAfter sets how long connects must have kept failing before
// TroubleConnecting, once a connection has worked (30 s): for test hosts.
// Call it before Run.
func (r *RTM) SetTroubleAfter(d time.Duration) { r.troubleAfter = d }
