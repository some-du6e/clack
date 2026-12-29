package popups

import "fmt"

// ProbeReady (a throwaway probe): the page has its results, or none came.
func (v *SearchView) ProbeReady() bool { return v.started && !v.loading }

// ProbeState is what the page holds.
func (v *SearchView) ProbeState() string {
	return fmt.Sprintf("%d results, %d cards, page %d of %d, err %q", v.total, len(v.cards), v.page, v.pages, v.err)
}
