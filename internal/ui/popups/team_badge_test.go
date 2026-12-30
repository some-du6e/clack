package popups

import "testing"

// getTeamInitials with limit 2.
func TestTeamInitials(t *testing.T) {
	for in, want := range map[string]string{
		"Partner Co": "PC", "synthetic": "S", "": "", "a-b c": "AB", "Example (Test) Org": "ET", "O'Neil Labs": "OL", "日本語": "日本",
	} {
		if got := teamInitials(in); got != want {
			t.Errorf("teamInitials(%q) = %q, want %q", in, got, want)
		}
	}
}
