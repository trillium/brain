//go:build darwin

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// readAgentPaths reads PATH and HOME from every agent process of the current
// user through sysctl KERN_PROCARGS2. A process that cannot be read (it exited, or
// is not ours to read) is skipped.
func readAgentPaths() ([]verifyAgentPath, error) {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil {
		return nil, err
	}
	var out []verifyAgentPath
	for _, p := range procs {
		pid := int(p.Proc.P_pid)
		data, err := unix.SysctlRaw("kern.procargs2", pid)
		if err != nil {
			continue
		}
		argv, path, home, ok := parseProcArgs2(data)
		if !ok {
			continue
		}
		if name := agentNameFromArgv(argv); name != "" {
			out = append(out, verifyAgentPath{Agent: name, PID: pid, Path: path, Home: home})
		}
	}
	return out, nil
}
