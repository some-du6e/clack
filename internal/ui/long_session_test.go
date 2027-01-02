package ui

// A long session's live heap (flake-check's long-session job): the whole
// client over internal/fakeslack with the Library's plugins on visits
// channels and threads, scrolls them and takes live messages, round after
// round. After each round, once slackc has swept the roots no longer drawn,
// it logs the live heap after a forced collection against the work done so
// far. Core's record of what was read is aged an hour a round, as it would
// be in the session the rounds stand for. At the end it reads a heap dump
// back: how much goes with each kind of thing that could keep memory, and
// what holds the plugin views slackc closed that are still there
// (retain_test.go).
//
//	LONG_SESSION_LIBRARY  the `plugins` release's files (index.json + bundles)
//	LONG_SESSION_PLUGINS  system:id list, "taut:@default" as PERF_PLUGINS
//	LONG_SESSION_ROUNDS   rounds (default 12)
//	LONG_SESSION_OUT      a directory: heap.csv and the last heap profile
//
// It uses nothing newer than v0.1.0-alpha.204, so the job runs this same
// file on older trees. Synthetic data only; nothing reaches Slack.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"gioui.org/layout"

	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/pluginlib"
	"github.com/some-du6e/clack/internal/ui/messages"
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
	size.Channels, size.History = 130, 200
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
	csv := "round,visits,frames,live_mb,roots\n"
	js, _ := e.tt.JS()
	visits, frames := 0, 0
	note := func(round int) float64 {
		ageReads(e, time.Hour)
		e.a.data.core.EvictMessages()
		e.settle(8 * time.Second) // past slackc's sweep of undrawn roots
		perfDrain(e)
		mb := liveHeapMB()
		csv += fmt.Sprintf("%d,%d,%d,%.1f,%d\n", round, visits, frames, mb, len(slackcRoots))
		t.Logf("LONG round %d: %d visits, %d scroll frames, live heap %.1f MB, %d plugin roots mounted", round, visits, frames, mb, len(slackcRoots))
		if now, _ := e.tt.JS(); now != js {
			js = now
			t.Errorf("LONG round %d: the plugin runtime was restarted: what follows isn't one session", round)
		}
		return mb
	}
	scroll := func(n int, dy float32) {
		for i := 0; i < n; i++ {
			e.scroll(e.listPoint(), dy)
			e.frame()
			frames++
			time.Sleep(4 * time.Millisecond)
		}
	}
	// a visit either between frames (a notification, a posted jump) or in
	// the middle of one (a link, the quick switcher), after the list drew
	visit := func(ch string, mid bool) {
		if !mid {
			e.openChannel(ch)
			return
		}
		e.a.ShowOverlay(&navOverlay{nav: func() { e.a.Navigate("c/" + ch) }})
		e.frame()
		e.frame()
	}
	// until every patched component on screen draws its plugins' tree
	drawn := func() {
		for dl := time.Now().Add(3 * time.Second); time.Now().Before(dl); {
			n := slackc.Awaiting()
			e.frame()
			if slackc.Awaiting() == n {
				return
			}
			time.Sleep(4 * time.Millisecond)
		}
	}
	low, explained := 0.0, 0
	note(0)
	for r := 1; r <= rounds; r++ {
		for i := 0; i < 10; i++ {
			ch := chans[((r-1)*10+i)%len(chans)]
			visit(ch, i%2 == 1)
			e.settle(250 * time.Millisecond)
			visits++
			tr := &perfTraffic{e: e, ch: ch, others: chans}
			tr.start()
			scroll(50, -400)
			e.settle(150 * time.Millisecond)
			scroll(50, 400)
			tr.stop()
			perfDrain(e) // the trees of what was drawn, as a person's pace gives them time
			drawn()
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
		mb := note(r)
		if low == 0 || mb < low {
			low = mb
		}
		if r > 1 && mb > low+150 && explained < 1 && r < rounds {
			explained++
			t.Logf("LONG round %d, %.0f MB over the lowest:\n%s", r, mb-low, longSessionHolds(t, e, fs))
		}
	}

	// back to the channels visited last: the first frame, laid out whole
	var back []float64
	for k := 0; k < 3; k++ {
		for i := 1; i <= 8; i++ {
			ch := chans[((rounds*10-i)%len(chans)+len(chans))%len(chans)]
			runtime.GC()
			t0 := time.Now()
			e.openChannel(ch)
			back = append(back, float64(time.Since(t0).Microseconds())/1000)
			drawn()
			e.settle(150 * time.Millisecond)
		}
	}
	slices.Sort(back)
	t.Logf("LONG back to a recent channel, its first frame: median %.1f ms, p90 %.1f ms, longest %.1f ms (%d switches)", back[len(back)/2], back[len(back)*9/10], back[len(back)-1], len(back))

	if err := os.WriteFile(filepath.Join(out, "heap.csv"), []byte(csv), 0o644); err != nil {
		t.Error(err)
	}
	if f, err := os.Create(filepath.Join(out, "heap.pprof")); err == nil {
		runtime.GC()
		_ = pprof.Lookup("heap").WriteTo(f, 0)
		f.Close()
	}
	t.Log("LONG right after the last round:\n" + longSessionHolds(t, e, fs))
	// past rowIdle and the rows' sweep: what the lists keep for good
	e.settle(rowsSwept)
	t.Logf("LONG idle: live heap %.1f MB, %d plugin roots mounted", liveHeapMB(), len(slackcRoots))
	t.Log("LONG idle:\n" + longSessionHolds(t, e, fs))
}

// rowsSwept is past messages' rowIdle and sweepEvery.
const rowsSwept = 42 * time.Second

// What the two packages keep by root id and by conversation. Read on the
// UI goroutine (the test's), which alone adds to them.
//
//go:linkname slackcRoots github.com/some-du6e/clack/internal/ui/slackc.roots
var slackcRoots map[uint64]unsafe.Pointer

//go:linkname messageLists github.com/some-du6e/clack/internal/ui/messages.listCache
var messageLists map[string]unsafe.Pointer

// ageReads makes core's reads so far d older (App.accessed and loaded).
func ageReads(e *benchEnv, d time.Duration) {
	c := reflect.ValueOf(e.a.data.core).Elem()
	mu := (*sync.Mutex)(c.FieldByName("mu").Addr().UnsafePointer())
	mu.Lock()
	defer mu.Unlock()
	for _, f := range []string{"accessed", "loaded"} {
		m := *(*map[string]time.Time)(c.FieldByName(f).Addr().UnsafePointer())
		for k, at := range m {
			m[k] = at.Add(-d)
		}
	}
}

// longSessionHolds says how many bytes only the lists, their rows, the
// rows' bodies, the CSS elements those keep, and the closed plugin views
// keep alive, from a heap dump, and what holds a few of the closed views.
func longSessionHolds(t *testing.T, e *benchEnv, fs *fakeslack.Server) string {
	word := func(p unsafe.Pointer) uint64 { return uint64(uintptr(p)) }
	var lists, rows, bodies, els []uint64
	laid := 0
	lt := reflect.TypeFor[messages.ChannelView]()
	sf, _ := lt.FieldByName("s")
	for _, p := range messageLists {
		lists = append(lists, word(p))
		for it := reflect.NewAt(sf.Type.Elem(), p).Elem().FieldByName("rows").MapRange(); it.Next(); {
			r := it.Value()
			rows = append(rows, word(r.UnsafePointer()))
			rv := r.Elem().FieldByName("rv")
			if rv.IsNil() {
				continue
			}
			bodies = append(bodies, word(rv.UnsafePointer()))
			if rv.Elem().FieldByName("recorded").Bool() {
				laid++
			}
			// cssParts.scope.e.el: an interface, its data word second
			el := rv.Elem().FieldByName("css").FieldByName("scope").FieldByName("e").FieldByName("el")
			if !el.IsNil() {
				els = append(els, *(*uint64)(unsafe.Add(el.Addr().UnsafePointer(), 8)))
			}
		}
	}
	mounted := map[uint64]bool{0: true} // 0: slackc's own, never a root's
	for r := range slackcRoots {
		mounted[r] = true
	}
	path := filepath.Join(t.TempDir(), "long.dump")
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
	views, closed := g.slackcViews(mounted)
	var s strings.Builder
	all := g.reached(nil)
	fmt.Fprintf(&s, "LONG holds: %.1f MB reachable; %d rows, %d of them laid out\n", all, len(rows), laid)
	for _, h := range []struct {
		what  string
		addrs []uint64
	}{
		{"the message lists", lists},
		{"their rows", rows},
		{"the rows' bodies (richview.View)", bodies},
		{"the CSS elements the bodies were laid out in", els},
		{"plugin views", views},
		{"closed plugin views", closed},
		{"the image cache", []uint64{word(unsafe.Pointer(e.a.images))}},
		{"core", []uint64{word(unsafe.Pointer(e.a.data.core))}},
		{"the fake server (the test's own)", []uint64{word(unsafe.Pointer(fs))}},
	} {
		fmt.Fprintf(&s, "LONG holds: %8.1f MB only through %d of %s\n", all-g.reached(h.addrs), len(h.addrs), h.what)
	}
	g.dominators(&s, 4<<20, 70)
	for k := 0; k < 4 && len(closed) > 0; k++ {
		g.retainers(&s, "a closed plugin view", closed[k*len(closed)/4], 3, 24, map[string]bool{})
	}
	return s.String()
}

// reached is the size of what the roots reach, in MB, without going
// through the objects at cut.
func (g *heapGraph) reached(cut []uint64) float64 {
	seen := make([]bool, len(g.starts))
	for _, a := range cut {
		if i := g.find(a); i >= 0 {
			seen[i] = true
		}
	}
	var queue []uint32
	var n uint64
	add := func(i uint32) {
		if !seen[i] {
			seen[i] = true
			n += g.sizes[i]
			queue = append(queue, i)
		}
	}
	for _, r := range g.roots {
		if !r.guess {
			add(r.obj)
		}
	}
	for len(queue) > 0 {
		i := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		for _, j := range g.fwd[g.fwdAt[i]:g.fwdAt[i+1]] {
			add(j)
		}
	}
	return float64(n) / (1 << 20)
}

// slackcViews finds the slackc.Views in the dump, and those whose root
// isn't in mounted. A View is found by the method value it keeps to itself
// (NewView's svgStyFn), so this needs nothing of slackc's.
func (g *heapGraph) slackcViews(mounted map[uint64]bool) (all, closed []uint64) {
	rootAt, _ := reflect.TypeFor[slackc.View]().FieldByName("root")
	seen := map[int]bool{}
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
		at := dumpWord(buf, 8) // inside its object: a big one starts with the allocator's header
		v := g.find(at)
		if v < 0 || seen[v] {
			continue
		}
		seen[v] = true
		all = append(all, g.starts[v])
		if _, err := g.f.ReadAt(buf[:8], g.cont[v]+int64(at-g.starts[v])+int64(rootAt.Offset)); err == nil && !mounted[dumpWord(buf, 0)] {
			closed = append(closed, g.starts[v])
		}
	}
	return all, closed
}

// navOverlay navigates in its first layout, which comes after the lists', and
// goes.
type navOverlay struct {
	nav  func()
	done bool
}

func (o *navOverlay) Layout(layout.Context) layout.Dimensions {
	if !o.done {
		o.done = true
		o.nav()
	}
	return layout.Dimensions{}
}

func (o *navOverlay) Dismissed() bool { return o.done }

// dominators writes what keeps the heap: an object's figure is all that goes
// with it. Objects held by the same ones and of one size are one line, the
// lines under min bytes left out.
func (g *heapGraph) dominators(w io.Writer, min uint64, lines int) {
	n := len(g.starts)
	if g.rev == nil {
		g.reverse()
	}
	isRoot := make([]bool, n)
	names := map[uint32]string{}
	// depth first from the roots: order is the postorder
	num := make([]int32, n) // postorder number, -1 not reached
	for i := range num {
		num[i] = -1
	}
	seen := make([]bool, n)
	var order []uint32
	type at struct{ v, e uint32 }
	var stack []at
	for _, r := range g.roots {
		if r.guess {
			continue
		}
		isRoot[r.obj] = true
		if names[r.obj] == "" {
			names[r.obj] = r.what
		}
		if seen[r.obj] {
			continue
		}
		seen[r.obj] = true
		stack = append(stack, at{r.obj, g.fwdAt[r.obj]})
		for len(stack) > 0 {
			t := &stack[len(stack)-1]
			if t.e == g.fwdAt[t.v+1] {
				num[t.v] = int32(len(order))
				order = append(order, t.v)
				stack = stack[:len(stack)-1]
				continue
			}
			u := g.fwd[t.e]
			t.e++
			if !seen[u] {
				seen[u] = true
				stack = append(stack, at{u, g.fwdAt[u]})
			}
		}
	}
	// Cooper, Harvey, Kennedy: in reverse postorder until nothing changes
	top := int32(len(order)) // the roots' own node
	idom := make([]int32, len(order)+1)
	for i := range idom {
		idom[i] = -1
	}
	idom[top] = top
	for changed := true; changed; {
		changed = false
		for i := len(order) - 1; i >= 0; i-- {
			v := order[i]
			d := int32(-1)
			if isRoot[v] {
				d = top
			}
			for _, u := range g.rev[g.revAt[v]:g.revAt[v+1]] {
				p := num[u]
				if p < 0 || idom[p] < 0 {
					continue
				}
				if d < 0 {
					d = p
					continue
				}
				for d != p {
					for d < p {
						d = idom[d]
					}
					for p < d {
						p = idom[p]
					}
				}
			}
			if idom[i] != d {
				idom[i], changed = d, true
			}
		}
	}
	sum := make([]uint64, len(order)+1)
	kids := make([][]int32, len(order)+1)
	for i := range order { // a dominator comes later in postorder
		sum[i] += g.sizes[order[i]]
		sum[idom[i]] += sum[i]
		kids[idom[i]] = append(kids[idom[i]], int32(i))
	}
	fmt.Fprintf(w, "LONG what goes with what (MB, objects over %d MB):\n", min>>20)
	var walk func(set []int32, depth int)
	walk = func(set []int32, depth int) {
		type group struct {
			sum  uint64
			objs []int32
		}
		by := map[uint64]*group{}
		for _, p := range set {
			for _, k := range kids[p] {
				key := g.sizes[order[k]]
				if p == top && sum[k] >= min {
					key = 1<<63 | uint64(k) // a big root is a line of its own
				}
				gr := by[key]
				if gr == nil {
					gr = &group{}
					by[key] = gr
				}
				gr.sum += sum[k]
				gr.objs = append(gr.objs, k)
			}
		}
		gs := make([]*group, 0, len(by))
		for _, gr := range by {
			if gr.sum >= min {
				gs = append(gs, gr)
			}
		}
		slices.SortFunc(gs, func(a, b *group) int { return cmp.Compare(b.sum, a.sum) })
		for _, gr := range gs {
			if lines--; lines < 0 {
				return
			}
			big := gr.objs[0]
			for _, k := range gr.objs {
				if sum[k] > sum[big] {
					big = k
				}
			}
			d := g.describe(int(order[big]), -1)
			if _, rest, ok := strings.Cut(d, " "); ok {
				d = strings.TrimSuffix(rest, ": the target")
			}
			if name := names[order[big]]; name != "" {
				d += " " + name
			}
			fmt.Fprintf(w, "  %s%.1f in %d × %s\n", strings.Repeat("  ", depth), float64(gr.sum)/(1<<20), len(gr.objs), d)
			if depth < 14 {
				walk(gr.objs, depth+1)
			}
		}
	}
	walk([]int32{top}, 0)
}
