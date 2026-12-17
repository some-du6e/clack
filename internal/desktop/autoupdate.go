package desktop

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/some-du6e/clack/internal/slack/tlsfp"
)

// The auto-updater: when the update check finds a newer release, Updater
// downloads the one package that matches how this copy was installed,
// checks it against the release's SHA256SUMS, and keeps it in the cache.
// It installs when the user restarts into it ("Install and restart") or,
// for the installs that swap in silently, when Clack quits, as Slack
// desktop's does (install.go; cmd/clack stageForQuit and installOnQuit). Releases aren't code-signed yet: the checksum catches a
// corrupt or truncated download, not a compromised repository
// (docs/SECURITY.md D-3).

// InstallKind is how this copy of Clack was installed, which decides the
// package an update downloads and how it is installed.
type InstallKind string

const (
	KindUnknown      InstallKind = ""                  // no automatic update (a bare macOS binary, other OSes)
	KindMacApp       InstallKind = "macos-app"         // Clack.app (from the .dmg or .zip)
	KindWinInstaller InstallKind = "windows-installer" // the Inno Setup per-user install
	KindWinPortable  InstallKind = "windows-portable"  // Clack.exe from the portable .zip
	KindAppImage     InstallKind = "appimage"          // running from an AppImage ($APPIMAGE)
	KindDeb          InstallKind = "deb"               // /usr/bin/clack owned by dpkg
	KindRPM          InstallKind = "rpm"               // /usr/bin/clack owned by rpm
	KindLinuxBinary  InstallKind = "linux-binary"      // anything else on Linux: gets the AppImage
)

// Install describes this copy of Clack.
type Install struct {
	Kind   InstallKind
	GOOS   string
	GOARCH string
	// Exe is the running executable (symlinks resolved).
	Exe string
	// Target is what an update replaces: the .app bundle, Clack.exe, the
	// AppImage file. Empty for packages the system installer handles and
	// for a Linux binary (its AppImage goes to ~/Applications).
	Target string
}

// probe is what DetectInstall looks at, replaceable in tests.
type probe struct {
	goos, goarch, exe string
	getenv            func(string) string
	glob              func(string) ([]string, error)
	isFile            func(string) bool
	owner             func(path string) InstallKind // the package manager that owns path
}

// DetectInstall works out how this copy was installed.
func DetectInstall() Install {
	exe, _ := os.Executable()
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return detectInstall(probe{
		goos: runtime.GOOS, goarch: runtime.GOARCH, exe: exe,
		getenv: os.Getenv, glob: filepath.Glob,
		isFile: func(p string) bool { fi, err := os.Stat(p); return err == nil && fi.Mode().IsRegular() },
		owner:  packageOwner,
	})
}

func detectInstall(p probe) Install {
	in := Install{GOOS: p.goos, GOARCH: p.goarch, Exe: p.exe}
	switch p.goos {
	case "darwin":
		// …/Clack.app/Contents/MacOS/clack
		macos := filepath.Dir(p.exe)
		contents := filepath.Dir(macos)
		bundle := filepath.Dir(contents)
		if filepath.Base(macos) == "MacOS" && filepath.Base(contents) == "Contents" && strings.HasSuffix(bundle, ".app") {
			in.Kind, in.Target = KindMacApp, bundle
		}
	case "windows":
		// Inno Setup leaves its uninstaller (unins000.exe) next to Clack.exe.
		if m, _ := p.glob(filepath.Join(filepath.Dir(p.exe), "unins*.exe")); len(m) > 0 {
			in.Kind = KindWinInstaller
		} else {
			in.Kind = KindWinPortable
		}
		in.Target = p.exe
	case "linux":
		if ai := p.getenv("APPIMAGE"); ai != "" && filepath.IsAbs(ai) && p.isFile(ai) {
			in.Kind, in.Target = KindAppImage, ai
			break
		}
		if k := p.owner(p.exe); k == KindDeb || k == KindRPM {
			in.Kind = k
			break
		}
		in.Kind = KindLinuxBinary
	}
	return in
}

// packageOwner asks dpkg, then rpm, whether they installed path.
func packageOwner(path string) InstallKind {
	if !strings.HasPrefix(path, "/usr/") && !strings.HasPrefix(path, "/opt/") {
		return KindUnknown
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := exec.LookPath("dpkg-query"); err == nil {
		if c := exec.CommandContext(ctx, "dpkg-query", "-S", path); waitDelay(c).Run() == nil {
			return KindDeb
		}
	}
	if _, err := exec.LookPath("rpm"); err == nil {
		if c := exec.CommandContext(ctx, "rpm", "-qf", path); waitDelay(c).Run() == nil {
			return KindRPM
		}
	}
	return KindUnknown
}

// ErrNoAsset: the release has no package for this install.
var ErrNoAsset = errors.New("update: no package for this install")

// AssetNames are the release files that update this install, preferred
// first (release.yml's names; <ver> is the tag without the v).
func (in Install) AssetNames(tag string) []string {
	ver := strings.TrimPrefix(tag, "v")
	linuxArch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[in.GOARCH]
	switch in.Kind {
	case KindMacApp:
		var names []string
		if in.GOARCH == "arm64" || in.GOARCH == "amd64" {
			names = append(names, "Clack-"+ver+"-macos-"+in.GOARCH+".dmg")
		}
		return append(names, "Clack-"+ver+"-macos-universal.dmg", "Clack-"+ver+"-macos-universal.zip")
	case KindWinInstaller: // the installer is amd64 only (and runs on arm64 under emulation)
		return []string{"Clack-" + ver + "-windows-amd64-setup.exe"}
	case KindWinPortable:
		return []string{"Clack-" + ver + "-windows-" + in.GOARCH + ".zip"}
	case KindAppImage, KindLinuxBinary:
		if linuxArch != "" {
			return []string{"Clack-" + ver + "-" + linuxArch + ".AppImage"}
		}
	case KindDeb:
		return []string{"clack_" + ver + "_" + in.GOARCH + ".deb"}
	case KindRPM:
		if linuxArch != "" {
			return []string{"clack-" + ver + "." + linuxArch + ".rpm"}
		}
	}
	return nil
}

// PickAsset returns the release's package for this install.
func (in Install) PickAsset(r Release) (Asset, error) {
	for _, n := range in.AssetNames(r.Tag) {
		for _, a := range r.Assets {
			if a.Name == n {
				return a, nil
			}
		}
	}
	return Asset{}, fmt.Errorf("%w (%s, %s/%s, %s)", ErrNoAsset, in.Kind, in.GOOS, in.GOARCH, r.Tag)
}

// ErrAssetsPending: the release is out, but this install's package or
// its SHA256SUMS isn't uploaded yet (release.yml publishes a draft only
// once every file is up, but a rerun, a CDN lagging behind the API or a
// hand-made release can show one early). Not a failure: check again in a
// few minutes.
var ErrAssetsPending = errors.New("update: the release's files are still uploading")

// assetGrace is how long after publishing a release's missing package
// counts as still on its way. Later, it's missing for good (a release
// without this platform): the check offers it as before, and the
// download says there's no package.
const assetGrace = time.Hour

// ReadyAsset returns the release's package for this install once it, and
// the SHA256SUMS the download checks it against, are fully uploaded.
// ErrAssetsPending while either is missing or still uploading (within
// assetGrace of r.PublishedAt, at now); ErrNoAsset for an install no
// release has a package for, or a package missing long after publishing.
func (in Install) ReadyAsset(r Release, now time.Time) (Asset, error) {
	if len(in.AssetNames(r.Tag)) == 0 {
		return in.PickAsset(r) // ErrNoAsset: not something waiting fixes
	}
	recent := r.PublishedAt.IsZero() || now.Sub(r.PublishedAt) < assetGrace
	a, err := in.PickAsset(r)
	if err != nil {
		if recent {
			return Asset{}, fmt.Errorf("%w (%s has no %s yet)", ErrAssetsPending, r.Tag, in.AssetNames(r.Tag)[0])
		}
		return Asset{}, err
	}
	if !a.Uploaded() {
		return Asset{}, fmt.Errorf("%w (%s is %s)", ErrAssetsPending, a.Name, a.State)
	}
	var sums *Asset
	for i := range r.Assets {
		if r.Assets[i].Name == "SHA256SUMS" {
			sums = &r.Assets[i]
		}
	}
	switch {
	case sums == nil && recent:
		return Asset{}, fmt.Errorf("%w (%s has no SHA256SUMS yet)", ErrAssetsPending, r.Tag)
	case sums == nil:
		return Asset{}, fmt.Errorf("%w (release %s has no SHA256SUMS)", ErrNoChecksum, r.Tag)
	case !sums.Uploaded():
		return Asset{}, fmt.Errorf("%w (SHA256SUMS is %s)", ErrAssetsPending, sums.State)
	}
	return a, nil
}

// Download errors.
var (
	ErrNoChecksum = errors.New("update: the release's SHA256SUMS has no entry for this package")
	ErrChecksum   = errors.New("update: the download doesn't match the release's SHA256SUMS")
	ErrTooLarge   = errors.New("update: the download is larger than allowed")
	ErrHost       = errors.New("update: download host not allowed")
	// ErrAssetMissing: GitHub answered 404/410 for a release file. Not
	// retried: the next check sees whether the release still lists it.
	ErrAssetMissing = errors.New("update: the release's file isn't on GitHub (yet)")
	// ErrAssetChanged: the server's file isn't the size the release
	// listed (re-uploaded, or still uploading). The partial download is
	// dropped and not retried: the next check gets the new listing.
	ErrAssetChanged = errors.New("update: the release's file changed while downloading")
)

// GitHubHosts are the only hosts a release download may come from:
// github.com's release URL redirects to a signed URL on one of the asset
// hosts.
var GitHubHosts = []string{"github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com"}

// Updater downloads and verifies update packages.
type Updater struct {
	// Dir holds the downloads, one directory per release tag.
	Dir string
	// UserAgent is Clack's own ("clack/<version>"), as on the update check.
	UserAgent string
	// Transport defaults to tlsfp.Mixed (GitHub hosts go through Go's
	// default transport; see internal/slack/tlsfp).
	Transport http.RoundTripper
	// Hosts the download (and every redirect) may use, https only.
	// Default GitHubHosts.
	Hosts []string
	// LoopbackHTTP also allows plain http to 127.0.0.1/localhost/::1
	// (CLACK_UPDATE_URL testing against a local fake server).
	LoopbackHTTP bool
	// MaxSize caps a package (default 400 MB); a release that declares a
	// larger one is refused, and a body that runs past the declared size
	// is cut off.
	MaxSize int64
	// Attempts per download, each resuming where the last stopped
	// (default 5), Backoff the first pause between them (doubling).
	Attempts int
	Backoff  time.Duration
	// Progress, when set, follows a download through its stages (on
	// Download's goroutine): at most once per ProgressEvery (default
	// 100ms) while bytes arrive or are hashed, plus every stage change
	// and each stage's last count. Never once per chunk.
	Progress      func(Progress)
	ProgressEvery time.Duration
}

// Stage is how far Download has got.
type Stage int

const (
	StageDownloading Stage = iota // fetching SHA256SUMS, then the package's bytes
	StageVerifying                // hashing the download against SHA256SUMS
	StageStaging                  // moving the verified file into the cache
	StageReady                    // verified and kept; Download returns next
)

func (s Stage) String() string {
	switch s {
	case StageDownloading:
		return "downloading"
	case StageVerifying:
		return "verifying"
	case StageStaging:
		return "staging"
	case StageReady:
		return "ready"
	}
	return "stage(" + strconv.Itoa(int(s)) + ")"
}

// Progress is a download's state. Total is 0 while the size isn't known
// (the release declared none and the server sent no Content-Length).
type Progress struct {
	Stage       Stage
	Done, Total int64
}

// reporter throttles Updater.Progress. One download uses it from one
// goroutine.
type reporter struct {
	fn    func(Progress)
	every time.Duration
	last  time.Time
	cur   Progress
	sent  bool
	now   func() time.Time // tests
}

func (u *Updater) reporter() *reporter {
	every := u.ProgressEvery
	if every <= 0 {
		every = 100 * time.Millisecond
	}
	return &reporter{fn: u.Progress, every: every, now: time.Now}
}

// report records p and passes it on when the stage changed, force is set
// or the interval has passed since the last one.
func (r *reporter) report(p Progress, force bool) {
	if r == nil || r.fn == nil {
		return
	}
	changed := !r.sent || p.Stage != r.cur.Stage
	r.cur = p
	now := r.now()
	if !changed && !force && now.Sub(r.last) < r.every {
		return
	}
	r.last, r.sent = now, true
	r.fn(p)
}

// progressReader counts the bytes read through it into a reporter.
type progressReader struct {
	r     io.Reader
	rep   *reporter
	stage Stage
	done  int64
	total int64
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.done += int64(n)
		p.rep.report(Progress{Stage: p.stage, Done: p.done, Total: p.total}, false)
	}
	return n, err
}

// flush passes on the last count (the throttle may have held it).
func (p *progressReader) flush() {
	p.rep.report(Progress{Stage: p.stage, Done: p.done, Total: p.total}, true)
}

const (
	defaultMaxSize = 400 << 20
	maxSumsSize    = 1 << 20
)

func (u *Updater) client() *http.Client {
	tr := u.Transport
	if tr == nil {
		tr = tlsfp.Mixed
	}
	return &http.Client{Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("update: too many redirects")
		}
		return u.checkURL(req.URL)
	}}
}

// checkURL refuses anything but https to an allowed host.
func (u *Updater) checkURL(p *url.URL) error {
	host := strings.ToLower(p.Hostname())
	hosts := u.Hosts
	if hosts == nil {
		hosts = GitHubHosts
	}
	allowed := false
	for _, h := range hosts {
		if host == strings.ToLower(h) {
			allowed = true
		}
	}
	switch {
	case p.Scheme == "https" && allowed:
		return nil
	case p.Scheme == "http" && allowed && u.LoopbackHTTP && isLoopback(host):
		return nil
	}
	return fmt.Errorf("%w: %s://%s", ErrHost, p.Scheme, p.Host)
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (u *Updater) maxSize() int64 {
	if u.MaxSize > 0 {
		return u.MaxSize
	}
	return defaultMaxSize
}

// safeName reports whether s is a plain file name (release tags and asset
// names become paths under Dir).
func safeName(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > 200 {
		return false
	}
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-', c == '_', c == '+':
		default:
			return false
		}
	}
	return true
}

// Path is where a verified package for tag is kept.
func (u *Updater) Path(tag, name string) string { return filepath.Join(u.Dir, tag, name) }

// Download fetches asset a of release r into Dir/<tag>/<name>, resuming
// a partial download, and returns its path once it matches the release's
// SHA256SUMS. A package without a checksum entry, or with a wrong one, is
// never kept.
func (u *Updater) Download(ctx context.Context, r Release, a Asset) (Package, error) {
	path, sum, err := u.download(ctx, r, a)
	if err != nil {
		return Package{}, err
	}
	return Package{Tag: r.Tag, Name: a.Name, Path: path, SHA256: sum}, nil
}

func (u *Updater) download(ctx context.Context, r Release, a Asset) (string, string, error) {
	if !safeName(r.Tag) || !safeName(a.Name) {
		return "", "", fmt.Errorf("update: odd release or file name %q/%q", r.Tag, a.Name)
	}
	if a.Size > u.maxSize() {
		return "", "", fmt.Errorf("%w: %s is %d bytes", ErrTooLarge, a.Name, a.Size)
	}
	rep := u.reporter()
	rep.report(Progress{Stage: StageDownloading, Total: max(a.Size, 0)}, true)
	var sums Asset
	for _, x := range r.Assets {
		if x.Name == "SHA256SUMS" {
			sums = x
		}
	}
	if sums.URL == "" {
		return "", "", fmt.Errorf("%w (release %s has no SHA256SUMS)", ErrNoChecksum, r.Tag)
	}
	sumsBody, err := u.fetchSmall(ctx, sums.URL, maxSumsSize)
	if err != nil {
		return "", "", fmt.Errorf("update: SHA256SUMS: %w", err)
	}
	want, ok := ParseSums(sumsBody, a.Name)
	if !ok {
		return "", "", ErrNoChecksum
	}
	dir := filepath.Join(u.Dir, r.Tag)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	u.prune(r.Tag)
	dst := filepath.Join(dir, a.Name)
	if _, err := os.Stat(dst); err == nil && verifyFile(dst, want, rep) == nil {
		rep.report(Progress{Stage: StageReady, Done: rep.cur.Total, Total: rep.cur.Total}, true)
		return dst, want, nil // downloaded before
	}
	_ = os.Remove(dst)
	part := dst + ".part"
	limit := u.maxSize()
	if a.Size > 0 {
		limit = a.Size
	}
	attempts, backoff := u.Attempts, u.Backoff
	if attempts <= 0 {
		attempts = 5
	}
	if backoff <= 0 {
		backoff = 2 * time.Second
	}
	for i := 0; ; i++ {
		err = u.fetchTo(ctx, a.URL, part, limit, a.Size > 0, rep)
		if err == nil {
			break
		}
		var perm permanent
		if errors.As(err, &perm) || errors.Is(err, ErrTooLarge) || errors.Is(err, ErrHost) || ctx.Err() != nil || i+1 >= attempts {
			if errors.Is(err, ErrTooLarge) || errors.Is(err, ErrAssetChanged) {
				_ = os.Remove(part) // not the file the release lists: don't resume it
			}
			return "", "", err
		}
		log.Printf("update: download %s (try %d): %v; retrying", a.Name, i+1, err)
		select {
		case <-time.After(backoff << i):
		case <-ctx.Done():
			return "", "", ctx.Err()
		}
	}
	if err := verifyFile(part, want, rep); err != nil {
		_ = os.Remove(part)
		return "", "", err
	}
	size := rep.cur.Total
	rep.report(Progress{Stage: StageStaging, Done: size, Total: size}, true)
	if err := os.Rename(part, dst); err != nil {
		return "", "", err
	}
	rep.report(Progress{Stage: StageReady, Done: size, Total: size}, true)
	return dst, want, nil
}

// permanent marks an error retrying won't fix (a 404, a 403).
type permanent struct{ error }

func (p permanent) Unwrap() error { return p.error }

func (u *Updater) get(ctx context.Context, raw string, offset int64) (*http.Response, error) {
	p, err := url.Parse(raw)
	if err != nil {
		return nil, permanent{err}
	}
	if err := u.checkURL(p); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil {
		return nil, permanent{err}
	}
	req.Header.Set("User-Agent", u.UserAgent)
	req.Header.Set("Accept", "application/octet-stream")
	if offset > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	return u.client().Do(req)
}

func (u *Updater) fetchSmall(ctx context.Context, raw string, max int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	resp, err := u.get(ctx, raw, 0)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return nil, permanent{fmt.Errorf("%w (%s)", ErrAssetMissing, resp.Status)}
	case resp.StatusCode != 200:
		return nil, fmt.Errorf("%s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, ErrTooLarge
	}
	return b, nil
}

// fetchTo downloads raw into part, resuming from part's size. limit is the
// declared size (exact, when exact) or the cap.
func (u *Updater) fetchTo(ctx context.Context, raw, part string, limit int64, exact bool, rep *reporter) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	var offset int64
	if fi, err := os.Stat(part); err == nil {
		offset = fi.Size()
	}
	if offset > limit || (exact && offset == limit) {
		// over the size, or complete but failed a check before: start over
		if err := os.Truncate(part, 0); err != nil {
			return err
		}
		offset = 0
	}
	resp, err := u.get(ctx, raw, offset)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	flags := os.O_WRONLY | os.O_CREATE
	switch {
	case resp.StatusCode == http.StatusPartialContent && offset > 0:
		cr := resp.Header.Get("Content-Range")
		start, ok := contentRangeStart(cr)
		if !ok || start != offset {
			_ = os.Truncate(part, 0)
			return fmt.Errorf("update: server resumed at %q, wanted %d", cr, offset)
		}
		if n, ok := contentRangeTotal(cr); ok && exact && n != limit {
			// the partial is of another upload of this file (or one
			// still growing): appending to it would mix two files
			_ = os.Truncate(part, 0)
			return permanent{fmt.Errorf("%w (%d bytes, the release lists %d)", ErrAssetChanged, n, limit)}
		}
		flags |= os.O_APPEND
	case resp.StatusCode == http.StatusOK:
		flags |= os.O_TRUNC // no range support: from the start
		offset = 0
		if exact && resp.ContentLength > 0 && resp.ContentLength < limit {
			// (more than limit is ErrTooLarge, below)
			return permanent{fmt.Errorf("%w (%d bytes, the release lists %d)", ErrAssetChanged, resp.ContentLength, limit)}
		}
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		_ = os.Truncate(part, 0)
		return errors.New("update: range not satisfiable; restarting")
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return permanent{fmt.Errorf("%w (%s)", ErrAssetMissing, resp.Status)}
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
		return fmt.Errorf("update: %s", resp.Status)
	default:
		return permanent{fmt.Errorf("update: %s", resp.Status)}
	}
	if resp.ContentLength > 0 && offset+resp.ContentLength > limit {
		return fmt.Errorf("%w: %d bytes", ErrTooLarge, offset+resp.ContentLength)
	}
	f, err := os.OpenFile(part, flags, 0o600)
	if err != nil {
		return err
	}
	// the size to show: declared, else what the server says; 0 unknown
	var size int64
	switch {
	case exact:
		size = limit
	case resp.ContentLength > 0:
		size = offset + resp.ContentLength
	}
	body := &progressReader{r: io.LimitReader(resp.Body, limit-offset+1), rep: rep, stage: StageDownloading, done: offset, total: size}
	body.flush()
	// one stream, as fast as it arrives: a 1 MiB buffer so the disk gets
	// large writes rather than one per TLS record. On an error what got
	// here is still written, so the next try resumes after it.
	// (struct{io.Writer} hides File.ReadFrom, which bufio would hand the
	// copy to unbuffered)
	w := bufio.NewWriterSize(struct{ io.Writer }{f}, 1<<20)
	n, err := io.Copy(w, body)
	body.flush()
	if ferr := w.Flush(); err == nil {
		err = ferr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	total := offset + n
	switch {
	case total > limit:
		return fmt.Errorf("%w: more than %d bytes", ErrTooLarge, limit)
	case err != nil:
		return err // keep what arrived; the next try resumes
	case exact && total != limit:
		return fmt.Errorf("update: got %d of %d bytes", total, limit)
	}
	return nil
}

func contentRangeStart(h string) (int64, bool) {
	// "bytes 100-999/1000"
	rest, ok := strings.CutPrefix(h, "bytes ")
	if !ok {
		return 0, false
	}
	i := strings.IndexByte(rest, '-')
	if i < 0 {
		return 0, false
	}
	n, err := strconv.ParseInt(rest[:i], 10, 64)
	return n, err == nil
}

// contentRangeTotal is the complete length in a Content-Range ("bytes
// 100-999/1000"); false when it's "*" or missing.
func contentRangeTotal(h string) (int64, bool) {
	i := strings.LastIndexByte(h, '/')
	if i < 0 {
		return 0, false
	}
	n, err := strconv.ParseInt(h[i+1:], 10, 64)
	return n, err == nil && n >= 0
}

// prune removes downloads of other releases.
func (u *Updater) prune(keep string) {
	ents, err := os.ReadDir(u.Dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if e.IsDir() && e.Name() != keep && safeName(e.Name()) && strings.HasPrefix(e.Name(), "v") {
			_ = os.RemoveAll(filepath.Join(u.Dir, e.Name()))
		}
	}
}

// ParseSums finds name's SHA-256 in a sha256sum listing ("<hex>  name" or
// "<hex> *name").
func ParseSums(sums []byte, name string) (string, bool) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 2 {
			continue
		}
		if strings.TrimPrefix(f[1], "*") != name {
			continue
		}
		h := strings.ToLower(f[0])
		if b, err := hex.DecodeString(h); err != nil || len(b) != sha256.Size {
			return "", false
		}
		return h, true
	}
	return "", false
}

// VerifyFile checks path's SHA-256 against want (hex).
func VerifyFile(path, want string) error { return verifyFile(path, want, nil) }

// verifyFile is VerifyFile, reporting the bytes hashed as StageVerifying.
func verifyFile(path, want string, rep *reporter) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var size int64
	if fi, err := f.Stat(); err == nil {
		size = fi.Size()
	}
	h := sha256.New()
	in := &progressReader{r: f, rep: rep, stage: StageVerifying, total: size}
	in.flush()
	_, err = io.Copy(h, in)
	in.flush()
	if err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != strings.ToLower(want) {
		return fmt.Errorf("%w (%s: got %s, want %s)", ErrChecksum, filepath.Base(path), got, want)
	}
	return nil
}
