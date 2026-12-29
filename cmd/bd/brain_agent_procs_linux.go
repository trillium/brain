//go:build linux

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// readAgentPaths reads PATH and HOME from /proc/<pid>/environ of every agent
// process of the current user. A process that cannot be read is skipped.
func readAgentPaths() ([]verifyAgentPath, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	uid := uint32(os.Getuid()) //nolint:gosec // a uid fits in 32 bits
	var out []verifyAgentPath
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		dir := filepath.Join("/proc", e.Name())
		info, err := os.Stat(dir)
		if err != nil {
			continue
		}
		if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Uid != uid {
			continue
		}
		cmdline, err := os.ReadFile(filepath.Join(dir, "cmdline")) //nolint:gosec // /proc of our own process
		if err != nil {
			continue
		}
		var argv []string
		for _, a := range bytes.Split(bytes.TrimRight(cmdline, "\x00"), []byte{0}) {
			argv = append(argv, string(a))
		}
		name := agentNameFromArgv(argv)
		if name == "" {
			continue
		}
		environ, err := os.ReadFile(filepath.Join(dir, "environ")) //nolint:gosec // /proc of our own process
		if err != nil {
			continue
		}
		if path, home, ok := pathFromEnviron(environ); ok {
			out = append(out, verifyAgentPath{Agent: name, PID: pid, Path: path, Home: home})
		}
	}
	return out, nil
}
