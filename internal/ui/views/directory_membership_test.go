package views

import "testing"

func TestDirectoryRemovalSupersedesVerification(t *testing.T) {
	d := &Directories{member: map[string]bool{"C": true}, opSeq: map[string]int{"C": 1}}
	d.applyMembership(dirMemberNote{id: "C", ev: true})
	d.applyMembership(dirMemberNote{id: "C", member: true, seq: 1})
	if d.member["C"] {
		t.Fatal("old verification restored removed channel membership")
	}
	d.applyMembership(dirMemberNote{id: "C", member: true, seq: d.opSeq["C"]})
	if !d.member["C"] {
		t.Fatal("fresh verification ignored")
	}
}
