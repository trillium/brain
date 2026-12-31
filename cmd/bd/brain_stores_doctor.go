package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/steveyegge/beads/internal/brain/exfiltrator"
)

// defaultStoreProbeTimeout bounds a single store read so one wedged store
// cannot hang the whole federation walk.
const defaultStoreProbeTimeout = 20 * time.Second

// probeWaitDelay is how long a killed probe gets to release its output pipes
// before they are closed out from under it.
const probeWaitDelay = 2 * time.Second

var (
	storesDoctorJSON    bool
	storesDoctorJobs    int
	storesDoctorTimeout time.Duration
	storesDoctorStrict  bool
)

// doctorRegistrySentinel names the failure when the registry itself cannot be
// read. Scheduler contract (see brain/scripts/stores-doctor.sh): every 'stores
// doctor' exit 1 is accompanied by a 'FAILING STORES: ...' line, so a failure
// the probe cannot attribute to a store still names what broke instead of
// surfacing as an opaque unnamed-failure bead (robots-j4g9). The scheduler
// splits that line on whitespace, so the sentinel must stay a single token.
const doctorRegistrySentinel = "__registry__"

// storeUnreadableRe matches the exact line bd emits when the store it was
// pointed at is missing or half-provisioned. Exit status is the primary signal;
// this is the belt-and-braces check for modes that report the error and still
// exit 0. It is deliberately anchored to the whole error line rather than a
// loose "Error:" match, so neither a bead title echoed by 'list' nor a longer
// message sharing the prefix can fail a store that is in fact healthy.
var storeUnreadableRe = regexp.MustCompile(`(?mi)^Error: no beads database found\r?$`)

// storeHealth is the per-store result of a doctor probe.
type storeHealth struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Wrapper string `json:"wrapper,omitempty"` // CLI wrapper actually probed, if any
	Probe   string `json:"probe"`             // "wrapper" | "direct"
	Status  string `json:"status"`            // "ok" | "info" | "warn" | "fail"
	Reason  string `json:"reason,omitempty"`  // one-line human cause
	Detail  string `json:"detail,omitempty"`  // first lines of the failing output
	Millis  int64  `json:"ms"`
	// State is the Docker-style health of the store: healthy | degraded | unhealthy.
	State string `json:"state,omitempty"`
}

// storeHealthState maps a probe status to the Docker-style state.
func storeHealthState(status string) string {
	switch status {
	case "fail":
		return healthUnhealthy
	case "warn":
		return healthDegraded
	default:
		return healthHealthy
	}
}

// localMachineState is this machine's Docker-style state for the single-host
// doctor: unhealthy when a store fails, degraded on any warning, else healthy.
func localMachineState(t storeTally) string {
	switch {
	case t.fail > 0:
		return healthUnhealthy
	case t.warn > 0:
		return healthDegraded
	default:
		return healthHealthy
	}
}

var brainStoresDoctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Assert every store in the registry answers a read",
	Long: `Walk every store registered in ~/.config/brain/stores.yaml and assert it
answers a read. The registry is the source of truth for which stores must
work; anything registered but unreadable is a provisioning bug.

Each store is probed the way an agent would reach it: its CLI wrapper at
~/.local/bin/<name> is invoked with 'list --limit 1'. Stores registered
with --no-wrapper are probed directly with BEADS_DIR pinned, and reported
as a warning so the missing wrapper stays visible.

A store fails when the probe exits non-zero, times out, or prints
'no beads database found' — the signature of a half-provisioned store that
was registered but never initialized. Such a store is silently non-functional
for as long as nobody happens to use it; for queue-shaped stores (staleness,
review, inbox) 'silently empty' is indistinguishable from 'nothing to do',
so the failure is invisible by construction until something asserts it.

Without --fleet it also checks the identity of the installed bd/brain
binary: it warns when the build stamp's commit is not the brain repo's
current main (checked against the clone's origin/main; set BRAIN_REPO to
point at the clone), when it was built from a dirty tree, or when the binary
carries no stamp at all. Fix: scripts/install-from-repo.sh.

It also checks that this machine really reads its store host from the shared
store-host.env, and reports each finding with a fix command: a wrapper (also
copies in ~/.pi/agent/bin) that sets the host itself, a loopback store-host.env
with no Dolt server here (a relay), no credentials entry for the host it names,
a wrapper whose BEADS_DIR does not exist, and a store whose metadata.json names
another server. See docs/brain/FLEET_DOCTOR.md.

It also runs the store connection health checks (docs/brain/FLEET_DOCTOR.md):
beads-dir-mode (a .beads directory open to group/world), registry-path-shape
(a registry path that is not a .beads directory), routed-repo-missing
(config.yaml repos.primary/additional naming a path that does not exist, which
fails every read), namespace-identity (metadata.json project_id disagreeing
with the shared database's _project_id for the namespace the store's wrapper
opens), poller (the stores-sync launchd poller missing or unloaded) and
bridge-sql (beads-bridge falling back from SQL on an access-denied login in the
last hour). All are read-only. A failed read names the first real error line,
never an advisory 'Warning:' line printed before it.

Every store and the machine get a Docker-style state: healthy, degraded
(warnings only) or unhealthy (a store does not read, or a fail finding); --json
carries it as "state".

Run it from a scheduler (launchd/cron) or a session-start probe so a
half-provisioned store surfaces within a day rather than a week.

With --fleet it first reads every machine's own hourly self-report
('stores verify-host --report', run by the com.brain.host-check launch agent)
from the shared database with no ssh: verified, failing (each check and its
fix), silent (its sync heartbeat is fresh but it has not self-reported for 2
hours, or never) or asleep (both old, for less than 24 hours; longer reads silent). A failing or silent machine exits 1.
--no-ssh stops there: no roster machine is contacted (a client machine still
reads the database through its relay host).

With --fleet it then proves the whole fleet converged on the shared store
registry: it reads the registry epoch and the generated artefacts (wrappers,
agent links, stores.yaml/env) on every machine of the roster over ssh,
read-only, and reports converged / lagging / drifted with the exact fix
command (exit 0 converged, 1 not converged, 2 registry unreadable).

--fleet also audits every machine (docs/brain/FLEET_DOCTOR.md): the installed
binary's build stamp against the repo's main, store-host.env against the live
host, wrapper and shim env-file host pins that disagree, a read and a write
probe of each store (the write probe creates and drops its own table
brain_fleet_probe_<nonce>; --no-write-probe skips it), backup freshness, reachability
(an unreachable machine is reported and never touched), and orphan beads on
--old-host or stray Dolt servers. Any drift exits 1. --repair rewrites drifted
wrapper pins on reachable machines through 'stores rewrite-wrappers' and does
nothing else.

A registered store with no _project_id row in the shared database is a FAIL
(no other machine can create it; 'brain stores sync' stops on it). Fix:
'brain stores doctor --repair-identity' on a machine that has the store's
.beads/metadata.json; it backfills the row, never overwrites an existing one,
and refuses and reports when the database and the file disagree.

Exit codes:
  0 — every store answered a read
  1 — at least one store failed (or, with --strict, produced a warning)

Every exit 1 is accompanied by a 'FAILING STORES: <names>' line so a
scheduler can attribute the failure. When the registry itself is unreadable
no store names are known, so the line carries the __registry__ sentinel.`,
	Args: cobra.NoArgs,
	Run:  runBrainStoresDoctor,
}

func runBrainStoresDoctor(cmd *cobra.Command, _ []string) {
	if doctorRepairIdentity {
		ctx := rootCtx
		if ctx == nil {
			ctx = context.Background()
		}
		runDoctorRepairIdentity(ctx)
		return
	}
	if doctorFleet {
		runBrainStoresDoctorFleet(cmd)
		return
	}
	// Identity of the installed binary vs the repo's main: a stale or
	// unstamped build runs different commands than the repo documents.
	binCheck := checkInstalledBinary()
	if !storesDoctorJSON {
		printBinaryCheck(os.Stderr, binCheck)
	}
	// Read the registry exactly as recorded and probe each entry as it stands:
	// an entry whose path names another home, or no longer exists, is reported
	// by that store's own result — never guessed at or rewritten
	// (robots-1nri, robots-1o77, robots-1ypiy).
	stores, err := loadStoresRegistry()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: loading registry: %v\n", err)
		fmt.Fprintf(os.Stderr, "FAILING STORES: %s\n", doctorRegistrySentinel)
		os.Exit(1)
	}
	if !storesDoctorJSON {
		printExfilDrift(os.Stderr, exfilDriftRoots(stores))
	}
	idCtx := rootCtx
	if idCtx == nil {
		idCtx = context.Background()
	}
	identityAudit := localIdentityAudit(idCtx)
	if len(stores) == 0 && len(identityAudit.Problems) == 0 && !identityAudit.Unverified {
		fmt.Println("No stores registered. Use 'brain stores create <name>' or 'brain stores add <name> <beads-dir>'.")
		return
	}

	self, err := os.Executable()
	if err != nil || self == "" {
		// Fallback to argv[0] — fine for interactive use.
		self = os.Args[0]
	}

	if storesDoctorJobs < 1 {
		storesDoctorJobs = 1
	}
	timeout := storesDoctorTimeout
	if timeout <= 0 {
		timeout = defaultStoreProbeTimeout
	}

	names := sortedKeys(stores)
	results := make([]storeHealth, len(names))
	sem := make(chan struct{}, storesDoctorJobs)
	home, _ := os.UserHomeDir()
	shView := readStoreHostView(home)
	hostFacts := &hostAudit{}
	hostFacts.Servers, hostFacts.ServerScan = discoverDoltServers()
	var wg sync.WaitGroup

	started := time.Now()
	for i, name := range names {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			r := probeStore(self, name, stores[name], timeout)
			// A store whose metadata.json pins its own Dolt host or port reads
			// from the shared file through its wrapper but diverges from the
			// federation on a bare bd run in the store directory. A pin that
			// agrees with store-host.env is informational; one naming another
			// server is a warning, so --strict fails on it.
			if status, reason := metadataServerPinAgainst(name, stores[name], shView, hostFacts); status != "" && r.Status != "fail" {
				if r.Status == "ok" {
					r.Status, r.Reason = status, reason
				} else {
					r.Reason += "; " + reason
				}
			}
			results[i] = r
		}(i, name)
	}
	wg.Wait()
	// A registered store with no _project_id row is unsyncable on every other machine.
	results = identityAudit.apply(results)
	// Store connection health: directory modes, registry path shape, dead
	// routed repos, namespace identity against the shared database, the
	// poller and the bridge's SQL login. Each store finding joins that
	// store's line; machine findings join the host findings below.
	health := collectHealthFacts(defaultHealthEnv(home), stores)
	health.Findings = append(health.Findings, namespaceIdentityFindings(health.IDs, identityAudit.ProjectIDs)...)
	results = applyStoreFindings(results, health.Findings)
	elapsed := time.Since(started)

	tally := tallyStoreHealth(results)
	if binCheck.Status == "warn" {
		tally.warn++
	}
	// Host-level conformance: does this machine read its store host from the
	// one shared setting, or only happen to agree with it today?
	hostFindings := localHostFindings(home, shView, hostFacts, results)
	hostFindings = append(hostFindings, machineFindingsAsDrift(machineName(), health.Findings)...)
	tally.warn += len(hostFindings)
	for i := range results {
		results[i].State = storeHealthState(results[i].Status)
	}
	state := localMachineState(tally)

	if storesDoctorJSON {
		summary := map[string]interface{}{
			"state":           state,
			"health_findings": health.Findings,
			"stores":          results,
			"binary":          binCheck,
			"host_findings":   hostFindings,
			"ok":              tally.ok + tally.info,
			"answered":        tally.answered,
			"warnings":        tally.warn,
			"informational":   tally.info,
			"failed":          tally.fail,
			"total":           len(results),
			"failing":         tally.failed,
			"ms":              elapsed.Milliseconds(),
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(summary)
	} else {
		width := 0
		for _, r := range results {
			if len(r.Name) > width {
				width = len(r.Name)
			}
		}
		for _, r := range results {
			label := map[string]string{"ok": "ok  ", "info": "info", "warn": "WARN", "fail": "FAIL"}[r.Status]
			line := fmt.Sprintf("%s  %-*s  %5dms", label, width, r.Name, r.Millis)
			if r.Reason != "" {
				line += "  " + r.Reason
			}
			fmt.Fprintln(os.Stderr, line)
			if r.Detail != "" && r.Status == "fail" {
				for _, dl := range strings.Split(r.Detail, "\n") {
					fmt.Fprintf(os.Stderr, "      %s\n", dl)
				}
			}
		}
		printHostFindings(os.Stderr, hostFindings)
		fmt.Fprintf(os.Stderr, "\nFederation: %d/%d stores answered a read (%d failed, %d warnings, %d informational) in %.1fs\n",
			tally.answered, len(results), tally.fail, tally.warn, tally.info, elapsed.Seconds())
		fmt.Fprintf(os.Stderr, "HEALTH %s %s\n", machineName(), state)
		if tally.fail > 0 {
			fmt.Fprintf(os.Stderr, "FAILING STORES: %s\n", strings.Join(tally.failed, " "))
		}
	}

	if code := doctorExitCode(tally.fail, tally.warn); code != 0 {
		os.Exit(code)
	}
}

// printHostFindings writes the single-host doctor's host conformance findings,
// each with its fix command.
func printHostFindings(w io.Writer, items []driftItem) {
	for _, d := range items {
		_, _ = fmt.Fprintf(w, "WARN host %s  %s\n     %s\n", d.Kind, d.Subject, d.Detail)
		if d.Fix != "" {
			_, _ = fmt.Fprintf(w, "     fix: %s\n", d.Fix)
		}
	}
}

// storeTally folds the doctor's probe results into the summary and exit
// counts. A store labeled informational still answered the read, so it counts
// as answered and ok; it is not a warning, so --strict does not fail on it.
type storeTally struct {
	ok       int
	warn     int
	fail     int
	info     int
	answered int
	failed   []string
}

func tallyStoreHealth(results []storeHealth) storeTally {
	var t storeTally
	t.failed = make([]string, 0, len(results))
	for _, r := range results {
		switch r.Status {
		case "fail":
			t.fail++
			t.failed = append(t.failed, r.Name)
		case "warn":
			t.warn++
		case "info":
			t.info++
		default:
			t.ok++
		}
	}
	t.answered = t.ok + t.info + t.warn
	return t
}

// doctorExitCode maps probe tallies to the process exit code. Kept separate
// from runBrainStoresDoctor so the exit-1-means-named-failures contract stays
// unit-testable without forking a process.
func doctorExitCode(failCount, warnCount int) int {
	if failCount > 0 || (storesDoctorStrict && warnCount > 0) {
		return 1
	}
	return 0
}

// probeStore runs one read against a single registered store and classifies the
// outcome. It never returns an error: every failure mode is folded into the
// returned storeHealth so one broken store cannot abort the federation walk.
func probeStore(self, name string, entry storeEntry, timeout time.Duration) storeHealth {
	beadsDir := expandPath(entry.Path)
	h := storeHealth{Name: name, Path: beadsDir}

	wrapper, wrapperOK := storeWrapperPath(name)
	h.Wrapper = wrapper

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var sub *exec.Cmd
	if wrapperOK {
		// Probe the way an agent reaches the store: through its own wrapper,
		// which pins BEADS_DIR plus any store-specific env (dolt server mode,
		// knowledge roots) that a bare BEADS_DIR would miss.
		h.Probe = "wrapper"
		sub = exec.CommandContext(ctx, wrapper, "list", "--limit", "1")
		sub.Env = storeWrapperEnv()
	} else {
		// Registered with --no-wrapper (or the wrapper was lost): fall back to
		// a direct read so we can still tell "no CLI" from "store is broken".
		h.Probe = "direct"
		// self is this binary's own path (os.Executable), not caller input.
		sub = exec.CommandContext(ctx, self, "list", "--limit", "1") //nolint:gosec // G702: self is os.Executable()
		sub.Env = append(os.Environ(), "BEADS_DIR="+beadsDir, "BD_NAME="+name)
	}
	// Never let a health probe trigger the auto-features a real session would.
	sub.Env = append(sub.Env, "BRAIN_NO_AUTO_FEATURE_REQUEST=1")
	// Killing the probe on timeout is not enough: a grandchild (dolt, a shell
	// wrapper's exec target) can hold the output pipe open and keep Wait
	// blocked long past the deadline. WaitDelay closes the pipes shortly after
	// the kill so the timeout is a real bound, not a suggestion.
	sub.WaitDelay = probeWaitDelay

	started := time.Now()
	out, runErr := sub.CombinedOutput()
	h.Millis = time.Since(started).Milliseconds()

	pathMissing := false
	if _, statErr := os.Stat(beadsDir); statErr != nil {
		pathMissing = true
	}

	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		h.Status = "fail"
		h.Reason = fmt.Sprintf("read timed out after %s", timeout)
	case runErr != nil:
		h.Status = "fail"
		h.Reason = reasonLine(out)
		if h.Reason == "" {
			h.Reason = runErr.Error()
		}
		h.Detail = headLines(out, 3)
	case storeUnreadableRe.Match(out):
		// Exited 0 but said it could not read — treat the text as truth.
		h.Status = "fail"
		h.Reason = reasonLine(out)
		h.Detail = headLines(out, 3)
	case pathMissing:
		// The read worked, so the store is reachable, but the registry points
		// at a path that no longer exists — a stale entry worth fixing.
		h.Status = "warn"
		h.Reason = fmt.Sprintf("registry path missing: %s", beadsDir)
	case !wrapperOK:
		h.Status = "warn"
		h.Reason = fmt.Sprintf("no CLI wrapper at %s (probed directly)", wrapper)
	default:
		h.Status = "ok"
	}

	if h.Status == "fail" && pathMissing {
		h.Reason = fmt.Sprintf("%s (registry path missing: %s)", h.Reason, beadsDir)
	}
	return h
}

// storeWrapperPath returns the conventional CLI wrapper location for a store and
// whether an executable file is actually there.
func storeWrapperPath(name string) (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", false
	}
	path := filepath.Join(home, ".local", "bin", name)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
		return path, false
	}
	return path, true
}

// storeIdentityEnv names the variables that pick the store a bd run opens and
// the folder it renders that store's markdown into (BRAIN_KNOWLEDGE_ROOT, see
// brainKnowledgeRoot). Store commands are often run through another store's
// wrapper (the brain wrapper exports BD_NAME=brain, the brain store's BEADS_DIR
// and BRAIN_KNOWLEDGE_ROOT=$HOME/data/brain). A hand-written wrapper that sets
// these only when they are unset would then read that store instead of its
// own, or, given only BD_NAME, be refused its own database (PROJECT IDENTITY
// MISMATCH); given its own BEADS_DIR but the brain root, its render-all would
// write its beads into the brain store's markdown.
var storeIdentityEnv = []string{"BD_NAME", "BEADS_DIR", "BRAIN_KNOWLEDGE_ROOT"}

// storeWrapperEnv is the environment for running a store's own wrapper: this
// process's, without its store identity, so the wrapper supplies its own.
func storeWrapperEnv() []string {
	return withoutEnvNames(os.Environ(), storeIdentityEnv)
}

func withoutEnvNames(env, names []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains(names, name) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// metadataServerPinAgainst reports a store whose metadata.json pins its own
// Dolt host or port. The generated wrapper resolves the shared store host
// config, but a bare bd run in the store directory would use the pinned value
// instead. It is informational while the pin agrees with this machine's
// store-host.env (or there is none to compare with); a metadata.json that
// names a different server is a warning,
// because everything that runs bd with BEADS_DIR and no wrapper (hooks, the
// bridge, launchd jobs) follows it, and it decides whether a relay can be
// retired safely. local is the machine's server facts, or nil when unknown.
func metadataServerPinAgainst(name string, entry storeEntry, sh storeHostView, local *hostAudit) (status, reason string) {
	pin, ok := storeMetadataPin(name, entry)
	if !ok {
		return "", ""
	}
	var pins []string
	if pin.Host != "" {
		pins = append(pins, "dolt_server_host="+pin.Host)
	}
	if pin.Port > 0 {
		pins = append(pins, "dolt_server_port="+strconv.Itoa(pin.Port))
	}
	if sh.Present && sh.Error == "" {
		want := hostAddr{Host: sh.Host, Port: sh.Port}
		if local == nil {
			local = &hostAudit{}
		}
		if !metaPinAgrees(local, pin, want) {
			return "warn", fmt.Sprintf("%s pins %s in metadata.json but store-host.env says %s; a bare bd run (hooks, bridge, launchd jobs) follows metadata.json. fix: %s",
				pin.BeadsDir, strings.Join(pins, ", "), want, metadataPinFix(pin.BeadsDir, want))
		}
	}
	return "info", fmt.Sprintf("%s pins %s in metadata.json; a bare bd run would use it instead of the shared store host config",
		pin.BeadsDir, strings.Join(pins, ", "))
}

// wrapperBeadsDir reads the BEADS_DIR a wrapper effectively assigns, with
// $HOME/~ expanded so it can be compared with a registry path. Comment lines
// documenting an override are not assignments. Reports false when the wrapper
// assigns no BEADS_DIR (then bd's own discovery decides the store, which no
// probe here can predict).
func wrapperBeadsDir(wrapperPath string) (string, bool) {
	data, err := readWrapperFile(wrapperPath)
	if err != nil {
		return "", false
	}
	v, ok := wrapperAssignedValue(string(data), wrapperBeadsAssignRe)
	if !ok || v == "" {
		return "", false
	}
	return expandWrapperHome(v), true
}

// expandWrapperHome expands the $HOME / ${HOME} / ~ prefix a generated wrapper
// may use, so a pinned path compares equal to a registry path.
func expandWrapperHome(v string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return v
	}
	v = strings.ReplaceAll(v, "${HOME}", home)
	v = strings.ReplaceAll(v, "$HOME", home)
	if strings.HasPrefix(v, "~/") {
		v = filepath.Join(home, v[2:])
	}
	return filepath.Clean(v)
}

func doctorFirstLine(b []byte) string {
	for _, line := range strings.Split(string(b), "\n") {
		if s := strings.TrimSpace(line); s != "" {
			return s
		}
	}
	return ""
}

func headLines(b []byte, n int) string {
	lines := make([]string, 0, n)
	for _, line := range strings.Split(string(b), "\n") {
		if s := strings.TrimSpace(line); s != "" {
			lines = append(lines, s)
			if len(lines) == n {
				break
			}
		}
	}
	return strings.Join(lines, "\n")
}

func init() {
	brainStoresDoctorCmd.Flags().BoolVar(&storesDoctorJSON, "json", false,
		"Emit a structured JSON object instead of per-store text lines")
	brainStoresDoctorCmd.Flags().IntVar(&storesDoctorJobs, "jobs", 8,
		"Probe this many stores concurrently")
	brainStoresDoctorCmd.Flags().DurationVar(&storesDoctorTimeout, "timeout", defaultStoreProbeTimeout,
		"Per-store read timeout")
	brainStoresDoctorCmd.Flags().BoolVar(&doctorRepairIdentity, "repair-identity", false,
		"Backfill the shared database's missing _project_id rows from this machine's store metadata.json (never overwrites a row; reports conflicts)")
	brainStoresDoctorCmd.Flags().BoolVar(&storesDoctorStrict, "strict", false,
		"Exit non-zero on warnings too (missing wrapper, stale registry path)")

	brainStoresCmd.AddCommand(brainStoresDoctorCmd)
}

// exfilDriftRoots returns the render roots whose dirty journals doctor reads:
// the active store's root plus each registered store's own directory, which is
// where its wrapper pins BRAIN_KNOWLEDGE_ROOT.
func exfilDriftRoots(stores map[string]storeEntry) []string {
	roots := map[string]struct{}{}
	if root := brainKnowledgeRoot(); root != "" {
		roots[root] = struct{}{}
	}
	for _, entry := range stores {
		if entry.Path == "" {
			continue
		}
		roots[filepath.Dir(entry.Path)] = struct{}{}
	}
	result := make([]string, 0, len(roots))
	for root := range roots {
		result = append(result, root)
	}
	sort.Strings(result)
	return result
}

// printExfilDrift reports how many issues have a markdown render that failed
// and is stale until reconcile (the exfiltrator's dirty journal). Silent when
// there is no drift.
func printExfilDrift(w io.Writer, roots []string) {
	var ids []string
	for _, root := range roots {
		dirty, err := exfiltrator.DirtyIDs(root)
		if err != nil {
			fmt.Fprintf(w, "warning: cannot read exfiltration dirty journal under %s: %v\n", root, err)
			continue
		}
		ids = append(ids, dirty...)
	}
	if len(ids) > 0 {
		fmt.Fprintf(w, "warning: %d brain markdown file(s) stale after failed render/remove: %s\n", len(ids), strings.Join(ids, ", "))
	}
}
