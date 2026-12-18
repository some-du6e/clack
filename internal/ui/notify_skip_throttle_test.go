package ui

import (
	"slices"
	"testing"
	"time"
)

// The notification tests read each decision's line: they see every one.
func init() { noteSkipCap = 0 }

func TestNoteSkipThrottle(t *testing.T) {
	old := noteSkipCap
	noteSkipCap = 2
	noteSkipMu.Lock()
	noteSkipStart = time.Time{}
	clear(noteSkipSeen)
	noteSkipMu.Unlock()
	t.Cleanup(func() { noteSkipCap = old })

	t0 := time.Unix(1_800_000_000, 0)
	var got []bool
	for i := range 4 {
		got = append(got, noteSkipThrottled("9", t0.Add(time.Duration(i)*time.Second)))
	}
	if want := []bool{false, false, true, true}; !slices.Equal(got, want) {
		t.Fatalf("throttled = %v, want %v", got, want)
	}
	if noteSkipThrottled("6", t0.Add(5*time.Second)) {
		t.Fatal("another reason has its own cap")
	}
	noteSkipMu.Lock()
	s := noteSkipSummaryLocked()
	noteSkipMu.Unlock()
	if s != "notify: skipped 2 more in 1m0s (9: 2)" {
		t.Fatalf("summary = %q", s)
	}
	if noteSkipThrottled("9", t0.Add(noteSkipWindow)) {
		t.Fatal("a new minute logs again")
	}
}
