package blockkit

import "testing"

// .p-section_block__fields sits 12px under the section's text
// (:not(:first-child){margin-top:12px}), 0 in a modal view. Synthetic.
func TestSectionFieldsMarginLikeSlack(t *testing.T) {
	h, _ := visibleHost()
	text := map[string]any{"type": "mrkdwn", "text": "A section"}
	fields := []any{map[string]any{"type": "mrkdwn", "text": "a field"}}
	// what the fields add under the text
	added := func(typ string) int {
		_, with := kindSurface(t, h, typ, map[string]any{"type": "section", "text": text, "fields": fields})
		_, without := kindSurface(t, h, typ, map[string]any{"type": "section", "text": text})
		return with - without
	}
	if got := added("home") - added("modal"); got != 12 {
		t.Errorf("App Home's fields sit %dpx further under the text than a modal's, want 12", got)
	}
}
