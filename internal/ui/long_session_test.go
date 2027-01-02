package ui

// A long session's live heap (flake-check's long-session job): the whole
// client over internal/fakeslack with the Library's plugins on visits
// channels and threads, scrolls them and takes live messages, round after
// round. After each round, once slackc has swept the roots no longer drawn,
// it logs the live heap after a forced collection against the work done so
// far. It then reads a heap dump back for the plugin views slackc closed
// that are still in memory, and names what holds them (retain_test.go).
//
//	LONG_SESSION_LIBRARY  the `plugins` release's files (index.json + bundles)
//	LONG_SESSION_PLUGINS  system:id list, "taut:@default" as PERF_PLUGINS
//	LONG_SESSION_ROUNDS   rounds (default 12)
//	LONG_SESSION_OUT      a directory: heap.csv and the last heap profile
//
// It uses nothing newer than v0.1.0-alpha.204, so the job runs this same
// file on older trees. Synthetic data only; nothing reaches Slack.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/pluginlib"
	"github.com/some-du6e/clack/internal/ui/slackc"
)

func TestLongSessionHeap(t *testing.T) {
	dir := os.Getenv("LONG_SESSION_LIBRARY")
	if dir == "" {
		t.Skip("LONG_SESSION_LIBRARY not set: flake-check's long-session job downloads the Library and runs this")
	}
	rounds := 12
	if n, _ := strconv.Atoi(os.Getenv("LONG_SESSION_ROUNDS")); n > 0 {
		rounds = n
	}
	out := os.Getenv("LONG_SESSION_OUT")
	if out == "" {
		out = t.TempDir()
	}

	srv := httptest.NewServer(http.StripPrefix("/rel/", http.FileServer(http.Dir(dir))))
	t.Cleanup(srv.Close)
	t.Setenv("CLACK_PLUGIN_LIBRARY", srv.URL+"/rel/index.json")
	b, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ix pluginlib.Index
	if err := json.Unmarshal(b, &ix); err != nil {
		t.Fatal(err)
	}
	want := os.Getenv("LONG_SESSION_PLUGINS")
	if want == "" {
		want = "taut:@default,taut:WhoReacted,slick:MessageLogger"
	}

	size := perfPluginSize
	size.Channels, size.History = 80, 200
	fs, err := fakeslack.Start(size)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	e := benchStart(t, fs)
	e.waitReady()
	e.until("Taut and Slick", 60*time.Second, func() bool { return e.a.Taut() != nil && e.a.Slick() != nil })
	e.tt = e.a.Taut()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if _, err := e.tt.Import(ctx, synthTaut("BenchWarm", "Bench warm-up", "no-op", "other", false), ""); err != nil {
		t.Fatal(err)
	}
	if err := e.tt.SetEnabled(ctx, "BenchWarm", true); err != nil {
		t.Fatal(err)
	}
	// which roots slackc unmounted (calls.gone)
	slackc.SetBridge(countingBridge{e.tt.Bridge(), &e.calls})
	if _, err := e.a.pluginLib().Index(ctx, true); err != nil {
		t.Fatal(err)
	}
	page := newLibraryPage(e.a)
	running := 0
	for _, w := range strings.Split(want, ",") {
		sys, id, _ := strings.Cut(strings.TrimSpace(w), ":")
		for _, entry := range ix.For(sys) {
			if !(id == "@default" && entry.DefaultEnabled || entry.ID == id) {
				continue
			}
			if err := perfInstall(ctx, e, page, entry); err != nil {
				t.Logf("%s:%s: %v", sys, entry.ID, err)
				continue
			}
			running++
		}
	}
	if running == 0 {
		t.Fatalf("no plugin of %q runs", want)
	}
	// the env's copy of every tree is the test's memory, not the client's
	deliverTap = nil
	e.mu.Lock()
	e.trees, e.perRoot = map[uint64][]byte{}, nil
	e.mu.Unlock()
	e.settle(1500 * time.Millisecond)
	t.Logf("%d plugins; patched: %s", running, strings.Join(slackc.PatchedNames(), " "))

	chans := fs.ChannelIDs()
	for _, ch := range chans {
		fs.HistoryAt(ch, 0) // the fake's own memory, made now rather than as channels are visited
	}
	threads := e.c.Threads
	if len(threads) == 0 {
		t.Fatal("the bench channel has no threads")
	}
	csv := "round,visits,frames,live_mb,unmounts\n"
	visits, frames := 0, 0
	note := func(round int) {
		// past rowIdle and its sweep, and slackc's: what a list may keep
		e.settle(8 * time.Second)
		mb := liveHeapMB()
		unm := e.calls.unmount.Load()
		csv += fmt.Sprintf("%d,%d,%d,%.1f,%d\n", round, visits, frames, mb, unm)
		t.Logf("LONG round %d: %d visits, %d scroll frames, live heap %.1f MB, %d roots unmounted", round, visits, frames, mb, unm)
	}
	scroll := func(n int, dy float32) {
		for i := 0; i < n; i++ {
			e.scroll(e.listPoint(), dy)
			e.frame()
			frames++
			time.Sleep(4 * time.Millisecond)
		}
	}
	note(0)
	for r := 1; r <= rounds; r++ {
		for i := 0; i < 10; i++ {
			ch := chans[((r-1)*10+i)%len(chans)]
			e.openChannel(ch)
			e.settle(250 * time.Millisecond)
			visits++
			tr := &perfTraffic{e: e, ch: ch, others: chans}
			tr.start()
			scroll(50, -400)
			e.settle(150 * time.Millisecond)
			scroll(50, 400)
			tr.stop()
		}
		e.openBench()
		scroll(60, -400)
		for i := 0; i < 2; i++ {
			e.a.OpenThread(fakeslack.BenchChannelID, threads[(2*r+i)%len(threads)])
			e.settle(400 * time.Millisecond)
			visits++
		}
		e.a.CloseSecondary()
		scroll(60, 400)
		note(r)
	}

	if err := os.WriteFile(filepath.Join(out, "heap.csv"), []byte(csv), 0o644); err != nil {
		t.Error(err)
	}
	if f, err := os.Create(filepath.Join(out, "heap.pprof")); err == nil {
		runtime.GC()
		_ = pprof.Lookup("heap").WriteTo(f, 0)
		f.Close()
	}
	t.Log(closedViews(t, e.calls.gone))
}

// closedViews counts the slackc.Views in a heap dump, and those whose root
// gone says is unmounted, and names what holds a few of the latter. A View
// is found by the method value it keeps to itself (NewView's svgStyFn), so
// this needs nothing of slackc's.
func closedViews(t *testing.T, gone func(root uint64) bool) string {
	rootAt, ok := reflect.TypeFor[slackc.View]().FieldByName("root")
	if !ok {
		return "slackc.View has no root field"
	}
	path := filepath.Join(t.TempDir(), "views.dump")
	f, err := os.Create(path)
	if err != nil {
		return err.Error()
	}
	runtime.GC()
	debug.WriteHeapDump(f.Fd())
	if err := f.Close(); err != nil {
		return err.Error()
	}
	g, err := readHeapDump(path)
	if err != nil {
		return err.Error()
	}
	defer g.f.Close()
	all, closed := map[int]bool{}, []int{}
	buf := make([]byte, 16)
	for i := range g.starts {
		if g.sizes[i] != 16 { // the method value: its code, the View
			continue
		}
		if _, err := g.f.ReadAt(buf, g.cont[i]); err != nil {
			continue
		}
		fn := runtime.FuncForPC(uintptr(dumpWord(buf, 0)))
		if fn == nil || !strings.HasSuffix(fn.Name(), "slackc.(*View).svgSty-fm") {
			continue
		}
		v := g.find(dumpWord(buf, 8))
		if v < 0 || all[v] {
			continue
		}
		all[v] = true
		word := make([]byte, 8)
		if _, err := g.f.ReadAt(word, g.cont[v]+int64(rootAt.Offset)); err == nil && gone(dumpWord(word, 0)) {
			closed = append(closed, v)
		}
	}
	var s strings.Builder
	fmt.Fprintf(&s, "LONG views: %d in the heap, %d of them closed\n", len(all), len(closed))
	for k := 0; k < 4 && len(closed) > 0; k++ {
		v := closed[k*len(closed)/4]
		g.retainers(&s, "a closed View", g.starts[v], 3, 24, map[string]bool{})
	}
	return s.String()
}
