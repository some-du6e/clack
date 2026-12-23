package ui

import "testing"

func TestParseUpdateNotes(t *testing.T) {
	raw := "## Bug Fixes\n\n### Messages & Clipboard\n- **Copy message skips embeds:** Copies only message text.\n- Plain bullet without bold\n"
	got := parseUpdateNotes(raw)
	if len(got) != 4 {
		t.Fatalf("len(got) = %d, want 4: %+v", len(got), got)
	}
	if got[0].kind != updNoteH1 || got[0].text != "Bug Fixes" {
		t.Errorf("got[0] = %+v", got[0])
	}
	if got[1].kind != updNoteH2 || got[1].text != "Messages & Clipboard" {
		t.Errorf("got[1] = %+v", got[1])
	}
	if got[2].kind != updNoteBullet || got[2].lead != "Copy message skips embeds" || got[2].text != "Copies only message text." {
		t.Errorf("got[2] = %+v", got[2])
	}
	if got[3].kind != updNoteBullet || got[3].lead != "" || got[3].text != "Plain bullet without bold" {
		t.Errorf("got[3] = %+v", got[3])
	}
}
