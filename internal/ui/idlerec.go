package ui

import (
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"gioui.org/app"
	"gioui.org/io/event"

	"github.com/some-du6e/clack/internal/ui/idleprobe"
)

// CLACK_IDLE_REC=<seconds> records what keeps the real window drawing:
// starting a minute after launch, for that many seconds, every frame and
// who asked for it (each op.InvalidateCmd's and Invalidate's caller), the
// process's CPU and Go heap, into <log dir>/idle-<time>.txt, then again
// every CLACK_IDLE_REC_EVERY seconds (default: once). It walks stacks
// only while recording: leave it unset in normal use. Release builds
// have it so an idle-CPU report from a real session names its cause
// (Karim, 2026-12-18: 45% CPU with Activity open and nothing changing,
// 45 laid-out frames a second).
var idleRecOnce sync.Once

func init() {
	prev := installHooks
	installHooks = func(a *App) {
		if prev != nil {
			prev(a)
		}
		secs, _ := strconv.Atoi(os.Getenv("CLACK_IDLE_REC"))
		if secs <= 0 || a.win == nil { // the real window's Run only
			return
		}
		idleRecOnce.Do(func() { startIdleRec(a, time.Duration(secs)*time.Second) })
	}
}

func startIdleRec(a *App, dur time.Duration) {
	rec := idleprobe.NewRecorder()
	ev := a.opts.OnWindowEvent
	a.opts.OnWindowEvent = func(e event.Event) {
		if ev != nil {
			ev(e)
		}
		if _, ok := e.(app.FrameEvent); ok {
			rec.Frame()
		}
	}
	prevInv := invalidateHook
	invalidateHook = func(b *App) {
		if prevInv != nil {
			prevInv(b)
		}
		if b == a {
			rec.Invalidated()
		}
	}
	every, _ := strconv.Atoi(os.Getenv("CLACK_IDLE_REC_EVERY"))
	dir := a.opts.LogDir
	if dir == "" {
		dir = a.opts.ConfigDir
	}
	go func() {
		time.Sleep(time.Minute)
		for {
			rec.Start("window")
			time.Sleep(dur)
			rep := rec.Stop()
			path := filepath.Join(dir, "idle-"+time.Now().Format("20060102-150405")+".txt")
			if err := os.WriteFile(path, []byte(rep.String()), 0o600); err != nil {
				log.Printf("idle-rec: %v", err)
			} else {
				log.Printf("idle-rec: %s; %s", rep.Summary(), path)
			}
			if every <= 0 {
				return
			}
			time.Sleep(time.Duration(every) * time.Second)
		}
	}()
}
