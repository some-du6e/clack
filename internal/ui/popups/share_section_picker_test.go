package popups

import (
	"testing"

	"gioui.org/io/key"
)

func TestShareSectionQueuedPickerKeys(t *testing.T) {
	target := shareTarget{user: "U1"}
	m := &ShareSectionModal{chips: []*shareChip{{t: target}}, match: []shareTarget{target}}
	m.pickerKey(key.NameTab)
	m.pickerKey(key.NameTab)
	m.pickerKey(key.NameDownArrow)
	m.pickerKey(key.NameUpArrow)
	m.pickerKey(key.NameDeleteBackward)
	m.pickerKey(key.NameDeleteBackward)
	if len(m.chips) != 0 || len(m.match) != 0 {
		t.Fatal("queued navigation restored cleared picker state")
	}
}

func TestShareSectionClearingQueryDropsRemoteRecipients(t *testing.T) {
	m := &ShareSectionModal{query: "alice", remote: []shareTarget{{user: "U1", lower: "alice"}}}
	m.refilter(false)
	if len(m.match) != 0 || len(m.remote) != 0 {
		t.Fatal("old directory results still selectable with an empty query")
	}
}
