//go:build !windows

package searchsources

import (
	"os/exec"
	"syscall"
)

// ownProcessGroup runs the source in its own process group and makes a timeout
// kill the whole group. Killing only /bin/sh would leave the programs a
// multi-line run script started running after the search, and the search
// waiting on their output pipe.
func ownProcessGroup(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error {
		if c.Process == nil {
			return nil
		}
		return syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
	}
}
