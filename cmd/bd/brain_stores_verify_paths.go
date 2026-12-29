package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// verify-host judges store commands under every PATH an agent may run with, not
// the checker's own. A legacy wrapper (or one a local writer makes) runs 'exec bd',
// so which bd answers depends on the PATH of whoever launched the store
// command; a current generated wrapper without a pin runs only ~/.local/bin/bd
// and exits 78 when that is missing or a Homebrew build. An agent started with
// /opt/homebrew/bin first runs Homebrew's stock bd behind every legacy wrapper, and a
// checker whose own PATH lists ~/.local/bin first never sees it.

// verifyCheckAgentPath is the check name of the per-PATH findings.
const verifyCheckAgentPath = "agent-path"

// launchdDefaultPath is the PATH launchd gives a job whose plist sets none. It
// has no ~/.local/bin and no Homebrew, so no store command resolves under it.
const launchdDefaultPath = "/usr/bin:/bin:/usr/sbin:/sbin"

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
	BaseEnv    []string // the environment each run starts from; PATH and HOME are replaced, BD_NAME and BEADS_DIR dropped
	JobPath    string   // the PATH of the job running the checker (source 4)
	AgentPaths verifyAgentPathReader
	// Root is prepended to /opt/homebrew and /usr/local in the fixed PATHs so a
	// test can stand in for them; /usr/bin and /bin stay real so a pin's own
	// shell commands (sed) run. It is empty on a real host.
	Root string
}

// The fixed PATH sources, with $HOME expanded at run time. The first is what an
// agent launched with Homebrew first carries; the second is the order the ssh,
// rollout and poller paths use; the third is the bare system PATH, which has no
// ~/.local/bin, so its wrappers are run by full path (see judgePath).
func verifyFixedPaths(home, root string) []struct{ Label, Path string } {
	local := filepath.Join(home, ".local", "bin")
	j := func(dirs ...string) string {
		for i, d := range dirs {
			if strings.HasPrefix(d, "/opt/homebrew") || strings.HasPrefix(d, "/usr/local") {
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
	Number int    `json:"number"`
	Source string `json:"source"`
	// ID is a space-free key that stays the same between runs: the source
	// label, or for an agent process a short hash of its PATH. Failing lines
	// and the JSON "store" field of a finding use it.
	ID         string              `json:"id"`
	Agents     []string            `json:"agents,omitempty"`
	Path       string              `json:"path"`
	ResolvedBd string              `json:"resolved_bd"`
	Verdict    string              `json:"verdict"` // ok, fail, or skipped (see Note)
	Note       string              `json:"note,omitempty"`
	Findings   []string            `json:"findings"`
	Fixes      []string            `json:"fixes"` // Fixes[i] is the remedy for Findings[i]
	Wrappers   []verifyPathWrapper `json:"wrappers"`
}

func (r *verifyPathResult) add(finding, fix string) {
	r.Findings = append(r.Findings, finding)
	r.Fixes = append(r.Fixes, fix)
}

func pathID(label, path string) string {
	if label != "agent-process" {
		return label
	}
	sum := sha256.Sum256([]byte(path))
	return "agent-process-" + hex.EncodeToString(sum[:4])
}

func (r verifyPathResult) name() string { return fmt.Sprintf("PATH (%d) %s", r.Number, r.Source) }

// probeDroppedEnv names the variables pathEnv never copies from the checker's
// environment. PATH and HOME are set per run. BD_NAME and BEADS_DIR are a
// store's identity: the checker usually runs through a store's own wrapper (the
// hourly job runs ~/.local/bin/brain), so it carries that store's values. A
// hand-written wrapper that sets them only when unset would then report the
// checker's prefix, or, given only BD_NAME, be refused its own database
// (PROJECT IDENTITY MISMATCH). An agent's shell carries neither.
var probeDroppedEnv = []string{"PATH", "HOME", "BD_NAME", "BEADS_DIR"}

func pathEnv(base []string, home, path string) []string {
	env := make([]string, 0, len(base)+2)
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains(probeDroppedEnv, name) {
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

// sameFile reports whether a and b name one file. A link to a generated
// wrapper (/opt/homebrew/bin/brain -> ~/.local/bin/brain) runs exactly that
// wrapper, so it is not a shadowing copy.
func sameFile(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)
	return aerr == nil && berr == nil && os.SameFile(ai, bi)
}

// agentHasOwnHome reports whether an agent runs with a HOME other than home.
// Such an agent (a sealed evaluation run, say) sees neither this user's
// wrappers nor the store host config they read, so its PATH is not judged. An
// agent with no HOME, or with home under another name, is judged.
func agentHasOwnHome(agentHome, home string) bool {
	return agentHome != "" && !sameFile(agentHome, home)
}

func pathListsDir(path, dir string) bool {
	for _, d := range strings.Split(path, ":") {
		if filepath.Clean(d) == dir {
			return true
		}
	}
	return false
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
// that does not match the binary, a missing store host config, or, with no pin,
// a missing or Homebrew ~/.local/bin/bd).
const refusalExit = 78

func isRefusal(err error) bool {
	var ec interface{ ExitCode() int }
	return errors.As(err, &ec) && ec.ExitCode() == refusalExit
}

type verifyPathSource struct {
	label  string
	path   string
	agents []string
	// ownHome is the HOME of agents that run with one of their own; their
	// PATH is listed but not judged.
	ownHome string
}

// verifyPaths judges every PATH source and returns one verdict each; the caller
// turns every finding of a failing result into a failing check, so the exit
// code and text output carry it. On a platform that cannot read other
// processes' PATH the agent-process sources are simply absent.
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
		var judged, sealed []verifyAgentPath
		for _, a := range list {
			if agentHasOwnHome(a.Home, home) {
				sealed = append(sealed, a)
			} else {
				judged = append(judged, a)
			}
		}
		for _, g := range distinctAgentPaths(judged) {
			sources = append(sources, verifyPathSource{label: "agent-process", path: g.Path, agents: g.Agents})
		}
		for _, g := range distinctAgentPaths(sealed) {
			sources = append(sources, verifyPathSource{label: "agent-process", path: g.Path, agents: g.Agents, ownHome: g.Home})
		}
	}

	pin, pinPresent := readPinWant(home)
	var results []verifyPathResult
	for i, src := range sources {
		r := verifyPathResult{Number: i + 1, Source: src.label, ID: pathID(src.label, src.path), Agents: src.agents, Path: src.path, Verdict: "ok", Findings: []string{}, Fixes: []string{}, Wrappers: []verifyPathWrapper{}}
		switch {
		case src.ownHome != "":
			r.Verdict = "skipped"
			r.Note = fmt.Sprintf("not judged: %s runs with HOME=%s, not %s, so it reaches neither this user's store commands nor the store host config they read",
				strings.Join(src.agents, ", "), src.ownHome, home)
		case strings.TrimSpace(src.path) == "":
			r.add("the job has no PATH set", "start the checker from a job that sets PATH")
		case src.label == "job" && src.path == launchdDefaultPath:
			// Judging every store against launchd's default would file one
			// "not on this PATH" finding per store, every hour, about a job whose
			// own PATH nobody chose. One finding names the cause.
			r.add("the job runs with launchd's default PATH ("+launchdDefaultPath+"), which lists no store command: its plist sets no PATH",
				"reinstall the launch agents so the plist sets ~/.local/bin first: 'brain stores poller install'")
		default:
			r.ResolvedBd = resolveOnPath(src.path, "bd")
			judgePath(ctx, home, timeout, opts, stores, pin, pinPresent, &r)
		}
		if len(r.Findings) > 0 {
			r.Verdict = "fail"
		}
		results = append(results, r)
	}
	if procErr != nil && !errors.Is(procErr, errAgentPathsUnsupported) {
		results = append(results, verifyPathResult{Number: len(results) + 1, Source: "agent-process", ID: "agent-process-unreadable", Verdict: "fail",
			Findings: []string{"could not read the PATH of running agent processes: " + procErr.Error()},
			Fixes:    []string{"run the checker as the user who owns the agent processes"}, Wrappers: []verifyPathWrapper{}})
	}
	return results
}

func judgePath(ctx context.Context, home string, timeout time.Duration, opts verifyHostOpts, stores map[string]storeEntry, pin string, pinPresent bool, r *verifyPathResult) {
	expectedDir := filepath.Join(home, ".local", "bin")
	kindStore := map[string]string{}
	var kinds []string
	for _, name := range sortedKeys(stores) {
		want := filepath.Join(expectedDir, name)
		if r.Source == "usr-local-first" {
			// A bare system PATH never lists ~/.local/bin, so resolving the name
			// would fail on every host and show nothing. An agent with this PATH
			// can still run a wrapper by its full path; run it and judge the bd it
			// finds, the pin and any refusal.
			if info, err := os.Stat(want); err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
				r.add(fmt.Sprintf("store command %q has no executable wrapper at %s", name, want),
					"generate the wrapper: 'brain stores rewrite-wrappers' (or 'brain stores sync')")
				continue
			}
		} else {
			hit := resolveOnPath(r.Path, name)
			switch {
			case hit == "" && pathListsDir(r.Path, expectedDir):
				r.add(fmt.Sprintf("store command %q has no executable wrapper at %s", name, want),
					"generate the wrapper: 'brain stores rewrite-wrappers' (or 'brain stores sync')")
				continue
			case hit == "":
				r.add(fmt.Sprintf("store command %q is not on this PATH", name),
					"add ~/.local/bin to the PATH of whatever starts the agent")
				continue
			case !sameFile(hit, want):
				r.add(fmt.Sprintf("store command %q resolves to %s, not its generated wrapper %s", name, hit, want),
					fmt.Sprintf("remove or rename %s, or put ~/.local/bin ahead of %s in that PATH", hit, filepath.Dir(hit)))
				continue
			}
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
		if finding, fix := runWrapperKind(ctx, timeout, opts.EnvRun, env, &w, pin, pinPresent, r.ResolvedBd); finding != "" {
			r.add(finding, fix)
		}
		r.Wrappers = append(r.Wrappers, w)
	}
}

// runWrapperKind runs one wrapper under env and returns the finding, or "".
// The wrapper must answer as the brain build with its full version and commit,
// and equal the pin's BD_WANT when a pin exists.
func runWrapperKind(ctx context.Context, timeout time.Duration, run verifyEnvRunner, env []string, w *verifyPathWrapper, pin string, pinPresent bool, resolvedBd string) (finding, fix string) {
	who := fmt.Sprintf("the %s wrapper %s", w.Kind, w.Wrapper)
	bdNote := ""
	if resolvedBd != "" {
		bdNote = " (a wrapper that reads the PATH would run " + resolvedBd + ")"
	}
	rerun := fmt.Sprintf("run '%s version --json' under that PATH to see the error", w.Wrapper)
	cctx, cancel := context.WithTimeout(ctx, timeout)
	stdout, stderr, err := run(cctx, env, w.Wrapper, "version", "--json")
	timedOut := ranOutOfTime(cctx)
	cancel()
	if isRefusal(err) {
		return fmt.Sprintf("%s refused to run (exit %d): %s", who, refusalExit, firstLines(stderr+"\n"+stdout, 3)),
			"act on the refusal text: install a brain build at ~/.local/bin/bd or pin one in ~/.local/bin/.bd-pin.sh (owned by the dotfiles pin); write the shared store host config (~/.config/brain/store-host.env) or correct BD_WANT in ~/.local/bin/.bd-pin.sh (owned by the dotfiles pin); this check changes neither"
	}
	payload, perr := unwrapVerifyJSON(stdout)
	if perr != nil && timedOut {
		return fmt.Sprintf("%s did not answer 'version --json' within %s (timed out)%s", who, timeout, bdNote), timeoutFix(timeout)
	}
	if perr != nil {
		detail := firstLines(stderr+"\n"+stdout, 3)
		if err != nil {
			detail = err.Error() + ": " + detail
		}
		return fmt.Sprintf("%s did not answer 'version --json': %s%s", who, detail, bdNote), rerun
	}
	var v struct {
		Version string `json:"version"`
		Brain   string `json:"brain"`
		Commit  string `json:"commit"`
	}
	if jerr := json.Unmarshal(payload, &v); jerr != nil {
		return fmt.Sprintf("%s answered unreadable 'version --json'%s", who, bdNote), rerun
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
		return fmt.Sprintf("%s answers as stock bd, not the brain build: %q%s", who, firstNonEmpty(line, v.Version), bdNote),
			"regenerate the wrapper with 'brain stores sync' and put a brain build at ~/.local/bin/bd or set BD_BIN in the pin; a legacy wrapper also needs ~/.local/bin ahead of the stock bd's directory"
	case v.Version == "" || (v.Commit == "" && !strings.Contains(line, "(")):
		return fmt.Sprintf("%s answers without a full version and commit (version %q, commit %q)%s", who, v.Version, v.Commit, bdNote),
			"install a brain build that reports its full version and commit"
	case lerr != nil && line == "":
		return fmt.Sprintf("%s did not answer '--version': %v%s", who, lerr, bdNote), rerun
	case pinPresent && pin != "" && line != pin:
		return fmt.Sprintf("%s reports %q but the pin (BD_WANT in ~/.local/bin/.bd-pin.sh) wants %q%s", who, line, pin, bdNote),
			"install the pinned build, or correct BD_WANT in ~/.local/bin/.bd-pin.sh (owned by the dotfiles pin)"
	}
	w.OK = true
	return "", ""
}
