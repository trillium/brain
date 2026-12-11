package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"path/filepath"
	"sort"
	"strings"
)

// An agent's store commands run under the PATH its process was started with,
// which is not the PATH of the shell running the checker. These helpers read
// that one variable from a running agent process and nothing else: the
// environment of an agent holds tokens, so no function here returns, stores or
// logs any other variable.

// verifyAgentPath is the PATH one running agent process carries.
type verifyAgentPath struct {
	Agent string
	PID   int
	Path  string
}

// verifyAgentPathReader lists the PATH of the user's running agent processes.
// It is the seam tests replace with recorded PATH strings.
type verifyAgentPathReader func() ([]verifyAgentPath, error)

// errAgentPathsUnsupported means this platform has no way to read a process's
// environment; the check then has no agent-process sources and does not fail.
var errAgentPathsUnsupported = errors.New("reading another process's PATH is not supported on this platform")

var agentProcessNames = map[string]bool{"claude": true, "codex": true, "pi": true}

// agentNameFromArgv names the agent a command line belongs to, or "". An agent
// is started either as its own binary (claude, codex, pi, possibly as
// .../claude/versions/<n>) or as a script run by node.
func agentNameFromArgv(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	if n := agentNameFromPath(argv[0]); n != "" {
		return n
	}
	switch filepath.Base(argv[0]) {
	case "node", "bun":
		for i := 1; i < len(argv) && i <= 3; i++ {
			if strings.HasPrefix(argv[i], "-") {
				continue
			}
			if n := agentNameFromPath(argv[i]); n != "" {
				return n
			}
		}
	}
	return ""
}

func agentNameFromPath(p string) string {
	base := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
	if agentProcessNames[base] {
		return base
	}
	for _, seg := range strings.Split(filepath.ToSlash(p), "/") {
		switch seg {
		case "claude", "claude-code", "codex":
			return strings.TrimSuffix(seg, "-code")
		}
	}
	return ""
}

// pathFromEnviron returns the PATH of a NUL-separated environment block (a
// Linux /proc/<pid>/environ) and drops every other variable.
func pathFromEnviron(env []byte) (string, bool) {
	for _, kv := range bytes.Split(env, []byte{0}) {
		if v, ok := bytes.CutPrefix(kv, []byte("PATH=")); ok {
			return string(v), true
		}
	}
	return "", false
}

// parseProcArgs2 decodes a macOS KERN_PROCARGS2 buffer: argc, the executable
// path, padding NULs, argc argument strings, then the environment. It returns
// the arguments and the PATH variable only; the rest of the environment is
// walked and discarded.
func parseProcArgs2(data []byte) (argv []string, path string, ok bool) {
	if len(data) < 4 {
		return nil, "", false
	}
	argc := int(binary.NativeEndian.Uint32(data[:4]))
	rest := data[4:]
	_, rest, found := bytes.Cut(rest, []byte{0}) // executable path
	if !found {
		return nil, "", false
	}
	rest = bytes.TrimLeft(rest, "\x00")
	for i := 0; i < argc; i++ {
		var s []byte
		s, rest, found = bytes.Cut(rest, []byte{0})
		if !found && len(s) == 0 {
			return nil, "", false
		}
		argv = append(argv, string(s))
	}
	for len(rest) > 0 {
		var kv []byte
		kv, rest, _ = bytes.Cut(rest, []byte{0})
		if v, isPath := bytes.CutPrefix(kv, []byte("PATH=")); isPath {
			path, ok = string(v), true
		}
	}
	return argv, path, ok
}

// distinctAgentPaths groups the agents that share one PATH, in the order each
// PATH was first seen.
type agentPathGroup struct {
	Path   string
	Agents []string
}

func distinctAgentPaths(list []verifyAgentPath) []agentPathGroup {
	sort.SliceStable(list, func(i, j int) bool { return list[i].PID < list[j].PID })
	var groups []agentPathGroup
	index := map[string]int{}
	for _, a := range list {
		if strings.TrimSpace(a.Path) == "" {
			continue
		}
		i, seen := index[a.Path]
		if !seen {
			i = len(groups)
			index[a.Path] = i
			groups = append(groups, agentPathGroup{Path: a.Path})
		}
		if !containsString(groups[i].Agents, a.Agent) {
			groups[i].Agents = append(groups[i].Agents, a.Agent)
		}
	}
	return groups
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
