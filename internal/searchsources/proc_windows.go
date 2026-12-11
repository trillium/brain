//go:build windows

package searchsources

import "os/exec"

// ownProcessGroup is a no-op: there is no process group to signal here, so a
// timeout kills the shell and WaitDelay bounds the wait on its pipes.
func ownProcessGroup(*exec.Cmd) {}
