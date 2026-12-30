package desktop

import (
	"slices"
	"testing"
)

func TestOpenArgs(t *testing.T) {
	got := openArgs("/tmp/Clack Blood.app", []string{"CLACK_GO_BIN=/Applications/Clack.app/Contents/MacOS/clack", "CLACK_GO_PID=42"})
	want := []string{
		"-n",
		"--env", "CLACK_GO_BIN=/Applications/Clack.app/Contents/MacOS/clack",
		"--env", "CLACK_GO_PID=42",
		"/tmp/Clack Blood.app",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("openArgs() = %q, want %q", got, want)
	}
}
