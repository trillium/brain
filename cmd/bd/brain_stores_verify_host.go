package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/steveyegge/beads/internal/storeregistry"
)

// 'brain stores verify-host' answers one question for the machine it runs on:
// will a store command here mint beads under that store's own prefix?
//
// A store and its id prefix are one and the same (the prefix is what makes a
// bead part of a store), so a host that mints task beads as lifespan-… is
// misconfigured, not merely untidy. The causes are all host-side and all
// silent until a bead lands in the wrong store: bd is stock rather than the
// brain build (stock bd mints from the database-wide issue_prefix, which on the
// shared database is the template store's seed), the registry is missing, a
// registered store has no wrapper, or a wrapper's store mints under another
// prefix. This command reads each of those and exits non-zero naming exactly
// which, so a drift check (dotfiles, a scheduler) can run it with --json.

// Verification check names, stable for JSON consumers.
const (
	verifyCheckBdBuild  = "bd-build"
	verifyCheckRegistry = "registry"
	verifyCheckWrapper  = "wrapper"
	verifyCheckMint     = "mint-prefix"
)

var (
	verifyHostJSON    bool
	verifyHostTimeout time.Duration
	verifyHostReport_ bool
	verifyHostQuiet   bool
)

// verifyHostRegistryPaths are the registry locations a healthy host carries,
// relative to the home directory: the one this build reads and the shared
// name the rest of the fleet's tooling resolves.
var verifyHostRegistryPaths = []string{
	storesYamlPath,
	".config/trillium-stores/stores.yaml",
}

// verifyCheck is one finding. Status is "ok" or "fail".
type verifyCheck struct {
	Check   string `json:"check"`
	Store   string `json:"store,omitempty"`
	Status  string `json:"status"`
	Message string `json:"message"`
	Fix     string `json:"fix,omitempty"`
}

// verifyStore is the per-store detail the mint probe produced.
type verifyStore struct {
	Name           string `json:"name"`
	Wrapper        string `json:"wrapper,omitempty"`
	WrapperFound   bool   `json:"wrapper_found"`
	ExpectedPrefix string `json:"expected_prefix"`
	MintPrefix     string `json:"mint_prefix,omitempty"`
	DBIssuePrefix  string `json:"db_issue_prefix,omitempty"`
	Probed         bool   `json:"probed"`
}

type verifyBdBuild struct {
	Path    string `json:"path"`
	Version string `json:"version,omitempty"`
	Brain   string `json:"brain,omitempty"`
	IsBrain bool   `json:"is_brain"`
	// NoAnswer says why 'version --json' gave nothing readable ("" when it
	// answered); TimedOut is set when it ran out of time.
	NoAnswer string `json:"-"`
	TimedOut bool   `json:"-"`
}

// verifyHostReport is the --json shape.
type verifyHostReport struct {
	OK      bool          `json:"ok"`
	Home    string        `json:"home"`
	Checks  []verifyCheck `json:"checks"`
	Stores  []verifyStore `json:"stores"`
	Failing []string      `json:"failing"`
	// Paths is one verdict per PATH an agent may run store commands under.
	Paths []verifyPathResult `json:"paths"`
}

// verifyRunner runs a command and returns its stdout, stderr and error. It is
// the seam tests replace so no real bd or wrapper is needed.
type verifyRunner func(ctx context.Context, name string, args ...string) (stdout, stderr string, err error)

func execVerifyRunner(ctx context.Context, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // a wrapper or bd path this command resolved itself
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.WaitDelay = probeWaitDelay
	err := cmd.Run()
	return out.String(), errb.String(), err
}

var brainStoresVerifyHostCmd = &cobra.Command{
	Use:   "verify-host",
	Short: "Prove this host mints each store's beads under that store's own prefix",
	Long: `Verify this machine is set up so every store command mints beads under its
own store's id prefix. A store and its prefix are one and the same: a task bead
minted as lifespan-… is in the wrong store.

It fails (exit 1, one FAIL line per cause, each with its fix) when:

  - the bd a store's own wrapper runs is not the brain build (stock bd mints from the
    database-wide issue_prefix, which on the shared database is the template
    store's seed, so every store mints lifespan-…);
  - ~/.config/brain/stores.yaml or ~/.config/trillium-stores/stores.yaml is
    missing;
  - a store in the registry has no executable wrapper in ~/.local/bin (a
    store this machine registered on its own, with no wrapper, as
    'brain stores create --local-only --no-wrapper' makes, passes: it has no
    store command to check);
  - a dry-run mint through a store's wrapper ('bd store-prefix probe', which
    resolves the prefix a create would use and inserts nothing) does not carry
    that store's prefix. The finding also reports the database's issue_prefix.

A command that runs out of time (--timeout, per command) fails as a time-out,
not as a wrong build or a wrong prefix.

It also judges store commands under every PATH an agent may carry, not the
checker's own: the agent-launch order with Homebrew first, the ssh/rollout/poller
order, /usr/local/bin:/usr/bin:/bin, the job's own PATH, and each distinct PATH
of the user's running agent processes (claude, codex, pi, node agents; only the
PATH and HOME variables are read). An agent that runs with a HOME of its own
(a sealed evaluation run) reaches neither this user's wrappers nor their store
host config, so its PATH is listed as skipped, not judged. Under each other
PATH, every store name must resolve to its generated wrapper in ~/.local/bin,
or to a link to it (under /usr/local/bin:/usr/bin:/bin, which has
no ~/.local/bin, each wrapper is run by its full path instead), and one wrapper per kind must answer as the
brain build with the full version and commit (equal to BD_WANT when a pin
exists); an exit 78 refusal fails and is named. --json adds "paths": one
verdict per PATH. The mint probe runs under the Homebrew-first PATH.

A store's expected prefix is the issue-prefix in its config.yaml, else its
BD_NAME, else its registry name. Only stores in the registry are checked;
backup copies of wrappers are ignored.

The probe writes nothing, so no bead is left behind. With --json it emits one
object for drift checks; the exit code is the same. Exit codes: 0 verified,
1 at least one check failed.

--report also writes this machine's result to the shared database, one row per
machine, check and store in brain_registry_checks (status, message, fix, the
build identity, when it first failed and when it was last checked; passing
rows stay as ok). 'brain stores doctor --fleet' reads those rows from every
machine with no ssh. The hourly launch agent com.brain.host-check runs
'verify-host --report --quiet --timeout 2m0s' (a longer limit, because it runs
at background priority); --quiet prints nothing when the host verifies.
If the report cannot be written the exit code is 2.`,
	Args: cobra.NoArgs,
	Run: func(cmd *cobra.Command, _ []string) {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			fmt.Fprintln(os.Stderr, "Error: cannot resolve the home directory")
			os.Exit(1)
		}
		timeout := verifyHostTimeout
		if timeout <= 0 {
			timeout = defaultStoreProbeTimeout
		}
		opts := verifyHostOpts{
			EnvRun:     execVerifyEnvRunner,
			BaseEnv:    os.Environ(),
			JobPath:    os.Getenv("PATH"),
			AgentPaths: readAgentPaths,
		}
		rep := verifyHostWith(context.Background(), home, timeout, execVerifyRunner, opts)
		if !(verifyHostQuiet && rep.OK) {
			writeVerifyHostReport(os.Stdout, os.Stderr, rep, verifyHostJSON)
		}
		if verifyHostReport_ {
			ctx := rootCtx
			if ctx == nil {
				ctx = context.Background()
			}
			if err := reportVerifyHost(ctx, rep); err != nil {
				fmt.Fprintf(os.Stderr, "Error: the result was not reported to the shared database: %v\n", err)
				os.Exit(2)
			}
		}
		if !rep.OK {
			os.Exit(1)
		}
	},
}

// verifyHost runs every check against home. It never returns an error: each
// failure is a finding.
func verifyHost(ctx context.Context, home string, timeout time.Duration, run verifyRunner) verifyHostReport {
	return verifyHostWith(ctx, home, timeout, run, verifyHostOpts{})
}

// verifyHostWith is verifyHost with the per-PATH checks of opts. When opts can
// run commands under an environment, every store command run here (the build
// check and the mint probe) runs under the first PATH an agent may carry, so
// the checker's own PATH never decides the answer.
func verifyHostWith(ctx context.Context, home string, timeout time.Duration, run verifyRunner, opts verifyHostOpts) verifyHostReport {
	rep := verifyHostReport{Home: home, Checks: []verifyCheck{}, Stores: []verifyStore{}, Failing: []string{}, Paths: []verifyPathResult{}}
	if opts.EnvRun != nil {
		agentEnv := pathEnv(opts.BaseEnv, home, verifyFixedPaths(home, opts.Root)[0].Path)
		run = func(ctx context.Context, name string, args ...string) (string, string, error) {
			return opts.EnvRun(ctx, agentEnv, name, args...)
		}
	}
	fail := func(check, store, msg, fix string) {
		rep.Checks = append(rep.Checks, verifyCheck{Check: check, Store: store, Status: "fail", Message: msg, Fix: fix})
	}
	pass := func(check, store, msg string) {
		rep.Checks = append(rep.Checks, verifyCheck{Check: check, Store: store, Status: "ok", Message: msg})
	}

	// 1. The registry files exist.
	registryOK := true
	for _, rel := range verifyHostRegistryPaths {
		path := filepath.Join(home, rel)
		if _, err := os.Stat(path); err != nil {
			registryOK = false
			fail(verifyCheckRegistry, "", fmt.Sprintf("%s is missing (%v)", path, simplifyPathError(err)),
				"provision this host's store registry: 'brain stores sync', or restore the file from the fleet's registry")
			continue
		}
		pass(verifyCheckRegistry, "", path+" present")
	}

	// 2 and 3. Each registered store: wrapper present, is the brain build, and mints its own prefix.
	stores, registryErr := verifyHostRegistry(home)
	if registryErr != nil {
		registryOK = false
		fail(verifyCheckRegistry, "", registryErr.Error(), "reconcile the registry files: 'brain stores sync'")
	}
	if len(stores) == 0 && registryOK {
		fail(verifyCheckRegistry, "", "the registry lists no stores", "register this host's stores: 'brain stores sync'")
	}
	sharedNames, cacheRead := verifyCachedRegistryNames(home)
	// pathStores are the stores judged under each agent PATH: every one with a
	// store command to judge.
	pathStores := make(map[string]storeEntry, len(stores))
	for _, name := range sortedKeys(stores) {
		entry := stores[name]
		vs := verifyStore{Name: name, ExpectedPrefix: verifyExpectedPrefix(name, entry)}
		wrapper := filepath.Join(home, ".local", "bin", name)
		vs.Wrapper = wrapper
		if info, err := os.Stat(wrapper); err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			if cacheRead && !sharedNames[name] {
				// 'brain stores create --local-only --no-wrapper' makes exactly
				// this: a store some other command (a hand-written wrapper of
				// its own) drives. With no store command there is nothing to
				// mint under the wrong prefix.
				pass(verifyCheckWrapper, name, fmt.Sprintf("store %q has no wrapper and is registered on this machine only (the shared registry this machine last applied does not list it), so there is no store command to check", name))
				rep.Stores = append(rep.Stores, vs)
				continue
			}
			pathStores[name] = entry
			fail(verifyCheckWrapper, name, fmt.Sprintf("store %q has no executable wrapper at %s", name, wrapper),
				fmt.Sprintf("generate the wrapper: 'brain stores rewrite-wrappers' (or 'brain stores sync')"))
			rep.Stores = append(rep.Stores, vs)
			continue
		}
		pathStores[name] = entry
		vs.WrapperFound = true
		pass(verifyCheckWrapper, name, wrapper+" present")

		wrapperBd := verifyBdIdentity(ctx, wrapper, timeout, run)
		switch {
		case wrapperBd.TimedOut:
			fail(verifyCheckBdBuild, name,
				fmt.Sprintf("wrapper %s did not answer 'version --json' within %s (timed out), so which bd it runs is unknown", wrapper, timeout),
				timeoutFix(timeout))
		case wrapperBd.NoAnswer != "":
			fail(verifyCheckBdBuild, name,
				fmt.Sprintf("wrapper %s did not answer 'version --json' (%s), so which bd it runs is unknown", wrapper, wrapperBd.NoAnswer),
				fmt.Sprintf("run '%s version --json' to see the error", name))
		case !wrapperBd.IsBrain:
			fail(verifyCheckBdBuild, name,
				fmt.Sprintf("wrapper %s does not run the brain build (reported no brain version): stock bd mints from the database-wide issue_prefix, so this store mints under that prefix instead of its own", wrapper),
				"install the brain build and regenerate this wrapper: 'brain stores rewrite-wrappers'")
		}
		if !wrapperBd.IsBrain {
			// Stock bd has no probe verb; the build check already failed, and
			// a mint here would leave a bead, so the probe is not attempted.
			rep.Stores = append(rep.Stores, vs)
			continue
		}
		pctx, cancel := context.WithTimeout(ctx, timeout)
		stdout, stderr, err := run(pctx, wrapper, "store-prefix", "probe", "--json")
		probeTimedOut := ranOutOfTime(pctx)
		cancel()
		probe, perr := parseVerifyProbe(stdout)
		if perr != nil && probeTimedOut {
			fail(verifyCheckMint, name, fmt.Sprintf("the dry-run mint through %s did not finish within %s (timed out)", wrapper, timeout), timeoutFix(timeout))
			rep.Stores = append(rep.Stores, vs)
			continue
		}
		if perr != nil {
			detail := strings.TrimSpace(firstLines(stderr+"\n"+stdout, 3))
			if err != nil {
				detail = fmt.Sprintf("%v: %s", err, detail)
			}
			fail(verifyCheckMint, name, fmt.Sprintf("the dry-run mint through %s failed: %s", wrapper, strings.TrimSpace(detail)),
				fmt.Sprintf("run '%s store-prefix probe' to see the error", name))
			rep.Stores = append(rep.Stores, vs)
			continue
		}
		vs.Probed = true
		vs.MintPrefix, vs.DBIssuePrefix = probe.MintPrefix, probe.DBIssuePrefix
		switch {
		case probe.Error != "":
			fail(verifyCheckMint, name, fmt.Sprintf("a dry-run mint through %s was refused: %s (database issue_prefix %q)", wrapper, probe.Error, probe.DBIssuePrefix),
				fmt.Sprintf("run '%s store-prefix probe' to see the refusal", name))
		case probe.Owned != nil && !*probe.Owned:
			fail(verifyCheckMint, name, fmt.Sprintf("a dry-run mint through %s carries unowned prefix %q (database issue_prefix %q)", wrapper, probe.MintPrefix, probe.DBIssuePrefix),
				fmt.Sprintf("claim prefix %q for %s with 'bd store-prefix add %s'", probe.MintPrefix, name, probe.MintPrefix))
		case probe.MintPrefix != vs.ExpectedPrefix:
			fail(verifyCheckMint, name, fmt.Sprintf("a dry-run mint through %s carries prefix %q, want %q (database issue_prefix %q)", wrapper, probe.MintPrefix, vs.ExpectedPrefix, probe.DBIssuePrefix),
				fmt.Sprintf("install the brain build and reprovision this wrapper (BD_NAME=%s); the database issue_prefix is shared state and is not changed here", probe.Store))
		default:
			pass(verifyCheckMint, name, fmt.Sprintf("a dry-run mint through %s carries prefix %q (database issue_prefix %q)", wrapper, probe.MintPrefix, probe.DBIssuePrefix))
		}
		rep.Stores = append(rep.Stores, vs)
	}

	if opts.EnvRun != nil {
		rep.Paths = verifyPaths(ctx, home, timeout, opts, pathStores)
		for _, r := range rep.Paths {
			switch r.Verdict {
			case "ok":
				pass(verifyCheckAgentPath, r.ID, fmt.Sprintf("%s: store commands resolve to their wrappers and answer as the brain build (bd on this PATH: %s)", r.name(), firstNonEmpty(r.ResolvedBd, "none")))
				continue
			case "skipped":
				pass(verifyCheckAgentPath, r.ID, r.name()+": "+r.Note)
				continue
			}
			for i, f := range r.Findings {
				fail(verifyCheckAgentPath, r.ID, fmt.Sprintf("%s [%s]: %s", r.name(), r.Path, f), r.Fixes[i])
			}
		}
	}

	seen := map[string]bool{}
	rep.OK = true
	for _, c := range rep.Checks {
		if c.Status != "fail" {
			continue
		}
		rep.OK = false
		key := c.Check
		if c.Store != "" {
			key += ":" + c.Store
		}
		if !seen[key] {
			seen[key] = true
			rep.Failing = append(rep.Failing, key)
		}
	}
	return rep
}

// verifyBdIdentity asks bd for its identity. Only the brain build carries the
// "brain" key in 'version --json'.
func verifyBdIdentity(ctx context.Context, bdPath string, timeout time.Duration, run verifyRunner) verifyBdBuild {
	b := verifyBdBuild{Path: bdPath}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stdout, stderr, runErr := run(cctx, bdPath, "version", "--json")
	payload, err := unwrapVerifyJSON(stdout)
	if err != nil && ranOutOfTime(cctx) {
		b.TimedOut, b.NoAnswer = true, "timed out"
		return b
	}
	if err != nil {
		b.NoAnswer = err.Error()
		if runErr != nil {
			b.NoAnswer = runErr.Error()
		}
		if detail := firstLines(stderr, 2); detail != "" {
			b.NoAnswer += ": " + detail
		}
		return b
	}
	var v struct {
		Version string `json:"version"`
		Brain   string `json:"brain"`
	}
	if json.Unmarshal(payload, &v) != nil {
		return b
	}
	b.Version, b.Brain = v.Version, v.Brain
	b.IsBrain = v.Brain != ""
	return b
}

func verifyHostRegistry(home string) (map[string]storeEntry, error) {
	all := make(map[string]storeEntry)
	var errs []error
	for _, rel := range verifyHostRegistryPaths {
		stores, found, err := readStoresFile(filepath.Join(home, rel))
		if !found || err != nil {
			if err != nil {
				errs = append(errs, err)
			}
			continue
		}
		for name, entry := range stores {
			if prior, exists := all[name]; exists && prior != entry {
				errs = append(errs, fmt.Errorf("registry entries for store %q disagree", name))
				continue
			}
			all[name] = entry
		}
	}
	return all, errors.Join(errs...)
}

// verifyCachedRegistryNames returns every name (store or alias, in any state)
// in the shared registry snapshot this machine last applied
// (~/.config/brain/registry.cache.json under home). read is false when there is
// no readable snapshot: then no store can be told apart as local-only.
func verifyCachedRegistryNames(home string) (names map[string]bool, read bool) {
	data, err := os.ReadFile(filepath.Join(home, registryCachePath)) //nolint:gosec // our own registry cache
	if err != nil {
		return nil, false
	}
	var c registryCache
	if json.Unmarshal(data, &c) != nil || len(c.Entries) == 0 {
		return nil, false
	}
	names = make(map[string]bool, len(c.Entries))
	for _, e := range c.Entries {
		names[e.Name] = true
	}
	return names, true
}

// verifyExpectedPrefix is the prefix a store's beads must carry: the
// issue-prefix of its config.yaml, else its BD_NAME, else the registry name.
// The prefix does not always equal the name (ideas mints idea-…), so the
// name is only the last resort.
func verifyExpectedPrefix(name string, entry storeEntry) string {
	data, err := os.ReadFile(filepath.Join(expandPath(entry.Path), "config.yaml")) //nolint:gosec
	if err == nil {
		var cfg map[string]any
		if yaml.Unmarshal(data, &cfg) == nil {
			for _, key := range []string{"issue-prefix", "BD_NAME"} {
				if v, ok := cfg[key].(string); ok && strings.TrimSpace(v) != "" {
					return strings.TrimSuffix(strings.TrimSpace(v), "-")
				}
			}
		}
	}
	return name
}

type verifyProbeResult struct {
	Store         string `json:"store"`
	MintPrefix    string `json:"mint_prefix"`
	DBIssuePrefix string `json:"db_issue_prefix"`
	Owned         *bool  `json:"owned"`
	Error         string `json:"error"`
}

// parseVerifyProbe decodes 'store-prefix probe --json'. A refusal exits
// non-zero but still prints the JSON, so the body, not the exit code, decides.
func parseVerifyProbe(stdout string) (verifyProbeResult, error) {
	var p verifyProbeResult
	payload, err := unwrapVerifyJSON(stdout)
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return p, fmt.Errorf("unreadable output: %w", err)
	}
	return p, nil
}

func unwrapVerifyJSON(stdout string) (json.RawMessage, error) {
	if strings.TrimSpace(stdout) == "" {
		return nil, errors.New("no output")
	}
	payload := json.RawMessage(stdout)
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return nil, fmt.Errorf("unreadable output: %w", err)
	}
	if len(envelope.Data) != 0 {
		payload = envelope.Data
	}
	return payload, nil
}

// hostCheckTimeout is the per-command limit of the hourly launch agent. It runs
// at background priority, which on a busy machine can hold a healthy wrapper
// well past the interactive default, and nobody waits on it.
const hostCheckTimeout = 2 * time.Minute

// ranOutOfTime reports whether ctx ended at its deadline. Call it before the
// context's cancel: a command killed at the deadline reads as "signal: killed",
// which alone does not say it ran out of time.
func ranOutOfTime(ctx context.Context) bool {
	return errors.Is(ctx.Err(), context.DeadlineExceeded)
}

// timeoutFix is the remedy for a command that ran out of time. A time-out says
// the machine was too busy to answer, not that the wrapper or its build is
// wrong, so the fix is a rerun, not a rewrite.
func timeoutFix(limit time.Duration) string {
	return fmt.Sprintf("the command did not answer within %s: rerun 'brain stores verify-host' when the machine is less busy, or allow longer with --timeout (the hourly job allows %s)", limit, hostCheckTimeout)
}

func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, " | ")
}

func simplifyPathError(err error) string {
	if errors.Is(err, os.ErrNotExist) {
		return "no such file"
	}
	return err.Error()
}

// writeVerifyHostReport renders the report: JSON to stdout, or per-check text
// to stderr (matching 'stores doctor') plus a FAILING line a scheduler can split.
func writeVerifyHostReport(stdout, stderr io.Writer, rep verifyHostReport, asJSON bool) {
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		return
	}
	for _, c := range rep.Checks {
		label := "ok  "
		if c.Status == "fail" {
			label = "FAIL"
		}
		_, _ = fmt.Fprintf(stderr, "%s  %-11s %s\n", label, c.Check, c.Message)
		if c.Status == "fail" && c.Fix != "" {
			_, _ = fmt.Fprintf(stderr, "      fix: %s\n", c.Fix)
		}
	}
	if rep.OK {
		_, _ = fmt.Fprintf(stderr, "\nHost verified: %d stores mint under their own prefix.\n", len(rep.Stores))
		return
	}
	_, _ = fmt.Fprintf(stderr, "\nHost NOT verified. FAILING CHECKS: %s\n", strings.Join(rep.Failing, " "))
}

// maxReportedText caps a message or fix stored in the shared database, so one
// run of many failing stores cannot grow a row without bound.
const maxReportedText = 1000

// verifyChecksForReport turns a report into the rows one machine writes: one
// per check and store. A check that fails for several reasons under one key
// (one agent PATH with several store findings) becomes one failing row with the
// messages joined, so the table's key stays unique.
func verifyChecksForReport(machine string, rep verifyHostReport) []storeregistry.Check {
	type key struct{ check, store string }
	index := map[key]int{}
	var rows []storeregistry.Check
	for _, c := range rep.Checks {
		k := key{c.Check, c.Store}
		i, seen := index[k]
		if !seen {
			index[k] = len(rows)
			rows = append(rows, storeregistry.Check{Machine: machine, Check: c.Check, Store: c.Store, Status: c.Status, Message: c.Message, Fix: c.Fix})
			continue
		}
		r := &rows[i]
		if c.Status == "fail" && r.Status != "fail" {
			r.Status, r.Message, r.Fix = c.Status, c.Message, c.Fix
			continue
		}
		if c.Status == "fail" {
			r.Message += " | " + c.Message
			if c.Fix != "" && !strings.Contains(r.Fix, c.Fix) {
				r.Fix = strings.TrimPrefix(r.Fix+" ; "+c.Fix, " ; ")
			}
		}
	}
	for i := range rows {
		if rows[i].Status == "ok" {
			rows[i].Fix = ""
		}
		rows[i].Message = clipText(rows[i].Message, maxReportedText)
		rows[i].Fix = clipText(rows[i].Fix, maxReportedText)
	}
	return rows
}

func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// reportVerifyHost writes the result to the shared database as this machine,
// through the registry source this machine uses (its own connection, or its
// relay host on a client machine), stamped with this process's own build line:
// the checker's identity never comes from a command found on PATH.
func reportVerifyHost(ctx context.Context, rep verifyHostReport) error {
	src, err := registrySourceForCommand()
	if err != nil {
		return err
	}
	rctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return src.ReportChecks(rctx, machineName(), buildLine(), verifyChecksForReport(machineName(), rep))
}

func init() {
	brainStoresVerifyHostCmd.Flags().BoolVar(&verifyHostReport_, "report", false, "Write this machine's result to the shared database (brain_registry_checks), one row per check and store")
	brainStoresVerifyHostCmd.Flags().BoolVar(&verifyHostQuiet, "quiet", false, "Print nothing when the host verifies (for the hourly job's log)")
	brainStoresVerifyHostCmd.Flags().BoolVar(&verifyHostJSON, "json", false, "Emit one structured JSON object (for drift checks); the exit code is unchanged")
	brainStoresVerifyHostCmd.Flags().DurationVar(&verifyHostTimeout, "timeout", defaultStoreProbeTimeout, "Per-command time limit")
	brainStoresCmd.AddCommand(brainStoresVerifyHostCmd)
}
