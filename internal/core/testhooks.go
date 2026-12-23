package core

import "time"

// SetBootRetryTimers sets the backoff of boot's unanswered reads and returns
// the undo: for test hosts. Call it before Boot.
func SetBootRetryTimers(base, limit time.Duration) (restore func()) {
	b, c := bootRetryBase, bootRetryCap
	bootRetryBase, bootRetryCap = base, limit
	return func() { bootRetryBase, bootRetryCap = b, c }
}

// SetNetworkWatch replaces what the network watcher (online.go) reads and how
// often, and returns the undo: for test hosts, which play the machine's
// network themselves. Call it before the first App starts its watcher.
func SetNetworkWatch(online func() bool, fingerprint func() string, poll, throttle time.Duration) (restore func()) {
	o, f, p, t := clientOnlineProbe, networkFingerprint, clientOnlinePoll, clientOfflineThrottle
	clientOnlineProbe, networkFingerprint, clientOnlinePoll, clientOfflineThrottle = online, fingerprint, poll, throttle
	return func() {
		clientOnlineProbe, networkFingerprint, clientOnlinePoll, clientOfflineThrottle = o, f, p, t
	}
}
