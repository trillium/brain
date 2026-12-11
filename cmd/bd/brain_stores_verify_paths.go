package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// verify-host judges store commands under every PATH an agent may run with, not
// the checker's own. A wrapper runs 'exec bd', so which bd answers depends on
// the PATH of whoever launched the store command: an agent started with
// /opt/homebrew/bin first runs Homebrew's stock bd behind every wrapper, and a
// checker whose own PATH lists ~/.local/bin first never sees it (SCR-1153).

// verifyCheckAgentPath is the check name of the per-PATH findings.
const verifyCheckAgentPath = "agent-path"

// verifyEnvRunner runs a command under exactly the given environment.
type verifyEnvRunner func(ctx context.Context, env []string, name string, args ...string) (stdout, stderr string, err error)

func execVerifyEnvRunner(ctx context.Context, env []string, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // a wrapper this command resolved itself
	cmd.Env = env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.WaitDelay = probeWaitDelay
	err := cmd.Run()
	return out.String(), errb.String(), err
}

// verifyHostOpts turns on the per-PATH checks. The zero value runs none, which
// is what tests of the single-PATH checks use.
type verifyHostOpts struct {
	EnvRun     verifyEnvRunner
	BaseEnv    []string // the environment each run starts from; PATH and HOME are replaced
	JobPath    string   // the PATH of the job running the checker (source 4)
	AgentPaths verifyAgentPathReader
	// Root is prepended to the system directories of the fixed PATHs
	// (/opt/homebrew, /usr/local, /usr, /bin) so a test can stand in for them;
	// it is empty on a real host.
	Root string
}

// The fixed PATH sources, with $HOME expanded at run time. The first is what an
// agent launched with Homebrew first carries; the second is the order the ssh,
// rollout and poller paths use; the third is the one from open bead robots-2jzyp.
func verifyFixedPaths(home, root string) []struct{ Label, Path string } {
	local := filepath.Join(home, ".local", "bin")
	j := func(dirs ...string) string {
		for i, d := range dirs {
			if d != local {
				dirs[i] = root + d
			}
		}
		return strings.Join(dirs, ":")
	}
	return []struct{ Label, Path string }{
		{"agent-homebrew", j("/opt/homebrew/bin", "/opt/homebrew/sbin", local, "/usr/bin", "/bin")},
		{"ssh-rollout", j(local, "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin")},
		{"usr-local-first", j("/usr/local/bin", "/usr/bin", "/bin")},
	}
}

// verifyPathWrapper is one wrapper run under a PATH.
type verifyPathWrapper struct {
	Kind    string `json:"kind"`
	Store   string `json:"store"`
	Wrapper string `json:"wrapper"`
	Version string `json:"version,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Brain   string `json:"brain,omitempty"`
	OK      bool   `json:"ok"`
}

// verifyPathResult is the verdict for one PATH.
type verifyPathResult struct {
	Number     int                 `json:"number"`
	Source     string              `json:"source"`
	Agents     []string            `json:"agents,omitempty"`
	Path       string              `json:"path"`
	ResolvedBd string              `json:"resolved_bd"`
	Verdict    string              `json:"verdict"`
	Findings   []string            `json:"findings"`
	Wrappers   []verifyPathWrapper `json:"wrappers"`
}

func (r verifyPathResult) name() string { return fmt.Sprintf("PATH (%d) %s", r.Number, r.Source) }

func pathEnv(base []string, home, path string) []string {
	env := make([]string, 0, len(base)+2)
	for _, kv := range base {
		if strings.HasPrefix(kv, "PATH=") || strings.HasPrefix(kv, "HOME=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "PATH="+path, "HOME="+home)
}

// resolveOnPath is what the shell does: the first executable regular file named
// name in a directory of path. Empty and relative entries are skipped.
func resolveOnPath(path, name string) string {
	for _, dir := range strings.Split(path, ":") {
		if !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, name)
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// readPinWant returns BD_WANT from ~/.local/bin/.bd-pin.sh, the pin the
// wrappers source, and whether a pin exists. It reads the assignment the way
// the rollout probe's sed does and does not evaluate the file.
func readPinWant(home string) (want string, present bool) {
	data, err := os.ReadFile(filepath.Join(home, ".local", "bin", ".bd-pin.sh")) //nolint:gosec // the pin in our own bin directory
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(data), "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "BD_WANT=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '\'' || v[0] == '"') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		return v, true
	}
	return "", true
}

func wrapperKind(path string) string {
	if wf, err := loadWrapperFile(path); err == nil && wf.Launcher {
		return "launcher"
	}
	return "script"
}

// refusalExit is the exit status a wrapper uses when it refuses to run (a pin
// that does not match the binary, a missing store host config).
const refusalExit = 78

func isRefusal(err error) bool {
	var ec interface{ ExitCode() int }
	return errors.As(err, &ec) && ec.ExitCode() == refusalExit
}

type verifyPathSource struct {
	label  string
	path   string
	agents []string
}

// verifyPaths judges every PATH source. Each result is one verdict; a failing
// result is also one finding in rep.Checks so the existing exit code and text
// output carry it.
func verifyPaths(ctx context.Context, home string, timeout time.Duration, opts verifyHostOpts, stores map[string]storeEntry) []verifyPathResult {
	var sources []verifyPathSource
	for _, f := range verifyFixedPaths(home, opts.Root) {
		sources = append(sources, verifyPathSource{label: f.Label, path: f.Path})
	}
	sources = append(sources, verifyPathSource{label: "job", path: opts.JobPath})
	var procErr error
	if opts.AgentPaths != nil {
		list, err := opts.AgentPaths()
		procErr = err
		for _, g := range distinctAgentPaths(list) {
			sources = append(sources, verifyPathSource{label: "agent-process", path: g.Path, agents: g.Agents})
		}
	}

	pin, pinPresent := readPinWant(home)
	var results []verifyPathResult
	for i, src := range sources {
		r := verifyPathResult{Number: i + 1, Source: src.label, Agents: src.agents, Path: src.path, Verdict: "ok", Findings: []string{}, Wrappers: []verifyPathWrapper{}}
		if strings.TrimSpace(src.path) == "" {
			r.Findings = append(r.Findings, "the job has no PATH set")
		} else {
			r.ResolvedBd = resolveOnPath(src.path, "bd")
			judgePath(ctx, home, timeout, opts, stores, pin, pinPresent, &r)
		}
		if len(r.Findings) > 0 {
			r.Verdict = "fail"
		}
		results = append(results, r)
	}
	if procErr != nil && !errors.Is(procErr, errAgentPathsUnsupported) {
		results = append(results, verifyPathResult{Number: len(results) + 1, Source: "agent-process", Verdict: "fail",
			Findings: []string{"could not read the PATH of running agent processes: " + procErr.Error()}, Wrappers: []verifyPathWrapper{}})
	}
	return results
}

func judgePath(ctx context.Context, home string, timeout time.Duration, opts verifyHostOpts, stores map[string]storeEntry, pin string, pinPresent bool, r *verifyPathResult) {
	expectedDir := filepath.Join(home, ".local", "bin")
	kindStore := map[string]string{}
	var kinds []string
	for _, name := range sortedKeys(stores) {
		want := filepath.Join(expectedDir, name)
		hit := resolveOnPath(r.Path, name)
		switch {
		case hit == "":
			msg := fmt.Sprintf("store command %q is not on this PATH", name)
			if r.Source == "usr-local-first" {
				msg += " (an agent with this PATH cannot run it; open bead robots-2jzyp owns the fix)"
			}
			r.Findings = append(r.Findings, msg)
			continue
		case filepath.Clean(hit) != want:
			r.Findings = append(r.Findings, fmt.Sprintf("store command %q resolves to %s, not its generated wrapper %s", name, hit, want))
			continue
		}
		kind := wrapperKind(want)
		if _, ok := kindStore[kind]; !ok {
			kindStore[kind] = name
			kinds = append(kinds, kind)
		}
	}
	if opts.EnvRun == nil {
		return
	}
	env := pathEnv(opts.BaseEnv, home, r.Path)
	for _, kind := range kinds {
		name := kindStore[kind]
		wrapper := filepath.Join(expectedDir, name)
		w := verifyPathWrapper{Kind: kind, Store: name, Wrapper: wrapper}
		finding := runWrapperKind(ctx, timeout, opts.EnvRun, env, &w, pin, pinPresent, r.ResolvedBd)
		if finding != "" {
			r.Findings = append(r.Findings, finding)
		}
		r.Wrappers = append(r.Wrappers, w)
	}
}

// runWrapperKind runs one wrapper under env and returns the finding, or "".
// The wrapper must answer as the brain build with its full version and commit,
// and equal the pin's BD_WANT when a pin exists.
func runWrapperKind(ctx context.Context, timeout time.Duration, run verifyEnvRunner, env []string, w *verifyPathWrapper, pin string, pinPresent bool, resolvedBd string) string {
	who := fmt.Sprintf("the %s wrapper %s", w.Kind, w.Wrapper)
	bdNote := ""
	if resolvedBd != "" {
		bdNote = " (the bd on this PATH is " + resolvedBd + ")"
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	stdout, stderr, err := run(cctx, env, w.Wrapper, "version", "--json")
	cancel()
	if isRefusal(err) {
		return fmt.Sprintf("%s refused to run (exit %d): %s", who, refusalExit, firstLines(stderr+"\n"+stdout, 3))
	}
	payload, perr := unwrapVerifyJSON(stdout)
	if perr != nil {
		detail := firstLines(stderr+"\n"+stdout, 3)
		if err != nil {
			detail = err.Error() + ": " + detail
		}
		return fmt.Sprintf("%s did not answer 'version --json': %s%s", who, detail, bdNote)
	}
	var v struct {
		Version string `json:"version"`
		Brain   string `json:"brain"`
		Commit  string `json:"commit"`
	}
	if jerr := json.Unmarshal(payload, &v); jerr != nil {
		return fmt.Sprintf("%s answered unreadable 'version --json'%s", who, bdNote)
	}
	w.Version, w.Brain, w.Commit = v.Version, v.Brain, v.Commit

	cctx, cancel = context.WithTimeout(ctx, timeout)
	line, _, lerr := run(cctx, env, w.Wrapper, "--version")
	cancel()
	line = strings.TrimSpace(strings.SplitN(strings.TrimSpace(line), "\n", 2)[0])
	line = strings.TrimSpace(strings.TrimPrefix(line, "bd version "))
	if w.Version == "" && line != "" {
		w.Version = line
	}
	switch {
	case v.Brain == "":
		return fmt.Sprintf("%s answers as stock bd, not the brain build: %q%s", who, firstNonEmpty(line, v.Version), bdNote)
	case v.Version == "" || (v.Commit == "" && !strings.Contains(line, "(")):
		return fmt.Sprintf("%s answers without a full version and commit (version %q, commit %q)%s", who, v.Version, v.Commit, bdNote)
	case lerr != nil && line == "":
		return fmt.Sprintf("%s did not answer '--version': %v%s", who, lerr, bdNote)
	case pinPresent && pin != "" && line != pin:
		return fmt.Sprintf("%s reports %q but the pin (BD_WANT in ~/.local/bin/.bd-pin.sh) wants %q%s", who, line, pin, bdNote)
	}
	w.OK = true
	return ""
}
