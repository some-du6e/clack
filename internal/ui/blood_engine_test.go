package ui

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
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
	opened  []bloodLaunch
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
// launches and quits instead of doing them. The platform has no published
// build, so nothing is downloaded unless a test calls bloodRelease.
func fakeBlood(t *testing.T) *bloodFake {
	t.Helper()
	f := &bloodFake{dir: t.TempDir()}
	t.Setenv("CLACK_BLOOD_BIN", "")
	t.Setenv("APPIMAGE", "")
	exe, look, start, open, exit := bloodExecutable, bloodLookPath, bloodStart, bloodOpen, bloodExit
	t.Cleanup(func() {
		bloodExecutable, bloodLookPath, bloodStart, bloodOpen, bloodExit = exe, look, start, open, exit
	})
	base, goos, goarch := bloodBaseURL, bloodGOOS, bloodGOARCH
	t.Cleanup(func() { bloodBaseURL, bloodGOOS, bloodGOARCH = base, goos, goarch })
	bloodBaseURL, bloodGOOS, bloodGOARCH = "http://127.0.0.1:1", "plan9", "386"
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
	bloodOpen = func(app string, env ...string) error {
		f.opened = append(f.opened, bloodLaunch{app, env})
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

func TestFindBloodCases(t *testing.T) {
	t.Run("FindBlood", testFindBlood)
	t.Run("WakeBlood", testWakeBlood)
	t.Run("GoClackBinInAppImage", testGoClackBinInAppImage)
	t.Run("WakeBloodDownloads", testWakeBloodDownloads)
	t.Run("WakeBloodDownloadFails", testWakeBloodDownloadFails)
	t.Run("WakeBloodUpdatesCache", testWakeBloodUpdatesCache)
	t.Run("WakeBloodOffline", testWakeBloodOffline)
	t.Run("WakeBloodLeavesOwnBinaries", testWakeBloodLeavesOwnBinaries)
	t.Run("EndProcessHandover", testEndProcessHandover)
}

func testFindBlood(t *testing.T) {
	f := fakeBlood(t)
	config := t.TempDir()
	check := func(want string) {
		t.Helper()
		got, ok := findBlood(config)
		if got != want || ok != (want != "") {
			t.Errorf("findBlood() = %q, %v; want %q", got, ok, want)
		}
	}
	check("")
	f.onPath = filepath.Join(t.TempDir(), "on-path")
	check(f.onPath)
	cache := filepath.Join(config, "blood")
	if err := os.Mkdir(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	check(bloodBinary(t, cache, 0o755))     // the download beats PATH
	sibling := bloodBinary(t, f.dir, 0o755) // beats both
	check(sibling)
	env := bloodBinary(t, t.TempDir(), 0o755) // beats them all
	t.Setenv("CLACK_BLOOD_BIN", env)
	check(env)
	t.Setenv("CLACK_BLOOD_BIN", t.TempDir()) // a directory: skipped
	check(sibling)
	if runtime.GOOS != "windows" {
		t.Setenv("CLACK_BLOOD_BIN", bloodBinary(t, t.TempDir(), 0o644)) // not executable
		check(sibling)
	}
}

func testWakeBlood(t *testing.T) {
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
		fmt.Sprintf("CLACK_GO_PID=%d", os.Getpid()),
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

func testGoClackBinInAppImage(t *testing.T) {
	fakeBlood(t)
	bloodExecutable = func() (string, error) { return "/tmp/.mount_ClackXYZ/usr/bin/clack", nil }
	t.Setenv("APPIMAGE", "/opt/Clack.AppImage")
	if got, err := goClackBin(); err != nil || got != "/opt/Clack.AppImage" {
		t.Errorf("goClackBin() = %q, %v", got, err)
	}
}

const (
	bloodPayload = "synthetic vessel"
	bloodLibrary = "synthetic renderer"
)

func bloodDigestBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func bloodDigest(s string) string { return bloodDigestBytes([]byte(s)) }

// bloodAppArchive packs a synthetic Clack Blood.app .tar.gz with payload as its
// executable.
func bloodAppArchive(t *testing.T, payload string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	files := []struct {
		name string
		body string
		mode int64
	}{
		{bloodApp + "/Contents/Info.plist", "<plist/>", 0o644},
		{bloodApp + "/Contents/Resources/AppIcon.icns", "synthetic-icns", 0o644},
		{bloodApp + "/Contents/MacOS/" + bloodName, payload, 0o755},
	}
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name:     f.name,
			Typeflag: tar.TypeReg,
			Mode:     f.mode,
			Size:     int64(len(f.body)),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, f.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// bloodRelease serves a synthetic blood-latest release for goos (linux/amd64
// or darwin/arm64), with SHA256SUMS.txt naming binSum, libSum (linux) and
// pkgSum (darwin). A status other than 200 answers every request with it. hits
// counts requests.
func bloodRelease(t *testing.T, goos, binSum, libSum string, status int) (hits *atomic.Int32) {
	t.Helper()
	pkg := bloodAppArchive(t, bloodPayload)
	return bloodReleaseWithPkg(t, goos, binSum, libSum, pkg, bloodDigestBytes(pkg), status)
}

func bloodReleaseWithPkg(t *testing.T, goos, binSum, libSum string, pkg []byte, pkgSum string, status int) (hits *atomic.Int32) {
	t.Helper()
	hits = new(atomic.Int32)
	arch := map[string]string{"linux": "amd64", "darwin": "arm64"}[goos]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch {
		case status != http.StatusOK:
			w.WriteHeader(status)
		case r.URL.Path == "/SHA256SUMS.txt":
			fmt.Fprintf(w, "%s  clack-blood-%s-%s\n%s *libwgpu_native.so\n%s  %s\n",
				binSum, goos, arch, libSum, pkgSum, bloodAppAsset)
		case r.URL.Path == "/clack-blood-"+goos+"-"+arch:
			io.WriteString(w, bloodPayload)
		case r.URL.Path == "/libwgpu_native.so":
			io.WriteString(w, bloodLibrary)
		case r.URL.Path == "/"+bloodAppAsset:
			w.Write(pkg)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	bloodBaseURL, bloodGOOS, bloodGOARCH = srv.URL, goos, arch
	return hits
}

func testWakeBloodDownloads(t *testing.T) {
	for _, c := range []struct {
		goos     string
		requests int32 // the sums, the binary (or .app tarball) and on Linux its renderer
	}{{"linux", 3}, {"darwin", 2}} {
		t.Run(c.goos, func(t *testing.T) {
			f := fakeBlood(t)
			a, _, _ := fakePrefsApp(t)
			hits := bloodRelease(t, c.goos, bloodDigest(bloodPayload), bloodDigest(bloodLibrary), http.StatusOK)
			want := bloodCache(a.opts.ConfigDir)
			bloodDir := filepath.Join(absPath(a.opts.ConfigDir), "blood")
			lib := filepath.Join(bloodDir, "libwgpu_native.so")
			legacy := filepath.Join(bloodDir, bloodName)
			if c.goos == "darwin" {
				// Pre-bundle bare binary should be cleaned up once the .app unpacks.
				if err := os.MkdirAll(bloodDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(legacy, []byte("old bare"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			launch := func(requests int32) {
				t.Helper()
				a.bloodAwake = false // as in the next Clack
				if c.goos == "darwin" {
					n := len(f.opened)
					if err := wake(t, a); err != nil {
						t.Fatal(err)
					}
					wantApp := filepath.Join(bloodDir, bloodApp)
					if len(f.opened) != n+1 || f.opened[n].bin != wantApp || len(f.started) != 0 || a.bloodOmen != "" {
						t.Fatalf("opened %+v, started %+v, status %q; want %s once more", f.opened, f.started, a.bloodOmen, wantApp)
					}
				} else {
					n := len(f.started)
					if err := wake(t, a); err != nil {
						t.Fatal(err)
					}
					if len(f.started) != n+1 || f.started[n].bin != want || len(f.opened) != 0 || a.bloodOmen != "" {
						t.Fatalf("launches %+v, opened %+v, status %q; want %s once more", f.started, f.opened, a.bloodOmen, want)
					}
				}
				if hits.Load() != requests {
					t.Errorf("%d requests, want %d", hits.Load(), requests)
				}
			}
			launch(c.requests)
			if got, err := os.ReadFile(want); err != nil || string(got) != bloodPayload || !runnable(want) {
				t.Errorf("cached %q (%v), runnable %v", got, err, runnable(want))
			}
			got, err := os.ReadFile(lib)
			if c.goos == "linux" && string(got) != bloodLibrary {
				t.Errorf("renderer %q (%v)", got, err)
			}
			if c.goos == "darwin" {
				if !os.IsNotExist(err) {
					t.Errorf("macOS fetched the Linux renderer (%v)", err)
				}
				if _, err := os.Stat(legacy); !os.IsNotExist(err) {
					t.Errorf("legacy bare binary was not removed (%v)", err)
				}
				plist := filepath.Join(bloodDir, bloodApp, "Contents", "Info.plist")
				if _, err := os.Stat(plist); err != nil {
					t.Errorf("bundle missing Info.plist: %v", err)
				}
			}
			launch(c.requests + 1) // cached: only the sums are asked for

			if c.goos == "linux" { // the missing half is downloaded again
				if err := os.Remove(lib); err != nil {
					t.Fatal(err)
				}
				launch(c.requests + 3) // the sums and the renderer
			}
		})
	}
}

func testWakeBloodDownloadFails(t *testing.T) {
	good, bad := bloodDigest(bloodPayload), strings.Repeat("0", 64)
	lib := bloodDigest(bloodLibrary)
	for _, c := range []struct {
		name           string
		binSum, libSum string
		status         int
		want           error
		says           string
	}{
		{"bad binary checksum", bad, lib, http.StatusOK, errBloodChecksum, bloodTainted},
		{"bad renderer checksum", good, bad, http.StatusOK, errBloodChecksum, bloodTainted},
		{"not found", good, lib, http.StatusNotFound, errBloodDownload, bloodUnreached},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := fakeBlood(t)
			a, _, _ := fakePrefsApp(t)
			bloodRelease(t, "linux", c.binSum, c.libSum, c.status)
			if err := wake(t, a); !errors.Is(err, c.want) {
				t.Fatalf("wake: %v, want %v", err, c.want)
			}
			if len(f.started) != 0 || f.exits != 0 || a.bloodAwake || a.bloodOmen != c.says {
				t.Errorf("%d launches, %d quits, awake %v, status %q", len(f.started), f.exits, a.bloodAwake, a.bloodOmen)
			}
			left, err := os.ReadDir(filepath.Dir(bloodCache(a.opts.ConfigDir)))
			if len(left) != 0 || (err != nil && !os.IsNotExist(err)) {
				t.Errorf("left behind %v (%v)", left, err)
			}
		})
	}
	t.Run("darwin bad bundle checksum", func(t *testing.T) {
		f := fakeBlood(t)
		a, _, _ := fakePrefsApp(t)
		pkg := bloodAppArchive(t, bloodPayload)
		bloodReleaseWithPkg(t, "darwin", good, lib, pkg, bad, http.StatusOK)
		if err := wake(t, a); !errors.Is(err, errBloodChecksum) {
			t.Fatalf("wake: %v, want %v", err, errBloodChecksum)
		}
		if len(f.opened) != 0 || f.exits != 0 || a.bloodOmen != bloodTainted {
			t.Errorf("opened %d, quits %d, status %q", len(f.opened), f.exits, a.bloodOmen)
		}
	})
	t.Run("darwin bad inner binary checksum", func(t *testing.T) {
		f := fakeBlood(t)
		a, _, _ := fakePrefsApp(t)
		pkg := bloodAppArchive(t, "wrong inner payload")
		bloodReleaseWithPkg(t, "darwin", good, lib, pkg, bloodDigestBytes(pkg), http.StatusOK)
		if err := wake(t, a); !errors.Is(err, errBloodChecksum) {
			t.Fatalf("wake: %v, want %v", err, errBloodChecksum)
		}
		if len(f.opened) != 0 || f.exits != 0 || a.bloodOmen != bloodTainted {
			t.Errorf("opened %d, quits %d, status %q", len(f.opened), f.exits, a.bloodOmen)
		}
	})
}

func testEndProcessHandover(t *testing.T) {
	a, _, _ := fakePrefsApp(t)
	var got string
	a.opts.EndProcess = func(why string) { got = why }
	a.endProcess("handed over to the Blood Engine")
	if got != "handed over to the Blood Engine" || !a.quitting.Load() {
		t.Fatalf("endProcess: got %q, quitting %v", got, a.quitting.Load())
	}
}

// bloodCached puts a downloaded clack-blood and its renderer in the cache.
func bloodCached(t *testing.T, configDir, bin, lib string) (binPath, libPath string) {
	t.Helper()
	binPath = bloodCache(configDir)
	libPath = filepath.Join(filepath.Dir(binPath), bloodWGPU)
	if err := os.MkdirAll(filepath.Dir(binPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binPath, []byte(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(libPath, []byte(lib), 0o755); err != nil {
		t.Fatal(err)
	}
	return binPath, libPath
}

func testWakeBloodUpdatesCache(t *testing.T) {
	const oldBin, oldLib = "synthetic old vessel", "synthetic old renderer"
	good, lib := bloodDigest(bloodPayload), bloodDigest(bloodLibrary)
	bad := strings.Repeat("0", 64)
	for _, c := range []struct {
		name             string
		haveBin, haveLib string
		binSum, libSum   string
		status           int
		wantBin, wantLib string
		requests         int32
	}{
		{"current", bloodPayload, bloodLibrary, good, lib, http.StatusOK, bloodPayload, bloodLibrary, 1},
		{"new binary", oldBin, bloodLibrary, good, lib, http.StatusOK, bloodPayload, bloodLibrary, 2},
		{"new renderer", bloodPayload, oldLib, good, lib, http.StatusOK, bloodPayload, bloodLibrary, 2},
		{"both new", oldBin, oldLib, good, lib, http.StatusOK, bloodPayload, bloodLibrary, 3},
		{"no sums", oldBin, oldLib, good, lib, http.StatusNotFound, oldBin, oldLib, 1},
		{"bad update", oldBin, oldLib, bad, lib, http.StatusOK, oldBin, oldLib, 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := fakeBlood(t)
			a, _, _ := fakePrefsApp(t)
			hits := bloodRelease(t, "linux", c.binSum, c.libSum, c.status)
			bin, so := bloodCached(t, a.opts.ConfigDir, c.haveBin, c.haveLib)
			if err := wake(t, a); err != nil {
				t.Fatal(err)
			}
			if len(f.started) != 1 || f.started[0].bin != bin || f.exits != 1 || a.bloodOmen != "" {
				t.Fatalf("launches %+v, %d quits, status %q", f.started, f.exits, a.bloodOmen)
			}
			for path, want := range map[string]string{bin: c.wantBin, so: c.wantLib} {
				if got, err := os.ReadFile(path); err != nil || string(got) != want {
					t.Errorf("%s holds %q (%v), want %q", filepath.Base(path), got, err, want)
				}
			}
			if !runnable(bin) {
				t.Error("the cached binary can't be run")
			}
			if hits.Load() != c.requests {
				t.Errorf("%d requests, want %d", hits.Load(), c.requests)
			}
			if left, err := filepath.Glob(filepath.Join(filepath.Dir(bin), "*.part")); err != nil || len(left) != 0 {
				t.Errorf("left behind %v (%v)", left, err)
			}
		})
	}
}

// With GitHub out of reach the cached copy still launches.
func testWakeBloodOffline(t *testing.T) {
	f := fakeBlood(t) // bloodBaseURL refuses connections
	a, _, _ := fakePrefsApp(t)
	bloodGOOS, bloodGOARCH = "linux", "amd64"
	bin, _ := bloodCached(t, a.opts.ConfigDir, bloodPayload, bloodLibrary)
	if err := wake(t, a); err != nil {
		t.Fatal(err)
	}
	if len(f.started) != 1 || f.started[0].bin != bin || f.exits != 1 {
		t.Fatalf("launches %+v, %d quits", f.started, f.exits)
	}
}

// Only the downloaded copy is updated, not one the user chose.
func testWakeBloodLeavesOwnBinaries(t *testing.T) {
	for _, where := range []string{"env", "env naming the cache", "sibling", "path"} {
		t.Run(where, func(t *testing.T) {
			f := fakeBlood(t)
			a, _, _ := fakePrefsApp(t)
			hits := bloodRelease(t, "linux", bloodDigest(bloodPayload), bloodDigest(bloodLibrary), http.StatusOK)
			var want string
			switch where {
			case "env":
				bloodCached(t, a.opts.ConfigDir, "synthetic old vessel", bloodLibrary)
				want = bloodBinary(t, t.TempDir(), 0o755)
				t.Setenv("CLACK_BLOOD_BIN", want)
			case "env naming the cache":
				want, _ = bloodCached(t, a.opts.ConfigDir, "synthetic old vessel", bloodLibrary)
				t.Setenv("CLACK_BLOOD_BIN", want)
			case "sibling":
				want = bloodBinary(t, f.dir, 0o755)
			case "path":
				want = bloodBinary(t, t.TempDir(), 0o755)
				f.onPath = want
			}
			if err := wake(t, a); err != nil {
				t.Fatal(err)
			}
			if len(f.started) != 1 || f.started[0].bin != want || hits.Load() != 0 {
				t.Fatalf("launches %+v after %d requests, want %s after none", f.started, hits.Load(), want)
			}
		})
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
		seek := func() bool { return p.vessel != vesselUnknown && p.vessel != vesselSeeking }
		// no build for this platform and none here: the switch is off for
		// good, and the card says why before any click
		if r, ok := find("toggle", "blood_engine"); !ok || r.On || r.Enabled || r.Label != "Blood" {
			t.Fatalf("dark %v: switch %+v (drawn %v)", dark, r, ok)
		}
		waitFor(t, a, "the look for a vessel", seek)
		if r, ok := find("text", "blood_engine_status"); !ok || r.Label != "No vessel exists for plan9/386 yet." {
			t.Errorf("dark %v: status %q, want no vessel for the platform", dark, r.Label)
		}
		p.clicks["blood_engine"].Click()
		if r, _ := find("toggle", "blood_engine"); r.On || r.Enabled || a.bloodWaking || f.exits != 0 {
			t.Errorf("dark %v: on %v, enabled %v, waking %v, %d quits without a vessel", dark, r.On, r.Enabled, a.bloodWaking, f.exits)
		}
		// a published build turns the switch on without one on this machine
		goos, goarch := bloodGOOS, bloodGOARCH
		bloodGOOS, bloodGOARCH, p.vessel = "linux", "amd64", vesselUnknown
		if r, _ := find("toggle", "blood_engine"); !r.Enabled {
			t.Errorf("dark %v: the switch is off on a platform with a build", dark)
		}
		bloodGOOS, bloodGOARCH = goos, goarch

		click := func() {
			t.Helper()
			p.clicks["blood_engine"].Click()
			pageRows(t, a, p, clackTabID)
			waitFor(t, a, "the launch", func() bool { return !a.bloodWaking })
		}
		// and so does one built here
		bloodBinary(t, f.dir, 0o755)
		p.vessel = vesselUnknown
		find("toggle", "blood_engine")
		waitFor(t, a, "the look for a vessel", seek)
		if _, ok := find("text", "blood_engine_status"); ok {
			t.Errorf("dark %v: a status before any click", dark)
		}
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
