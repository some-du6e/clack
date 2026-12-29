//go:build linux || windows || (darwin && cgo)

package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/gpu"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/op"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
)

// The OS's input, where the platform's file sets it.
var (
	hotMove func(x, y float64)
	hotKey  func()
)

type hotRec struct {
	mu     sync.Mutex
	on     bool
	ds     map[string][]time.Duration
	posted time.Time // the oldest event no frame has shown yet
	taken  time.Time // … that the frame under way began after
	asked  time.Time // the oldest move that asked for a frame and has none yet
	cur    hotFrame  // the frame under way
	slow   []hotFrame
	why    map[string]int // what each frame was drawn for
	refuse []string       // who asked for a frame since the last began
	asker  []string       // … that the frame under way is for
	who    map[string]int
}

// hotFrame is one frame a mouse move asked for.
type hotFrame struct {
	asked, began          time.Time
	total                 time.Duration
	layout, gpu, drawable time.Duration
}

func (r *hotRec) add(s string, d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch s {
	case "asked":
		if r.asked.IsZero() {
			r.asked = time.Now()
		}
		return
	case "winmode": // a frame begins
		r.taken, r.posted = r.posted, time.Time{}
		r.asker, r.refuse = r.refuse, nil
		r.cur, r.asked = hotFrame{asked: r.asked, began: time.Now()}, time.Time{}
	case "layout":
		r.cur.layout = d
	case "gpu":
		r.cur.gpu = d
	case "drawable":
		r.cur.drawable = d
	}
	if !r.on {
		return
	}
	if f := r.cur; s == "present" && !f.asked.IsZero() {
		f.total = time.Since(f.asked)
		r.ds["shown"] = append(r.ds["shown"], f.total)
		r.ds["wait"] = append(r.ds["wait"], f.began.Sub(f.asked))
		r.slow = append(r.slow, f)
		r.cur.asked = time.Time{}
	}
	r.ds[s] = append(r.ds[s], d)
	if s == "present" && !r.taken.IsZero() {
		r.ds["latency"] = append(r.ds["latency"], time.Since(r.taken))
		r.taken = time.Time{}
	}
}

func (r *hotRec) post() {
	r.mu.Lock()
	if r.posted.IsZero() {
		r.posted = time.Now()
	}
	r.mu.Unlock()
}

func hotQ(v []time.Duration, q float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), v...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return float64(s[min(len(s)-1, int(q*float64(len(s))))].Microseconds()) / 1000
}

func TestHotReal(t *testing.T) {
	if on, why := realWindowGate(); !on {
		t.Skip(why)
	}
	if hotMove == nil {
		t.Skip("no OS input here")
	}
	fs, err := fakeslack.Start(fakeslack.HackClub)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	home := t.TempDir()
	t.Setenv("CLACK_HOME", home)
	if seed := os.Getenv("HOT_HOME"); seed != "" {
		if err := exec.Command("cp", "-R", seed+"/.", home).Run(); err != nil {
			t.Fatal(err)
		}
	}
	cache := filepath.Join(home, "cache")
	rec := &hotRec{ds: map[string][]time.Duration{}}
	app.ProbeStage = rec.add
	hotFrameHook = func(d time.Duration) { rec.add("layout", d) }
	images := imgcache.New(fs.Fetch, "", nil)
	a := New(Options{ConfigDir: home, NoRealtime: true, Started: time.Now(), OnWindowEvent: func(e event.Event) { realWindowEvent(e) }}, images)
	hotFrameHook = func(d time.Duration) {
		rec.add("layout", d)
		rec.mu.Lock()
		if rec.on {
			rec.why[a.quietWhy]++
		}
		rec.mu.Unlock()
	}
	input.ProbeRefused = func(s string) {
		rec.mu.Lock()
		rec.refuse = append(rec.refuse, s)
		rec.mu.Unlock()
	}
	app.SetGPUFrameHook(func(st gpu.FrameStats) {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		if !rec.on {
			return
		}
		what := "changed"
		if !st.Partial {
			what = "whole (" + st.Whole + ")"
		} else if st.DamageRects == 0 {
			what = "NOTHING changed"
		}
		rec.who["all: "+what]++
		seen := map[string]bool{}
		var by []string
		for _, s := range rec.asker {
			if !seen[s] {
				seen[s] = true
				by = append(by, s)
			}
		}
		sort.Strings(by)
		rec.who[what+": "+strings.Join(by, ", ")]++
	})
	a.prefs.MainWindow = &mainWindowSettings{Size: &winSize{Width: 1440, Height: 860}, Bounds: &winRect{X: 20, Y: 40, Width: 1440, Height: 860}}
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
		case <-time.After(30 * time.Second):
			t.Fatal("work posted to the UI goroutine didn't run")
		}
	}
	until := func(what string, ok func() bool) {
		for dl := time.Now().Add(60 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(dl) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	until("core ready", func() (ok bool) {
		onUI(func() { ok = a.data != nil && !a.data.booted.IsZero() })
		return
	})
	realWindowShow(t)
	ch := fs.ChannelIDs()[1]
	onUI(func() { a.Navigate("c/" + ch) })
	until("the composer", func() (ok bool) {
		onUI(func() {
			if c := a.convoFor(ch, ""); a.data.core.S.Timeline(ch) != nil && c != nil && c.comp != nil {
				c.comp.Focus()
				ok = true
			}
		})
		return
	})
	time.Sleep(8 * time.Second) // boot's deferred loads
	var sz, org, side = a.winSize, a.primaryOrigin, a.sidebar.origin
	var scale float32
	onUI(func() { sz, org, side, scale = a.winSize, a.primaryOrigin, a.sidebar.origin, a.pxPerDp })
	t.Logf("HOTR window %v scale %v side %q plugins %q", sz, scale, os.Getenv("HOT_SIDE"), os.Getenv("HOT_HOME"))
	pt := func(px int) float64 { return float64(px) / float64(scale) }
	midX, midY := pt(org.X+(sz.X-org.X)/2), pt(org.Y+(sz.Y-org.Y)/3)

	phase := func(name string, every, d time.Duration, step func(i int)) {
		time.Sleep(700 * time.Millisecond)
		rec.mu.Lock()
		rec.on, rec.ds = true, map[string][]time.Duration{}
		rec.slow, rec.why, rec.who = nil, map[string]int{}, map[string]int{}
		rec.mu.Unlock()
		var prof *os.File
		var smp *exec.Cmd
		if o := os.Getenv("HOT_PROF"); o != "" {
			f := filepath.Join(o, strings.ReplaceAll(name, " ", "-"))
			if os.Getenv("HOT_SAMPLE") != "" {
				smp = exec.Command("sample", strconv.Itoa(os.Getpid()), "4", "1", "-file", f+".sample.txt")
				_ = smp.Start()
			} else if prof, _ = os.Create(f + ".pprof"); prof != nil {
				runtime.SetCPUProfileRate(400)
				_ = pprof.StartCPUProfile(prof)
			}
		}
		asks := map[string]int{}
		var amu sync.Mutex
		prevAsk := input.ExecuteHook
		input.ExecuteHook = func(c input.Command) {
			if prevAsk != nil {
				prevAsk(c)
			}
			ic, ok := c.(op.InvalidateCmd)
			if !ok || time.Until(ic.At) > 12*time.Millisecond {
				return
			}
			pc := make([]uintptr, 28)
			fr := runtime.CallersFrames(pc[:runtime.Callers(2, pc)])
			var at []string
			for len(at) < 4 {
				f, more := fr.Next()
				if !strings.Contains(f.Function, "input.Source") && !strings.Contains(f.Function, "layout.Context") {
					at = append(at, f.Function[strings.LastIndex(f.Function, "/")+1:]+":"+strconv.Itoa(f.Line))
				}
				if !more {
					break
				}
			}
			amu.Lock()
			asks[strings.Join(at, " < ")]++
			amu.Unlock()
		}
		defer func() {
			input.ExecuteHook = prevAsk
			amu.Lock()
			defer amu.Unlock()
			for k, v := range asks {
				if v >= 8 {
					t.Logf("HOTL %-12s   asked %3d x %s", name, v, k)
				}
			}
		}()
		i0, y0 := app.ProbeUsage()
		var g0, g1 runtime.MemStats
		runtime.ReadMemStats(&g0)
		c0, t0 := procCPU(), time.Now()
		tick := time.NewTicker(every)
		n := 0
		for time.Since(t0) < d {
			<-tick.C
			rec.post()
			step(n)
			n++
		}
		tick.Stop()
		cpu, el := procCPU()-c0, time.Since(t0)
		i1, y1 := app.ProbeUsage()
		runtime.ReadMemStats(&g1)
		if prof != nil {
			pprof.StopCPUProfile()
			prof.Close()
		}
		if smp != nil {
			_ = smp.Wait()
		}
		defer func() {
			t.Logf("HOTI %-12s %.0f M instructions/s, %.0f M cycles/s, %.2f GHz while running, %d collections, %.1f MB/s allocated", name,
				float64(i1-i0)/1e6/el.Seconds(), float64(y1-y0)/1e6/el.Seconds(), float64(y1-y0)/1e9/max(cpu.Seconds(), 1e-9), g1.NumGC-g0.NumGC, float64(g1.TotalAlloc-g0.TotalAlloc)/1e6/el.Seconds())
		}()
		rec.mu.Lock()
		rec.on = false
		ds, slow, why, who := rec.ds, rec.slow, rec.why, rec.who
		rec.mu.Unlock()
		sort.Slice(slow, func(i, j int) bool { return slow[i].total > slow[j].total })
		t.Logf("HOTL %-12s %d frames a move asked for: asked to shown p50 %.1f p95 %.1f max %.1f ms, of it waiting for the frame p50 %.1f p95 %.1f | drawn for %v", name,
			len(slow), hotQ(ds["shown"], .5), hotQ(ds["shown"], .95), hotQ(ds["shown"], 1), hotQ(ds["wait"], .5), hotQ(ds["wait"], .95), why)
		for i, f := range slow {
			if i == 6 {
				break
			}
			t.Logf("HOTL %-12s   slow: %.1f ms = waited %.1f + layout %.1f + gpu %.1f (drawable %.1f)", name, float64(f.total.Microseconds())/1000,
				float64(f.began.Sub(f.asked).Microseconds())/1000, float64(f.layout.Microseconds())/1000, float64(f.gpu.Microseconds())/1000, float64(f.drawable.Microseconds())/1000)
		}
		var whos []string
		for k := range who {
			whos = append(whos, k)
		}
		sort.Slice(whos, func(i, j int) bool { return who[whos[i]] > who[whos[j]] })
		for i, k := range whos {
			if i < 24 {
				t.Logf("HOTW %-12s %3d %s", name, who[k], k)
			}
		}
		var busy time.Duration
		for _, x := range append(ds["draw"], ds["mouse"]...) {
			busy += x
		}
		line := ""
		for _, s := range []string{"latency", "draw", "layout", "drawable", "gpu", "router", "present", "winmode", "mouse"} {
			line += " | " + s + " " + strconv.FormatFloat(hotQ(ds[s], .5), 'f', 2, 64) + "/" + strconv.FormatFloat(hotQ(ds[s], .95), 'f', 2, 64)
		}
		t.Logf("HOTR %-12s %3d events %3d frames %3.0f fps main thread busy %3.0f%% CPU %3.0f%%%s", name, n, len(ds["draw"]),
			float64(len(ds["draw"]))/el.Seconds(), 100*busy.Seconds()/el.Seconds(), 100*cpu.Seconds()/el.Seconds(), line)
	}
	jitter := func(i int) { hotMove(midX+float64(i%2), midY) }
	sweep := func(i int) { hotMove(midX, 200+float64((i*7)%450)) }
	scroll := func(i int) {
		dy := -24
		if i%120 >= 60 {
			dy = 24
		}
		a.Post(func() {
			if v, ok := a.convoFor(ch, "").list.(interface{ ScrollPx(int) }); ok {
				v.ScrollPx(dy)
			}
		})
	}
	const fast = 8 * time.Millisecond
	d := 4 * time.Second
	phase("moves", fast, d, jitter)
	phase("hover rows", fast, d, sweep)
	phase("hover side", fast, d, func(i int) { hotMove(pt(side.X)+90, 200+float64((i*7)%450)) })
	phase("scroll", fast, d, scroll)
}
