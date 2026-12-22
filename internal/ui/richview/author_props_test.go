package richview

import (
	"testing"

	"github.com/some-du6e/clack/internal/richtext"
)

// BetterBlock hides a blocked person's files by MessageFile's file.user.
func TestFilePropsNameTheUploader(t *testing.T) {
	if got := slackcFile(&richtext.File{ID: "F1", User: "UCARA0001"})["user"]; got != "UCARA0001" {
		t.Errorf("file.user = %v", got)
	}
}
