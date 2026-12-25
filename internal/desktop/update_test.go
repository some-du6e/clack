package desktop

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestUpdater(t *testing.T) {
	t.Run("CleanStages", testCleanStages)
	t.Run("LogTail", testLogTail)
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		latest, current string
		want            bool
	}{
		{"v0.2.0", "v0.1.0", true},
		{"v0.1.0", "v0.1.0", false},
		{"v0.1.0", "v0.2.0", false},
		{"v1.0.0", "v0.99.99", true},
		{"v0.10.0", "v0.9.0", true},
		{"v0.1.0", "v0.1.0-rc.1", true},
		{"v0.1.0-rc.2", "v0.1.0-rc.1", true},
		{"v0.1.0-rc.10", "v0.1.0-rc.9", true},
		{"v0.1.0-rc.1", "v0.1.0", false},
		{"v0.1.0-beta", "v0.1.0-alpha", true},
		{"v0.1.0-alpha.1", "v0.1.0-alpha", true},
		{"v0.1.0+build.5", "v0.1.0", false},
		{"v0.2.0", "dev", false},
		{"nightly", "v0.1.0", false},
		{"v0.2", "v0.1.0", false},
	} {
		if got := Newer(c.latest, c.current); got != c.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.latest, c.current, got, c.want)
		}
	}
	if Released("dev") || !Released("v0.0.0-test.3") {
		t.Fatal("Released")
	}
}

// The asset names of a real release (v0.1.0-alpha.8, release.yml).
var alpha8 = []string{
	"Clack-0.1.0-alpha.8-aarch64.AppImage", "Clack-0.1.0-alpha.8-macos-universal.dmg",
	"Clack-0.1.0-alpha.8-macos-universal.zip", "Clack-0.1.0-alpha.8-windows-amd64-setup.exe",
	"Clack-0.1.0-alpha.8-windows-amd64.zip", "Clack-0.1.0-alpha.8-windows-arm64.zip",
	"Clack-0.1.0-alpha.8-x86_64.AppImage", "clack-0.1.0-alpha.8.aarch64.rpm",
	"clack-0.1.0-alpha.8.x86_64.rpm", "clack_0.1.0-alpha.8_amd64.deb", "clack_0.1.0-alpha.8_arm64.deb",
	"SHA256SUMS",
}

func release(tag string, names ...string) Release {
	r := Release{Tag: tag}
	for _, n := range names {
		r.Assets = append(r.Assets, Asset{Name: n, URL: "https://github.com/some-du6e/clack/releases/download/" + tag + "/" + n, Size: 10})
	}
	return r
}

func TestDetectInstall(t *testing.T) {
	files := map[string]bool{"/home/k/Apps/Clack.AppImage": true}
	globs := map[string][]string{`C:\Users\k\AppData\Local\Programs\Clack\unins*.exe`: {`C:\Users\k\AppData\Local\Programs\Clack\unins000.exe`}}
	owners := map[string]InstallKind{"/usr/bin/clack": KindDeb, "/usr/local/bin/clack": KindUnknown, "/opt/clack/clack": KindRPM}
	for _, c := range []struct {
		goos, exe, appimage string
		kind                InstallKind
		target              string
	}{
		{"darwin", "/Applications/Clack.app/Contents/MacOS/clack", "", KindMacApp, "/Applications/Clack.app"},
		{"darwin", "/Users/k/Downloads/Clack 2.app/Contents/MacOS/clack", "", KindMacApp, "/Users/k/Downloads/Clack 2.app"},
		{"darwin", "/Users/k/go/bin/clack", "", KindUnknown, ""},
		{"windows", `C:\Users\k\AppData\Local\Programs\Clack\Clack.exe`, "", KindWinInstaller, `C:\Users\k\AppData\Local\Programs\Clack\Clack.exe`},
		{"windows", `D:\Tools\Clack\Clack.exe`, "", KindWinPortable, `D:\Tools\Clack\Clack.exe`},
		{"linux", "/tmp/.mount_ClackXYZ/usr/bin/clack", "/home/k/Apps/Clack.AppImage", KindAppImage, "/home/k/Apps/Clack.AppImage"},
		{"linux", "/usr/bin/clack", "/home/k/gone.AppImage", KindDeb, ""}, // a stale $APPIMAGE
		{"linux", "/usr/bin/clack", "", KindDeb, ""},
		{"linux", "/opt/clack/clack", "", KindRPM, ""},
		{"linux", "/usr/local/bin/clack", "", KindLinuxBinary, ""},
		{"freebsd", "/usr/local/bin/clack", "", KindUnknown, ""},
	} {
		if c.goos == "windows" && runtime.GOOS != "windows" || c.goos != "windows" && runtime.GOOS == "windows" {
			continue // filepath separators
		}
		in := detectInstall(probe{
			goos: c.goos, goarch: "amd64", exe: c.exe,
			getenv: func(k string) string {
				if k == "APPIMAGE" {
					return c.appimage
				}
				return ""
			},
			glob:   func(p string) ([]string, error) { return globs[p], nil },
			isFile: func(p string) bool { return files[p] },
			owner:  func(p string) InstallKind { return owners[p] },
		})
		if in.Kind != c.kind || in.Target != c.target {
			t.Errorf("%s %s: %q %q, want %q %q", c.goos, c.exe, in.Kind, in.Target, c.kind, c.target)
		}
	}
}

func TestPickAsset(t *testing.T) {
	r := release("v0.1.0-alpha.8", alpha8...)
	for _, c := range []struct {
		kind   InstallKind
		goarch string
		want   string
	}{
		{KindMacApp, "arm64", "Clack-0.1.0-alpha.8-macos-universal.dmg"},
		{KindMacApp, "amd64", "Clack-0.1.0-alpha.8-macos-universal.dmg"},
		{KindWinInstaller, "amd64", "Clack-0.1.0-alpha.8-windows-amd64-setup.exe"},
		{KindWinPortable, "amd64", "Clack-0.1.0-alpha.8-windows-amd64.zip"},
		{KindWinPortable, "arm64", "Clack-0.1.0-alpha.8-windows-arm64.zip"},
		{KindAppImage, "amd64", "Clack-0.1.0-alpha.8-x86_64.AppImage"},
		{KindAppImage, "arm64", "Clack-0.1.0-alpha.8-aarch64.AppImage"},
		{KindLinuxBinary, "amd64", "Clack-0.1.0-alpha.8-x86_64.AppImage"},
		{KindDeb, "amd64", "clack_0.1.0-alpha.8_amd64.deb"},
		{KindDeb, "arm64", "clack_0.1.0-alpha.8_arm64.deb"},
		{KindRPM, "amd64", "clack-0.1.0-alpha.8.x86_64.rpm"},
		{KindRPM, "arm64", "clack-0.1.0-alpha.8.aarch64.rpm"},
		{KindUnknown, "amd64", ""},
		{KindAppImage, "riscv64", ""},
	} {
		a, err := Install{Kind: c.kind, GOARCH: c.goarch}.PickAsset(r)
		if a.Name != c.want || (c.want == "") != errors.Is(err, ErrNoAsset) {
			t.Errorf("%s/%s: %q %v, want %q", c.kind, c.goarch, a.Name, err, c.want)
		}
	}
	// a release without the dmg falls back to the zip
	noDMG := release("v0.2.0", "Clack-0.2.0-macos-universal.zip", "SHA256SUMS")
	if a, _ := (Install{Kind: KindMacApp}).PickAsset(noDMG); a.Name != "Clack-0.2.0-macos-universal.zip" {
		t.Errorf("mac without dmg: %q", a.Name)
	}
	// a name that only looks right isn't taken
	odd := release("v0.2.0", "Clack-0.2.0-macos-universal.dmg.sig", "SHA256SUMS")
	if _, err := (Install{Kind: KindMacApp}).PickAsset(odd); !errors.Is(err, ErrNoAsset) {
		t.Errorf("picked a lookalike: %v", err)
	}
}

func TestParseReleases(t *testing.T) {
	list := `[{"tag_name":"v0.1.0-alpha.7","prerelease":true},{"tag_name":"v0.2.0","draft":true},
		{"tag_name":"v0.1.0-alpha.10","prerelease":true},{"tag_name":"nightly"},{"tag_name":"v0.1.0-alpha.9","prerelease":true}]`
	r, err := parseReleases([]byte(list))
	if err != nil || r.Tag != "v0.1.0-alpha.10" {
		t.Errorf("list: %q %v", r.Tag, err)
	}
	r, err = parseReleases([]byte(`{"tag_name":"v0.3.0","assets":[{"name":"SHA256SUMS","browser_download_url":"https://x/y","size":5}]}`))
	if err != nil || r.Tag != "v0.3.0" || len(r.Assets) != 1 || r.Assets[0].Size != 5 {
		t.Errorf("object: %+v %v", r, err)
	}
	if _, err := parseReleases([]byte(`[{"tag_name":"v1.0.0","draft":true}]`)); err == nil {
		t.Error("only drafts: no error")
	}
	// pre-release builds follow the pre-release channel
	if u := releasesURL("v0.1.0-alpha.8"); u != ReleaseListURL {
		t.Errorf("pre-release build checks %s", u)
	}
	if u := releasesURL("v0.1.0"); u != ReleasesURL {
		t.Errorf("release build checks %s", u)
	}
}

// fakeReleases is a local GitHub: the releases API, release downloads (with
// Range support) and SHA256SUMS.
type fakeReleases struct {
	srv   *httptest.Server
	mu    sync.Mutex
	files map[string][]byte // served bytes
	sums  map[string][]byte // what SHA256SUMS lists (default: files)
	// cut: serve only this many bytes of the next n requests for a file,
	// then drop the connection.
	cut      map[string]int
	cutTimes map[string]int
	ranges   []string // Range headers seen
	extra    map[string][]byte
	gets     map[string]int
}

func newFakeReleases(t *testing.T) *fakeReleases {
	f := &fakeReleases{files: map[string][]byte{}, sums: map[string][]byte{}, cut: map[string]int{}, cutTimes: map[string]int{}, extra: map[string][]byte{}, gets: map[string]int{}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeReleases) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	name := strings.TrimPrefix(r.URL.Path, "/download/")
	f.gets[name]++
	if strings.HasPrefix(r.URL.Path, "/redirect/") {
		http.Redirect(w, r, r.URL.Query().Get("to"), http.StatusFound)
		return
	}
	if name == "SHA256SUMS" {
		var b bytes.Buffer
		for n, body := range f.files {
			if s, ok := f.sums[n]; ok {
				if s != nil {
					fmt.Fprintf(&b, "%x  %s\n", sha256.Sum256(s), n)
				}
				continue
			}
			fmt.Fprintf(&b, "%x  %s\n", sha256.Sum256(body), n)
		}
		w.Write(b.Bytes())
		return
	}
	body, ok := f.files[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	body = append(body, f.extra[name]...)
	f.ranges = append(f.ranges, r.Header.Get("Range"))
	if n := f.cut[name]; n > 0 && f.cutTimes[name] > 0 {
		f.cutTimes[name]--
		start := 0
		if rg := r.Header.Get("Range"); rg != "" {
			fmt.Sscanf(rg, "bytes=%d-", &start)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(body)-1, len(body)))
			w.Header().Set("Content-Length", fmt.Sprint(len(body)-start))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		}
		w.Write(body[start:min(len(body), start+n)])
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler) // drop the connection mid-body
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
}

func (f *fakeReleases) url(name string) string { return f.srv.URL + "/download/" + name }

// release lists the files with their real sizes (or size, if given).
func (f *fakeReleases) release(tag string, names ...string) Release {
	r := Release{Tag: tag}
	for _, n := range names {
		r.Assets = append(r.Assets, Asset{Name: n, URL: f.url(n), Size: int64(len(f.files[n]))})
	}
	r.Assets = append(r.Assets, Asset{Name: "SHA256SUMS", URL: f.url("SHA256SUMS")})
	return r
}

func (f *fakeReleases) updater(t *testing.T) *Updater {
	return &Updater{Dir: t.TempDir(), UserAgent: "clack/v0.1.0", Transport: f.srv.Client().Transport,
		Hosts: []string{"127.0.0.1"}, Backoff: time.Millisecond}
}

func payload(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i * 7)
	}
	return b
}

// noInstall fails the test if anything runs a command (an installer, a
// mount, a relaunch) or starts the helper.
func noInstall(t *testing.T) {
	t.Helper()
	oldRun, oldStart := runCmd, startCmd
	runCmd = func(ctx context.Context, name string, args ...string) error {
		t.Errorf("ran %s %v without the click", name, args)
		return nil
	}
	startCmd = func(name string, args ...string) error {
		t.Errorf("started %s %v without the click", name, args)
		return nil
	}
	t.Cleanup(func() { runCmd, startCmd = oldRun, oldStart })
}

func TestDownloadVerifies(t *testing.T) {
	noInstall(t)
	f := newFakeReleases(t)
	const name = "Clack-0.2.0-macos-universal.dmg"
	f.files[name] = payload(100_000)
	u := f.updater(t)
	r := f.release("v0.2.0", name)
	pkg, err := u.Download(context.Background(), r, r.Assets[0])
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(pkg.Path)
	if !bytes.Equal(b, f.files[name]) || pkg.Path != u.Path("v0.2.0", name) || pkg.SHA256 != fmt.Sprintf("%x", sha256.Sum256(b)) {
		t.Fatalf("package %+v", pkg)
	}
	// already there: not fetched again
	gets := f.gets[name]
	if _, err := u.Download(context.Background(), r, r.Assets[0]); err != nil || f.gets[name] != gets {
		t.Errorf("second download: %v, %d fetches", err, f.gets[name]-gets)
	}
	// a newer release's download replaces the older one's directory
	f.files["Clack-0.3.0-macos-universal.dmg"] = payload(10)
	r3 := f.release("v0.3.0", "Clack-0.3.0-macos-universal.dmg")
	if _, err := u.Download(context.Background(), r3, r3.Assets[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(u.Dir, "v0.2.0")); !os.IsNotExist(err) {
		t.Errorf("old release's download kept: %v", err)
	}
}

func TestDownloadTampered(t *testing.T) {
	noInstall(t)
	f := newFakeReleases(t)
	const name = "clack_0.2.0_amd64.deb"
	f.files[name] = payload(5000)
	f.sums[name] = append(payload(4999), 1) // SHA256SUMS lists other bytes
	u := f.updater(t)
	r := f.release("v0.2.0", name)
	_, err := u.Download(context.Background(), r, r.Assets[0])
	if !errors.Is(err, ErrChecksum) {
		t.Fatalf("tampered: %v", err)
	}
	for _, p := range []string{u.Path("v0.2.0", name), u.Path("v0.2.0", name) + ".part"} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s kept after a mismatch", filepath.Base(p))
		}
	}
	// the bytes change after a good download: Prepare re-checks before installing
	f.sums = map[string][]byte{}
	pkg, err := u.Download(context.Background(), r, r.Assets[0])
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(pkg.Path, []byte("evil"), 0o600)
	if _, err := Prepare(context.Background(), Install{Kind: KindDeb}, pkg); !errors.Is(err, ErrChecksum) {
		t.Errorf("Prepare of a changed package: %v", err)
	}
	// no entry in SHA256SUMS, or no SHA256SUMS at all: never offered
	f.sums[name] = nil
	os.Remove(pkg.Path)
	if _, err := u.Download(context.Background(), r, r.Assets[0]); !errors.Is(err, ErrNoChecksum) {
		t.Errorf("missing entry: %v", err)
	}
	noSums := Release{Tag: "v0.2.0", Assets: r.Assets[:1]}
	if _, err := u.Download(context.Background(), noSums, r.Assets[0]); !errors.Is(err, ErrNoChecksum) {
		t.Errorf("no SHA256SUMS: %v", err)
	}
	if _, err := os.Stat(u.Path("v0.2.0", name)); !os.IsNotExist(err) {
		t.Error("an unverified package is on disk")
	}
}

func TestParseSums(t *testing.T) {
	h := strings.Repeat("ab", 32)
	sums := []byte("# comment\n" + h + "  a.dmg\n" + strings.Repeat("cd", 32) + " *b.zip\nzz  c.deb\n" + h + "  a.dmg.sig\n")
	if s, ok := ParseSums(sums, "a.dmg"); !ok || s != h {
		t.Errorf("a.dmg: %q %v", s, ok)
	}
	if s, ok := ParseSums(sums, "b.zip"); !ok || s != strings.Repeat("cd", 32) {
		t.Errorf("b.zip (binary mode): %q %v", s, ok)
	}
	for _, n := range []string{"c.deb", "missing", "a"} {
		if _, ok := ParseSums(sums, n); ok {
			t.Errorf("%s: found", n)
		}
	}
}

// A dropped connection resumes with a Range request where it stopped.
func TestDownloadResumes(t *testing.T) {
	noInstall(t)
	f := newFakeReleases(t)
	const name = "Clack-0.2.0-x86_64.AppImage"
	f.files[name] = payload(300_000)
	f.cut[name], f.cutTimes[name] = 70_000, 2 // two drops
	u := f.updater(t)
	r := f.release("v0.2.0", name)
	pkg, err := u.Download(context.Background(), r, r.Assets[0])
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(pkg.Path); !bytes.Equal(b, f.files[name]) {
		t.Fatal("resumed download differs")
	}
	if len(f.ranges) != 3 || f.ranges[0] != "" || !strings.HasPrefix(f.ranges[1], "bytes=") || f.ranges[1] == f.ranges[2] {
		t.Errorf("Range headers %q", f.ranges)
	}
	// out of attempts: the error, and the partial file kept for next time
	f.files["b.AppImage"] = payload(300_000)
	f.cut["b.AppImage"], f.cutTimes["b.AppImage"] = 1000, 10
	u.Attempts = 2
	rb := f.release("v0.2.0", "b.AppImage")
	if _, err := u.Download(context.Background(), rb, rb.Assets[0]); err == nil {
		t.Fatal("no error after the attempts ran out")
	}
	if fi, err := os.Stat(u.Path("v0.2.0", "b.AppImage") + ".part"); err != nil || fi.Size() != 2000 {
		t.Errorf("partial download: %v %v", fi, err)
	}
	f.cutTimes["b.AppImage"] = 0
	if _, err := u.Download(context.Background(), rb, rb.Assets[0]); err != nil {
		t.Errorf("finishing the partial download: %v", err)
	}
	if last := f.ranges[len(f.ranges)-1]; last != "bytes=2000-" {
		t.Errorf("didn't resume from 2000: %q", last)
	}
}

func TestDownloadCap(t *testing.T) {
	noInstall(t)
	f := newFakeReleases(t)
	f.files["big.dmg"] = payload(50_000)
	u := f.updater(t)
	u.MaxSize = 10_000
	r := f.release("v0.2.0", "big.dmg")
	// the release declares more than the cap: not even fetched
	if _, err := u.Download(context.Background(), r, r.Assets[0]); !errors.Is(err, ErrTooLarge) || f.gets["big.dmg"] != 0 {
		t.Errorf("declared too large: %v, %d fetches", err, f.gets["big.dmg"])
	}
	// the server sends more than the release declared: cut off, not kept
	f.files["small.dmg"] = payload(5_000)
	f.extra["small.dmg"] = payload(20_000)
	r = f.release("v0.2.0", "small.dmg")
	if _, err := u.Download(context.Background(), r, r.Assets[0]); !errors.Is(err, ErrTooLarge) {
		t.Errorf("body past the declared size: %v", err)
	}
	if _, err := os.Stat(u.Path("v0.2.0", "small.dmg") + ".part"); !os.IsNotExist(err) {
		t.Error("oversized partial kept")
	}
	// no declared size: the cap applies
	delete(f.extra, "small.dmg")
	f.files["nosize.dmg"] = payload(20_000)
	r = f.release("v0.2.0", "nosize.dmg")
	r.Assets[0].Size = 0
	if _, err := u.Download(context.Background(), r, r.Assets[0]); !errors.Is(err, ErrTooLarge) {
		t.Errorf("undeclared size over the cap: %v", err)
	}
}

func TestDownloadHosts(t *testing.T) {
	noInstall(t)
	f := newFakeReleases(t)
	f.files["a.dmg"] = payload(100)
	r := f.release("v0.2.0", "a.dmg")
	// only the allowed hosts, https only
	u := f.updater(t)
	u.Hosts = nil // GitHub's only
	if _, err := u.Download(context.Background(), r, r.Assets[0]); !errors.Is(err, ErrHost) {
		t.Errorf("127.0.0.1 with GitHub's hosts: %v", err)
	}
	u = f.updater(t)
	plain := r
	plain.Assets = []Asset{{Name: "a.dmg", URL: strings.Replace(f.url("a.dmg"), "https:", "http:", 1), Size: 100}, r.Assets[1]}
	if _, err := u.Download(context.Background(), plain, plain.Assets[0]); !errors.Is(err, ErrHost) {
		t.Errorf("plain http: %v", err)
	}
	// a redirect to another host is refused
	redir := r
	redir.Assets = []Asset{{Name: "a.dmg", URL: f.srv.URL + "/redirect/x?to=https://evil.example/a.dmg", Size: 100}, r.Assets[1]}
	if _, err := u.Download(context.Background(), redir, redir.Assets[0]); !errors.Is(err, ErrHost) {
		t.Errorf("redirect off GitHub: %v", err)
	}
	for _, c := range []struct {
		url string
		ok  bool
	}{
		{"https://github.com/some-du6e/clack/releases/download/v1/x", true},
		{"https://objects.githubusercontent.com/x", true},
		{"https://release-assets.githubusercontent.com/x", true},
		{"http://github.com/x", false},
		{"https://github.com.evil.example/x", false},
		{"https://api.github.com/x", false},
		{"https://slack.com/x", false},
	} {
		p, _ := url.Parse(c.url)
		if err := (&Updater{}).checkURL(p); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.url, err)
		}
	}
	// odd tag or file names never become paths
	bad := Release{Tag: "../x", Assets: r.Assets}
	if _, err := u.Download(context.Background(), bad, r.Assets[0]); err == nil {
		t.Error("tag ../x accepted")
	}
}

func TestLatestReleaseFromFake(t *testing.T) {
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		json.NewEncoder(w).Encode([]Release{{Tag: "v0.1.0-alpha.9", Prerelease: true, Assets: []Asset{{Name: "SHA256SUMS", URL: "https://github.com/x", Size: 1}}}, {Tag: "v0.1.0-alpha.8"}})
	}))
	defer srv.Close()
	t.Setenv("CLACK_UPDATE_URL", srv.URL)
	r, err := LatestRelease(context.Background(), "v0.1.0-alpha.8")
	if err != nil || r.Tag != "v0.1.0-alpha.9" || len(r.Assets) != 1 || !strings.Contains(r.URL, "/releases/tag/v0.1.0-alpha.9") {
		t.Fatalf("%+v %v", r, err)
	}
	if ua != "clack/v0.1.0-alpha.8" {
		t.Errorf("User-Agent %q", ua)
	}
}

// recordCmds replaces the command runners, recording what an install runs.
type recordCmds struct {
	mu      sync.Mutex
	ran     [][]string
	started [][]string
	fail    map[string]error // by command base name
}

func record(t *testing.T) *recordCmds {
	rc := &recordCmds{fail: map[string]error{}}
	oldRun, oldStart, oldLook := runCmd, startCmd, lookPath
	runCmd = func(ctx context.Context, name string, args ...string) error {
		rc.mu.Lock()
		defer rc.mu.Unlock()
		rc.ran = append(rc.ran, append([]string{name}, args...))
		return rc.fail[filepath.Base(name)]
	}
	startCmd = func(name string, args ...string) error {
		rc.mu.Lock()
		defer rc.mu.Unlock()
		rc.started = append(rc.started, append([]string{name}, args...))
		return nil
	}
	lookPath = func(name string) (string, error) {
		switch name {
		case "pkexec", "apt-get", "dnf", "xdg-open":
			return "/usr/bin/" + name, nil
		}
		return "", exec.ErrNotFound
	}
	t.Cleanup(func() { runCmd, startCmd, lookPath = oldRun, oldStart, oldLook })
	return rc
}

func pkgFor(t *testing.T, name string, body []byte) Package {
	dir := t.TempDir()
	p := filepath.Join(dir, name)
	os.WriteFile(p, body, 0o600)
	h := sha256.Sum256(body)
	return Package{Tag: "v0.2.0", Name: name, Path: p, SHA256: hex.EncodeToString(h[:])}
}

func TestPrepareWindowsInstaller(t *testing.T) {
	rc := record(t)
	pkg := pkgFor(t, "Clack-0.2.0-windows-amd64-setup.exe", []byte("MZsetup"))
	in := Install{Kind: KindWinInstaller, Exe: filepath.Join(t.TempDir(), "Clack.exe")}
	p, err := Prepare(context.Background(), in, pkg)
	if err != nil {
		t.Fatal(err)
	}
	want := append([]string{pkg.Path}, "/VERYSILENT", "/CURRENTUSER", "/SUPPRESSMSGBOXES", "/NORESTART", "/LOG="+pkg.Path+".log")
	if fmt.Sprint(p.Run) != fmt.Sprint(want) || fmt.Sprint(p.Relaunch) != fmt.Sprint([]string{in.Exe}) || p.PID != os.Getpid() {
		t.Errorf("plan %+v", p)
	}
	if len(rc.ran)+len(rc.started) != 0 {
		t.Errorf("Prepare ran %v %v; the installer runs after Clack exits", rc.ran, rc.started)
	}
	// the helper runs it, then relaunches
	waitExit = func(int, time.Duration) bool { return true }
	t.Cleanup(func() { waitExit = waitPID })
	if err := applyPlan(p, time.Second); err != nil {
		t.Fatal(err)
	}
	if len(rc.ran) != 1 || rc.ran[0][0] != pkg.Path || len(rc.started) != 1 || rc.started[0][0] != in.Exe {
		t.Errorf("ran %v, started %v", rc.ran, rc.started)
	}
}

func TestPrepareWindowsPortable(t *testing.T) {
	rc := record(t)
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	for name, body := range map[string]string{"Clack/Clack.exe": "MZnew", "Clack/README.txt": "readme", "Clack.exe": "MZwrong"} {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	zw.Close()
	pkg := pkgFor(t, "Clack-0.2.0-windows-amd64.zip", zb.Bytes())
	dir := t.TempDir()
	exe := filepath.Join(dir, "Clack.exe")
	os.WriteFile(exe, []byte("MZold"), 0o755)
	in := Install{Kind: KindWinPortable, Exe: exe, Target: exe}
	p, err := Prepare(context.Background(), in, pkg)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "MZold" {
		t.Fatal("Prepare replaced the running exe")
	}
	waitExit = func(int, time.Duration) bool { return true }
	t.Cleanup(func() { waitExit = waitPID })
	if err := applyPlan(p, time.Second); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "MZnew" {
		t.Errorf("after the swap: %q", b)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Errorf("left behind in Clack's folder: %v", ents)
	}
	if len(rc.started) != 1 || rc.started[0][0] != exe {
		t.Errorf("relaunch %v", rc.started)
	}
}

func TestPrepareAppImage(t *testing.T) {
	rc := record(t)
	pkg := pkgFor(t, "Clack-0.2.0-x86_64.AppImage", []byte("\x7fELFnew"))
	dir := t.TempDir()
	ai := filepath.Join(dir, "Clack-0.1.0-x86_64.AppImage") // the user's file keeps its name
	os.WriteFile(ai, []byte("\x7fELFold"), 0o755)
	p, err := Prepare(context.Background(), Install{Kind: KindAppImage, Target: ai}, pkg)
	if err != nil {
		t.Fatal(err)
	}
	waitExit = func(int, time.Duration) bool { return true }
	t.Cleanup(func() { waitExit = waitPID })
	if err := applyPlan(p, time.Second); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(ai)
	if b, _ := os.ReadFile(ai); string(b) != "\x7fELFnew" || (runtime.GOOS != "windows" && fi.Mode().Perm()&0o100 == 0) {
		t.Errorf("AppImage after the swap: %q %v", b, fi.Mode())
	}
	if len(rc.started) != 1 || rc.started[0][0] != ai {
		t.Errorf("relaunch %v", rc.started)
	}
	// a failed swap puts the old copy back
	os.WriteFile(ai, []byte("\x7fELFold"), 0o755)
	if err := installPlan(Plan{Swap: &Swap{Target: ai, New: filepath.Join(dir, "missing")}}); err == nil {
		t.Error("swap from a missing file succeeded")
	}
	if b, _ := os.ReadFile(ai); string(b) != "\x7fELFold" {
		t.Errorf("not rolled back: %q", b)
	}
}

type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e exitCode) ExitCode() int { return int(e) }

func TestPrepareLinuxPackages(t *testing.T) {
	rc := record(t)
	deb := pkgFor(t, "clack_0.2.0_amd64.deb", []byte("!<arch>"))
	in := Install{Kind: KindDeb, Exe: "/usr/bin/clack"}
	p, err := Prepare(context.Background(), in, deb)
	if err != nil {
		t.Fatal(err)
	}
	// pkexec asks for the password; nothing installs as root silently
	if want := []string{"/usr/bin/pkexec", "/usr/bin/apt-get", "install", "-y", deb.Path}; fmt.Sprint(rc.ran) != fmt.Sprint([][]string{want}) {
		t.Errorf("ran %v", rc.ran)
	}
	if fmt.Sprint(p.Relaunch) != "[/usr/bin/clack]" || p.Swap != nil {
		t.Errorf("plan %+v", p)
	}
	rpm := pkgFor(t, "clack-0.2.0.x86_64.rpm", []byte("rpm"))
	rc.ran = nil
	if _, err := Prepare(context.Background(), Install{Kind: KindRPM, Exe: "/usr/bin/clack"}, rpm); err != nil || rc.ran[0][1] != "/usr/bin/dnf" {
		t.Errorf("rpm: %v %v", err, rc.ran)
	}
	// the password dialog dismissed: cancelled, nothing else opens
	rc.ran, rc.started = nil, nil
	rc.fail["pkexec"] = exitCode(126)
	if _, err := Prepare(context.Background(), in, deb); !errors.Is(err, ErrCancelled) || len(rc.started) != 0 {
		t.Errorf("dismissed: %v %v", err, rc.started)
	}
	// no polkit agent: the software installer opens instead
	if runtime.GOOS != "linux" {
		return
	}
	rc.fail["pkexec"] = exitCode(127)
	if _, err := Prepare(context.Background(), in, deb); !errors.Is(err, ErrManual) || fmt.Sprint(rc.started) != fmt.Sprint([][]string{{"xdg-open", deb.Path}}) {
		t.Errorf("no agent: %v %v", err, rc.started)
	}
}

// waitPID sees a real process exit.
func TestWaitPID(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperSleep$")
	cmd.Env = append(os.Environ(), "CLACK_TEST_SLEEP=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }() // reap it (Unix)
	if waitPID(cmd.Process.Pid, 200*time.Millisecond) {
		t.Error("waitPID returned while the process runs")
	}
	if !waitPID(cmd.Process.Pid, 20*time.Second) {
		t.Error("waitPID timed out after the process exited")
	}
	<-done
}

func TestHelperSleep(t *testing.T) {
	if os.Getenv("CLACK_TEST_SLEEP") == "" {
		t.Skip("helper process for TestWaitPID")
	}
	time.Sleep(1500 * time.Millisecond)
}

// The helper's whole run through ApplyUpdate: plan file in, swap, log.
func TestApplyUpdateFromPlanFile(t *testing.T) {
	rc := record(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "Clack.exe")
	os.WriteFile(target, []byte("old"), 0o755)
	stage, _ := os.MkdirTemp(dir, stagePrefix)
	os.WriteFile(filepath.Join(stage, "Clack.exe"), []byte("new"), 0o755)
	plan := Plan{Tag: "v0.2.0", Stage: stage, Swap: &Swap{Target: target, New: filepath.Join(stage, "Clack.exe")}, Relaunch: []string{target}}
	b, _ := json.Marshal(plan)
	hd := t.TempDir()
	os.WriteFile(filepath.Join(hd, "plan.json"), b, 0o600)
	if err := ApplyUpdate(filepath.Join(hd, "plan.json")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "new" {
		t.Errorf("target %q", b)
	}
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Error("stage left behind")
	}
	if l, _ := os.ReadFile(filepath.Join(hd, "update.log")); !strings.Contains(string(l), "installed v0.2.0") {
		t.Errorf("log %q", l)
	}
	if len(rc.started) != 1 {
		t.Errorf("relaunch %v", rc.started)
	}
}

// The helper waits for the real process to exit before it swaps the
// executable (on Windows the running exe can't be replaced).
func TestApplyWaitsForExit(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "Clack")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	if err := copyFile(os.Args[0], exe, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestHelperSleep$")
	cmd.Env = append(os.Environ(), "CLACK_TEST_SLEEP=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	stage, _ := os.MkdirTemp(dir, stagePrefix)
	os.WriteFile(filepath.Join(stage, filepath.Base(exe)), []byte("new"), 0o755)
	p := Plan{PID: cmd.Process.Pid, Stage: stage, Swap: &Swap{Target: exe, New: filepath.Join(stage, filepath.Base(exe))}}
	if err := applyPlan(p, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	default:
		t.Error("swapped while the process still ran")
	}
	if b, _ := os.ReadFile(exe); string(b) != "new" {
		t.Errorf("exe after the swap: %d bytes", len(b))
	}
	if _, err := os.Stat(exe + ".clack-old"); !os.IsNotExist(err) {
		t.Errorf("old copy left: %v", err)
	}
	// a process that doesn't exit: nothing is touched
	cmd = exec.Command(os.Args[0], "-test.run=^TestHelperSleep$")
	cmd.Env = append(os.Environ(), "CLACK_TEST_SLEEP=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	os.WriteFile(filepath.Join(stage+"2"), []byte("newer"), 0o755)
	if err := applyPlan(Plan{PID: cmd.Process.Pid, Swap: &Swap{Target: exe, New: stage + "2"}}, 200*time.Millisecond); err == nil {
		t.Error("no error when Clack didn't exit")
	}
	if b, _ := os.ReadFile(exe); string(b) != "new" {
		t.Error("swapped although Clack didn't exit")
	}
}

// A release is only ready for this install once its package and
// SHA256SUMS are both uploaded: missing or still "open" is
// ErrAssetsPending (soon after publishing), not an available update.
func TestReadyAsset(t *testing.T) {
	mac := Install{Kind: KindMacApp, GOOS: "darwin", GOARCH: "arm64"}
	now := time.Date(2026, 11, 15, 3, 30, 0, 0, time.UTC)
	const tag = "v0.1.0-alpha.82"
	dmg := "Clack-0.1.0-alpha.82-macos-universal.dmg"
	ready := release(tag, dmg, "SHA256SUMS")
	for i := range ready.Assets {
		ready.Assets[i].State = "uploaded"
	}
	ready.PublishedAt = now.Add(-time.Minute)
	if a, err := mac.ReadyAsset(ready, now); err != nil || a.Name != dmg {
		t.Fatalf("uploaded: %+v %v", a, err)
	}
	pending := func(what string, r Release) {
		t.Helper()
		if _, err := mac.ReadyAsset(r, now); !errors.Is(err, ErrAssetsPending) {
			t.Errorf("%s: %v, want ErrAssetsPending", what, err)
		}
	}
	tagOnly := Release{Tag: tag, PublishedAt: now.Add(-time.Minute)}
	pending("no assets yet", tagOnly)
	pending("no assets, no publish time", Release{Tag: tag})
	open := ready
	open.Assets = append([]Asset(nil), ready.Assets...)
	open.Assets[0].State = "open"
	pending("package still uploading", open)
	noSums := ready
	noSums.Assets = ready.Assets[:1]
	pending("no SHA256SUMS yet", noSums)
	sumsOpen := ready
	sumsOpen.Assets = append([]Asset(nil), ready.Assets...)
	sumsOpen.Assets[1].State = "open"
	pending("SHA256SUMS still uploading", sumsOpen)
	others := release(tag, "clack_0.1.0-alpha.82_amd64.deb", "SHA256SUMS")
	others.PublishedAt = now.Add(-time.Minute)
	pending("other platforms' packages only", others)
	// no state (a test server's JSON): uploaded
	if _, err := mac.ReadyAsset(release(tag, dmg, "SHA256SUMS"), now); err != nil {
		t.Errorf("no state: %v", err)
	}
	// published long ago and still missing: missing for good, not pending
	old := others
	old.PublishedAt = now.Add(-2 * time.Hour)
	if _, err := mac.ReadyAsset(old, now); !errors.Is(err, ErrNoAsset) {
		t.Errorf("missing an hour later: %v", err)
	}
	old = noSums
	old.PublishedAt = now.Add(-2 * time.Hour)
	if _, err := mac.ReadyAsset(old, now); !errors.Is(err, ErrNoChecksum) {
		t.Errorf("no SHA256SUMS an hour later: %v", err)
	}
	// an install no release has a package for: ErrNoAsset, never pending
	if _, err := (Install{Kind: KindUnknown, GOOS: "darwin"}).ReadyAsset(tagOnly, now); !errors.Is(err, ErrNoAsset) {
		t.Errorf("unknown install: %v", err)
	}
	// GitHub's JSON
	var r Release
	if err := json.Unmarshal([]byte(`{"tag_name":"`+tag+`","published_at":"2026-11-15T03:27:11Z","assets":[{"name":"`+dmg+`","state":"open","size":5},{"name":"SHA256SUMS","state":"uploaded"}]}`), &r); err != nil {
		t.Fatal(err)
	}
	if r.Assets[0].Uploaded() || !r.Assets[1].Uploaded() || r.PublishedAt.IsZero() {
		t.Errorf("parsed %+v", r)
	}
	pending("GitHub's open asset", r)
}

// A 404 for the package (or SHA256SUMS) gives up at once with
// ErrAssetMissing, instead of five tries with a doubling wait.
func TestDownloadMissingFailsFast(t *testing.T) {
	noInstall(t)
	f := newFakeReleases(t)
	const name = "Clack-0.2.0-macos-universal.dmg"
	u := f.updater(t)
	u.Attempts, u.Backoff = 5, 10*time.Second // retrying would time the test out
	f.files[name] = payload(1000)             // SHA256SUMS lists it…
	r := f.release("v0.2.0", name)
	r.Assets[0].URL = f.url("missing-" + name) // …but its URL 404s
	start := time.Now()
	_, err := u.Download(context.Background(), r, r.Assets[0])
	if !errors.Is(err, ErrAssetMissing) {
		t.Fatalf("404 package: %v", err)
	}
	if n := f.gets["missing-"+name]; n != 1 || time.Since(start) > 5*time.Second {
		t.Errorf("404 package: %d requests in %v", n, time.Since(start))
	}
	// SHA256SUMS 404s: the same, before the package is asked for
	r = f.release("v0.2.0", name)
	r.Assets[1].URL = f.url("SHA256SUMS.missing")
	gets := f.gets[name]
	if _, err := u.Download(context.Background(), r, r.Assets[0]); !errors.Is(err, ErrAssetMissing) || f.gets[name] != gets {
		t.Errorf("404 SHA256SUMS: %v, %d package requests", err, f.gets[name]-gets)
	}
}

// The server's file isn't the size the release listed (re-uploaded, or
// still growing): the partial isn't resumed into a mix of two files, and
// the download stops rather than retrying against the same listing.
func TestDownloadSizeChanged(t *testing.T) {
	noInstall(t)
	f := newFakeReleases(t)
	const name = "Clack-0.2.0-x86_64.AppImage"
	f.files[name] = payload(200_000)
	u := f.updater(t)
	u.Attempts, u.Backoff = 5, 10*time.Second
	r := f.release("v0.2.0", name)
	r.Assets[0].Size = 150_000 // the listing from before a re-upload
	part := u.Path("v0.2.0", name) + ".part"
	if err := os.MkdirAll(filepath.Dir(part), 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(part, payload(1000), 0o600)
	if _, err := u.Download(context.Background(), r, r.Assets[0]); !errors.Is(err, ErrAssetChanged) {
		t.Fatalf("resume against another size: %v", err)
	}
	if n := f.gets[name]; n != 1 || len(f.ranges) != 1 || f.ranges[0] != "bytes=1000-" {
		t.Errorf("%d requests, ranges %q", n, f.ranges)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Errorf("the other file's partial kept: %v", err)
	}
	// from the start: the server's file is smaller than listed
	r.Assets[0].Size = 300_000
	if _, err := u.Download(context.Background(), r, r.Assets[0]); !errors.Is(err, ErrAssetChanged) {
		t.Fatalf("shorter file: %v", err)
	}
	if n := f.gets[name]; n != 2 {
		t.Errorf("%d requests for the shorter file (retried)", n-1)
	}
	// the listing catches up: it downloads
	r.Assets[0].Size = 200_000
	if _, err := u.Download(context.Background(), r, r.Assets[0]); err != nil {
		t.Errorf("after the listing caught up: %v", err)
	}
}

// slowReleases serves SHA256SUMS and one large asset a chunk at a time,
// pausing between chunks: a release download that takes a while.
type slowReleases struct {
	srv   *httptest.Server
	name  string
	body  []byte
	chunk int
	pause time.Duration
	// noLength: no Content-Length (chunked), so the size is unknown
	noLength bool
	// hold, when set, stops the body after holdAt bytes until it closes
	hold   chan struct{}
	holdAt int

	mu     sync.Mutex
	ranges []string
}

func newSlowReleases(t *testing.T, name string, size, chunk int, pause time.Duration) *slowReleases {
	s := &slowReleases{name: name, body: payload(size), chunk: chunk, pause: pause}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *slowReleases) serve(w http.ResponseWriter, r *http.Request) {
	switch strings.TrimPrefix(r.URL.Path, "/download/") {
	case "SHA256SUMS":
		fmt.Fprintf(w, "%x  %s\n", sha256.Sum256(s.body), s.name)
		return
	case s.name:
	default:
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	s.ranges = append(s.ranges, r.Header.Get("Range"))
	s.mu.Unlock()
	start := 0
	if rg := r.Header.Get("Range"); rg != "" {
		fmt.Sscanf(rg, "bytes=%d-", &start)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(s.body)-1, len(s.body)))
		if !s.noLength {
			w.Header().Set("Content-Length", fmt.Sprint(len(s.body)-start))
		}
		w.WriteHeader(http.StatusPartialContent)
	} else if !s.noLength {
		w.Header().Set("Content-Length", fmt.Sprint(len(s.body)))
	}
	fl := w.(http.Flusher)
	for off := start; off < len(s.body); off += s.chunk {
		if s.hold != nil && off >= s.holdAt {
			select {
			case <-s.hold:
			case <-r.Context().Done():
				return
			}
		}
		if _, err := w.Write(s.body[off:min(off+s.chunk, len(s.body))]); err != nil {
			return
		}
		fl.Flush()
		select {
		case <-time.After(s.pause):
		case <-r.Context().Done():
			return
		}
	}
}

func (s *slowReleases) release(tag string, size int64) Release {
	return Release{Tag: tag, Assets: []Asset{
		{Name: s.name, URL: s.srv.URL + "/download/" + s.name, Size: size},
		{Name: "SHA256SUMS", URL: s.srv.URL + "/download/SHA256SUMS"},
	}}
}

func (s *slowReleases) updater(t *testing.T) *Updater {
	return &Updater{Dir: t.TempDir(), UserAgent: "clack/v0.1.0", Transport: s.srv.Client().Transport,
		Hosts: []string{"127.0.0.1"}, Backoff: time.Millisecond}
}

type progressLog struct {
	mu  sync.Mutex
	evs []Progress
	at  []time.Time
}

func (l *progressLog) add(p Progress) {
	l.mu.Lock()
	l.evs, l.at = append(l.evs, p), append(l.at, time.Now())
	l.mu.Unlock()
}

func (l *progressLog) get() []Progress {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Progress(nil), l.evs...)
}

// stages lists the stages in the order they first appear.
func stages(evs []Progress) []Stage {
	var out []Stage
	for _, e := range evs {
		if len(out) == 0 || out[len(out)-1] != e.Stage {
			out = append(out, e.Stage)
		}
	}
	return out
}

// A large asset served slowly: progress comes through each stage in
// order, the byte counts only grow and end at the size, and they're
// throttled (about 10 a second), not one per chunk.
func TestDownloadProgressSlow(t *testing.T) {
	noInstall(t)
	const size = 3 << 20
	s := newSlowReleases(t, "Clack-0.2.0-x86_64.AppImage", size, 32<<10, 4*time.Millisecond) // 96 chunks, ~0.4s+
	u := s.updater(t)
	var log progressLog
	u.Progress = log.add
	r := s.release("v0.2.0", size)
	start := time.Now()
	pkg, err := u.Download(context.Background(), r, r.Assets[0])
	if err != nil {
		t.Fatal(err)
	}
	took := time.Since(start)
	if b, _ := os.ReadFile(pkg.Path); !bytes.Equal(b, s.body) {
		t.Fatal("download differs")
	}
	evs := log.get()
	if got, want := fmt.Sprint(stages(evs)), fmt.Sprint([]Stage{StageDownloading, StageVerifying, StageStaging, StageReady}); got != want {
		t.Fatalf("stages %s, want %s", got, want)
	}
	var dl, ver []Progress
	for _, e := range evs {
		switch e.Stage {
		case StageDownloading:
			dl = append(dl, e)
		case StageVerifying:
			ver = append(ver, e)
		}
	}
	for i, e := range dl {
		if e.Total != size {
			t.Errorf("event %d: total %d, want the declared %d", i, e.Total, size)
		}
		if i > 0 && e.Done < dl[i-1].Done {
			t.Errorf("event %d: done went back from %d to %d", i, dl[i-1].Done, e.Done)
		}
	}
	if last := dl[len(dl)-1]; last.Done != size {
		t.Errorf("last download event %+v, want all %d bytes", last, size)
	}
	if last := ver[len(ver)-1]; last.Done != size || last.Total != size {
		t.Errorf("last verify event %+v", last)
	}
	// throttled: 96 chunks, but at most one event per 100ms plus each
	// fetch's first and last
	limit := int(took/(100*time.Millisecond)) + 4
	if len(dl) > limit || len(dl) >= 96 {
		t.Errorf("%d download events in %v (want ≤ %d): not throttled", len(dl), took, limit)
	}
	if len(dl) < 3 {
		t.Errorf("only %d download events in %v: no progress in between", len(dl), took)
	}
	// already downloaded: verifying, then ready, no bytes fetched
	var again progressLog
	u.Progress = again.add
	s.mu.Lock()
	n := len(s.ranges)
	s.mu.Unlock()
	if _, err := u.Download(context.Background(), r, r.Assets[0]); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(stages(again.get())); got != fmt.Sprint([]Stage{StageDownloading, StageVerifying, StageReady}) {
		t.Errorf("cached download stages %s", got)
	}
	s.mu.Lock()
	if len(s.ranges) != n {
		t.Error("a verified download was fetched again")
	}
	s.mu.Unlock()
}

// No declared size and no Content-Length: Total stays 0 (the UI shows an
// indeterminate bar) while Done counts up; with only Content-Length, that
// is the total.
func TestDownloadProgressUnknownSize(t *testing.T) {
	noInstall(t)
	const size = 600 << 10
	s := newSlowReleases(t, "clack_0.2.0_amd64.deb", size, 16<<10, time.Millisecond)
	s.noLength = true
	u := s.updater(t)
	u.ProgressEvery = time.Millisecond
	var log progressLog
	u.Progress = log.add
	r := s.release("v0.2.0", 0)
	if _, err := u.Download(context.Background(), r, r.Assets[0]); err != nil {
		t.Fatal(err)
	}
	var last Progress
	for _, e := range log.get() {
		if e.Stage == StageDownloading {
			if e.Total != 0 {
				t.Fatalf("unknown size reported a total: %+v", e)
			}
			last = e
		}
	}
	if last.Done != size {
		t.Errorf("last download event %+v, want %d bytes", last, size)
	}

	s2 := newSlowReleases(t, "clack_0.2.0_amd64.deb", size, 64<<10, time.Millisecond)
	u2 := s2.updater(t)
	var log2 progressLog
	u2.Progress = log2.add
	r2 := s2.release("v0.2.0", 0)
	if _, err := u2.Download(context.Background(), r2, r2.Assets[0]); err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, e := range log2.get() {
		if e.Stage == StageDownloading && e.Done > 0 {
			seen = true
			if e.Total != size {
				t.Errorf("Content-Length %d, total %+v", size, e)
			}
		}
	}
	if !seen {
		t.Error("no download progress")
	}
}

// Cancelling the context stops a download mid-body right away, keeps the
// partial file (no package), and the next download resumes from it.
func TestDownloadProgressCancel(t *testing.T) {
	noInstall(t)
	const size = 2 << 20
	s := newSlowReleases(t, "Clack-0.2.0-windows-amd64.zip", size, 64<<10, time.Millisecond)
	s.hold, s.holdAt = make(chan struct{}), 512<<10
	u := s.updater(t)
	u.ProgressEvery = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reached := make(chan struct{})
	var once sync.Once
	u.Progress = func(p Progress) {
		// (the throttle may hold the exact count at the hold: half is enough)
		if p.Stage == StageDownloading && p.Done >= int64(s.holdAt/2) {
			once.Do(func() { close(reached) })
		}
	}
	r := s.release("v0.2.0", size)
	done := make(chan error, 1)
	go func() { _, err := u.Download(ctx, r, r.Assets[0]); done <- err }()
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("the download never got to the hold")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a cancelled download succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel didn't stop the download")
	}
	if _, err := os.Stat(u.Path("v0.2.0", s.name)); !os.IsNotExist(err) {
		t.Error("a cancelled download left a package")
	}
	fi, err := os.Stat(u.Path("v0.2.0", s.name) + ".part")
	if err != nil || fi.Size() < int64(s.holdAt/2) || fi.Size() >= size {
		t.Fatalf("partial file after cancel: %v %v", fi, err)
	}
	close(s.hold)
	u.Progress = nil
	pkg, err := u.Download(context.Background(), r, r.Assets[0])
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(pkg.Path); !bytes.Equal(b, s.body) {
		t.Fatal("resumed download differs")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if last := s.ranges[len(s.ranges)-1]; last != fmt.Sprintf("bytes=%d-", fi.Size()) {
		t.Errorf("didn't resume from %d: %q", fi.Size(), last)
	}
}

// The throttle: inside the interval only stage changes and forced
// (final) counts get through.
func TestDownloadProgressReporter(t *testing.T) {
	now := time.Unix(1000, 0)
	var got []Progress
	r := &reporter{fn: func(p Progress) { got = append(got, p) }, every: 100 * time.Millisecond, now: func() time.Time { return now }}
	r.report(Progress{Stage: StageDownloading, Total: 10}, false) // first: sent
	for i := int64(1); i <= 5; i++ {
		now = now.Add(10 * time.Millisecond)
		r.report(Progress{Stage: StageDownloading, Done: i, Total: 10}, false) // held
	}
	now = now.Add(60 * time.Millisecond)
	r.report(Progress{Stage: StageDownloading, Done: 6, Total: 10}, false) // 110ms: sent
	r.report(Progress{Stage: StageDownloading, Done: 7, Total: 10}, false) // held
	r.report(Progress{Stage: StageDownloading, Done: 10, Total: 10}, true) // forced
	r.report(Progress{Stage: StageVerifying, Total: 10}, false)            // new stage
	if want := "[{downloading 0 10} {downloading 6 10} {downloading 10 10} {verifying 0 10}]"; fmt.Sprint(got) != want {
		t.Errorf("reported %v, want %s", got, want)
	}
	var nilRep *reporter
	nilRep.report(Progress{}, true) // no Progress set: nothing, no panic
}

// A copy Slack would call unable to update itself (getIsUpdateSupported:
// a translocated copy, one in the temp directory, one on a dmg) says why.
func TestUpdateUnsupported(t *testing.T) {
	tmp := filepath.Join(os.TempDir(), "unpacked", "Clack")
	cases := []struct {
		in   Install
		want string
	}{
		{Install{Target: "/private/var/folders/ab/xyz/d/AppTranslocation/1234/d/Clack.app", Exe: "/private/var/folders/ab/xyz/d/AppTranslocation/1234/d/Clack.app/Contents/MacOS/clack"}, "running from a translocated copy"},
		{Install{Target: tmp, Exe: tmp}, "running from Temp directory"},
		{Install{Target: "/Applications/Clack.app", Exe: "/Applications/Clack.app/Contents/MacOS/clack"}, ""},
	}
	if runtime.GOOS == "darwin" {
		cases = append(cases, struct {
			in   Install
			want string
		}{Install{Target: "/Volumes/Clack/Clack.app", Exe: "/Volumes/Clack/Clack.app/Contents/MacOS/clack"}, "running from DMG"})
	}
	for _, c := range cases {
		if got := UpdateUnsupported(c.in); got != c.want {
			t.Errorf("%s: %q, want %q", c.in.Target, got, c.want)
		}
	}
}

// PrepareQuiet never opens the package for the user: where Prepare would
// open the dmg in Finder (a translocated Clack.app), it says so instead.
func TestPrepareQuietNeverOpens(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "Clack-mac.dmg")
	body := []byte("not really a dmg")
	if err := os.WriteFile(p, body, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	pkg := Package{Tag: "v9.9.9", Name: "Clack-mac.dmg", Path: p, SHA256: hex.EncodeToString(sum[:])}
	in := Install{Kind: KindMacApp, Target: "/private/var/folders/ab/xyz/d/AppTranslocation/1234/d/Clack.app"}
	ran := false
	defer func(f func(context.Context, string, ...string) error) { runCmd = f }(runCmd)
	runCmd = func(context.Context, string, ...string) error { ran = true; return nil }
	_, err := PrepareQuiet(context.Background(), in, pkg)
	if !errors.Is(err, ErrNeedsUser) {
		t.Fatalf("PrepareQuiet = %v, want ErrNeedsUser", err)
	}
	if ran {
		t.Error("PrepareQuiet ran a command (it would have opened the dmg)")
	}
}

// Stages older than an hour beside Clack go at start; a newer one (a
// helper may still be swapping it in) and anything else stay.
func testCleanStages(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "Clack.app")
	old, fresh, other := filepath.Join(dir, stagePrefix+"old"), filepath.Join(dir, stagePrefix+"new"), filepath.Join(dir, "Notes")
	for _, d := range []string{target, old, fresh, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	then := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(old, then, then); err != nil {
		t.Fatal(err)
	}
	CleanStages(target)
	for d, want := range map[string]bool{target: true, old: false, fresh: true, other: true} {
		if _, err := os.Stat(d); (err == nil) != want {
			t.Errorf("%s: exists %v, want %v", filepath.Base(d), err == nil, want)
		}
	}
}

// A helper's update.log is read before its folder goes: the last lines,
// from the end of a long log.
func testLogTail(t *testing.T) {
	p := filepath.Join(t.TempDir(), "update.log")
	long := strings.Repeat("padding line\n", 600) + "swap: moving the old copy aside: permission denied\nexit 1\n"
	if err := os.WriteFile(p, []byte(long), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := logTail(p, 2); got != "swap: moving the old copy aside: permission denied | exit 1" {
		t.Errorf("logTail = %q", got)
	}
	if got := logTail(filepath.Join(t.TempDir(), "none.log"), 2); got != "" {
		t.Errorf("a missing log: %q", got)
	}
}

// releasesAPI is a fake GitHub releases list: the handler answers with
// whatever the test set last.
type releasesAPI struct {
	srv   *httptest.Server
	hits  atomic.Int32
	reply atomic.Pointer[func(w http.ResponseWriter)]
}

func newReleasesAPI(t *testing.T) *releasesAPI {
	api := &releasesAPI{}
	api.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.hits.Add(1)
		if ua := r.Header.Get("User-Agent"); ua == "" {
			t.Errorf("no User-Agent (GitHub refuses those)")
		}
		(*api.reply.Load())(w)
	}))
	t.Cleanup(api.srv.Close)
	t.Setenv("CLACK_UPDATE_URL", api.srv.URL)
	return api
}

func (api *releasesAPI) set(f func(w http.ResponseWriter)) { api.reply.Store(&f) }

func (api *releasesAPI) list(rs ...Release) {
	api.set(func(w http.ResponseWriter) { json.NewEncoder(w).Encode(rs) })
}

// The check Clack runs against GitHub: up to date, a newer pre-release, a
// server error, and the rate limit (429 and 403 with the limit used up),
// with the time GitHub asks for.
func TestReleaseCheckFakeServer(t *testing.T) {
	api := newReleasesAPI(t)
	ctx := context.Background()
	const cur = "v0.1.0-alpha.12"

	// up to date: the newest release is this one
	api.list(Release{Tag: "v0.1.0-alpha.11", Prerelease: true}, Release{Tag: cur, Prerelease: true}, Release{Tag: "v0.1.0-alpha.20", Draft: true})
	r, err := LatestRelease(ctx, cur)
	if err != nil || r.Tag != cur || Newer(r.Tag, cur) {
		t.Fatalf("up to date: %+v %v", r, err)
	}

	// alpha.13 and alpha.14 are out: alpha.14 is found
	api.list(Release{Tag: "v0.1.0-alpha.13", Prerelease: true}, Release{Tag: "v0.1.0-alpha.14", Prerelease: true}, Release{Tag: cur, Prerelease: true})
	r, err = LatestRelease(ctx, cur)
	if err != nil || r.Tag != "v0.1.0-alpha.14" || !Newer(r.Tag, cur) {
		t.Fatalf("newer pre-release: %+v %v", r, err)
	}
	if r.URL != "https://github.com/some-du6e/clack/releases/tag/v0.1.0-alpha.14" {
		t.Errorf("release page %q", r.URL)
	}

	// a server error: a StatusError, not a rate limit
	api.set(func(w http.ResponseWriter) { http.Error(w, "upstream", http.StatusBadGateway) })
	_, err = LatestRelease(ctx, cur)
	var se *StatusError
	var rl *RateLimitError
	if !errors.As(err, &se) || se.Code != 502 || errors.As(err, &rl) {
		t.Fatalf("502: %v", err)
	}

	// a plain 403 (no rate-limit headers) isn't a rate limit either
	api.set(func(w http.ResponseWriter) { http.Error(w, "forbidden", http.StatusForbidden) })
	if _, err = LatestRelease(ctx, cur); errors.As(err, &rl) || !errors.As(err, &se) {
		t.Fatalf("plain 403: %v", err)
	}

	// 429 with Retry-After: seconds from now
	api.set(func(w http.ResponseWriter) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	before := time.Now()
	_, err = LatestRelease(ctx, cur)
	if !errors.As(err, &rl) {
		t.Fatalf("429: %v", err)
	}
	if d := rl.RetryAt().Sub(before); d < 119*time.Second || d > 125*time.Second {
		t.Errorf("429 Retry-After 120: retry in %v", d)
	}

	// 403 with the primary limit used up: x-ratelimit-reset (unix seconds)
	reset := time.Now().Add(40 * time.Minute).Truncate(time.Second)
	api.set(func(w http.ResponseWriter) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
		w.WriteHeader(http.StatusForbidden)
	})
	_, err = LatestRelease(ctx, cur)
	if !errors.As(err, &rl) || !rl.RetryAt().Equal(reset) {
		t.Fatalf("403 rate limit: %v", err)
	}
}

func TestReleaseRateLimitHeaders(t *testing.T) {
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	resp := func(code int, kv ...string) *http.Response {
		h := http.Header{}
		for i := 0; i+1 < len(kv); i += 2 {
			h.Set(kv[i], kv[i+1])
		}
		return &http.Response{StatusCode: code, Status: strconv.Itoa(code), Header: h}
	}
	for _, c := range []struct {
		name string
		r    *http.Response
		want time.Duration // -1: not a rate limit
	}{
		{"200", resp(200), -1},
		{"plain 403", resp(403), -1},
		{"403 remaining 1", resp(403, "X-RateLimit-Remaining", "1"), -1},
		{"429 bare", resp(429), rateLimitWait},
		{"429 retry-after", resp(429, "Retry-After", "30"), 30 * time.Second},
		{"429 retry-after date", resp(429, "Retry-After", now.Add(5*time.Minute).Format(http.TimeFormat)), 5 * time.Minute},
		{"403 secondary limit", resp(403, "Retry-After", "60"), time.Minute},
		{"403 reset", resp(403, "X-RateLimit-Remaining", "0", "X-RateLimit-Reset", strconv.FormatInt(now.Add(17*time.Minute).Unix(), 10)), 17 * time.Minute},
		{"retry-after beats reset", resp(429, "Retry-After", "90", "X-RateLimit-Reset", strconv.FormatInt(now.Add(time.Hour).Unix(), 10)), 90 * time.Second},
		{"reset in the past", resp(403, "X-RateLimit-Remaining", "0", "X-RateLimit-Reset", strconv.FormatInt(now.Add(-time.Hour).Unix(), 10)), rateLimitWait},
		{"reset days away", resp(403, "X-RateLimit-Remaining", "0", "X-RateLimit-Reset", strconv.FormatInt(now.Add(72*time.Hour).Unix(), 10)), rateLimitWait},
	} {
		rl := rateLimit(c.r, now)
		switch {
		case c.want < 0 && rl != nil:
			t.Errorf("%s: rate limited until %v", c.name, rl.Until)
		case c.want >= 0 && rl == nil:
			t.Errorf("%s: not a rate limit", c.name)
		case c.want >= 0 && rl.Until.Sub(now) != c.want:
			t.Errorf("%s: wait %v, want %v", c.name, rl.Until.Sub(now), c.want)
		}
	}
}

// cliEnv is `clack --update` against the fake releases server, updating an
// AppImage in a temp dir, applied in this process.
type cliEnv struct {
	f       *fakeReleases
	target  string
	out     bytes.Buffer
	applied int
}

func newCLIEnv(t *testing.T) *cliEnv {
	e := &cliEnv{f: newFakeReleases(t)}
	e.target = filepath.Join(t.TempDir(), "Clack.AppImage")
	os.WriteFile(e.target, []byte("old"), 0o755)
	e.f.files["Clack-0.1.0-alpha.10-x86_64.AppImage"] = payload(200_000)
	e.f.files["Clack-0.1.0-alpha.10-aarch64.AppImage"] = payload(10)
	return e
}

func (e *cliEnv) cli(t *testing.T, version string, latest Release) *CLI {
	return &CLI{Version: version, Out: &e.out,
		Install: Install{Kind: KindAppImage, GOOS: "linux", GOARCH: "amd64", Target: e.target},
		Updater: e.f.updater(t),
		Latest:  func(context.Context, string) (Release, error) { return latest, nil },
		Apply: func(p Plan) (bool, string, error) {
			e.applied++
			if len(p.Relaunch) != 0 {
				t.Errorf("the CLI relaunches Clack: %v", p.Relaunch)
			}
			p.PID = 0
			return false, "", applyPlan(p, time.Second)
		},
	}
}

func TestUpdateCLIInstalls(t *testing.T) {
	noInstall(t) // nothing exec'd: the swap is a rename, no relaunch
	e := newCLIEnv(t)
	r := e.f.release("v0.1.0-alpha.10", "Clack-0.1.0-alpha.10-x86_64.AppImage", "Clack-0.1.0-alpha.10-aarch64.AppImage")
	c := e.cli(t, "v0.1.0-alpha.9", r)
	c.Yes = true
	if err := c.Run(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	if b, _ := os.ReadFile(e.target); !bytes.Equal(b, e.f.files["Clack-0.1.0-alpha.10-x86_64.AppImage"]) || e.applied != 1 {
		t.Errorf("AppImage not replaced (applied %d)", e.applied)
	}
	out := e.out.String()
	for _, want := range []string{"Clack v0.1.0-alpha.9 (install type: appimage", "Newer release: v0.1.0-alpha.10",
		"Package for this install: Clack-0.1.0-alpha.10-x86_64.AppImage", "downloading", "(100%)",
		"Verified against SHA256SUMS: ", "Installing…", "Updated to Clack v0.1.0-alpha.10"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestUpdateCLITampered(t *testing.T) {
	noInstall(t)
	e := newCLIEnv(t)
	name := "Clack-0.1.0-alpha.10-x86_64.AppImage"
	e.f.sums[name] = payload(5) // SHA256SUMS lists other bytes
	c := e.cli(t, "v0.1.0-alpha.9", e.f.release("v0.1.0-alpha.10", name))
	c.Yes = true
	if err := c.Run(context.Background()); !errors.Is(err, ErrChecksum) {
		t.Fatalf("tampered: %v", err)
	}
	if b, _ := os.ReadFile(e.target); string(b) != "old" || e.applied != 0 {
		t.Error("a tampered package was installed")
	}
	if strings.Contains(e.out.String(), "Verified") || strings.Contains(e.out.String(), "Installing") {
		t.Errorf("claims verification:\n%s", e.out.String())
	}
	// no SHA256SUMS entry: same
	e.f.sums[name] = nil
	if err := c.Run(context.Background()); !errors.Is(err, ErrNoChecksum) || e.applied != 0 {
		t.Errorf("missing entry: %v", err)
	}
}

func TestUpdateCLIUpToDateAndCheck(t *testing.T) {
	noInstall(t)
	e := newCLIEnv(t)
	r := e.f.release("v0.1.0-alpha.10", "Clack-0.1.0-alpha.10-x86_64.AppImage")
	// up to date (same, and newer than the newest release)
	for _, v := range []string{"v0.1.0-alpha.10", "v0.1.0"} {
		e.out.Reset()
		if err := e.cli(t, v, r).Run(context.Background()); err != nil || !strings.Contains(e.out.String(), "Clack is up to date (newest release: v0.1.0-alpha.10)") {
			t.Errorf("%s: %v\n%s", v, err, e.out.String())
		}
	}
	// --check: reports, downloads nothing
	e.out.Reset()
	c := e.cli(t, "v0.1.0-alpha.9", r)
	c.Check = true
	if err := c.Run(context.Background()); err != nil || !strings.Contains(e.out.String(), "Package for this install: Clack-0.1.0-alpha.10-x86_64.AppImage") {
		t.Errorf("check: %v\n%s", err, e.out.String())
	}
	if n := e.f.gets["Clack-0.1.0-alpha.10-x86_64.AppImage"] + e.f.gets["SHA256SUMS"]; n != 0 || e.applied != 0 {
		t.Errorf("--check fetched %d files, applied %d", n, e.applied)
	}
	// a dev build can't compare
	if err := e.cli(t, "dev", r).Run(context.Background()); !errors.Is(err, ErrDevBuild) {
		t.Errorf("dev: %v", err)
	}
	// no package for this install: the release page
	c = e.cli(t, "v0.1.0-alpha.9", r)
	c.Install.Kind = KindUnknown
	if err := c.Run(context.Background()); !errors.Is(err, ErrNoAsset) {
		t.Errorf("unknown install: %v", err)
	}
}

func TestUpdateCLIPrompt(t *testing.T) {
	noInstall(t)
	e := newCLIEnv(t)
	r := e.f.release("v0.1.0-alpha.10", "Clack-0.1.0-alpha.10-x86_64.AppImage")
	for _, answer := range []string{"n\n", "\n", ""} {
		c := e.cli(t, "v0.1.0-alpha.9", r)
		c.In = strings.NewReader(answer)
		if err := c.Run(context.Background()); !errors.Is(err, ErrNotConfirmed) {
			t.Errorf("answer %q: %v", answer, err)
		}
	}
	if e.f.gets["Clack-0.1.0-alpha.10-x86_64.AppImage"] != 0 || e.applied != 0 {
		t.Error("downloaded or installed without a yes")
	}
	if !strings.Contains(e.out.String(), "Download and install Clack v0.1.0-alpha.10? [y/N]") {
		t.Errorf("no prompt:\n%s", e.out.String())
	}
	c := e.cli(t, "v0.1.0-alpha.9", r)
	c.In = strings.NewReader("y\n")
	if err := c.Run(context.Background()); err != nil || e.applied != 1 {
		t.Errorf("y: %v, applied %d", err, e.applied)
	}
}

// The real release lookup (LatestRelease, pre-release aware) through
// CLACK_UPDATE_URL, as `clack --update` uses it.
func TestUpdateCLIRealLookup(t *testing.T) {
	noInstall(t)
	e := newCLIEnv(t)
	r := e.f.release("v0.1.0-alpha.10", "Clack-0.1.0-alpha.10-x86_64.AppImage")
	r.Prerelease = true
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode([]Release{{Tag: "v0.1.0-alpha.9", Prerelease: true}, r, {Tag: "v0.2.0", Draft: true}})
	}))
	defer api.Close()
	t.Setenv("CLACK_UPDATE_URL", api.URL)
	c := e.cli(t, "v0.1.0-alpha.9", Release{})
	c.Latest = nil // LatestRelease
	c.Yes = true
	if err := c.Run(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	if !strings.Contains(e.out.String(), "Updated to Clack v0.1.0-alpha.10") {
		t.Errorf("output:\n%s", e.out.String())
	}
}
