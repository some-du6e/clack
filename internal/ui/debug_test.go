package ui

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/layout"
	"github.com/some-du6e/clack/internal/tracerec"
	"github.com/some-du6e/clack/internal/ui/composer"
	xtrace "golang.org/x/exp/trace"
)

func TestDiagnosticsText(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	in := diagInfo{
		version:  "v0.9.0-alpha.19",
		started:  now.Add(-90 * time.Minute),
		logDir:   filepath.Join(home, "Library", "Logs", "Clack"),
		realtime: true,
		patched:  []string{"ClientPrimaryView", "RenderedViewContents"},
		route:    Route("search?q=quarterly numbers").logString(),
		plugins:  "slick: chat-tabs (running); taut: none",
		log:      []string{"2026/11/08 11:59:00 ui: first line", "2026/11/08 11:59:59 rtm: dial ?token=xoxc-LEAKED: refused"},
	}
	got := in.text(now)
	for _, want := range []string{
		"Clack diagnostics\n", "version: v0.9.0-alpha.19\n", "os: ", "running for: 1h30m0s\n",
		"log file: ~" + string(filepath.Separator) + filepath.Join("Library", "Logs", "Clack", "clack.log") + "\n",
		"live updates: on\n", "page: search?…\n",
		"plugins: slick: chat-tabs (running); taut: none\n",
		"patched components: ClientPrimaryView, RenderedViewContents\n",
		"last 2 log lines:\n2026/11/08 11:59:00 ui: first line\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	for _, leak := range []string{"LEAKED", "quarterly", home + string(filepath.Separator)} {
		if strings.Contains(got, leak) {
			t.Errorf("%q in the diagnostics:\n%s", leak, got)
		}
	}
	empty := diagInfo{}.text(now)
	if !strings.Contains(empty, "version: dev\n") || !strings.Contains(empty, "plugins: none\n") || !strings.Contains(empty, "patched components: none\n") {
		t.Errorf("no plugins, no log:\n%s", empty)
	}
	if pluginStates(nil, nil) != "slick: none; taut: none" || runningPlugins(nil, nil) != "slick: none; taut: none" {
		t.Errorf("no plugin systems: %q / %q", pluginStates(nil, nil), runningPlugins(nil, nil))
	}
}

// lockedBuf is a log output read while the log goroutine writes.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// The missed-frame line: written at the first stand-in, then at most once
// per focusLogEvery, with the counts, the route (no search query) and the
// patch state.
func TestMissedFrameLogLine(t *testing.T) {
	var out lockedBuf
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&out)
	log.SetFlags(0)
	defer func() { log.SetOutput(prevOut); log.SetFlags(prevFlags) }()

	lines := func(want int) []string {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			var ls []string
			for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
				if strings.HasPrefix(l, "ui: missed frames") {
					ls = append(ls, l)
				}
			}
			if len(ls) >= want || time.Now().After(deadline) {
				return ls
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	composer.TakeFocusStats() // what earlier tests' frames counted
	a := &App{}
	t0 := time.Unix(1_800_000_000, 0)
	frame := func(at time.Time) { a.logMissedFrames(layout.Context{Now: at}) }

	frame(t0) // nothing missed: no line
	a.missedFrameLog.standIn("c/C1/", true)
	a.missedFrameLog.standIn("c/C1/", false)
	frame(t0.Add(time.Millisecond))
	ls := lines(1)
	if len(ls) != 1 {
		t.Fatalf("first stand-ins: %d lines\n%s", len(ls), out.String())
	}
	for _, want := range []string{"body missing from 2 frame(s)", "kept its focus in 1)", "route c/C1/", "patched ClientPrimaryView=false RenderedViewContents=false", "plugins running: slick: none; taut: none"} {
		if !strings.Contains(ls[0], want) {
			t.Errorf("no %q in %q", want, ls[0])
		}
	}
	a.missedFrameLog.standIn("search?q=private words", false)
	frame(t0.Add(2 * time.Second)) // rate-limited
	a.missedFrameLog.standIn("search?q=private words", false)
	frame(t0.Add(5 * time.Second))
	time.Sleep(50 * time.Millisecond)
	if ls := lines(1); len(ls) != 1 {
		t.Fatalf("a second line within %v: %q", focusLogEvery, ls)
	}
	frame(t0.Add(11 * time.Second))
	ls = lines(2)
	if len(ls) != 2 || !strings.Contains(ls[1], "body missing from 2 frame(s)") || !strings.Contains(ls[1], "route search?…") || strings.Contains(out.String(), "private") {
		t.Fatalf("after %v: %q", focusLogEvery, ls)
	}
	frame(t0.Add(30 * time.Second)) // nothing new: no line
	time.Sleep(50 * time.Millisecond)
	if ls := lines(2); len(ls) != 2 {
		t.Errorf("a line with nothing missed: %q", ls)
	}
}

// traceStats parses a trace the flight recorder wrote, as go tool trace
// would, and counts what's in it.
type traceStats struct {
	events      int
	transitions int  // goroutine and proc state changes
	stw         int  // stop-the-world ranges
	gc          int  // GC mark phases
	unread      bool // a newer trace format than x/exp's reader reads (Go 1.25 and newer)
}

func readTrace(t *testing.T, path string) traceStats {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var minor int
	if len(b) < 16 {
		t.Fatalf("%s has %d bytes: not a trace", path, len(b))
	}
	if _, err := fmt.Sscanf(string(bytes.TrimRight(b[:16], "\x00")), "go 1.%d trace", &minor); err != nil {
		t.Fatalf("%s starts %q: not a trace", path, b[:16])
	}
	if minor > 23 {
		t.Logf("flightrec: %s is a go 1.%d trace, newer than x/exp/trace's reader reads: not parsed", filepath.Base(path), minor)
		return traceStats{unread: true}
	}
	rd, err := xtrace.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("%s isn't a trace: %v", path, err)
	}
	var st traceStats
	for {
		ev, err := rd.ReadEvent()
		if err == io.EOF {
			return st
		}
		if err != nil {
			t.Fatalf("%s: event %d: %v", path, st.events, err)
		}
		st.events++
		switch ev.Kind() {
		case xtrace.EventStateTransition:
			st.transitions++
		case xtrace.EventRangeBegin, xtrace.EventRangeActive:
			switch n := ev.Range().Name; {
			case strings.HasPrefix(n, "stop-the-world"):
				st.stw++
			case n == "GC concurrent mark phase":
				st.gc++
			}
		}
	}
}

// recWatchdog is a watchdog writing into a temporary config directory
// with the flight recorder on; traces receives each trace's path.
func recWatchdog(t *testing.T, gap time.Duration) (wd *watchdog, traces chan string) {
	t.Helper()
	wd = newWatchdog(t.TempDir(), time.Now())
	wd.traceGap = gap
	on := true
	<-wd.startRecorder(&on)
	rec := wd.rec.Load()
	if rec == nil {
		t.Fatal("the flight recorder didn't start")
	}
	traces = make(chan string, 8)
	rec.written = func(p string) { traces <- p }
	t.Cleanup(wd.stop)
	return wd, traces
}

func waitTrace(t *testing.T, traces chan string, what string) string {
	t.Helper()
	select {
	case p := <-traces:
		return p
	case <-time.After(30 * time.Second):
		t.Fatalf("no trace for %s", what)
		return ""
	}
}

func TestDebug(t *testing.T) {
	t.Run("FlightRecorderSlowTask", testFlightRecorderSlowTask)
	t.Run("FlightRecorderFreezeReport", testFlightRecorderFreezeReport)
	t.Run("FlightRecorderPrune", testFlightRecorderPrune)
	t.Run("SlowPacer", testSlowPacer)
	t.Run("FlightRecorderStuckQuit", testFlightRecorderStuckQuit)
	t.Run("FlightRecorderWanted", testFlightRecorderWanted)
	t.Run("WatchdogSlowCaptureCooldown", testWatchdogSlowCaptureCooldown)
	t.Run("WatchdogSecondSnapshot", testWatchdogSecondSnapshot)
	t.Run("WatchdogPrune", testWatchdogPrune)
	t.Run("WatchdogPruneClockBack", testWatchdogPruneClockBack)
}

// A UI-goroutine task of slowTrace or more writes the recorder's window
// next to the freeze reports, as a trace go tool trace reads (parsed here
// with the same reader); a collection during the task is in it, with its
// stop-the-world. Another slow task inside traceGap writes nothing; one
// after it does. A fast task never does.
func testFlightRecorderSlowTask(t *testing.T) {
	wd, traces := recWatchdog(t, 3*time.Second)
	slow := func() {
		wd.begin(&stageEvent)
		wd.next(&stageLayout)
		runtime.GC() // a collection while the frame waits: what the trace is for
		time.Sleep(slowTrace + 30*time.Millisecond)
		wd.next(&stageSubmit)
		wd.end()
	}
	wd.begin(&stageLayout)
	wd.end() // fast: nothing
	slow()
	first := time.Now()
	p := waitTrace(t, traces, "a slow task")
	slow() // inside the gap
	select {
	case p := <-traces:
		t.Fatalf("a second trace inside traceGap: %s", p)
	case <-time.After(500 * time.Millisecond):
	}
	if time.Since(first) > 2*time.Second {
		t.Logf("flightrec: the first trace took %v to write: the gap check above may have come too late", time.Since(first))
	}
	if dir, name := filepath.Split(p); filepath.Clean(dir) != wd.dir || !strings.HasPrefix(name, "slow-") || !strings.HasSuffix(name, ".trace") {
		t.Errorf("trace written to %s, want %s/slow-<time>.trace", p, wd.dir)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	st := readTrace(t, p)
	t.Logf("flightrec: %s (%s): %.1f MB, %d events, %d state transitions, %d stop-the-world ranges, %d GC mark phases", filepath.Base(p), tracerec.Impl, float64(fi.Size())/1e6, st.events, st.transitions, st.stw, st.gc)
	if !st.unread && (st.transitions == 0 || st.stw == 0 || st.gc == 0) {
		t.Errorf("the trace lacks goroutine transitions, the collection or its stop-the-world: %+v", st)
	}
	time.Sleep(time.Until(first.Add(3*time.Second + 100*time.Millisecond))) // past the gap
	slow()
	if p2 := waitTrace(t, traces, "a slow task after the gap"); p2 == p {
		t.Errorf("the second trace overwrote the first: %s", p2)
	}
}

// A freeze report gets a trace of the seconds before it, written as the
// report is (so it holds the freeze's start), named like the report and
// named in it.
func testFlightRecorderFreezeReport(t *testing.T) {
	wd, traces := recWatchdog(t, time.Hour)
	wd.after, wd.second = 300*time.Millisecond, time.Hour
	reports := make(chan string, 2)
	wd.written = func(p string) { reports <- p }
	go wd.run()
	wd.begin(&stageLayout)
	var report string
	select {
	case report = <-reports:
	case <-time.After(10 * time.Second):
		t.Fatal("no freeze report")
	}
	p := waitTrace(t, traces, "the freeze report")
	if want := strings.TrimSuffix(report, ".txt") + ".trace"; p != want {
		t.Errorf("the report's trace is %s, want %s", p, want)
	}
	if st := readTrace(t, p); !st.unread && st.transitions == 0 {
		t.Errorf("the freeze trace has no goroutine transitions: %+v", st)
	}
	b, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	if name := filepath.Base(p); !strings.Contains(string(b), "Execution trace of the 5s up to this report") || !strings.Contains(string(b), "go tool trace "+name) {
		t.Errorf("the report doesn't name its trace %s:\n%.2000s", name, b)
	}
	wd.end()
}

// Each kind of trace has its own budget: slow-frame traces never push out
// a freeze's, however many come after it. Freeze traces go by age and
// their own budget too, and with their report: one whose report the
// reports' pruning deleted goes (at the next trace or report). Reports and
// other files are left alone.
func testFlightRecorderPrune(t *testing.T) {
	dir := t.TempDir()
	mk := func(name string, size int, age time.Duration) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		mt := time.Now().Add(-age)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	names := func() string {
		ents, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range ents {
			got = append(got, e.Name())
		}
		return strings.Join(got, " ")
	}
	mk("slow-20261101-100000.000.trace", 100, 8*24*time.Hour) // too old
	mk("slow-20261116-100000.000.trace", 6<<10, 3*time.Hour)  // past the slow budget beside the two newer
	mk("slow-20261116-120000.000.trace", 3<<10, time.Hour)
	mk("slow-20261116-130000.000.trace", 3<<10, 0) // just written
	// freeze traces, older than every slow one: a shared budget would have
	// let the slow ones push these out
	mk("freeze-20261116-110000.000.trace", 4<<10, 2*time.Hour)
	mk("freeze-20261116-110000.000.txt", 50<<10, 2*time.Hour)
	mk("freeze-20261116-090000.000.trace", 4<<10, 4*time.Hour)
	mk("freeze-20261116-090000.000.txt", 50<<10, 4*time.Hour)
	mk("freeze-20261116-080000.000.trace", 4<<10, 5*time.Hour) // past the freeze budget beside the two newer
	mk("freeze-20261116-080000.000.txt", 50<<10, 5*time.Hour)
	mk("freeze-20261116-120000.000.trace", 1<<10, 30*time.Minute) // within the budget, but its report is gone
	mk("notes.txt", 100, 30*24*time.Hour)
	r := &flightRecorder{dir: dir, keepAge: traceKeepAge, slowMax: 10 << 10, freezeMax: 10 << 10}
	r.prune("slow-20261116-130000.000.trace")
	want := "freeze-20261116-080000.000.txt freeze-20261116-090000.000.trace freeze-20261116-090000.000.txt freeze-20261116-110000.000.trace freeze-20261116-110000.000.txt notes.txt slow-20261116-120000.000.trace slow-20261116-130000.000.trace"
	if g := names(); g != want {
		t.Errorf("after pruning the traces:\n got %s\nwant %s", g, want)
	}

	// the reports' pruning takes a report's trace with it
	wd := newWatchdog(t.TempDir(), time.Now())
	wd.dir = dir
	mk("freeze-20261108-100000.000.txt", 100, 8*24*time.Hour) // too old
	mk("freeze-20261108-100000.000.trace", 100, 8*time.Hour)  // its trace, recent
	mk("freeze-20261116-140000.000.txt", 100, 0)              // the report just written
	wd.prune(filepath.Join(dir, "freeze-20261116-140000.000.txt"))
	if g := names(); strings.Contains(g, "20261108") || !strings.Contains(g, "freeze-20261116-140000.000.txt") || !strings.Contains(g, "freeze-20261116-110000.000.trace") {
		t.Errorf("after pruning the reports: %s", g)
	}
}

// The pacer writes the first slow task of a run of them, then after 1, 2,
// 4, … gaps up to its maximum, and starts over after a quiet spell.
func testSlowPacer(t *testing.T) {
	p := slowPacer{base: time.Minute, max: 8 * time.Minute, quiet: 10 * time.Minute}
	t0 := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		at   time.Duration
		want bool
	}{
		{0, true},
		{30 * time.Second, false},
		{time.Minute, true}, // the gap is 2 min now
		{2 * time.Minute, false},
		{3 * time.Minute, true},  // 4 min
		{6 * time.Minute, false}, // turned down, but a slow task: the run goes on
		{7 * time.Minute, true},  // 8 min (the most)
		{15 * time.Minute, true},
		{22 * time.Minute, false},
		{23 * time.Minute, true},
		{34 * time.Minute, true}, // 11 min without a slow task: a new run, 1 min
		{35 * time.Minute, true},
		{36 * time.Minute, false},
	} {
		if got := p.allow(t0.Add(c.at)); got != c.want {
			t.Fatalf("a slow task at +%v: %v, want %v (gap %v)", c.at, got, c.want, p.gap)
		}
	}
}

// stuckWindow is a tracer that doesn't come back from WriteTo, or from
// Stop, until release closes: x/exp's recorder on Go 1.26 and newer
// (internal/tracerec's package comment).
type stuckWindow struct {
	release               chan struct{}
	writing               chan struct{} // closes when WriteTo begins
	once                  sync.Once
	stuckWrite, stuckStop bool
}

func (w *stuckWindow) Start() error { return nil }

func (w *stuckWindow) Stop() {
	if w.stuckStop {
		<-w.release
	}
}

func (w *stuckWindow) WriteTo(io.Writer) (int64, error) {
	w.once.Do(func() { close(w.writing) })
	if w.stuckWrite {
		<-w.release
	}
	return 0, nil
}

// Quitting never waits long on the recorder: with its tracer stuck in a
// trace being written, or in Stop, the watchdog's stop (the window's
// DestroyEvent calls it on the UI goroutine) returns after stopWait.
func testFlightRecorderStuckQuit(t *testing.T) {
	for _, c := range []struct {
		name        string
		write, stop bool
	}{
		{"a trace being written", true, false},
		{"the tracer's Stop", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := &stuckWindow{release: make(chan struct{}), writing: make(chan struct{}), stuckWrite: c.write, stuckStop: c.stop}
			old := newTraceWindow
			newTraceWindow = func(time.Duration, uint64) tracerec.Recorder { return w }
			defer func() { newTraceWindow = old }()
			wd := newWatchdog(t.TempDir(), time.Now())
			on := true
			<-wd.startRecorder(&on)
			rec := wd.rec.Load()
			if rec == nil {
				t.Fatal("the recorder didn't start")
			}
			if c.write {
				wd.begin(&stageLayout)
				time.Sleep(slowTrace + 20*time.Millisecond)
				wd.end()
				select {
				case <-w.writing:
				case <-time.After(10 * time.Second):
					t.Fatal("no trace began to be written")
				}
			}
			t0 := time.Now()
			stopped := make(chan struct{})
			go func() {
				wd.stop()
				close(stopped)
			}()
			select {
			case <-stopped:
			case <-time.After(stopWait + 10*time.Second):
				t.Fatalf("the watchdog's stop still waits on the stuck recorder after %v", time.Since(t0))
			}
			if d := time.Since(t0); d > stopWait+2*time.Second {
				t.Errorf("stop took %v with the recorder stuck (bound %v)", d, stopWait)
			}
			// let the stuck goroutines go, and finish with the directory
			close(w.release)
			select {
			case <-rec.done:
			case <-time.After(10 * time.Second):
				t.Fatal("the recorder's goroutine didn't end once its tracer came back")
			}
		})
	}
}

// The recorder is off unless asked for (flightRecorderDefault: tracing
// every cgo call slowed each frame by ~17 ms on a Mac):
// CLACK_FLIGHT_RECORDER=0 turns it off and =1 on, over ui.json's
// "flight_recorder", which counts only when set.
func testFlightRecorderWanted(t *testing.T) {
	on, off := true, false
	for _, c := range []struct {
		env  string
		pref *bool
		want bool
	}{
		{"", nil, false},
		{"", &off, false},
		{"", &on, true},
		{"1", &off, true},
		{"yes", nil, true},
		{"0", &on, false},
		{"off", nil, false},
	} {
		t.Setenv("CLACK_FLIGHT_RECORDER", c.env)
		if got := flightRecorderWanted(c.pref); got != c.want {
			pref := "unset"
			if c.pref != nil {
				pref = fmt.Sprint(*c.pref)
			}
			t.Errorf("CLACK_FLIGHT_RECORDER=%q, ui.json %s: %v, want %v", c.env, pref, got, c.want)
		}
	}
	// a watchdog without reports (no config directory) never starts one
	wd := newWatchdog("", time.Now())
	t.Setenv("CLACK_FLIGHT_RECORDER", "1")
	<-wd.startRecorder(&on)
	if wd.rec.Load() != nil {
		wd.stop()
		t.Error("a recorder started with nowhere to write")
	}
}

func testWatchdogSlowCaptureCooldown(t *testing.T) {
	w := &watchdog{stackRetry: time.Now().Add(time.Minute)}
	s := w.snapshot("follow-up")
	if !strings.Contains(s, "stacks: skipped") || !strings.Contains(s, "Go runtime: heap") || strings.Contains(s, "stacks: asked") {
		t.Fatal("cooldown should preserve metrics without another stack dump")
	}
}

// A task still stuck at the second mark gets a second snapshot in its
// report. The second snapshot keeps runtime metrics without another dump.
func testWatchdogSecondSnapshot(t *testing.T) {
	home := t.TempDir()
	wd := newWatchdog(home, time.Now())
	wd.after, wd.second = 300*time.Millisecond, 900*time.Millisecond
	got := make(chan string, 4)
	wd.written = func(p string) { got <- p }
	go wd.run()
	defer wd.stop()
	wd.begin(&stageLayout)
	var path string
	select {
	case path = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("no report for a task stuck past the limit")
	}
	read := func() string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(read(), "a second snapshot"); {
		if time.Now().After(deadline) {
			t.Fatalf("no second snapshot for a task stuck past %v:\n%.3000s", wd.second, read())
		}
		time.Sleep(50 * time.Millisecond)
	}
	wd.next(&stageSubmit)
	time.Sleep(600 * time.Millisecond)
	wd.end()
	time.Sleep(600 * time.Millisecond)
	s := read()
	for _, want := range []string{
		"Go runtime: heap",
		"waiting for every goroutine to stop, for a GC: ",
		"waiting for every goroutine to stop, for anything else",
		"JS runtimes",
		"stacks: asked for at ",
		"Still blocked after ",
		"responsive again",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("report lacks %q:\n%.3000s", want, s)
		}
	}
	if n := strings.Count(s, "Go runtime: heap"); n != 2 {
		t.Errorf("%d runtime snapshots, want 2", n)
	}
	if n := strings.Count(s, "stacks: asked for at "); n != 1 || !strings.Contains(s, "stacks: skipped") {
		t.Errorf("%d stack dumps, want one dump and one cooldown skip", n)
	}
	if n := strings.Count(s, "a second snapshot"); n != 1 {
		t.Errorf("%d second snapshots, want 1", n)
	}
}

// pruneDir is a watchdog with a 10 KiB budget and its reports directory;
// mk writes a report of size bytes last modified age ago and returns its
// path, names lists the directory.
func pruneDir(t *testing.T) (wd *watchdog, mk func(name string, size int, age time.Duration) string, names func() string) {
	home := t.TempDir()
	wd = newWatchdog(home, time.Now())
	wd.keepMax = 10 << 10
	dir := filepath.Join(home, "freeze-reports")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	mk = func(name string, size int, age time.Duration) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, bytes.Repeat([]byte("x"), size), 0o600); err != nil {
			t.Fatal(err)
		}
		mt := time.Now().Add(-age)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
		return p
	}
	names = func() string {
		ents, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range ents {
			out = append(out, e.Name())
		}
		return strings.Join(out, " ")
	}
	return wd, mk, names
}

// Reports are kept by age and by total size, not by count; the report just
// written always stays, and files that aren't reports are left alone.
func testWatchdogPrune(t *testing.T) {
	wd, mk, names := pruneDir(t)
	// twelve small reports from the last hour all stay (the old limit was
	// ten); one from last week goes
	for i := 0; i < 12; i++ {
		mk(fmt.Sprintf("freeze-20261115-1000%02d.000.txt", i), 100, time.Hour-time.Duration(i)*time.Minute)
	}
	mk("freeze-20261107-100000.000.txt", 100, 8*24*time.Hour)
	mk("notes.txt", 100, 30*24*time.Hour)
	wd.prune("")
	got := names()
	if n := strings.Count(got, "freeze-20261115-"); n != 12 {
		t.Errorf("%d recent reports kept, want 12: %s", n, got)
	}
	if strings.Contains(got, "freeze-20261107-") {
		t.Errorf("a report older than %v kept: %s", wd.keepAge, got)
	}
	if !strings.Contains(got, "notes.txt") {
		t.Errorf("a file that isn't a report was deleted: %s", got)
	}
	// a 9 KiB report: with a 10 KiB budget, the ten newest small ones fit
	// beside it and the two oldest go
	wd.prune(mk("freeze-20261115-110000.000.txt", 9<<10, 0))
	got = names()
	if n := strings.Count(got, "freeze-20261115-1000"); n != 10 {
		t.Errorf("%d small reports beside the big one, want 10: %s", n, got)
	}
	for _, gone := range []string{"freeze-20261115-100000.000.txt", "freeze-20261115-100001.000.txt"} {
		if strings.Contains(got, gone) {
			t.Errorf("%s (among the oldest) kept past the size budget: %s", gone, got)
		}
	}
	// the report just written stays even when it alone is over the budget
	wd.prune(mk("freeze-20261115-120000.000.txt", 11<<10, 0))
	got = names()
	if !strings.Contains(got, "freeze-20261115-120000.000.txt") || strings.Contains(got, "freeze-20261115-110000") {
		t.Errorf("after an over-budget report: %s", got)
	}
}

// A report's name is local wall time, which can go back; the report just
// written is never the one pruned for it.
func testWatchdogPruneClockBack(t *testing.T) {
	// DST fall-back: at 01:59 the clock goes back to 01:00, so the report
	// written at the second 01:30 has an older name than the one from the
	// first 01:50. It is the newer one (by modification time) and stays;
	// within the 10 KiB budget the older one goes.
	wd, mk, names := pruneDir(t)
	mk("freeze-20261101-015000.000.txt", 6<<10, 40*time.Minute)
	wd.prune(mk("freeze-20261101-013000.000.txt", 6<<10, 0))
	if got := names(); got != "freeze-20261101-013000.000.txt" {
		t.Errorf("after a DST fall-back: %s, want only the report just written", got)
	}

	// a clock set back four hours: the report just written is dated before
	// the one written before the step, and still stays
	wd, mk, names = pruneDir(t)
	mk("freeze-20261115-130000.000.txt", 6<<10, 0)
	wd.prune(mk("freeze-20261115-090000.000.txt", 6<<10, 4*time.Hour))
	if got := names(); !strings.Contains(got, "freeze-20261115-090000.000.txt") {
		t.Errorf("after a clock step back: %s lacks the report just written", got)
	}
}
