package desktop

import "os/exec"

// StartDetached starts c so that it outlives Clack, and lets go of it.
func StartDetached(c *exec.Cmd) error {
	detach(c)
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}
