package richview

import (
	"testing"
)

// TestActionsHiddenElements: an Actions block whose every element is
// hidden from the viewer (visible_to_user_ids; codeRes's viewer is U0)
// draws nothing but stays, as Slack's empty .p-actions_block does: its
// 8px bottom margin (the 8px above it came from its elements' own
// margins), so the next block sits 8px lower than without it. A hidden
// button among visible ones isn't drawn.
func TestActionsHiddenElements(t *testing.T) {
	st := newTestStyle()
	d := kitDoc(t, `[
		{"type":"section","text":{"type":"mrkdwn","text":"Alfa"}},
		{"type":"actions","block_id":"a","elements":[{"type":"button","action_id":"x","text":{"type":"plain_text","text":"Xray"},"visible_to_user_ids":["U2"]}]},
		{"type":"section","text":{"type":"mrkdwn","text":"Bravo"}},
		{"type":"actions","block_id":"b","elements":[
			{"type":"button","action_id":"y","text":{"type":"plain_text","text":"Yankee"},"visible_to_user_ids":["U2"]},
			{"type":"button","action_id":"z","text":{"type":"plain_text","text":"Zulu"}}]}
	]`)
	v := layoutAt(st, d, Options{}, 800)
	alfa, bravo := findFrag(t, &v.d, "Alfa"), findFrag(t, &v.d, "Bravo")
	// Alfa's 22px line and its section's 4px bottom margin, the empty
	// actions block's 8px bottom margin, Bravo's section's 8px top margin
	if got, want := bravo.top-alfa.top, 22+4+8+8; got != want {
		t.Errorf("Bravo %dpx under Alfa, want %d", got, want)
	}
	for _, s := range []string{"Xray", "Yankee"} {
		if hasFrag(&v.d, s) {
			t.Errorf("hidden button %q drawn", s)
		}
	}
	findFrag(t, &v.d, "Zulu")
}

// stoppedOpts are Options with StoppedLabel's label (by: the stopper's
// name), and editedStopped both labels' flags. The red-evidence commit
// replaces this file with a stub returning plain Options.
func stoppedOpts(by string) Options { return Options{Stopped: true, StoppedBy: by} }

func editedStoppedOpts() Options { return Options{Edited: true, Stopped: true} }

// StoppedLabel (J825) on an agent reply whose stream the person stopped:
// insertMessageLabelIntoBlocks puts "(stopped)" where "(edited)" goes
// (editedPlace), in c-message__stopped_label's 13px, the same colour; with a
// name it reads "(stopped by {name})"; a message showing "(edited)" shows
// that alone.

func TestAgentStoppedLabel(t *testing.T) {
	st := newTestStyle()
	v := layoutAt(st, doc(para(txt("Here is the start"))), stoppedOpts(""), 400)
	body, lbl := findFrag(t, &v.d, "start"), findFrag(t, &v.d, "(stopped)")
	if lbl.line != body.line || lbl.x <= body.x+body.w {
		t.Errorf("(stopped) not after the text on its line: %+v, text %+v", lbl, body)
	}
	if lbl.col != st.Palette.Edited || lbl.size != 13 {
		t.Errorf("(stopped) colour %v size %d, want the edited label's", lbl.col, lbl.size)
	}
	if string(v.d.plain) != "Here is the start" {
		t.Errorf("plain %q: the label takes no text", v.d.plain)
	}
	v = layoutAt(st, doc(para(txt("Here is the start"))), stoppedOpts("Ana"), 400)
	findFrag(t, &v.d, "(stopped by Ana)")
	v = layoutAt(st, doc(para(txt("Here is the start"))), editedStoppedOpts(), 400)
	findFrag(t, &v.d, "(edited)")
	if hasFrag(&v.d, "(stopped)") {
		t.Errorf("both labels drawn: Slack shows (edited) alone")
	}
}
