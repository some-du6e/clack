package ui

// The Blood Engine: Preferences > Clack's experimental switch that hands
// Clack over to the separate native client, clack-blood. This file is the
// handoff (finding or downloading the binary, its environment, quitting);
// blood_engine_card.go is the card.

import (
	"bufio"
	"bytes"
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
	bloodMaxBinary = 200 << 20
	bloodMaxSums   = 1 << 20
	bloodTimeout   = 10 * time.Minute // per file, body included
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
	bloodExit       = func(a *App) { a.QuitBecause("handed over to the Blood Engine") }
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

// bloodCache is where a downloaded clack-blood is kept.
func bloodCache(configDir string) string {
	return filepath.Join(absPath(configDir), "blood", bloodFileName())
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

// downloadBlood fetches this platform's clack-blood (and on Linux its
// renderer) into the cache, keeping them only if every file matches its line
// in the release's SHA256SUMS.txt. summoning is called once there is
// something to fetch.
func downloadBlood(configDir string, summoning func()) (string, error) {
	asset, ok := bloodAssets[bloodGOOS+"/"+bloodGOARCH]
	if !ok {
		return "", errNoVessel
	}
	if configDir == "" {
		return "", fmt.Errorf("%w: no config directory", errBloodDownload)
	}
	summoning()
	client := &http.Client{Transport: tlsfp.Mixed, Timeout: bloodTimeout}
	var sums bytes.Buffer
	if err := fetchBlood(client, "SHA256SUMS.txt", &sums, bloodMaxSums); err != nil {
		return "", err
	}
	dst := bloodCache(configDir)
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("%w: %w", errBloodDownload, err)
	}
	// the binary goes last: once it is there, so is what it needs
	type file struct{ asset, dst, tmp string }
	files := []file{{asset: asset, dst: dst}}
	if bloodGOOS == "linux" {
		files = []file{{asset: bloodWGPU, dst: filepath.Join(dir, bloodWGPU)}, files[0]}
	}
	// after the renames there is nothing left to remove
	defer func() {
		for _, f := range files {
			if f.tmp != "" {
				os.Remove(f.tmp)
			}
		}
	}()
	for i, f := range files {
		want, ok := bloodSum(sums.Bytes(), f.asset)
		if !ok {
			return "", fmt.Errorf("%w: no entry for %s", errBloodChecksum, f.asset)
		}
		var err error
		if files[i].tmp, err = fetchBloodFile(client, f.asset, dir, want); err != nil {
			return "", err
		}
	}
	for _, f := range files {
		if err := os.Rename(f.tmp, f.dst); err != nil {
			return "", fmt.Errorf("%w: %w", errBloodDownload, err)
		}
	}
	return dst, nil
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
	if err := fetchBlood(client, name, io.MultiWriter(tmp, h), bloodMaxBinary); err != nil {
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
func fetchBlood(client *http.Client, name string, w io.Writer, limit int64) error {
	resp, err := client.Get(bloodBaseURL + "/" + name)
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
// creds.json from CLACK_CONFIG_DIR and relaunches CLACK_GO_BIN to escape. It
// reads the disk, the network and execs: never on the UI goroutine.
func launchBlood(configDir string, flush, summoning func()) error {
	bin, ok := findBlood(configDir)
	if !ok {
		var err error
		if bin, err = downloadBlood(configDir, summoning); err != nil {
			return err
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
	return bloodStart(bin, "CLACK_GO_BIN="+goBin, "CLACK_CONFIG_DIR="+absPath(configDir))
}

// wakeBlood launches clack-blood off the UI goroutine, downloading it first
// if need be, then quits Clack.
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
		err := launchBlood(configDir, flush, func() {
			a.Post(func() { a.bloodOmen = bloodSummoning })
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
