package ui

// The Blood Engine: Preferences > Clack's experimental switch that hands
// Clack over to the separate native client, clack-blood. This file is the
// handoff (finding or downloading the binary, its environment, quitting);
// blood_engine_card.go is the card.

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/some-du6e/clack/internal/desktop"
	"github.com/some-du6e/clack/internal/slack/tlsfp"
)

const (
	bloodName      = "clack-blood"
	bloodWGPU      = "libwgpu_native.so" // the Linux build's renderer
	bloodApp       = "Clack Blood.app"   // the macOS build, with its icon
	bloodAppAsset  = "Clack-Blood-darwin-arm64.tar.gz"
	bloodMaxBinary = 200 << 20
	bloodMaxSums   = 1 << 20
	bloodTimeout   = 10 * time.Minute // per file, body included
	// how long SHA256SUMS.txt may take when there is a cached copy to
	// launch instead
	bloodCheckTimeout = 8 * time.Second
)

// bloodAssets are the platforms clack-blood is published for.
var bloodAssets = map[string]string{
	"darwin/arm64": "clack-blood-darwin-arm64",
	"linux/amd64":  "clack-blood-linux-amd64",
}

// Tests replace these, so no test spawns a process, quits or reaches GitHub.
var (
	bloodBaseURL    = "https://github.com/some-du6e/clack/releases/download/blood-latest"
	bloodGOOS       = runtime.GOOS
	bloodGOARCH     = runtime.GOARCH
	bloodExecutable = os.Executable
	bloodLookPath   = desktop.FindProgram
	bloodStart      = desktop.StartDetached
	bloodOpen       = desktop.OpenApp
	bloodExit       = func(a *App) { a.endProcess("handed over to the Blood Engine") }
)

var (
	errNoVessel      = errors.New("no clack-blood build for this platform")
	errBloodDownload = errors.New("downloading clack-blood")
	errBloodChecksum = errors.New("clack-blood doesn't match SHA256SUMS.txt")
)

func bloodFileName() string {
	if runtime.GOOS == "windows" {
		return bloodName + ".exe"
	}
	return bloodName
}

// bloodCache is where a downloaded clack-blood is kept: on macOS inside its
// app bundle, which clack-blood's own updater replaces too.
func bloodCache(configDir string) string {
	dir := filepath.Join(absPath(configDir), "blood")
	if bloodGOOS == "darwin" {
		dir = filepath.Join(dir, bloodApp, "Contents", "MacOS")
	}
	return filepath.Join(dir, bloodFileName())
}

// bloodBundle is the app bundle bin is the executable of, "" for a bare one.
func bloodBundle(bin string) string {
	macos := filepath.Dir(bin)
	app := filepath.Dir(filepath.Dir(macos))
	if filepath.Base(macos) == "MacOS" && filepath.Ext(app) == ".app" {
		return app
	}
	return ""
}

// findBlood is clack-blood's path: CLACK_BLOOD_BIN, then beside Clack
// (Contents/MacOS in Clack.app), then the downloaded copy, then PATH.
func findBlood(configDir string) (string, bool) {
	if p := os.Getenv("CLACK_BLOOD_BIN"); p != "" && runnable(p) {
		return absPath(p), true
	}
	if exe, err := bloodExecutable(); err == nil {
		if p := filepath.Join(filepath.Dir(exe), bloodFileName()); runnable(p) {
			return p, true
		}
	}
	if configDir != "" {
		if p := bloodCache(configDir); runnable(p) && bloodLibsBeside(p) {
			return p, true
		}
	}
	if p, err := bloodLookPath(bloodName); err == nil {
		return absPath(p), true
	}
	return "", false
}

// isBloodCache reports whether findBlood's bin is the downloaded copy, and
// not one CLACK_BLOOD_BIN names.
func isBloodCache(configDir, bin string) bool {
	if p := os.Getenv("CLACK_BLOOD_BIN"); p != "" && absPath(p) == bin {
		return false
	}
	return configDir != "" && bin == bloodCache(configDir)
}

// bloodLibsBeside reports whether a downloaded clack-blood has what it needs
// to start: on Linux, its renderer beside it (the build's rpath is $ORIGIN).
func bloodLibsBeside(bin string) bool {
	if bloodGOOS != "linux" {
		return true
	}
	st, err := os.Stat(filepath.Join(filepath.Dir(bin), bloodWGPU))
	return err == nil && st.Mode().IsRegular()
}

// runnable reports whether p is a file that can be started (Windows has
// no execute bit).
func runnable(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular() && (runtime.GOOS == "windows" || st.Mode()&0o111 != 0)
}

func absPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// goClackBin is what Blood runs to come back. Inside an AppImage the
// executable's mount goes away with Clack, so it is the AppImage itself.
func goClackBin() (string, error) {
	exe, err := bloodExecutable()
	if err != nil {
		return "", err
	}
	if img := os.Getenv("APPIMAGE"); img != "" && strings.Contains(filepath.ToSlash(exe), "/.mount_") {
		return img, nil
	}
	return exe, nil
}

// syncBlood brings the cached clack-blood (and on Linux its renderer) up to
// this platform's blood-latest: each file whose SHA-256 differs from its line
// in the release's SHA256SUMS.txt is downloaded, and replaces the cached one
// only once every download matches. cached says there is a copy to fall back
// on, so the sums get bloodCheckTimeout. omen is told what the card should say.
func syncBlood(configDir string, cached bool, omen func(string)) (string, error) {
	asset, ok := bloodAssets[bloodGOOS+"/"+bloodGOARCH]
	if !ok {
		return "", errNoVessel
	}
	if configDir == "" {
		return "", fmt.Errorf("%w: no config directory", errBloodDownload)
	}
	sumsTimeout := bloodTimeout
	if cached {
		sumsTimeout = bloodCheckTimeout
		omen(bloodChecking)
	} else {
		omen(bloodSummoning)
	}
	client := &http.Client{Transport: tlsfp.Mixed, Timeout: bloodTimeout}
	ctx, cancel := context.WithTimeout(context.Background(), sumsTimeout)
	defer cancel()
	var sums bytes.Buffer
	if err := fetchBlood(ctx, client, "SHA256SUMS.txt", &sums, bloodMaxSums); err != nil {
		return "", err
	}
	dst := bloodCache(configDir)
	dir := filepath.Join(absPath(configDir), "blood")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("%w: %w", errBloodDownload, err)
	}
	if bloodGOOS == "darwin" {
		return dst, syncBloodApp(client, sums.Bytes(), asset, dir, dst, omen)
	}
	// the binary goes last: once it is there, so is what it needs
	type file struct{ asset, dst, want, tmp string }
	files := []file{{asset: asset, dst: dst}}
	if bloodGOOS == "linux" {
		files = []file{{asset: bloodWGPU, dst: filepath.Join(dir, bloodWGPU)}, files[0]}
	}
	stale := files[:0]
	for _, f := range files {
		if f.want, ok = bloodSum(sums.Bytes(), f.asset); !ok {
			return "", fmt.Errorf("%w: no entry for %s", errBloodChecksum, f.asset)
		}
		// a binary that lost its execute bit is fetched again
		if !bloodMatches(f.dst, f.want) || (f.dst == dst && !runnable(dst)) {
			stale = append(stale, f)
		}
	}
	if len(stale) == 0 {
		return dst, nil
	}
	omen(bloodSummoning)
	// after the renames there is nothing left to remove
	defer func() {
		for _, f := range stale {
			if f.tmp != "" {
				os.Remove(f.tmp)
			}
		}
	}()
	for i, f := range stale {
		var err error
		if stale[i].tmp, err = fetchBloodFile(client, f.asset, dir, f.want); err != nil {
			return "", err
		}
	}
	for _, f := range stale {
		if err := os.Rename(f.tmp, f.dst); err != nil {
			return "", fmt.Errorf("%w: %w", errBloodDownload, err)
		}
	}
	return dst, nil
}

// syncBloodApp replaces dir's app bundle when its executable isn't the one
// the sums name. The bundle's signature is in the executable and covers the
// icon and Info.plist, so that one digest stands for all of it.
func syncBloodApp(client *http.Client, sums []byte, asset, dir, dst string, omen func(string)) error {
	want, ok := bloodSum(sums, asset)
	if !ok {
		return fmt.Errorf("%w: no entry for %s", errBloodChecksum, asset)
	}
	old := filepath.Join(dir, bloodName) // the bare binary Clack kept before the bundle
	if bloodMatches(dst, want) && runnable(dst) {
		os.Remove(old)
		return nil
	}
	pkgSum, ok := bloodSum(sums, bloodAppAsset)
	if !ok {
		return fmt.Errorf("%w: no entry for %s", errBloodChecksum, bloodAppAsset)
	}
	omen(bloodSummoning)
	pkg, err := fetchBloodFile(client, bloodAppAsset, dir, pkgSum)
	if err != nil {
		return err
	}
	defer os.Remove(pkg)
	stage, err := os.MkdirTemp(dir, "stage-*")
	if err != nil {
		return fmt.Errorf("%w: %w", errBloodDownload, err)
	}
	defer os.RemoveAll(stage)
	if err := unpackBlood(pkg, stage); err != nil {
		return fmt.Errorf("%w: %w", errBloodDownload, err)
	}
	fresh := filepath.Join(stage, bloodApp)
	if bin := filepath.Join(fresh, "Contents", "MacOS", bloodName); !bloodMatches(bin, want) || !runnable(bin) {
		return fmt.Errorf("%w: %s in %s", errBloodChecksum, bloodName, bloodAppAsset)
	}
	app, aside := filepath.Join(dir, bloodApp), filepath.Join(stage, "old.app")
	if err := os.Rename(app, aside); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("%w: %w", errBloodDownload, err)
	}
	if err := os.Rename(fresh, app); err != nil {
		os.Rename(aside, app) // the old one still works
		return fmt.Errorf("%w: %w", errBloodDownload, err)
	}
	os.Remove(old)
	return nil
}

// unpackBlood unpacks the .tar.gz pkg into dir: plain files and folders
// inside it only.
func unpackBlood(pkg, dir string) error {
	f, err := os.Open(pkg)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, bloodMaxBinary))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.FromSlash(h.Name)
		if !filepath.IsLocal(name) {
			return fmt.Errorf("unpacking: bad path %q", h.Name)
		}
		p := filepath.Join(dir, name)
		switch h.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(p, 0o755)
		case tar.TypeReg:
			err = writeBloodFile(p, tr, os.FileMode(h.Mode)&0o755|0o600)
		default:
			err = fmt.Errorf("unpacking: %q is not a file", h.Name)
		}
		if err != nil {
			return err
		}
	}
}

func writeBloodFile(p string, r io.Reader, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	return errors.Join(err, f.Close())
}

// bloodMatches reports whether the file at path has the SHA-256 want.
func bloodMatches(path, want string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return err == nil && strings.EqualFold(hex.EncodeToString(h.Sum(nil)), want)
}

// fetchBloodFile downloads name to an executable temporary file in dir and
// checks its SHA-256. It returns the file's path, "" after an error.
func fetchBloodFile(client *http.Client, name, dir, want string) (path string, err error) {
	tmp, err := os.CreateTemp(dir, bloodName+"-*.part")
	if err != nil {
		return "", fmt.Errorf("%w: %w", errBloodDownload, err)
	}
	defer func() {
		tmp.Close() // a second Close after success is harmless
		if err != nil {
			os.Remove(tmp.Name())
		}
	}()
	h := sha256.New()
	if err := fetchBlood(context.Background(), client, name, io.MultiWriter(tmp, h), bloodMaxBinary); err != nil {
		return "", err
	}
	if !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), want) {
		return "", fmt.Errorf("%w: %s", errBloodChecksum, name)
	}
	if runtime.GOOS != "windows" { // no execute bit there
		err = tmp.Chmod(0o755)
	}
	if err == nil {
		err = tmp.Close()
	}
	if err != nil {
		return "", fmt.Errorf("%w: %w", errBloodDownload, err)
	}
	return tmp.Name(), nil
}

// fetchBlood copies the release file name into w, refusing anything but a
// 200 of at most limit bytes.
func fetchBlood(ctx context.Context, client *http.Client, name string, w io.Writer, limit int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, bloodBaseURL+"/"+name, nil)
	if err != nil {
		return fmt.Errorf("%w: %w", errBloodDownload, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", errBloodDownload, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: %s: HTTP %d", errBloodDownload, name, resp.StatusCode)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fmt.Errorf("%w: %s: %w", errBloodDownload, name, err)
	}
	if n > limit {
		return fmt.Errorf("%w: %s is over %d bytes", errBloodDownload, name, limit)
	}
	return nil
}

// bloodSum is name's digest in sha256sum output.
func bloodSum(sums []byte, name string) (string, bool) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			return f[0], true
		}
	}
	return "", false
}

// launchBlood finds (or downloads) and starts clack-blood, which reuses
// creds.json from CLACK_CONFIG_DIR and relaunches CLACK_GO_BIN to escape. The
// downloaded copy is updated first, and launched as it is if that fails; a
// clack-blood the user put somewhere is left alone. It reads the disk, the
// network and execs: never on the UI goroutine.
func launchBlood(configDir string, flush func(), omen func(string)) error {
	bin, ok := findBlood(configDir)
	switch {
	case !ok:
		var err error
		if bin, err = syncBlood(configDir, false, omen); err != nil {
			return err
		}
	case isBloodCache(configDir, bin):
		if _, err := syncBlood(configDir, true, omen); err != nil && !errors.Is(err, errNoVessel) {
			log.Printf("blood engine: launching the cached copy, not updated: %v", err)
		}
	}
	goBin, err := goClackBin()
	if err != nil {
		return err
	}
	// Blood reads creds.json as it starts: the latest cookies go first
	if flush != nil {
		flush()
	}
	env := []string{"CLACK_GO_BIN=" + goBin, "CLACK_CONFIG_DIR=" + absPath(configDir),
		fmt.Sprintf("CLACK_GO_PID=%d", os.Getpid())} // coming back waits for this Clack to be gone
	// Through LaunchServices, not as Clack's child: macOS counts a child as
	// part of the app that spawned it, and the Dock kept Clack's icon lit as
	// "Running in Background" for as long as Blood ran.
	if app := bloodBundle(bin); app != "" && bloodGOOS == "darwin" {
		return bloodOpen(app, env...)
	}
	return bloodStart(bin, env...)
}

// wakeBlood launches clack-blood off the UI goroutine, downloading or
// updating it first if need be, then quits Clack.
// done runs on the UI goroutine with the outcome; on an error nothing has
// started and Clack stays. UI goroutine only.
func (a *App) wakeBlood(done func(error)) {
	if a.bloodWaking || a.bloodAwake { // one launch at a time
		return
	}
	a.bloodWaking = true
	a.bloodOmen = ""
	configDir, flush := a.opts.ConfigDir, a.opts.FlushSession
	go func() {
		err := launchBlood(configDir, flush, func(omen string) {
			a.Post(func() {
				a.bloodOmen = omen
				a.Invalidate()
			})
		})
		a.Post(func() {
			a.bloodWaking = false
			a.bloodOmen = bloodOutcome(err)
			done(err)
			a.Invalidate()
			if err == nil {
				a.bloodAwake = true
				bloodExit(a)
			} else if !errors.Is(err, errNoVessel) {
				log.Printf("blood engine: %v", err)
			}
		})
	}()
}

// bloodOutcome is what the card says after a launch ("" when it worked).
func bloodOutcome(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errNoVessel):
		return fmt.Sprintf(bloodNoBuild, bloodGOOS, bloodGOARCH)
	case errors.Is(err, errBloodChecksum):
		return bloodTainted
	case errors.Is(err, errBloodDownload):
		return bloodUnreached
	}
	return bloodFailed
}
