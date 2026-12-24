package ui

// The Blood Engine: Preferences > Clack's experimental switch that hands
// Clack over to the separate native client, clack-blood. This file is the
// handoff (finding the binary, its environment, quitting);
// blood_engine_card.go is the card.

import (
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/some-du6e/clack/internal/desktop"
)

const bloodName = "clack-blood"

// Tests replace these, so no test spawns a process or quits.
var (
	bloodExecutable = os.Executable
	bloodLookPath   = exec.LookPath
	bloodStart      = desktop.StartDetached
	bloodExit       = func(a *App) { a.QuitBecause("handed over to the Blood Engine") }
)

var errNoVessel = errors.New("clack-blood not found")

// findBlood is clack-blood's path: CLACK_BLOOD_BIN, then beside Clack
// (Contents/MacOS in Clack.app), then PATH.
func findBlood() (string, bool) {
	if p := os.Getenv("CLACK_BLOOD_BIN"); p != "" && runnable(p) {
		return absPath(p), true
	}
	name := bloodName
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if exe, err := bloodExecutable(); err == nil {
		if p := filepath.Join(filepath.Dir(exe), name); runnable(p) {
			return p, true
		}
	}
	if p, err := bloodLookPath(bloodName); err == nil {
		return absPath(p), true
	}
	return "", false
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

// bloodCommand is clack-blood's launch: it reuses creds.json from
// CLACK_CONFIG_DIR and relaunches CLACK_GO_BIN to escape.
func bloodCommand(bin, goBin, configDir string) *exec.Cmd {
	c := exec.Command(bin)
	c.Env = append(os.Environ(), "CLACK_GO_BIN="+goBin, "CLACK_CONFIG_DIR="+absPath(configDir))
	return c
}

// wakeBlood starts clack-blood and quits Clack. On an error nothing has
// started and Clack stays.
func (a *App) wakeBlood() error {
	if a.bloodAwake { // already handed over, the window is closing
		return nil
	}
	bin, ok := findBlood()
	if !ok {
		return errNoVessel
	}
	goBin, err := goClackBin()
	if err != nil {
		return err
	}
	// Blood reads creds.json as it starts: the latest cookies go first
	if a.opts.FlushSession != nil {
		a.opts.FlushSession()
	}
	if err := bloodStart(bloodCommand(bin, goBin, a.opts.ConfigDir)); err != nil {
		log.Printf("blood engine: %v", err)
		return err
	}
	a.bloodAwake = true
	bloodExit(a)
	return nil
}
