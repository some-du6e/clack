package ui

import (
	"errors"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"gioui.org/op"
	"gioui.org/widget"
)

type bloodLaunch struct {
	bin string
	env []string
}

type bloodFake struct {
	dir     string // holds the pretend Clack executable
	onPath  string // what the PATH lookup finds ("": nothing)
	started []bloodLaunch
	fail    error
	exits   int
}

// wake runs one launch to its end and returns its outcome.
func wake(t *testing.T, a *App) (err error) {
	t.Helper()
	a.wakeBlood(func(e error) { err = e })
	waitFor(t, a, "the launch", func() bool { return !a.bloodWaking })
	return err
}

// fakeBlood points the Blood Engine at a temp directory and records
// launches and quits instead of doing them.
func fakeBlood(t *testing.T) *bloodFake {
	t.Helper()
	f := &bloodFake{dir: t.TempDir()}
	t.Setenv("CLACK_BLOOD_BIN", "")
	t.Setenv("APPIMAGE", "")
	exe, look, start, exit := bloodExecutable, bloodLookPath, bloodStart, bloodExit
	t.Cleanup(func() { bloodExecutable, bloodLookPath, bloodStart, bloodExit = exe, look, start, exit })
	bloodExecutable = func() (string, error) { return filepath.Join(f.dir, "clack"), nil }
	bloodLookPath = func(string) (string, error) {
		if f.onPath == "" {
			return "", exec.ErrNotFound
		}
		return f.onPath, nil
	}
	bloodStart = func(bin string, env ...string) error {
		f.started = append(f.started, bloodLaunch{bin, env})
		return f.fail
	}
	bloodExit = func(*App) { f.exits++ }
	return f
}

func bloodBinary(t *testing.T, dir string, mode os.FileMode) string {
	t.Helper()
	name := bloodName
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("synthetic"), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFindBlood(t *testing.T) {
	f := fakeBlood(t)
	check := func(want string) {
		t.Helper()
		got, ok := findBlood()
		if got != want || ok != (want != "") {
			t.Errorf("findBlood() = %q, %v; want %q", got, ok, want)
		}
	}
	check("")
	f.onPath = filepath.Join(t.TempDir(), "on-path")
	check(f.onPath)
	sibling := bloodBinary(t, f.dir, 0o755) // beats PATH
	check(sibling)
	env := bloodBinary(t, t.TempDir(), 0o755) // beats both
	t.Setenv("CLACK_BLOOD_BIN", env)
	check(env)
	t.Setenv("CLACK_BLOOD_BIN", t.TempDir()) // a directory: skipped
	check(sibling)
	if runtime.GOOS != "windows" {
		t.Setenv("CLACK_BLOOD_BIN", bloodBinary(t, t.TempDir(), 0o644)) // not executable
		check(sibling)
	}
}

func TestWakeBlood(t *testing.T) {
	f := fakeBlood(t)
	a, _, _ := fakePrefsApp(t)
	flushed := 0
	a.opts.FlushSession = func() {
		if len(f.started) != 0 {
			t.Error("cookies flushed after Blood started")
		}
		flushed++
	}
	if err := wake(t, a); !errors.Is(err, errNoVessel) || f.exits != 0 || len(f.started) != 0 {
		t.Fatalf("with no binary: %v, %d launches, %d quits", err, len(f.started), f.exits)
	}
	bin := bloodBinary(t, f.dir, 0o755)
	if err := wake(t, a); err != nil {
		t.Fatal(err)
	}
	if len(f.started) != 1 || f.exits != 1 || flushed != 1 {
		t.Fatalf("%d launches, %d quits, %d flushes, want one of each", len(f.started), f.exits, flushed)
	}
	c := f.started[0]
	if c.bin != bin {
		t.Errorf("launched %q, want %q", c.bin, bin)
	}
	for _, kv := range []string{
		"CLACK_GO_BIN=" + filepath.Join(f.dir, "clack"),
		"CLACK_CONFIG_DIR=" + a.opts.ConfigDir,
	} {
		if !slices.Contains(c.env, kv) {
			t.Errorf("environment lacks %s", kv)
		}
	}
	// a second click while the window closes starts nothing more
	a.wakeBlood(func(error) { t.Error("a second launch ran") })
	if a.bloodWaking || len(f.started) != 1 {
		t.Errorf("second wake: waking %v, %d launches", a.bloodWaking, len(f.started))
	}
}

func TestGoClackBinInAppImage(t *testing.T) {
	fakeBlood(t)
	bloodExecutable = func() (string, error) { return "/tmp/.mount_ClackXYZ/usr/bin/clack", nil }
	t.Setenv("APPIMAGE", "/opt/Clack.AppImage")
	if got, err := goClackBin(); err != nil || got != "/opt/Clack.AppImage" {
		t.Errorf("goClackBin() = %q, %v", got, err)
	}
}

// The card draws in both modes; its switch says why nothing happened, or
// hands over.
func TestBloodEngineCard(t *testing.T) {
	for _, dark := range []bool{false, true} {
		f := fakeBlood(t)
		a, _, _ := fakePrefsApp(t)
		a.th.SetDark(dark)
		p := &prefsModal{a: a, clicks: map[string]*widget.Clickable{}}
		t.Cleanup(p.close)
		find := func(kind, key string) (prefsDrawn, bool) {
			t.Helper()
			for _, r := range pageRows(t, a, p, clackTabID) {
				if r.Kind == kind && r.Key == key {
					return r, true
				}
			}
			return prefsDrawn{}, false
		}
		if r, ok := find("toggle", "blood_engine"); !ok || r.On || r.Label != bloodTitle {
			t.Fatalf("dark %v: switch %+v (drawn %v)", dark, r, ok)
		}
		if _, ok := find("text", "blood_engine_status"); ok {
			t.Errorf("dark %v: a status before any click", dark)
		}
		click := func() {
			t.Helper()
			p.clicks["blood_engine"].Click()
			pageRows(t, a, p, clackTabID)
			waitFor(t, a, "the launch", func() bool { return !a.bloodWaking })
		}

		click()
		if r, ok := find("text", "blood_engine_status"); !ok || r.Label != bloodMissing {
			t.Errorf("dark %v: status %q, want the missing vessel", dark, r.Label)
		}
		if r, _ := find("toggle", "blood_engine"); r.On || f.exits != 0 {
			t.Errorf("dark %v: on %v, %d quits without a binary", dark, r.On, f.exits)
		}

		bloodBinary(t, f.dir, 0o755)
		f.fail = errors.New("synthetic start failure")
		click()
		if r, ok := find("text", "blood_engine_status"); !ok || r.Label != bloodFailed {
			t.Errorf("dark %v: status %q, want the failed rite", dark, r.Label)
		}
		if f.exits != 0 {
			t.Errorf("dark %v: quit after a failed start", dark)
		}

		f.fail = nil
		click()
		if r, _ := find("toggle", "blood_engine"); !r.On || f.exits != 1 {
			t.Errorf("dark %v: on %v, %d quits after waking", dark, r.On, f.exits)
		}
		if _, ok := find("text", "blood_engine_status"); ok {
			t.Errorf("dark %v: the old status stayed", dark)
		}

		// a narrow page wraps the copy into a taller card
		height := func(w int) int {
			gtx := ttContext(new(op.Ops), image.Pt(w, 900))
			a.slackcFrame(gtx)
			form := p.form(gtx)
			p.bloodCard(form)
			return form.y
		}
		if wide, narrow := height(523), height(240); narrow <= wide {
			t.Errorf("dark %v: card %d px at 240, %d at 523", dark, narrow, wide)
		}
	}
}
