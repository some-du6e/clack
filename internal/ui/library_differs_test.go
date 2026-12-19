package ui

import (
	"context"
	"strings"
	"testing"

	"github.com/some-du6e/clack/internal/pluginbench"
	"github.com/some-du6e/clack/internal/pluginlib"
)

// TestLibraryDifferingVersionsAsk: a plugin whose Taut and Slick versions
// don't do the same thing (pluginlib.DiffOf: Better Typing Indicator's
// Slick version has profile pictures, Taut's doesn't) gets no pick. The
// row says how they differ, Install opens the choice instead of
// installing, and the choice has no "(recommended)", each version saying
// what it has (Karim, 2026-12-18: "if its not the exact same thing it
// should say, hey taut has no pfps and slick has pfps which one do u
// want").
func TestLibraryDifferingVersionsAsk(t *testing.T) {
	a, _ := ttApp(t, t.TempDir())
	ix := &pluginlib.Index{Schema: 1, Plugins: []pluginlib.Entry{
		{System: pluginlib.Taut, ID: "BetterTypingIndicator", Name: "Better Typing Indicator", Category: "messageBox", File: pluginlib.File{SHA256: "t"}},
		{System: pluginlib.Slick, ID: "BetterTypingIndicator", Name: "Better Typing Indicator", Category: "people", File: pluginlib.File{SHA256: "s"}},
	}}
	v := newLibraryPage(a, nil)
	defer v.close()
	v.ix = ix
	v.bench = pluginbench.Load() // its pick (Taut's, the smaller bundle) mustn't decide
	v.hosts = func(sys string) (libraryHost, bool) {
		return libraryHost{
			installed: func(string) (string, string) { return "", "" },
			install:   func(ctx context.Context, e pluginlib.Entry, code, main []byte, update bool) error { return nil },
		}, true
	}
	gs := libraryGroups(libraryEntries(ix))
	if len(gs) != 1 || len(gs[0].Entries) != 2 {
		t.Fatalf("not one row of both versions: %+v", gs)
	}
	g := gs[0]
	if _, line := libFace(v, g); !strings.Contains(line, "differ") || !strings.Contains(line, "profile pictures") {
		t.Errorf("the row says %q, want how the versions differ", line)
	}
	act := v.action(g)
	if act.label != "Install" || act.do == nil {
		t.Fatalf("action %q (do %v)", act.label, act.do != nil)
	}
	act.do()
	for _, e := range g.Entries {
		if v.busy[libKey(e)] {
			t.Errorf("Install installed %s's version without asking", e.System)
		}
	}
	items := v.installMenu(v.installChoices(g))
	if len(items) != 3 {
		t.Fatalf("menu %+v", items)
	}
	for _, it := range items[1:] {
		if strings.Contains(it.Label, "recommended") {
			t.Errorf("recommends one of two different plugins: %+v", it)
		}
	}
	got := map[string]string{}
	for _, it := range items[1:] {
		got[it.Label] = it.Subtitle
	}
	if !strings.Contains(got["Taut"], "no profile pictures") || !strings.Contains(got["Slick"], "profile pictures") || strings.Contains(got["Slick"], "no profile") {
		t.Errorf("the choice doesn't say what each has: %+v", got)
	}
}
