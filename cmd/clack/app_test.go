package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"runtime/metrics"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/pointer"
)

func TestApp(t *testing.T) {
	t.Run("FreeOSLimiter", testFreeOSLimiter)
	t.Run("TrimMetricsExist", testTrimMetricsExist)
	t.Run("FreeOSLimiterWaitsForQuiet", testFreeOSLimiterWaitsForQuiet)
	t.Run("FreeOSLimiterSkipsWithoutQuiet", testFreeOSLimiterSkipsWithoutQuiet)
	t.Run("WaitQuietOnInput", testWaitQuietOnInput)
}

func TestDemoArgs(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
		rest []string
	}{
		{[]string{"demo"}, true, nil},
		{[]string{"demo", "--speed", "2"}, true, []string{"--speed", "2"}},
		{[]string{"--demo", "--reset"}, true, []string{"--reset"}},
		{[]string{"-dark", "-demo"}, true, []string{"-dark"}},
		{[]string{"-dark"}, false, nil},
		{[]string{"login", "demo"}, false, nil}, // "demo" as a workspace name
		{nil, false, nil},
	} {
		if got := wantsDemo(c.args); got != c.want {
			t.Errorf("wantsDemo(%q) = %v", c.args, got)
		}
		if c.want {
			if got := demoArgs(c.args); !reflect.DeepEqual(got, c.rest) {
				t.Errorf("demoArgs(%q) = %q, want %q", c.args, got, c.rest)
			}
		}
	}
}

// The demo's folder is never the real config, and --reset deletes only a
// folder the demo made.
func TestDemoDirSafety(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	t.Setenv("CLACK_HOME", real)
	t.Setenv("CLACK_DEMO_HOME", filepath.Join(root, "demo"))
	dir, err := demoDir()
	if err != nil || dir != filepath.Join(root, "demo") {
		t.Fatalf("demoDir %q %v", dir, err)
	}
	for _, bad := range []string{real, root, filepath.Dir(root)} {
		if err := checkDemoDir(bad); err == nil {
			t.Errorf("checkDemoDir(%s) allowed the real config (or a parent of it)", bad)
		}
	}
	// a folder holding credentials is refused, even with the marker
	creds := filepath.Join(root, "withcreds")
	os.MkdirAll(creds, 0o700)
	os.WriteFile(filepath.Join(creds, "creds.json"), []byte("{}"), 0o600)
	os.WriteFile(filepath.Join(creds, demoMarker), nil, 0o600)
	if err := resetDemoDir(creds); err == nil || !strings.Contains(err.Error(), "creds.json") {
		t.Errorf("reset of a folder with creds.json: %v", err)
	}
	if _, err := os.Stat(filepath.Join(creds, "creds.json")); err != nil {
		t.Fatal("reset deleted creds.json")
	}
	// no marker: not reset
	other := filepath.Join(root, "other")
	os.MkdirAll(other, 0o700)
	os.WriteFile(filepath.Join(other, "keep.txt"), []byte("x"), 0o600)
	if err := resetDemoDir(other); err == nil {
		t.Error("reset a folder without the demo's marker")
	}
	if _, err := os.Stat(filepath.Join(other, "keep.txt")); err != nil {
		t.Fatal("reset deleted an unmarked folder's files")
	}
	// the demo's own folder: made with a marker and a first ui.json, then reset
	if err := prepareDemoDir(dir); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "ui.json"))
	if err != nil || !strings.Contains(string(b), `"realtime":true`) {
		t.Fatalf("ui.json %q %v", b, err)
	}
	os.MkdirAll(filepath.Join(dir, "cache", "img"), 0o700)
	if err := prepareDemoDir(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "cache")); err == nil {
		t.Error("a start kept the last run's cache")
	}
	if err := resetDemoDir(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("reset left %s: %v", dir, err)
	}
	if err := resetDemoDir(dir); err != nil { // nothing to reset
		t.Errorf("reset of a missing folder: %v", err)
	}
}

// The body of `for e := range app.Events` runs inside the OS's open-URL
// callback on the main thread (macOS, Windows). Anything that waits for the
// main thread there, such as Window.Perform (a.Raise), deadlocks: Clack
// beachballed on 2026-11-08 when a browser handed it a sign-in link. So
// the body may only inspect the event and start goroutines.
func TestEventsLoopOnlyHandsOff(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		rs, ok := n.(*ast.RangeStmt)
		if !ok {
			return true
		}
		sel, ok := rs.X.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Events" {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); !ok || id.Name != "app" {
			return true
		}
		found = true
		ast.Inspect(rs.Body, func(m ast.Node) bool {
			switch x := m.(type) {
			case *ast.GoStmt:
				return false // a goroutine may do anything
			case *ast.FuncLit:
				return false // only reachable through a go statement (checked above) or unused
			case *ast.CallExpr:
				// u.URL.String() is a plain method on the event; anything else
				// could block the main thread.
				if s, ok := x.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "String" {
					return true
				}
				t.Errorf("%s: call in the app.Events loop body; hand it to a goroutine", fset.Position(x.Pos()))
			}
			return true
		})
		return false
	})
	if !found {
		t.Fatal("no `range app.Events` loop in main.go")
	}
}

// Forced collections are at least the gap apart: requests inside it
// coalesce into one run when it ends, and none is dropped.
func testFreeOSLimiter(t *testing.T) {
	var runs atomic.Int32
	l := &freeOSLimiter{gap: 300 * time.Millisecond, run: func() { runs.Add(1) }}
	l.request() // runs at once
	if n := runs.Load(); n != 1 {
		t.Fatalf("first request: %d runs", n)
	}
	l.request() // inside the gap: deferred
	l.request() // coalesced with it
	l.request()
	if n := runs.Load(); n != 1 {
		t.Fatalf("requests inside the gap ran at once: %d runs", n)
	}
	deadline := time.Now().Add(5 * time.Second)
	for runs.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runs.Load(); n != 2 {
		t.Fatalf("the deferred requests: %d runs, want 2", n)
	}
	time.Sleep(500 * time.Millisecond)
	if n := runs.Load(); n != 2 {
		t.Fatalf("coalesced requests ran %d times, want once", n-1)
	}
	l.request() // a gap after the deferred run: at once
	if n := runs.Load(); n != 3 {
		t.Fatalf("a request after the gap: %d runs, want 3", n)
	}
}

// The trim loop's metrics exist (a renamed metric would make it skip
// every check without a word).
func testTrimMetricsExist(t *testing.T) {
	s := trimSamples()
	metrics.Read(s)
	if !allUint64(s) {
		for _, x := range s {
			t.Logf("%s: kind %v", x.Name, x.Value.Kind())
		}
		t.Fatal("a trim metric is missing")
	}
}

// A collection waits for the window to be quiet; requests meanwhile don't
// start a second one beside it, and the last of them still gets one after
// it (at the gap's end).
func testFreeOSLimiterWaitsForQuiet(t *testing.T) {
	var runs atomic.Int32
	release := make(chan struct{})
	var waits atomic.Int32
	l := &freeOSLimiter{gap: 200 * time.Millisecond, run: func() { runs.Add(1) },
		quiet: func() bool {
			if waits.Add(1) == 1 {
				<-release // the first collection waits for a quiet window
			}
			return true
		}}
	go l.request()
	deadline := time.Now().Add(5 * time.Second)
	for waits.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	l.request() // while the first waits: no second collection now
	l.request()
	time.Sleep(300 * time.Millisecond)
	if n := runs.Load(); n != 0 {
		t.Fatalf("%d collections while the window was busy", n)
	}
	close(release)
	for runs.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runs.Load(); n != 2 {
		t.Fatalf("%d collections, want 2 (the waiting one, then one for the requests meanwhile)", n)
	}
	time.Sleep(400 * time.Millisecond)
	if n := runs.Load(); n != 2 {
		t.Fatalf("the requests made while it waited ran %d times, want once", n-1)
	}
}

// A collection that never found a pause is skipped, not forced at the
// deadline; the next request tries again.
func testFreeOSLimiterSkipsWithoutQuiet(t *testing.T) {
	var runs atomic.Int32
	quiet := atomic.Bool{}
	l := &freeOSLimiter{gap: time.Hour, run: func() { runs.Add(1) }, quiet: func() bool { return quiet.Load() }}
	l.request()
	if n := runs.Load(); n != 0 {
		t.Fatalf("%d collections without a pause", n)
	}
	quiet.Store(true)
	l.request() // the skipped one used no gap
	if n := runs.Load(); n != 1 {
		t.Fatalf("%d collections once quiet, want 1", n)
	}
}

// waitQuiet keys on input, not frames: it returns once input stops for
// quietFor, and at quietMax gives up (false) while input continues.
func testWaitQuietOnInput(t *testing.T) {
	defer func(f, m, b time.Duration) { quietFor, quietMax, quietBusy = f, m, b }(quietFor, quietMax, quietBusy)
	quietFor, quietMax, quietBusy = 300*time.Millisecond, 900*time.Millisecond, 150*time.Millisecond
	// input as a window gives it: events queued to a Gio router (Gio
	// patch 33 keeps the clock inputidle reads)
	give := func(r *input.Router) { r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse}) }

	var r1 input.Router
	give(&r1)
	t0 := time.Now()
	if !waitQuiet() {
		t.Fatal("no pause found after one input")
	}
	if d := time.Since(t0); d < 250*time.Millisecond {
		t.Fatalf("collected %v after input, before the pause (%v)", d, quietFor)
	}

	stop := make(chan struct{})
	give(&r1)   // the scrolling has begun before the request comes
	go func() { // and goes on the whole time
		var r2 input.Router
		for {
			select {
			case <-stop:
				return
			default:
				give(&r2)
				time.Sleep(2 * time.Millisecond)
			}
		}
	}()
	t0 = time.Now()
	ok := waitQuiet()
	close(stop)
	if ok {
		t.Fatal("collected during continuous input")
	}
	if d := time.Since(t0); d < 850*time.Millisecond || d > 4*time.Second {
		t.Fatalf("gave up after %v, want about %v", d, quietMax)
	}
}
