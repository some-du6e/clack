//go:build linux || windows || (darwin && cgo)

package ui

import (
	"encoding/json"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/gpu"
	"gioui.org/io/event"
	"gioui.org/io/input"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/imgcache/webptest"
	"github.com/some-du6e/clack/internal/jsrt"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/idleprobe"
	"github.com/some-du6e/clack/internal/ui/messages"
	"github.com/some-du6e/clack/internal/ui/popups"
	"github.com/some-du6e/clack/internal/ui/slackc"
)

// appRec times the frames of the whole app's scenarios (a throwaway probe).
type appRec struct {
	mu      sync.Mutex
	on      bool
	ds      map[string][]time.Duration
	frames  int
	partial int
	whole   map[string]int
	why     map[string]int
	dmg     int64
	shown   chan struct{}      // told of each frame presented
	begin   time.Duration      // this frame's BeginFrame
	slow    [][2]time.Duration // each frame's gpu step, and its BeginFrame
	invs    map[string]int     // who called Invalidate
}

func (r *appRec) add(s string, d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.on {
		r.ds[s] = append(r.ds[s], d)
		if s == "gpu" {
			r.slow = append(r.slow, [2]time.Duration{d, r.begin})
		}
		if s == "present" {
			r.frames++
		}
	}
	if s == "present" {
		select {
		case r.shown <- struct{}{}:
		default:
		}
	}
}

func appQ(v []time.Duration, q float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), v...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return float64(s[min(len(s)-1, int(q*float64(len(s))))].Microseconds()) / 1000
}

func TestAppReal(t *testing.T) {
	if on, why := realWindowGate(); !on {
		t.Skip(why)
	}
	sz := fakeslack.HackClubScale
	sz.GIFs, sz.ThreadOpen = 40, true
	fs, err := fakeslack.Start(sz)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	emojiName, u := fs.FixtureEmoji()
	emojiPath, data := strings.TrimPrefix(u, fs.URL+"img/"), webptest.Explodes()
	var emojiHit atomic.Int32
	fs.SetImages(func(p string) ([]byte, string, bool) {
		if p == emojiPath {
			emojiHit.Add(1)
			return data, "image/png", true
		}
		return nil, "", false
	})
	home := os.Getenv("APP_HOME_DIR") // kept between the cold and the warm run
	if home == "" {
		home = t.TempDir()
	}
	t.Setenv("CLACK_HOME", home)
	_, warmErr := os.Stat(filepath.Join(home, "cache"))
	if seed := os.Getenv("HOT_HOME"); seed != "" {
		if err := exec.Command("cp", "-R", seed+"/.", home).Run(); err != nil {
			t.Fatal(err)
		}
	}
	cache := filepath.Join(home, "cache")
	rec := &appRec{ds: map[string][]time.Duration{}, shown: make(chan struct{}, 1), whole: map[string]int{}, why: map[string]int{}, invs: map[string]int{}}
	app.ProbeStage = rec.add
	images := imgcache.New(fs.Fetch, "", nil)
	bootC, boot := procCPU(), time.Now()
	a := New(Options{ConfigDir: home, Started: boot, OnWindowEvent: func(e event.Event) { realWindowEvent(e) }}, images)
	yes := true
	a.prefs.Realtime = &yes
	a.prefs.MainWindow = &mainWindowSettings{Size: &winSize{Width: 1440, Height: 860}, Bounds: &winRect{X: 20, Y: 40, Width: 1440, Height: 860}}
	hotFrameHook = func(d time.Duration) {
		rec.add("layout", d)
		rec.mu.Lock()
		if rec.on {
			rec.why[a.quietWhy]++
		}
		rec.mu.Unlock()
	}
	app.SetGPUFrameHook(func(st gpu.FrameStats) {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		if !rec.on {
			return
		}
		if st.Partial {
			rec.partial++
			rec.dmg += st.DamagePx
		} else {
			rec.whole[st.Whole]++
		}
	})
	defer app.SetGPUFrameHook(nil)
	gpu.ProbeCmdBuffer(func(d time.Duration) { rec.add("cmdbuf", d) })
	gpu.ProbeBegin = func(d time.Duration) {
		rec.add("wait", d)
		rec.mu.Lock()
		rec.begin = d
		rec.mu.Unlock()
	}
	invalidateHook = func(*App) {
		rec.mu.Lock()
		on := rec.on
		rec.mu.Unlock()
		if !on {
			return
		}
		who := idleprobe.Caller(1)
		rec.mu.Lock()
		rec.invs[who]++
		rec.mu.Unlock()
	}
	defer func() { invalidateHook = nil }()
	a.Attach(core.New(slack.New(fs.Creds()), store.New(cache)), cache)
	done := make(chan error, 1)
	go func() { done <- a.Run() }()
	t.Cleanup(func() {
		a.Quit()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Error("Quit didn't end Run")
		}
	})
	onUI := func(f func()) {
		ran := make(chan struct{})
		a.Post(func() { f(); close(ran) })
		select {
		case <-ran:
		case <-time.After(60 * time.Second):
			t.Fatal("work posted to the UI goroutine didn't run")
		}
	}
	// until polls ok on the UI goroutine every 2 ms and is the time it took
	until := func(what string, d time.Duration, ok func() bool) time.Duration {
		t0 := time.Now()
		for {
			var y bool
			onUI(func() { y = ok() })
			if y {
				return time.Since(t0)
			}
			if time.Since(t0) > d {
				t.Logf("APPX timed out waiting for %s", what)
				return -1
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	side, prof := os.Getenv("HOT_SIDE"), os.Getenv("HOT_PROF")
	profile := func(name string) func() {
		if prof == "" {
			return func() {}
		}
		f, err := os.Create(filepath.Join(prof, strings.NewReplacer(" ", "-", "/", "-per-", ",", "").Replace(name)+".pprof"))
		if err != nil {
			return func() {}
		}
		if os.Getenv("APP_SAMPLE") != "" {
			f.Close()
			smp := exec.Command("sample", fmt.Sprint(os.Getpid()), "5", "1", "-file", strings.TrimSuffix(f.Name(), ".pprof")+".sample.txt")
			_ = smp.Start()
			return func() { _ = smp.Wait() }
		}
		runtime.SetCPUProfileRate(400)
		_ = pprof.StartCPUProfile(f)
		return func() { pprof.StopCPUProfile(); f.Close() }
	}
	endBoot := profile("boot")
	warm := map[bool]string{true: "warm", false: "cold"}[warmErr == nil]
	ready := until("core ready", 90*time.Second, func() bool { return a.data != nil && !a.data.booted.IsZero() })
	realWindowShow(t)
	ids := fs.ChannelIDs()
	long := fs.LongChannelIDs()
	list := func(ch, ts string) (n int, loaded bool) {
		c := a.convoFor(ch, ts)
		if v, ok := c.list.(channelList); ok {
			n, loaded, _ = v.LayoutSig()
			return n, loaded && len(v.VisibleRows()) > 0
		}
		return 0, false
	}
	onUI(func() { a.Navigate("c/" + ids[0]) })
	first := until("the first channel", 60*time.Second, func() bool { _, ok := list(ids[0], ""); return ok })
	t.Logf("APPB %-5s %-6s core ready %.0f ms, the first channel's messages %.0f ms later, CPU so far %.0f ms", warm, side, ready.Seconds()*1000, first.Seconds()*1000, (procCPU()-bootC).Seconds()*1000)
	bc, bt := procCPU(), time.Now()
	time.Sleep(12 * time.Second) // boot's deferred loads
	t.Logf("APPB %-5s %-6s the 12 s after: CPU %.0f ms (%.0f%% of a core)", warm, side, (procCPU()-bc).Seconds()*1000, 100*(procCPU()-bc).Seconds()/time.Since(bt).Seconds())
	endBoot()
	var hs runtime.MemStats
	runtime.ReadMemStats(&hs)
	t.Logf("APPB %-5s %-6s heap %.0f MB, plugins %v", warm, side, float64(hs.HeapAlloc)/1e6, os.Getenv("HOT_HOME") != "")
	only := os.Getenv("APP_ONLY") // boot, nav, overlays, sit; empty: all
	if only == "boot" {
		return
	}
	do := func(set string) bool { return only == "" || only == set }

	begin := func() (cpu time.Duration, t0 time.Time, m runtime.MemStats) {
		time.Sleep(300 * time.Millisecond)
		rec.mu.Lock()
		rec.on, rec.ds, rec.frames, rec.partial, rec.dmg = true, map[string][]time.Duration{}, 0, 0, 0
		rec.whole, rec.why = map[string]int{}, map[string]int{}
		rec.slow, rec.invs = nil, map[string]int{}
		rec.mu.Unlock()
		runtime.ReadMemStats(&m)
		return procCPU(), time.Now(), m
	}
	end := func(name string, cpu0 time.Duration, t0 time.Time, m0 runtime.MemStats, extra string) {
		cpu, el := procCPU()-cpu0, time.Since(t0)
		var m1 runtime.MemStats
		runtime.ReadMemStats(&m1)
		rec.mu.Lock()
		rec.on = false
		ds, frames, partial, dmg, whole, why := rec.ds, rec.frames, rec.partial, rec.dmg, rec.whole, rec.why
		slow, invs := rec.slow, rec.invs
		rec.mu.Unlock()
		sort.Slice(slow, func(i, j int) bool { return slow[i][0] > slow[j][0] })
		for i, x := range slow {
			if i < 4 {
				t.Logf("APPG %-30s gpu step %.1f ms, of it waiting for the last frame's commands %.1f ms", name, x[0].Seconds()*1000, x[1].Seconds()*1000)
			}
		}
		var by []string
		for k := range invs {
			by = append(by, k)
		}
		sort.Slice(by, func(i, j int) bool { return invs[by[i]] > invs[by[j]] })
		for i, k := range by {
			if i < 10 {
				t.Logf("APPI %-30s %4d x %s", name, invs[k], k)
			}
		}
		st := func(s string) string {
			return fmt.Sprintf("%.1f/%.1f/%.1f", appQ(ds[s], .5), appQ(ds[s], .95), appQ(ds[s], 1))
		}
		sum := func(s string) (ms float64) {
			for _, d := range ds[s] {
				ms += d.Seconds() * 1000
			}
			return ms
		}
		t.Logf("APPC %-30s %d command buffers %s ms, %.1f ms in all; waits for the last frame %s ms, %.1f ms in all; gpu steps %.1f ms in all", name, len(ds["cmdbuf"]), st("cmdbuf"), sum("cmdbuf"), st("wait"), sum("wait"), sum("gpu"))
		t.Logf("APPR %-30s %-6s CPU %3.0f%% | %4d frames %3.0f/s | layout %s draw %s gpu %s ms | %.0f MB/s, %d GCs | partial %d (%d px each) whole %v why %v | %s", name, side,
			100*cpu.Seconds()/el.Seconds(), frames, float64(frames)/el.Seconds(), st("layout"), st("draw"), st("gpu"),
			float64(m1.TotalAlloc-m0.TotalAlloc)/1e6/el.Seconds(), m1.NumGC-m0.NumGC, partial, dmg/int64(max(partial, 1)), whole, why, extra)
	}
	// steps runs each step and times it until ok, on screen
	steps := func(name string, n int, step func(i int), ok func(i int) bool, after func(i int)) {
		stop := profile(name)
		c, t0, m := begin()
		var lat []time.Duration
		for i := range n {
			s := time.Now()
			onUI(func() { step(i) })
			if until(name, 15*time.Second, func() bool { return ok(i) }) >= 0 {
				select { // the frame that has it, presented
				case <-rec.shown:
				default:
				}
				a.Invalidate()
				select {
				case <-rec.shown:
				case <-time.After(time.Second):
				}
				lat = append(lat, time.Since(s))
			}
			if after != nil {
				onUI(func() { after(i) })
			}
			time.Sleep(120 * time.Millisecond)
		}
		end(name, c, t0, m, fmt.Sprintf("step to shown p50 %.1f p95 %.1f max %.1f ms (%d)", appQ(lat, .5), appQ(lat, .95), appQ(lat, 1), len(lat)))
		stop()
	}
	sit := func(name string, d time.Duration, every time.Duration, tick func(i int)) {
		time.Sleep(1200 * time.Millisecond)
		stop := profile(name)
		c, t0, m := begin()
		if tick == nil {
			time.Sleep(d)
		} else {
			tk := time.NewTicker(every)
			for i := 0; time.Since(t0) < d; i++ {
				<-tk.C
				tick(i)
			}
			tk.Stop()
		}
		end(name, c, t0, m, "")
		stop()
	}

	if do("nav") {
		// 1. switching between channels: never opened, then cached
		set := append(append([]string{}, long...), ids[10:18]...)
		open := func(set []string) (func(i int), func(i int) bool) {
			return func(i int) { a.Navigate("c/" + set[i%len(set)]) }, func(i int) bool { _, ok := list(set[i%len(set)], ""); return ok }
		}
		st, ok := open(set)
		var nav time.Time
		var tl []string
		mark := func(what string) { tl = append(tl, fmt.Sprintf("%s %.0f", what, time.Since(nav).Seconds()*1000)) }
		messages.ProbeHold = func(first, held, trees bool, views int, hist bool, items int, vis [2]int) {
			mark(fmt.Sprintf("[first %v held %v trees %v awaiting %d views %d hist %v items %d vis %v]", first, held, trees, slackc.Awaiting(), views, hist, items, vis))
		}
		hotFrameHook = func(d time.Duration) {
			rec.add("layout", d)
			if !nav.IsZero() {
				mark(fmt.Sprintf("frame of %.0f ms ends", d.Seconds()*1000))
			}
		}
		var dmu sync.Mutex
		var dfirst, dlast time.Time
		var dn int
		slackc.ProbeDeliver = func() {
			dmu.Lock()
			defer dmu.Unlock()
			dlast = time.Now()
			if dn == 0 {
				dfirst = dlast
			}
			dn++
		}
		hold := messages.ProbeHold
		var laidAt time.Time
		// what the JS thread did while the skeleton was up
		var kmu sync.Mutex
		var kOn bool
		var kFrom time.Time
		kBusy, kN, kAll := map[string]time.Duration{}, map[string]int{}, time.Duration(0)
		jsrt.SetTaskHook(func(r jsrt.TaskRun) {
			kmu.Lock()
			defer kmu.Unlock()
			if kOn {
				kBusy[r.Name] += r.Took
				kN[r.Name]++
				kAll += r.Took
			}
		})
		defer jsrt.SetTaskHook(nil)
		spanT, spanN, spanC := map[string]time.Duration{}, map[string]int{}, map[string]time.Duration{}
		jsrt.ProbeCPU = app.ProbeThreadCPU
		var visits [][]string // each visit's mounts
		jsrt.ProbeMounts = func(b []byte) {
			kmu.Lock()
			defer kmu.Unlock()
			if kOn && len(visits) > 0 {
				visits[len(visits)-1] = append(visits[len(visits)-1], string(b))
			}
		}
		jsrt.ProbeSpan = func(name string, d, cpu time.Duration) {
			kmu.Lock()
			defer kmu.Unlock()
			if kOn {
				spanT[name] += d
				spanC[name] += cpu
				spanN[name]++
			}
		}
		asked := map[string]int{}
		type tree struct {
			name string
			same bool
			at   time.Duration
		}
		var treeLog []tree
		slackc.ProbeTree = func(name string, same bool) {
			kmu.Lock()
			defer kmu.Unlock()
			if kOn {
				treeLog = append(treeLog, tree{name, same, time.Since(kFrom)})
			}
		}
		defer func() { slackc.ProbeTree = nil }()
		slackc.ProbeAsk = func(name string, first, early bool) {
			kmu.Lock()
			defer kmu.Unlock()
			if kOn {
				if !first {
					name += " again"
				}
				asked[name]++
			}
		}
		defer func() { slackc.ProbeAsk = nil }()
		messages.ProbeHold = func(first, held, trees bool, views int, hist bool, items int, vis [2]int) {
			dmu.Lock()
			n, f, l := dn, dfirst, dlast
			dn = 0
			dmu.Unlock()
			if !laidAt.IsZero() && n > 0 {
				ms := func(d time.Duration) float64 { return d.Seconds() * 1000 }
				t.Logf("APPJ since the last layout: %d trees, first after %.1f ms, last after %.1f ms, the next layout %.1f ms after it", n, ms(f.Sub(laidAt)), ms(l.Sub(laidAt)), ms(time.Since(l)))
			}
			laidAt = time.Now()
			kmu.Lock()
			if first {
				kOn, kFrom, kAll = true, laidAt, 0
				clear(kBusy)
				clear(kN)
				clear(asked)
				treeLog = treeLog[:0]
				clear(spanT)
				clear(spanN)
				clear(spanC)
				visits = append(visits, nil)
			}
			if !held && kOn {
				kOn = false
				el := laidAt.Sub(kFrom).Seconds() * 1000
				var by []string
				for k := range kBusy {
					by = append(by, k)
				}
				sort.Slice(by, func(i, j int) bool { return kBusy[by[i]] > kBusy[by[j]] })
				s := ""
				for i, k := range by {
					if i < 6 {
						s += fmt.Sprintf(" | %d x %s %.1f ms", kN[k], k, kBusy[k].Seconds()*1000)
					}
				}
				var an []string
				total := 0
				for k, n := range asked {
					an = append(an, k)
					total += n
				}
				sort.Slice(an, func(i, j int) bool { return asked[an[i]] > asked[an[j]] })
				as := ""
				for _, k := range an {
					as += fmt.Sprintf(" %d %s,", asked[k], k)
				}
				t.Logf("APPA %s %d renders asked:%s", side, total, as)
				same, last := map[string][2]int{}, time.Duration(0)
				for _, x := range treeLog {
					c := same[x.name]
					if x.same {
						c[0]++
					} else {
						c[1]++
						last = max(last, x.at)
					}
					same[x.name] = c
				}
				t.Logf("APPD %s held %.0f ms, the last tree that changes anything after %.0f ms: %v (same, changed)", side, el, last.Seconds()*1000, same)
				ss := ""
				for k, d := range spanT {
					if d > 100*time.Microsecond {
						ss += fmt.Sprintf(" | %d x %s %.1f ms cpu %.1f", spanN[k], k, d.Seconds()*1000, spanC[k].Seconds()*1000)
					}
				}
				t.Logf("APPS %s%s", side, ss)
				t.Logf("APPK %s under the skeleton %.0f ms, the JS thread busy %.0f ms of it%s", side, el, kAll.Seconds()*1000, s)
			}
			kmu.Unlock()
			if !held {
				laidAt = time.Time{}
			}
			hold(first, held, trees, views, hist, items, vis)
		}
		core.ProbeHistory = func(what string) { a.Post(func() { mark(what) }) }
		// channels never opened, waiting for every part (old) and for those
		// that change something (new) in turns, in the one process
		fresh := append(append([]string{}, long...), ids[10:min(len(ids), 70)]...)
		fst, fok := open(fresh)
		first := map[string][]time.Duration{}
		for i := range fresh {
			old := i%4 == 0 || i%4 == 3
			slackc.ProbeWaitAll.Store(old)
			side = map[bool]string{true: "before", false: "after"}[old]
			nav, tl = time.Now(), nil
			from := nav
			onUI(func() { fst(i) })
			if until("a first visit", 15*time.Second, func() bool { return fok(i) }) >= 0 {
				select {
				case <-rec.shown:
				default:
				}
				a.Invalidate()
				select {
				case <-rec.shown:
				case <-time.After(time.Second):
				}
				first[side] = append(first[side], time.Since(from))
				t.Logf("APPF %s visit %d shown after %.0f ms", side, i, time.Since(from).Seconds()*1000)
			}
			onUI(func() {
				for j := 0; j < len(tl); j += 6 {
					t.Logf("APPT %2d %s", i, strings.Join(tl[j:min(j+6, len(tl))], " | "))
				}
				nav = time.Time{}
			})
			time.Sleep(500 * time.Millisecond) // what was put off, done
		}
		slackc.ProbeWaitAll.Store(false)
		messages.ProbeHold = nil
		slackc.ProbeDeliver = nil
		steps("switch, cached", 3*len(set), st, ok, nil)

		jsrt.ProbeSpan, jsrt.ProbeMounts = nil, nil

		// 2. long threads
		onUI(func() { a.Navigate("c/" + fakeslack.ThreadOpenChannel) })
		until("#open-top", 15*time.Second, func() bool { _, ok := list(fakeslack.ThreadOpenChannel, ""); return ok })
		time.Sleep(time.Second)
		roots := fakeslack.ThreadOpenRoots
		th := func(i int) bool {
			v, ok := a.convoFor(fakeslack.ThreadOpenChannel, roots[i%len(roots)]).list.(threadList)
			return ok && v.HasMessages()
		}
		steps("open an 80-reply thread", 2*len(roots), func(i int) { a.OpenThread(fakeslack.ThreadOpenChannel, roots[i%len(roots)]) }, th, func(int) { a.CloseSecondary() })

	}

	// 3. overlays and typing in them, a key every 90 ms
	closeAll := func() {
		for i := 0; len(a.overlays) > 0 && i < 8; i++ {
			a.dismissAt(len(a.overlays) - 1)
		}
	}
	typeIn := func(name, words string, openIt func()) {
		stop := profile(name)
		onUI(openIt)
		time.Sleep(700 * time.Millisecond)
		c, t0, m := begin()
		var lat []time.Duration
		for i, ch := range words {
			select {
			case <-rec.shown:
			default:
			}
			s := time.Now()
			if appType != nil {
				appType(ch)
			}
			select {
			case <-rec.shown:
				lat = append(lat, time.Since(s))
			case <-time.After(time.Second):
			}
			if d := 90*time.Millisecond - time.Since(s); d > 0 {
				time.Sleep(d)
			}
			_ = i
		}
		end(name, c, t0, m, fmt.Sprintf("key to first frame p50 %.1f p95 %.1f max %.1f ms (%d of %d)", appQ(lat, .5), appQ(lat, .95), appQ(lat, 1), len(lat), len(words)))
		stop()
		onUI(closeAll)
		time.Sleep(300 * time.Millisecond)
	}
	if do("search") {
		words := []string{"the", "synthetic", "message", "a", "hello", "and"}
		page := func(i int) *popups.SearchView {
			v, _ := a.views[Route("search?q="+words[i%len(words)])].(*popups.SearchView)
			return v
		}
		steps("open the search page", len(words), func(i int) { a.Navigate("search?q=" + words[i%len(words)]) },
			func(i int) bool { v := page(i); return v != nil && v.ProbeReady() }, nil)
		for i := range words {
			if v := page(i); v != nil {
				onUI(func() { t.Logf("APPX search %d: %s", i, v.ProbeState()) })
			}
		}
	}
	if do("overlays") {
		onUI(func() { a.Navigate("c/" + ids[1]) })
		time.Sleep(time.Second)
		n0 := func() int { return len(a.overlays) }
		steps("open the quick switcher", 6, func(int) { a.openSwitcher() }, func(int) bool { return n0() > 0 }, func(int) { closeAll() })
		typeIn("type in the quick switcher", "general hack\b\b\b\b\bproject", func() { a.openSwitcher() })
		steps("open the emoji picker", 6, func(int) { a.OpenEmojiPicker(image.Pt(700, 500), func(string) {}) }, func(int) bool { return n0() > 0 }, func(int) { closeAll() })
		typeIn("type in the emoji picker", "parrot\b\b\b\b\b\bblobcat\b\b\bheart", func() { a.OpenEmojiPicker(image.Pt(700, 500), func(string) {}) })

	}

	if !do("sit") {
		return
	}
	// 4. sitting there
	quietCh := ids[1]
	onUI(func() { a.Navigate("c/" + quietCh) })
	time.Sleep(3 * time.Second)
	sit("idle", 6*time.Second, 0, nil)
	users := make([]string, 0, 40)
	for i := range 40 {
		users = append(users, fmt.Sprintf("U0FAKE%05d", i+5))
	}
	push := func(i int) {
		u := users[i%len(users)]
		ch := ids[20+i%60]
		switch i % 5 {
		case 0, 1:
			_, ev := fs.PostQuiet(ch, u, fmt.Sprintf("synthetic background message %d", i))
			fs.Push(ev)
		case 2:
			fs.Push(map[string]any{"type": "user_typing", "channel": ch, "user": u})
		case 3:
			fs.Push(map[string]any{"type": "presence_change", "user": u, "presence": []string{"active", "away"}[i/5%2]})
		case 4:
			fs.Push(map[string]any{"type": "reaction_added", "user": u, "reaction": "wave", "item_user": users[0], "event_ts": fmt.Sprintf("%d.%06d", time.Now().Unix(), i),
				"item": map[string]any{"type": "message", "channel": ch, "ts": "1700000000.000100"}})
		}
	}
	sit("RTM, 10/s elsewhere", 8*time.Second, 100*time.Millisecond, push)
	sit("RTM, 50/s elsewhere", 8*time.Second, 20*time.Millisecond, push)
	// one animated custom emoji in the open channel
	_, ev := fs.PostQuiet(quietCh, a.Core().Self().ID, "boom :"+emojiName+": boom")
	raw, _ := json.Marshal(ev)
	chJSON, _ := json.Marshal(quietCh)
	a.data.core.Inject(slack.Event{Type: "message", Channel: chJSON, Raw: raw})
	bottom := func() {
		if v, ok := a.convoFor(quietCh, "").list.(interface{ ScrollToBottom() }); ok {
			v.ScrollToBottom()
		}
	}
	onUI(bottom)
	time.Sleep(time.Second)
	onUI(bottom)
	until("the emoji to play", 15*time.Second, func() bool { return images.Stats().Players > 0 })
	time.Sleep(2 * time.Second)
	// old and new in turns, in the one process
	turns := func(scene string, set func(old bool)) {
		for i := range 12 {
			old := i%4 == 0 || i%4 == 3
			set(old)
			sit(fmt.Sprintf("%s, %s", scene, map[bool]string{true: "old", false: "new"}[old]), 5*time.Second, 0, nil)
		}
		set(false)
	}
	turns("one animated emoji", func(old bool) { gpu.ProbeReadOps.Store(old); input.ProbeReadOps.Store(old) })
	t.Logf("APPX the animated emoji was fetched %d times", emojiHit.Load())
	onUI(func() { a.Navigate("c/" + fakeslack.GIFWallID) })
	until("#gif-wall", 15*time.Second, func() bool { _, ok := list(fakeslack.GIFWallID, ""); return ok })
	time.Sleep(3 * time.Second)
	turns("a wall of GIFs", func(old bool) { imgcache.ProbeOldGIF.Store(old) })
}

// appType types one character through the OS ('\b': Backspace).
var appType func(r rune)
