package composer

import (
	"testing"
	"time"
	_ "time/tzdata"
)

func TestScheduleClockTimeAcrossDST(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, day := range []time.Time{
		time.Date(2026, time.March, 8, 0, 0, 0, 0, loc),
		time.Date(2026, time.November, 1, 0, 0, 0, 0, loc),
	} {
		for _, minutes := range []int{9 * 60, 23*60 + 45} {
			got := scheduleClockTime(day, minutes)
			if !sameDate(got, day) || minsOf(got) != minutes {
				t.Errorf("selected %s %02d:%02d, got %v", day.Format("2006-01-02"), minutes/60, minutes%60, got)
			}
		}
	}
}
