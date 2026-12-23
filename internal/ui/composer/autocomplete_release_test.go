package composer

import "testing"

// A closed popup holds no copy of core's users and conversations; the next
// trigger reads them again.
func TestAutocompleteReleasesSnapshotWhenClosed(t *testing.T) {
	app, _ := acSlackApp(t)
	ac := newAutocomplete(&slickHost{app: app}, tChGen)
	t.Cleanup(ac.Close)
	update := func(text string) {
		d := acDocOf(text)
		ac.Update(d, d.Len())
	}
	update("@al")
	if len(ac.known) == 0 {
		t.Fatal("no users read for an @ token")
	}
	update("hello")
	if ac.known != nil || ac.convs != nil || ac.dmUsers != nil || ac.items != nil {
		t.Errorf("closed popup still holds %d users, %d conversations, %d rows", len(ac.known), len(ac.convs), len(ac.items))
	}
	update("@al")
	if len(ac.known) == 0 {
		t.Error("the users weren't read again on the next trigger")
	}
	ac.Close()
	if ac.known != nil {
		t.Error("Close kept the users")
	}
}
