package taut

import (
	"encoding/json"
	"testing"
)

// A member patch that only renames must not shrink the large pictures to
// image_72; one that swaps the picture must not leave the old face behind.
func TestMemberFieldsAvatars(t *testing.T) {
	for _, c := range []struct {
		name, profile   string
		want72, want192 string
		want512         string
	}{
		{"rename only", `{"image_72":"a72","image_192":"a192","image_512":"a512"}`, "a72", "a192", "a512"},
		{"no large sizes", `{"image_72":"a72"}`, "a72", "a192", "a512"},
		{"swaps every size", `{"image_72":"b72","image_192":"b192","image_512":"b512"}`, "b72", "b192", "b512"},
		{"swaps image_72 only", `{"image_72":"b72","image_192":"a192","image_512":"a512"}`, "b72", "b72", "b72"},
		{"no picture", `{}`, "a72", "a192", "a512"},
	} {
		f := decodeMember(json.RawMessage(`{"id":"U0SYNTH","profile":` + c.profile + `}`))
		a, b, d := f.Avatars("a72", "a192", "a512")
		if a != c.want72 || b != c.want192 || d != c.want512 {
			t.Errorf("%s: %q %q %q, want %q %q %q", c.name, a, b, d, c.want72, c.want192, c.want512)
		}
	}
}
