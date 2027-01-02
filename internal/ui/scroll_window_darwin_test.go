//go:build darwin && cgo

package ui

import (
	"fmt"
	"image"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/pprof"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/app/cocoatest"
	"gioui.org/io/event"

	"github.com/some-du6e/clack/internal/core"
	"github.com/some-du6e/clack/internal/fakeslack"
	"github.com/some-du6e/clack/internal/imgcache"
	"github.com/some-du6e/clack/internal/imgcache/webptest"
	"github.com/some-du6e/clack/internal/slack"
	"github.com/some-du6e/clack/internal/store"
	"github.com/some-du6e/clack/internal/ui/messages"
)

// scrollFrame is one frame of the window as TestRealWindowScroll saw it.
// Times are CACurrentMediaTime's seconds.
type scrollFrame struct {
	began         float64
	total, layout time.Duration
	moved         int // px the list moved in it
	shown         float64
}

type scrollStep struct {
	at  float64
	sum int // px posted so far, this step's included
}

// TestRealWindowScroll measures a trackpad's scroll on Clack's real macOS
// window (CLACK_SCROLL_PROBE=1 with CLACK_MACOS_WINDOW_TESTS; flake-check's
// scroll-lag job): events through AppKit at a steady speed, every frame's
// cost and how far its list moved, and when each Metal drawable reached the
// screen. Report only. The fixture is the heavy case of 2027-01-01: a
// message with 60 reactions beside an open thread of 1,000 replies.
// CLACK_SCROLL_HOME is a CLACK_HOME to start from (plugins);
// CLACK_SCROLL_PROF a directory for a CPU profile of each pass. Synthetic
// data only.
func TestRealWindowScroll(t *testing.T) {
	if os.Getenv("CLACK_SCROLL_PROBE") == "" {
		t.Skip("CLACK_SCROLL_PROBE not set")
	}
	if on, why := realWindowGate(); !on {
		t.Skip(why)
	}
	fs, err := fakeslack.Start(fakeslack.HackClub)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fs.Close() })
	fs.PagedReplies = true
	anim := webptest.Explodes()
	fs.SetImages(func(p string) ([]byte, string, bool) {
		if strings.Contains(p, "/pill-anim-") {
			return anim, "image/png", true
		}
		return nil, "", false
	})
	ch := fs.ChannelIDs()[1]
	users := fs.GroupDMUsers()
	ids := make([]string, 0, len(users))
	for _, u := range users {
		ids = append(ids, u.ID)
	}
	pills := make([]string, 60)
	for i := range pills {
		pills[i] = fmt.Sprintf("pill-%02d", i)
		if i%4 == 0 {
			pills[i] = fmt.Sprintf("pill-anim-%02d", i)
		}
		fs.AddEmojiQuietly(pills[i], fs.URL+"img/64x64/T0/"+pills[i]+"/0.png")
	}
	var root string
	for i := 0; i < 60; i++ {
		ts, _ := fs.PostQuiet(ch, ids[i%len(ids)], fmt.Sprintf("synthetic message %d: %s", i, strings.Repeat("words that wrap ", 1+i%12)))
		if i%20 == 10 {
			for _, p := range pills {
				fs.ReactQuiet(ch, ts, p, ids...)
			}
		}
		root = ts
	}
	for i := 0; i < 1000; i++ {
		ts := fs.PostReplyQuiet(ch, root, ids[i%len(ids)], fmt.Sprintf("reply %d: %s", i, strings.Repeat("words that wrap ", 1+i%9)))
		if i%15 == 0 {
			for _, p := range pills[:8] {
				fs.ReactReplyQuiet(ch, root, ts, p, ids...)
			}
		}
	}

	home := t.TempDir()
	t.Setenv("CLACK_HOME", home)
	if seed := os.Getenv("CLACK_SCROLL_HOME"); seed != "" {
		if out, err := exec.Command("cp", "-R", seed+"/.", home).CombinedOutput(); err != nil {
			t.Fatalf("copying the home: %v: %s", err, out)
		}
	}

	var mu sync.Mutex
	var on bool
	var frames []scrollFrame
	var key string          // the conversation under the pointer
	var open bool           // a frame began and hasn't been read yet
	var prev map[string]int // its rows, by key
	var last frameStats
	var a *App
	rows := func() map[string]int {
		c := a.convos[key]
		if c == nil {
			return nil
		}
		l, ok := c.list.(interface{ RowRects() []messages.RowRect })
		if !ok {
			return nil
		}
		m := map[string]int{}
		for _, r := range l.RowRects() {
			m[r.TS] = r.R.Min.Y
		}
		return m
	}
	a = New(Options{ConfigDir: home, NoRealtime: true, Started: time.Now(), OnWindowEvent: func(e event.Event) {
		realWindowEvent(e)
		mu.Lock()
		defer mu.Unlock()
		if open { // the frame before this event is laid out and drawn
			f := &frames[len(frames)-1]
			st := a.frameStats
			f.total, f.layout = st.total-last.total, st.layout-last.layout
			now := rows()
			f.moved = listMoved(prev, now)
			prev, open = now, false
		}
		if _, ok := e.(app.FrameEvent); ok && on {
			if prev == nil {
				prev = rows()
			}
			last = a.frameStats
			frames, open = append(frames, scrollFrame{began: cocoatest.Now()}), true
		}
	}}, imgcache.New(fs.Fetch, "", nil))
	a.prefs.MainWindow = &mainWindowSettings{Size: &winSize{Width: 1440, Height: 860}, Bounds: &winRect{X: 0, Y: 30, Width: 1440, Height: 860}}
	cache := filepath.Join(home, "cache")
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
		t.Helper()
		ran := make(chan struct{})
		a.Post(func() { f(); close(ran) })
		select {
		case <-ran:
		case <-time.After(30 * time.Second):
			t.Fatal("work posted to the UI goroutine didn't run")
		}
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for dl := time.Now().Add(90 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			y := false
			onUI(func() { y = ok() })
			if y {
				return
			}
			if time.Now().After(dl) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	until("core ready", func() bool { return a.data != nil && !a.data.booted.IsZero() })
	realWindowShow(t)
	onMain(func() {
		cocoatest.TracePresents()
		cocoatest.TraceScrolls(realWindowView.Load())
	})
	shownRows := func(k string) int {
		c := a.convos[k]
		if c == nil {
			return 0
		}
		if l, ok := c.list.(interface{ RowRects() []messages.RowRect }); ok {
			return len(l.RowRects())
		}
		return 0
	}
	onUI(func() { a.Navigate("c/" + ch) })
	until("the channel", func() bool { return shownRows(ch+"/") > 0 })
	onUI(func() { a.OpenThread(ch, root) })
	until("the thread", func() bool { return shownRows(ch+"/"+root) > 0 })
	time.Sleep(8 * time.Second) // boot's deferred loads, first decodes

	var win, org, torg image.Point
	var scale float32
	onUI(func() { win, org, torg, scale = a.winSize, a.primaryOrigin, a.secondaryOrigin, a.pxPerDp })
	t.Logf("SCROLL window %v scale %v channel at %v thread at %v plugins %v", win, scale, org, torg, os.Getenv("CLACK_SCROLL_HOME") != "")
	at := func(x, y int) cocoatest.ScrollTarget {
		var tg cocoatest.ScrollTarget
		onMain(func() {
			cocoatest.PostMoved(realWindowView.Load(), float64(x)/float64(scale), float64(y)/float64(scale))
			tg = cocoatest.ScrollAt(realWindowView.Load(), float64(x)/float64(scale), float64(y)/float64(scale))
		})
		return tg
	}

	pass := func(name, k string, tg cocoatest.ScrollTarget, every time.Duration, dy int) {
		time.Sleep(1200 * time.Millisecond)
		var prof *os.File
		if d := os.Getenv("CLACK_SCROLL_PROF"); d != "" {
			if prof, _ = os.Create(filepath.Join(d, strings.ReplaceAll(name, " ", "-")+".pprof")); prof != nil {
				_ = pprof.StartCPUProfile(prof)
			}
		}
		cocoatest.TakePresents()
		onMain(func() { cocoatest.ScrollTrace() })
		mu.Lock()
		key, prev, frames, open, on = k, nil, nil, false, true
		mu.Unlock()
		const d = 2500 * time.Millisecond
		var steps []scrollStep
		ours := true
		sum, c0, t0 := 0, procCPU(), time.Now()
		for i := 0; time.Since(t0) < d; i++ {
			time.Sleep(time.Until(t0.Add(time.Duration(i) * every)))
			phase := 2 // kCGScrollPhaseChanged
			if i == 0 {
				phase = 1 // began
			}
			sum -= dy
			steps = append(steps, scrollStep{cocoatest.Now(), int(float32(sum) * scale)})
			ours = tg.Post(dy, phase, 0) && ours
		}
		el := time.Since(t0)
		cpu := procCPU() - c0
		tg.Post(0, 4, 0) // ended
		time.Sleep(300 * time.Millisecond)
		mu.Lock()
		on = false
		fr := append([]scrollFrame(nil), frames...)
		mu.Unlock()
		if prof != nil {
			pprof.StopCPUProfile()
			prof.Close()
		}
		if len(fr) > 0 { // the last may still be under way
			fr = fr[:len(fr)-1]
		}
		var trace string
		var seen, got int
		onMain(func() { trace, seen, got = cocoatest.ScrollTrace() })
		trace = strings.Join(strings.SplitN(trace, "\n", 7)[:min(6, strings.Count(trace, "\n"))], "; ")
		t.Logf("SCROLL %-20s the app took %d events, the view %d: %s", name, seen, got, trace)
		reportScroll(t, name, steps, fr, cocoatest.TakePresents(), el, cpu, ours)
	}
	channel := at(org.X+(torg.X-org.X)/2, win.Y*2/5)
	const hz120, hz60 = time.Second / 120, time.Second / 60
	pass("channel up 120", ch+"/", channel, hz120, 6)
	pass("channel down 120", ch+"/", channel, hz120, -6)
	pass("channel up 60", ch+"/", channel, hz60, 12)
	pass("channel down 60", ch+"/", channel, hz60, -12)
	pass("channel fast up 120", ch+"/", channel, hz120, 30)
	thread := at(torg.X+(win.X-torg.X)/2, win.Y*2/5)
	pass("thread down 120", ch+"/"+root, thread, hz120, -6)
	pass("thread up 120", ch+"/"+root, thread, hz120, 6)
	pass("thread down 60", ch+"/"+root, thread, hz60, -12)
	pass("thread fast down 120", ch+"/"+root, thread, hz120, -30)
}

// listMoved is how far the list moved: what most rows did. One whose height
// a plugin's tree just changed has its top elsewhere, the list held where the
// reader is.
func listMoved(a, b map[string]int) int {
	n := map[int]int{}
	best := 0
	for k, y := range b {
		if y0, ok := a[k]; ok {
			d := y0 - y
			if n[d]++; n[d] > n[best] {
				best = d
			}
		}
	}
	return best
}

// reportScroll logs a pass: frames and refreshes missed, and for each frame
// that moved the list how old the input it shows was as it reached the
// screen. At a steady speed that age is the same in every frame of a smooth
// scroll; judder is how much it changes from a frame to the next.
func reportScroll(t *testing.T, name string, steps []scrollStep, fr []scrollFrame, pr []cocoatest.Present, el, cpu time.Duration, ours bool) {
	t.Helper()
	sort.Slice(pr, func(i, j int) bool { return pr[i].Taken < pr[j].Taken })
	unshown, j := 0, 0
	for i := range fr {
		for j < len(pr) && pr[j].Taken < fr[i].began {
			j++
		}
		if j < len(pr) && (i+1 == len(fr) || pr[j].Taken < fr[i+1].began) {
			if fr[i].shown = pr[j].Shown; fr[i].shown == 0 {
				unshown++
				fr[i].shown = pr[j].Told // the nearest there is to it
			}
		}
	}
	var total, layout, gaps, age, oldest, judder []float64
	const refresh = 1000. / 60
	missed, moved, next, n := 0, 0, 0, 0
	shown, lastAge := 0., math.NaN()
	for _, f := range fr {
		total = append(total, ms(f.total))
		layout = append(layout, ms(f.layout))
		if f.moved == 0 {
			continue
		}
		n++
		moved += f.moved
		first := next
		for next < len(steps) && abs(steps[next].sum) <= abs(moved) {
			next++
		}
		if f.shown == 0 || next == first {
			continue
		}
		if shown != 0 {
			g := (f.shown - shown) * 1000
			gaps = append(gaps, g)
			missed += max(0, int(math.Round(g/refresh))-1)
		}
		shown = f.shown
		v := (f.shown - steps[next-1].at) * 1000
		age = append(age, v)
		oldest = append(oldest, (f.shown-steps[first].at)*1000)
		if !math.IsNaN(lastAge) {
			judder = append(judder, math.Abs(v-lastAge))
		}
		lastAge = v
	}
	if n == 0 {
		t.Errorf("%s: the list never moved: nothing was measured", name)
	}
	q := func(v []float64) string {
		if len(v) == 0 {
			return "-"
		}
		s := append([]float64(nil), v...)
		sort.Float64s(s)
		p := func(x float64) float64 { return s[min(len(s)-1, int(x*float64(len(s))))] }
		return fmt.Sprintf("%.1f/%.1f/%.1f", p(.5), p(.95), s[len(s)-1])
	}
	t.Logf("SCROLL %-20s %3d events (ours %v) %5d px posted %5d moved | %3d frames %3d moving %5.1f fps, %d shown with no presentedTime, %d refreshes missed | CPU %3.0f%% | p50/p95/max ms: gap %s newest input's age %s oldest %s judder %s total %s layout %s",
		name, len(steps), ours, steps[len(steps)-1].sum, moved, len(fr), n, float64(n)/el.Seconds(), unshown, missed, 100*cpu.Seconds()/el.Seconds(),
		q(gaps), q(age), q(oldest), q(judder), q(total), q(layout))
}
