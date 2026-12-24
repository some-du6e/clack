package messages

import (
	"testing"

	"github.com/some-du6e/clack/internal/core"
)

// A plugin's view that only drops the subtype draws differently
// (BringBackSlackbot on a custom response), so the row must take it.
func TestSameViewComparesSubtype(t *testing.T) {
	src := core.Message{User: "USLACKBOT", Subtype: core.SubtypeSlackbotResponse, Text: "a synthetic custom response"}
	view := src
	view.Subtype = ""
	if sameView(&src, &view) {
		t.Error("a view without the source's subtype counts as the same")
	}
}
