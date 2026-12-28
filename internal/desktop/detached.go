package desktop

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// FindProgram is name's path on PATH.
func FindProgram(name string) (string, error) { return exec.LookPath(name) }

// StartDetached starts bin, with env added to Clack's environment, so
// that it outlives Clack, and lets go of it.
func StartDetached(bin string, env ...string) error {
	c := waitDelay(exec.Command(bin))
	c.Env = append(os.Environ(), env...)
	detach(c)
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}

// OpenApp starts a new instance of the macOS app bundle at app through
// LaunchServices, with env in its environment. The app is its own launchd
// job then, not a child macOS holds Clack responsible for.
func OpenApp(app string, env ...string) error {
	out, err := waitDelay(exec.Command("/usr/bin/open", openArgs(app, env)...)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("open: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func openArgs(app string, env []string) []string {
	args := []string{"-n"}
	for _, kv := range env {
		args = append(args, "--env", kv)
	}
	return append(args, app)
}
