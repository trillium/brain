package main

// Store connection health checks shared by 'brain stores doctor' (this
// machine) and 'brain stores host-audit' (the facts 'stores doctor --fleet'
// collects from every roster machine). Every check is read-only: it stats
// files, reads config files and logs, and (namespace-identity) reads one
// metadata table. None of them writes, chmods, or repairs anything; each
// finding names the fix for an operator to run.
//
// The checks, by name (the name is also the drift kind --fleet reports):
//
//   beads-dir-mode       a store's .beads directory is group/world accessible
//   registry-path-shape  a registry path is not a .beads directory
//   routed-repo-missing  config.yaml repos.primary/additional names a missing path
//   namespace-identity   metadata.json project_id disagrees with the shared
//                        database's _project_id for the store's namespace
//   poller               the stores-sync launchd poller is missing or unloaded
//   bridge-sql           beads-bridge fell back from SQL on an access-denied
//                        login within the last hour

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/steveyegge/beads/internal/storeregistry"
)

// Health check names. They double as --fleet drift kinds.
const (
	checkBeadsDirMode     = "beads-dir-mode"
	checkRegistryShape    = "registry-path-shape"
	checkRoutedRepo       = "routed-repo-missing"
	checkNamespaceID      = "namespace-identity"
	checkPoller           = "poller"
	checkBridgeSQL        = "bridge-sql"
	bridgeSQLWindow       = time.Hour
	bridgeLogTailBytes    = 512 * 1024
	bridgeLogEnv          = "BRAIN_BRIDGE_LOG"
	defaultBridgeLogDir   = ".local/share/beads-bridge"
	healthSeverityWarn    = "warn"
	healthSeverityFail    = "fail"
	maxBridgeVerbsInFinds = 5
)

// localHealthChecks are the checks a host-audit runs itself; namespace-identity
// is compared by whoever can read the shared database (the doctor or the
// --fleet orchestrator) from the project ids the audit reports.
var localHealthChecks = []string{checkBeadsDirMode, checkRegistryShape, checkRoutedRepo, checkPoller, checkBridgeSQL}

// healthFinding is one result of a health check.
type healthFinding struct {
	Check    string `json:"check"`
	Store    string `json:"store,omitempty"` // empty for machine-level checks
	Severity string `json:"severity"`        // "warn" | "fail"
	Subject  string `json:"subject,omitempty"`
	Detail   string `json:"detail"`
	Fix      string `json:"fix,omitempty"`
}

// storeNamespaceFact is what one store's open would compare: the project_id
// in the metadata.json of the .beads directory its wrapper uses, and the
// namespace (BD_NAME) whose _project_id row the database holds for it.
type storeNamespaceFact struct {
	Namespace string `json:"namespace"`
	BeadsDir  string `json:"beads_dir"`
	ProjectID string `json:"project_id"`
}

// healthFacts is the host-audit's health section.
type healthFacts struct {
	// Checks lists the checks this binary ran, so the orchestrator can tell
	// "ran and found nothing" from "an older binary that never looked".
	Checks   []string                      `json:"checks"`
	Findings []healthFinding               `json:"findings,omitempty"`
	IDs      map[string]storeNamespaceFact `json:"project_ids,omitempty"`
}

// healthEnv is everything the checks read from the machine, injectable so the
// tests run on fixtures.
type healthEnv struct {
	Home         string
	Now          time.Time
	GOOS         string
	PollerFile   bool
	PollerActive bool
	PollerDaemon bool
	BridgeLogs   []string
}

func defaultHealthEnv(home string) healthEnv {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return healthEnv{Home: home, Now: time.Now(), GOOS: runtime.GOOS,
		PollerFile: pollerInstalled(), PollerActive: pollerLoaded(), PollerDaemon: pollerDaemonInstalled(), BridgeLogs: bridgeLogPaths(home)}
}

// bridgeLogPaths is where beads-bridge writes its logs: $BRAIN_BRIDGE_LOG
// (a path list) when set, else the launchd job's default log files.
func bridgeLogPaths(home string) []string {
	if v := strings.TrimSpace(os.Getenv(bridgeLogEnv)); v != "" {
		return filepath.SplitList(v)
	}
	dir := filepath.Join(home, filepath.FromSlash(defaultBridgeLogDir))
	return []string{filepath.Join(dir, "server.err.log"), filepath.Join(dir, "server.out.log")}
}

// collectHealthFacts runs the local checks over every registered store.
func collectHealthFacts(env healthEnv, stores map[string]storeEntry) healthFacts {
	f := healthFacts{Checks: append([]string(nil), localHealthChecks...), IDs: map[string]storeNamespaceFact{}}
	f.Checks = append(f.Checks, checkNamespaceID)
	for _, name := range sortedKeys(stores) {
		dir, shape := resolveStoreBeadsDir(name, stores[name])
		if shape != nil {
			f.Findings = append(f.Findings, *shape)
		}
		if dir == "" {
			continue
		}
		if fd := beadsDirModeFinding(name, dir); fd != nil {
			f.Findings = append(f.Findings, *fd)
		}
		f.Findings = append(f.Findings, routedRepoFindings(env.Home, name, dir)...)
		if pid := localProjectID(dir); pid != "" {
			f.IDs[name] = storeNamespaceFact{Namespace: storeNamespace(name, dir), BeadsDir: dir, ProjectID: pid}
		}
	}
	if fd := pollerFinding(env.GOOS, env.PollerFile, env.PollerActive, env.PollerDaemon); fd != nil {
		f.Findings = append(f.Findings, *fd)
	}
	if fd := bridgeSQLFinding(env.BridgeLogs, env.Now, bridgeSQLWindow); fd != nil {
		f.Findings = append(f.Findings, *fd)
	}
	if len(f.IDs) == 0 {
		f.IDs = nil
	}
	return f
}

// resolveStoreBeadsDir is the .beads directory a store's reads use: its
// wrapper's BEADS_DIR, else the registry path. A registry path that is not a
// .beads directory (the store's main folder, say) is a registry-path-shape
// finding; when that folder holds a .beads directory, the checks continue
// against it.
func resolveStoreBeadsDir(name string, entry storeEntry) (string, *healthFinding) {
	reg := expandPath(entry.Path)
	dir := reg
	if wrapper, ok := storeWrapperPath(name); ok {
		if pinned, ok := wrapperBeadsDir(wrapper); ok {
			dir = pinned
		}
	}
	var shape *healthFinding
	if reg != "" && filepath.Base(filepath.Clean(reg)) != ".beads" {
		shape = &healthFinding{Check: checkRegistryShape, Store: name, Severity: healthSeverityWarn, Subject: reg,
			Detail: fmt.Sprintf("registry path %s is not a .beads directory", reg),
			Fix:    "brain stores add " + name + " <path-to-its-.beads> (re-register the store at its .beads directory)"}
		inner := filepath.Join(reg, ".beads")
		if st, err := os.Stat(inner); err == nil && st.IsDir() {
			shape.Detail += "; it holds " + inner + ", which is where the store lives"
			shape.Fix = "brain stores add " + name + " " + inner + " (re-register the store at its .beads directory)"
			if dir == reg {
				dir = inner
			}
		}
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return "", shape
	}
	return dir, shape
}

// beadsDirModeFinding reports a .beads directory with group or world bits, the
// same condition bd's per-command 'Warning: ... has permissions' line names.
func beadsDirModeFinding(name, dir string) *healthFinding {
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return nil
	}
	perm := st.Mode().Perm()
	if perm&0o077 == 0 {
		return nil
	}
	return &healthFinding{Check: checkBeadsDirMode, Store: name, Severity: healthSeverityWarn, Subject: dir,
		Detail: fmt.Sprintf("%s has permissions %04o (recommended 0700): other local users can read the store's config and credentials", dir, perm),
		Fix:    "chmod 700 " + dir}
}

// routedRepoFindings reports config.yaml repos.primary / repos.additional
// entries that point at a path that does not exist: bd opens every routed
// store on each read, so one dead path fails every read of the store
// ("failed to open routed store ...").
func routedRepoFindings(home, name, dir string) []healthFinding {
	cfgPath := filepath.Join(dir, "config.yaml")
	data, err := os.ReadFile(cfgPath) //nolint:gosec // the store's own config
	if err != nil {
		return nil
	}
	var cfg struct {
		Repos struct {
			Primary    string   `yaml:"primary"`
			Additional []string `yaml:"additional"`
		} `yaml:"repos"`
	}
	if yaml.Unmarshal(data, &cfg) != nil {
		return nil
	}
	root := filepath.Dir(dir)
	var out []healthFinding
	check := func(field, p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		abs := p
		switch {
		case strings.HasPrefix(p, "~/"):
			abs = filepath.Join(home, p[2:])
		case !filepath.IsAbs(p):
			abs = filepath.Join(root, p)
		}
		if _, err := os.Stat(abs); err == nil {
			return
		}
		fix := "edit " + cfgPath + ": remove or correct the " + field + " entry " + p
		if field == "repos.additional" {
			fix = "BEADS_DIR=" + dir + " bd repo remove " + p + "   # or correct the path in " + cfgPath
		}
		out = append(out, healthFinding{Check: checkRoutedRepo, Store: name, Severity: healthSeverityFail, Subject: abs,
			Detail: fmt.Sprintf("%s in %s names %s, which does not exist; every read of the store fails to open it", field, cfgPath, abs),
			Fix:    fix})
	}
	check("repos.primary", cfg.Repos.Primary)
	for _, a := range cfg.Repos.Additional {
		check("repos.additional", a)
	}
	return out
}

// storeNamespace is the namespace a store's open uses: the BD_NAME its
// wrapper exports, else its config.yaml BD_NAME, else the registry name.
func storeNamespace(name, dir string) string {
	if wrapper, ok := storeWrapperPath(name); ok {
		if data, err := readWrapperFile(wrapper); err == nil {
			if m := wrapperBDNameRe.FindSubmatch(data); m != nil {
				return string(m[1])
			}
		}
	}
	if ns := configYAMLBDName(dir); ns != "" {
		return ns
	}
	return name
}

// configYAMLBDName reads the BD_NAME key of dir/config.yaml ("" when absent).
func configYAMLBDName(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "config.yaml")) //nolint:gosec // a store's own config
	if err != nil {
		return ""
	}
	var cfg map[string]interface{}
	if yaml.Unmarshal(data, &cfg) != nil {
		return ""
	}
	if v, ok := cfg["BD_NAME"].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// namespaceIdentityFindings compares each store's metadata.json project_id
// with the shared database's _project_id row for the namespace the store's
// wrapper opens. This is exactly the comparison bd makes at open time
// (verifyProjectIdentity), done per store with the store's own pairing of
// BEADS_DIR and BD_NAME, so it reports only a genuinely mismatched store and
// never the '-C with another store's BD_NAME' false alarm. A missing row is the
// identity audit's finding, not this one.
func namespaceIdentityFindings(ids map[string]storeNamespaceFact, dbIDs map[string]string) []healthFinding {
	var out []healthFinding
	for _, name := range sortedKeys(ids) {
		f := ids[name]
		db, ok := dbIDs[f.Namespace]
		if !ok || db == "" || f.ProjectID == "" || db == f.ProjectID {
			continue
		}
		out = append(out, healthFinding{Check: checkNamespaceID, Store: name, Severity: healthSeverityFail, Subject: f.BeadsDir,
			Detail: fmt.Sprintf("%s/metadata.json has project_id %s but the shared database has %s for namespace %q: every open of the store refuses with PROJECT IDENTITY MISMATCH",
				f.BeadsDir, f.ProjectID, db, f.Namespace),
			Fix: "find which is right (bd dolt status; compare with the store's other machines), then correct project_id in " + filepath.Join(f.BeadsDir, "metadata.json") + "; doctor never rewrites either side"})
	}
	return out
}

// sharedProjectIDs reads every namespace's _project_id row. Read-only.
func sharedProjectIDs(ctx context.Context, q storeregistry.DBTX) (map[string]string, error) {
	rows, err := q.QueryContext(ctx, "SELECT `store`, value FROM brain_unified_metadata WHERE `key` = '_project_id'")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var s, v string
		if rows.Scan(&s, &v) == nil {
			out[s] = strings.TrimSpace(v)
		}
	}
	return out, rows.Err()
}

// pollerFinding reports a missing or unloaded stores-sync poller, with the
// same rule and fix 'stores doctor --fleet' applies to a machine's verify
// report. daemon says the system daemon is this machine's poller.
func pollerFinding(goos string, installed, loaded, daemon bool) *healthFinding {
	rep := &verifyReport{OS: goos, PollerLoaded: installed, PollerActive: &loaded, PollerDaemon: daemon}
	problem := pollerProblem(rep)
	if problem == "" {
		return nil
	}
	return &healthFinding{Check: checkPoller, Severity: healthSeverityWarn, Subject: pollerLabel,
		Detail: problem + ": nothing keeps this machine converged on the store registry while it is idle",
		Fix:    pollerFix(rep)}
}

var (
	bridgeDeniedRe  = regexp.MustCompile(`(?i)access denied for user`)
	bridgeVerbRe    = regexp.MustCompile(`\[sql-fallback\]\s*([A-Za-z0-9_.-]+):`)
	bridgeLineTSRe  = regexp.MustCompile(`^\[?(\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?)\]?`)
	bridgeTSLayouts = []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02 15:04:05Z07:00", "2006-01-02T15:04:05Z0700"}
)

// bridgeSQLFinding reports beads-bridge falling back from its direct SQL path
// because the database refused its login. The bridge keeps answering through
// bd subprocesses, so the misconfiguration is otherwise silent. A log line
// with a leading timestamp counts when it is inside the window; a line without
// one counts only when the log was written inside the window (its tail is
// what the bridge is doing now). Credentials are never read or printed; the
// finding names the log, the count and the fallback verbs.
func bridgeSQLFinding(logs []string, now time.Time, window time.Duration) *healthFinding {
	for _, p := range logs {
		st, err := os.Stat(p)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		recentFile := now.Sub(st.ModTime()) <= window
		f, err := os.Open(p) //nolint:gosec // the bridge's own log
		if err != nil {
			continue
		}
		if st.Size() > bridgeLogTailBytes {
			_, _ = f.Seek(-bridgeLogTailBytes, io.SeekEnd)
		}
		count := 0
		verbs := map[string]bool{}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			line := sc.Text()
			if !bridgeDeniedRe.MatchString(line) {
				continue
			}
			inWindow := recentFile
			if m := bridgeLineTSRe.FindStringSubmatch(line); m != nil {
				for _, layout := range bridgeTSLayouts {
					if ts, perr := time.Parse(layout, m[1]); perr == nil {
						inWindow = now.Sub(ts) <= window && !ts.After(now.Add(time.Minute))
						break
					}
				}
			}
			if !inWindow {
				continue
			}
			count++
			if m := bridgeVerbRe.FindStringSubmatch(line); m != nil {
				verbs[m[1]] = true
			}
		}
		_ = f.Close()
		if count == 0 {
			continue
		}
		names := sortedKeys(verbs)
		if len(names) > maxBridgeVerbsInFinds {
			names = append(names[:maxBridgeVerbsInFinds], fmt.Sprintf("…(+%d)", len(verbs)-maxBridgeVerbsInFinds))
		}
		via := ""
		if len(names) > 0 {
			via = " (" + strings.Join(names, ", ") + ")"
		}
		return &healthFinding{Check: checkBridgeSQL, Severity: healthSeverityWarn, Subject: p,
			Detail: fmt.Sprintf("beads-bridge's SQL login was refused (access denied) %d time(s) in the last %s and fell back to bd subprocesses%s; it still answers, slower, and nothing else reports it", count, window, via),
			Fix:    "give the bridge's database user a valid credential (check the bridge's env file and the credentials file section for the store host); doctor never edits credentials"}
	}
	return nil
}

// applyStoreFindings folds per-store findings into the doctor's per-store
// results: a fail finding fails the store, a warn finding downgrades an ok or
// informational store to a warning, and the finding's detail and fix join the
// store's reason so the line names the real cause.
func applyStoreFindings(results []storeHealth, findings []healthFinding) []storeHealth {
	idx := map[string]int{}
	for i, r := range results {
		idx[r.Name] = i
	}
	for _, f := range findings {
		if f.Store == "" {
			continue
		}
		i, ok := idx[f.Store]
		if !ok {
			continue
		}
		r := &results[i]
		msg := f.Check + ": " + f.Detail
		if f.Fix != "" {
			msg += ". fix: " + f.Fix
		}
		switch {
		case f.Severity == healthSeverityFail:
			r.Status = "fail"
		case r.Status == "ok" || r.Status == "info":
			r.Status = "warn"
		}
		if r.Reason != "" {
			r.Reason += "; " + msg
		} else {
			r.Reason = msg
		}
	}
	return results
}

// machineFindingsAsDrift turns machine-level findings (poller, bridge-sql)
// into the doctor's host findings.
func machineFindingsAsDrift(machine string, findings []healthFinding) []driftItem {
	var out []driftItem
	for _, f := range findings {
		if f.Store != "" {
			continue
		}
		out = append(out, driftItem{Machine: machine, Kind: f.Check, Subject: f.Subject, Detail: f.Detail, Fix: f.Fix, Severity: f.Severity})
	}
	return out
}

// healthFindingsAsDrift turns every finding of a machine into --fleet drift.
func healthFindingsAsDrift(machine string, findings []healthFinding) []driftItem {
	var out []driftItem
	for _, f := range findings {
		subject := f.Subject
		if f.Store != "" {
			subject = f.Store
		}
		out = append(out, driftItem{Machine: machine, Kind: f.Check, Subject: subject, Store: f.Store, Detail: f.Detail, Fix: f.Fix, Severity: f.Severity})
	}
	return out
}

// ---------------------------------------------------------------------------
// failure reasons
// ---------------------------------------------------------------------------

// reasonLine returns the line of a command's output that says why it failed:
// the first non-empty line that is not an advisory 'Warning:' / 'warning:'
// line. bd prints advisories (beads.role not configured, directory
// permissions) before the real error, and a doctor that reported the first
// line named the advisory instead of the cause. When every line is an
// advisory, the first one is still better than nothing.
func reasonLine(b []byte) string {
	for _, line := range strings.Split(string(b), "\n") {
		s := strings.TrimSpace(line)
		if s == "" || isAdvisoryLine(s) {
			continue
		}
		return s
	}
	return doctorFirstLine(b)
}

func isAdvisoryLine(s string) bool {
	return strings.HasPrefix(strings.ToLower(s), "warning:")
}
