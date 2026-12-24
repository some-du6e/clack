package desktop

import (
	"os"
	"os/exec"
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
