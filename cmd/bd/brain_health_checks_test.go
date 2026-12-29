package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/steveyegge/beads/internal/storeregistry"
)

// mkBeads makes dir (and parents) with the given mode, chmod'ed explicitly so
// the umask cannot change it, with an optional metadata.json project_id and
// config.yaml body.
func mkBeads(t *testing.T, dir string, mode os.FileMode, projectID, configYAML string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
	if projectID != "" {
		mustWrite(t, filepath.Join(dir, "metadata.json"), fmt.Sprintf(`{"backend":"dolt","project_id":%q}`, projectID), 0o600)
	}
	if configYAML != "" {
		mustWrite(t, filepath.Join(dir, "config.yaml"), configYAML, 0o600)
	}
}

func findingsByCheck(fs []healthFinding) map[string][]healthFinding {
	out := map[string][]healthFinding{}
	for _, f := range fs {
		out[f.Check] = append(out[f.Check], f)
	}
	return out
}

func TestBeadsDirModeFinding(t *testing.T) {
	open := filepath.Join(t.TempDir(), "chores", ".beads")
	mkBeads(t, open, 0o755, "", "")
	f := beadsDirModeFinding("chores", open)
	if f == nil || f.Check != checkBeadsDirMode || f.Severity != healthSeverityWarn || !strings.Contains(f.Detail, "0755") || f.Fix != "chmod 700 "+open {
		t.Fatalf("0755 .beads: %+v", f)
	}
	closed := filepath.Join(t.TempDir(), "task", ".beads")
	mkBeads(t, closed, 0o700, "", "")
	if f := beadsDirModeFinding("task", closed); f != nil {
		t.Fatalf("0700 .beads must be clean: %+v", f)
	}
}

func TestRegistryPathShapeAtTheStoresMainFolder(t *testing.T) {
	isolatedHome(t)
	main := filepath.Join(t.TempDir(), "education")
	mkBeads(t, filepath.Join(main, ".beads"), 0o755, "", "")

	dir, shape := resolveStoreBeadsDir("education", storeEntry{Path: main})
	if shape == nil || shape.Check != checkRegistryShape || shape.Store != "education" {
		t.Fatalf("a registry path at the store's main folder must be a finding: %+v", shape)
	}
	inner := filepath.Join(main, ".beads")
	if !strings.Contains(shape.Fix, inner) {
		t.Errorf("fix should name the .beads directory to register: %q", shape.Fix)
	}
	if dir != inner {
		t.Errorf("checks should continue against %s, got %q", inner, dir)
	}

	// A registry path at the .beads directory is the right shape.
	if _, shape := resolveStoreBeadsDir("education", storeEntry{Path: inner}); shape != nil {
		t.Fatalf("a .beads registry path is not a finding: %+v", shape)
	}
}

func TestRoutedRepoMissingNamesTheDeadPath(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(t.TempDir(), "education", ".beads")
	live := t.TempDir()
	mkBeads(t, dir, 0o700, "", "repos:\n    primary: \".\"\n    additional:\n        - \"/Users/trilliumsmith/.beads-planning\"\n        - \""+live+"\"\n        - \"~/gone\"\n")
	got := routedRepoFindings(home, "education", dir)
	if len(got) != 2 {
		t.Fatalf("want the retired-home path and ~/gone, got %+v", got)
	}
	if got[0].Check != checkRoutedRepo || got[0].Severity != healthSeverityFail || got[0].Subject != "/Users/trilliumsmith/.beads-planning" {
		t.Errorf("finding = %+v", got[0])
	}
	if !strings.Contains(got[0].Fix, "bd repo remove /Users/trilliumsmith/.beads-planning") {
		t.Errorf("fix = %q", got[0].Fix)
	}
	if got[1].Subject != filepath.Join(home, "gone") {
		t.Errorf("~ path not expanded against home: %+v", got[1])
	}
	// repos.primary "." is the store's own root and exists.
	for _, f := range got {
		if strings.Contains(f.Detail, "repos.primary") {
			t.Errorf("primary '.' flagged: %+v", f)
		}
	}
}

func TestNamespaceIdentityOnlyFlagsAGenuineMismatch(t *testing.T) {
	ids := map[string]storeNamespaceFact{
		"chores":  {Namespace: "chores", BeadsDir: "/d/chores/.beads", ProjectID: "p-chores"},
		"friends": {Namespace: "friends", BeadsDir: "/d/friends/.beads", ProjectID: "p-local"},
		"newbie":  {Namespace: "newbie", BeadsDir: "/d/newbie/.beads", ProjectID: "p-newbie"},
	}
	db := map[string]string{
		// The '-C' false alarm pairs chores' metadata.json with brain's row;
		// the check pairs each store with its own namespace, so brain's
		// differing id never touches chores.
		"brain":   "p-brain",
		"chores":  "p-chores",
		"friends": "p-other",
	}
	got := namespaceIdentityFindings(ids, db)
	if len(got) != 1 || got[0].Store != "friends" || got[0].Check != checkNamespaceID || got[0].Severity != healthSeverityFail {
		t.Fatalf("want only friends (and no finding for newbie, which has no row), got %+v", got)
	}
	if !strings.Contains(got[0].Detail, "p-local") || !strings.Contains(got[0].Detail, "p-other") {
		t.Errorf("detail should name both ids: %q", got[0].Detail)
	}
}

func TestStoreNamespaceFollowsWrapperThenConfigYAML(t *testing.T) {
	home := isolatedHome(t)
	dir := filepath.Join(t.TempDir(), ".beads")
	mkBeads(t, dir, 0o700, "", "issue-prefix: \"task\"\nBD_NAME: \"task\"\n")
	if ns := storeNamespace("tasks-alias", dir); ns != "task" {
		t.Errorf("config.yaml BD_NAME: got %q", ns)
	}
	mustWrite(t, filepath.Join(home, ".local/bin/tasks-alias"), "#!/bin/sh\nexport BEADS_DIR="+dir+"\nexport BD_NAME=\"wrapped\"\nexec bd \"$@\"\n", 0o755)
	if ns := storeNamespace("tasks-alias", dir); ns != "wrapped" {
		t.Errorf("wrapper BD_NAME should win: got %q", ns)
	}
	if ns := storeNamespace("plain", t.TempDir()); ns != "plain" {
		t.Errorf("fallback to the registry name: got %q", ns)
	}
}

func TestPollerFinding(t *testing.T) {
	if f := pollerFinding("darwin", false, false, false); f == nil || f.Check != checkPoller || !strings.Contains(f.Detail, "not installed") || f.Fix != "brain stores poller install" {
		t.Fatalf("missing poller: %+v", f)
	}
	if f := pollerFinding("darwin", true, false, false); f == nil || !strings.Contains(f.Detail, "not loaded") {
		t.Fatalf("unloaded poller: %+v", f)
	}
	if f := pollerFinding("darwin", true, true, false); f != nil {
		t.Fatalf("loaded poller: %+v", f)
	}
	if f := pollerFinding("linux", false, false, false); f != nil {
		t.Fatalf("no launchd, no finding: %+v", f)
	}
}

const bridgeDeniedLine = "[sql-fallback] retrieval_search: Access denied for user 'brain_app' — using bd subprocess path\n"

func TestBridgeSQLFindingInTheLastHour(t *testing.T) {
	now := time.Now()
	log := filepath.Join(t.TempDir(), "server.err.log")
	body := "started\n" + bridgeDeniedLine + bridgeDeniedLine +
		"[sql-fallback] bead_show_freshness: Access denied for user 'brain_app' — using bd subprocess path\n"
	mustWrite(t, log, body, 0o600)

	f := bridgeSQLFinding([]string{filepath.Join(t.TempDir(), "absent.log"), log}, now, time.Hour)
	if f == nil || f.Check != checkBridgeSQL || f.Subject != log {
		t.Fatalf("fresh access-denied fallbacks: %+v", f)
	}
	if !strings.Contains(f.Detail, "3 time(s)") || !strings.Contains(f.Detail, "bead_show_freshness, retrieval_search") {
		t.Errorf("detail = %q", f.Detail)
	}
	if strings.Contains(f.Detail+f.Fix, "brain_app") {
		t.Errorf("finding should not echo the account: %q", f.Detail)
	}

	// A log last written two hours ago is history, not now.
	old := now.Add(-2 * time.Hour)
	if err := os.Chtimes(log, old, old); err != nil {
		t.Fatal(err)
	}
	if f := bridgeSQLFinding([]string{log}, now, time.Hour); f != nil {
		t.Fatalf("stale log reported: %+v", f)
	}

	// Timestamped lines are judged by their own time, even in a fresh file.
	ts := filepath.Join(t.TempDir(), "ts.log")
	mustWrite(t, ts, now.Add(-3*time.Hour).UTC().Format(time.RFC3339)+" "+bridgeDeniedLine, 0o600)
	if f := bridgeSQLFinding([]string{ts}, now, time.Hour); f != nil {
		t.Fatalf("a 3h-old timestamped line is outside the window: %+v", f)
	}
	mustWrite(t, ts, now.Add(-10*time.Minute).UTC().Format(time.RFC3339)+" "+bridgeDeniedLine, 0o600)
	if err := os.Chtimes(ts, old, old); err != nil {
		t.Fatal(err)
	}
	if f := bridgeSQLFinding([]string{ts}, now, time.Hour); f == nil {
		t.Fatal("a 10m-old timestamped line is inside the window whatever the file time")
	}

	// A clean log is clean.
	clean := filepath.Join(t.TempDir(), "clean.log")
	mustWrite(t, clean, "listening on :8787\n", 0o600)
	if f := bridgeSQLFinding([]string{clean}, now, time.Hour); f != nil {
		t.Fatalf("clean log: %+v", f)
	}
}

// TestReasonLineSkipsAdvisories is the education store's real output: the
// doctors named the advisory instead of the routed-store failure.
func TestReasonLineSkipsAdvisories(t *testing.T) {
	education := "warning: beads.role not configured. Run 'bd init' to set it.\n" +
		"Warning: /Users/mini0/data/education/.beads has permissions 0755 (recommended: 0700). Run: chmod 700 /Users/mini0/data/education/.beads\n" +
		"Error: failed to open routed store /Users/trilliumsmith/.beads-planning: database \"beads\" not found\n"
	want := "Error: failed to open routed store /Users/trilliumsmith/.beads-planning: database \"beads\" not found"
	if got := reasonLine([]byte(education)); got != want {
		t.Fatalf("reasonLine = %q", got)
	}
	if got := failureReason(nil, []byte(education)); got != want {
		t.Fatalf("failureReason = %q", got)
	}
	if got := reasonLine([]byte("warning: only advisories\n")); got != "warning: only advisories" {
		t.Errorf("all-advisory output should still say something: %q", got)
	}

	isolatedHome(t)
	stub := fakeBd(t, "printf '%s' '"+strings.ReplaceAll(education, "'", `'\''`)+"' >&2; exit 1")
	h := probeStore(stub, "education", storeEntry{Path: t.TempDir()}, 10*time.Second)
	if h.Status != "fail" || h.Reason != want {
		t.Fatalf("doctor probe reason = %q (status %s)", h.Reason, h.Status)
	}
}

func TestCollectHealthFactsAndApplyToDoctorLines(t *testing.T) {
	home := isolatedHome(t)
	data := t.TempDir()
	ok := filepath.Join(data, "task", ".beads")
	mkBeads(t, ok, 0o700, "p-task", "BD_NAME: \"task\"\n")
	chores := filepath.Join(data, "chores", ".beads")
	mkBeads(t, chores, 0o755, "p-chores", "")
	education := filepath.Join(data, "education")
	mkBeads(t, filepath.Join(education, ".beads"), 0o700, "p-edu", "repos:\n  additional:\n    - /Users/trilliumsmith/.beads-planning\n")
	stores := map[string]storeEntry{"task": {Path: ok}, "chores": {Path: chores}, "education": {Path: education}}

	env := healthEnv{Home: home, Now: time.Now(), GOOS: "darwin", PollerFile: false}
	f := collectHealthFacts(env, stores)
	by := findingsByCheck(f.Findings)
	if len(by[checkBeadsDirMode]) != 1 || by[checkBeadsDirMode][0].Store != "chores" {
		t.Errorf("beads-dir-mode: %+v", by[checkBeadsDirMode])
	}
	if len(by[checkRegistryShape]) != 1 || by[checkRegistryShape][0].Store != "education" {
		t.Errorf("registry-path-shape: %+v", by[checkRegistryShape])
	}
	if len(by[checkRoutedRepo]) != 1 || by[checkRoutedRepo][0].Store != "education" {
		t.Errorf("routed-repo-missing (found through the main folder's .beads): %+v", by[checkRoutedRepo])
	}
	if len(by[checkPoller]) != 1 || by[checkPoller][0].Store != "" {
		t.Errorf("poller: %+v", by[checkPoller])
	}
	if f.IDs["task"].ProjectID != "p-task" || f.IDs["education"].ProjectID != "p-edu" || f.IDs["task"].Namespace != "task" {
		t.Errorf("ids = %+v", f.IDs)
	}
	for _, c := range []string{checkBeadsDirMode, checkRegistryShape, checkRoutedRepo, checkPoller, checkBridgeSQL, checkNamespaceID} {
		if !sliceHas(f.Checks, c) {
			t.Errorf("checks list misses %s: %v", c, f.Checks)
		}
	}

	results := []storeHealth{{Name: "chores", Status: "ok"}, {Name: "education", Status: "info", Reason: "pins x"}, {Name: "task", Status: "ok"}}
	results = applyStoreFindings(results, f.Findings)
	if results[0].Status != "warn" || !strings.Contains(results[0].Reason, "beads-dir-mode") || !strings.Contains(results[0].Reason, "chmod 700") {
		t.Errorf("chores = %+v", results[0])
	}
	if results[1].Status != "fail" || !strings.HasPrefix(results[1].Reason, "pins x; ") || !strings.Contains(results[1].Reason, checkRoutedRepo) {
		t.Errorf("education = %+v", results[1])
	}
	if results[2].Status != "ok" || results[2].Reason != "" {
		t.Errorf("task = %+v", results[2])
	}
	tally := tallyStoreHealth(results)
	if localMachineState(tally) != healthUnhealthy || storeHealthState(results[0].Status) != healthDegraded {
		t.Errorf("states: machine %s chores %s", localMachineState(tally), storeHealthState(results[0].Status))
	}
	host := machineFindingsAsDrift("mini0", f.Findings)
	if len(host) != 1 || host[0].Kind != checkPoller {
		t.Errorf("machine findings = %+v", host)
	}
}

func TestHostAuditEmitsHealthFacts(t *testing.T) {
	home := isolatedHome(t)
	dir := filepath.Join(t.TempDir(), "chores", ".beads")
	mkBeads(t, dir, 0o755, "p-chores", "")
	stub := fakeBd(t, "exit 0")
	a := buildHostAudit(context.Background(), auditOptions{Home: home, Self: stub,
		StoresFunc: func() (map[string]storeEntry, error) { return map[string]storeEntry{"chores": {Path: dir}}, nil },
		HealthEnv:  func(h string) healthEnv { return healthEnv{Home: h, Now: time.Now(), GOOS: "linux"} }})
	if a.Health == nil {
		t.Fatal("host-audit carries no health section")
	}
	raw, _ := json.Marshal(a)
	var back hostAudit
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.Health == nil || len(back.Health.Findings) != 1 || back.Health.Findings[0].Check != checkBeadsDirMode || back.Health.IDs["chores"].ProjectID != "p-chores" {
		t.Fatalf("health facts did not survive the JSON the fleet reads: %s", raw)
	}
}

// ---- --fleet: the health facts, the states, unmonitored and timeouts ----

func healthAuditJSON(findings []healthFinding, ids map[string]storeNamespaceFact, readFail string) string {
	h, _ := json.Marshal(healthFacts{Checks: localHealthChecks, Findings: findings, IDs: ids})
	read := `{"status":"ok"}`
	if readFail != "" {
		read = fmt.Sprintf(`{"status":"fail","reason":%q}`, readFail)
	}
	return fmt.Sprintf(`{"machine":"x","bd_version":"1.3.4","stamp":{"commit":"aaaaaaaaaaaa","dirty":"no"},"store_host":{"path":"/h/store-host.env","present":true,"host":"100.84.99.99","port":3307},"pins":[],"stores":[{"name":"chores","read":%s},{"name":"task","read":{"status":"ok"}}],"health":%s}`, read, h)
}

type healthFake struct {
	mu     sync.Mutex
	audits map[string]string // "" = ssh refused, "hang" = never answers
	calls  []string
}

func (f *healthFake) run(ctx context.Context, m fleetMember, args ...string) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, m.Name+" "+strings.Join(args, " "))
	body, ok := f.audits[m.Name]
	f.mu.Unlock()
	switch {
	case !ok || body == "":
		return nil, errors.New("exit status 255: Permission denied (publickey)")
	case body == "hang":
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return []byte(body), nil
}

func TestFleetCarriesHealthFindingsAndStates(t *testing.T) {
	mode := healthFinding{Check: checkBeadsDirMode, Store: "chores", Severity: healthSeverityWarn, Subject: "/d/chores/.beads", Detail: "0755", Fix: "chmod 700 /d/chores/.beads"}
	bridge := healthFinding{Check: checkBridgeSQL, Severity: healthSeverityWarn, Subject: "/l/server.err.log", Detail: "refused"}
	ids := map[string]storeNamespaceFact{"task": {Namespace: "task", BeadsDir: "/d/task/.beads", ProjectID: "p-local"}}
	f := &healthFake{audits: map[string]string{
		"mini0":   healthAuditJSON([]healthFinding{mode, bridge}, ids, ""),
		"mini1":   healthAuditJSON(nil, nil, "Error: failed to open routed store /x"),
		"macbook": healthAuditJSON(nil, nil, ""),
		"slow":    "hang",
		"refuses": "",
	}}
	roster := []fleetMember{{Name: "mini0", SSH: "mini0"}, {Name: "mini1", SSH: "mini1"}, {Name: "macbook", SSH: "macbook"},
		{Name: "slow", SSH: "slow"}, {Name: "refuses", SSH: "refuses"},
		{Name: "m2mini0", SSH: "m2mini0", Unmonitored: true, Reason: unmonitoredDefaultReason}}
	opts := fleetAuditOptions{Live: liveMini0, LiveSource: "test", MainSHA: "aaaaaaaaaaaa",
		LiveChecker: func(context.Context, hostAddr) error { return nil },
		ProjectIDs:  map[string]string{"task": "p-db"}}

	audit := runFleetAudit(context.Background(), roster, f.run, opts, 50*time.Millisecond)
	for _, c := range f.calls {
		if strings.HasPrefix(c, "m2mini0 ") {
			t.Fatalf("an unmonitored machine was contacted: %q", c)
		}
	}
	kinds := map[string][]string{}
	for _, d := range audit.Drift {
		kinds[d.Machine] = append(kinds[d.Machine], d.Kind)
	}
	if got := strings.Join(kinds["mini0"], " "); got != "beads-dir-mode bridge-sql namespace-identity" {
		t.Errorf("mini0 drift = %q", got)
	}
	if len(kinds["m2mini0"]) != 0 || len(kinds["macbook"]) != 0 {
		t.Errorf("unmonitored/clean machines drifted: %v", kinds)
	}
	var slow, unmon fleetHostResult
	for _, h := range audit.Hosts {
		switch h.Name {
		case "slow":
			slow = h
		case "m2mini0":
			unmon = h
		}
	}
	if !slow.TimedOut || !strings.Contains(slow.Error, "timed out after") {
		t.Errorf("slow = %+v", slow)
	}
	if !unmon.Unmonitored || unmon.Error != unmonitoredDefaultReason {
		t.Errorf("unmonitored = %+v", unmon)
	}

	rep := &fleetReport{Audit: audit, Consistent: []string{`registry store "fable" has no brain_stores row`}}
	h := buildFleetHealth(rep)
	state := map[string]machineHealthView{}
	for _, m := range h.Machines {
		state[m.Name] = m
	}
	want := map[string]string{"mini0": healthUnhealthy, "mini1": healthUnhealthy, "macbook": healthHealthy, "slow": healthUnknown, "refuses": healthUnknown, "m2mini0": healthUnknown}
	for name, s := range want {
		if state[name].State != s {
			t.Errorf("%s state = %s, want %s (%v)", name, state[name].State, s, state[name].Reasons)
		}
	}
	if !state["m2mini0"].Unmonitored || !state["slow"].TimedOut {
		t.Errorf("flags lost: %+v %+v", state["m2mini0"], state["slow"])
	}
	stores := map[string]string{}
	for _, s := range state["mini0"].Stores {
		stores[s.Name] = s.State
	}
	if stores["chores"] != healthDegraded || stores["task"] != healthUnhealthy {
		t.Errorf("mini0 stores = %v", stores)
	}
	if h.State != healthUnhealthy || h.Counts[healthUnhealthy] != 2 || h.Counts[healthUnknown] != 2 || h.Counts["unmonitored"] != 1 || h.Counts[healthHealthy] != 1 {
		t.Errorf("rollup = %s %v", h.State, h.Counts)
	}
	if len(h.Reasons) != 1 || !strings.Contains(h.Reasons[0], "fable") {
		t.Errorf("fleet reasons = %v", h.Reasons)
	}

	var sb strings.Builder
	printFleetHealth(&sb, h)
	printFleetAudit(&sb, audit)
	out := sb.String()
	for _, s := range []string{"HEALTH m2mini0      unknown (unmonitored)", "FLEET HEALTH: UNHEALTHY", "UNMONITORED", "audit timed out"} {
		if !strings.Contains(out, s) {
			t.Errorf("text report misses %q:\n%s", s, out)
		}
	}
}

func TestFleetHealthRollupOfAHealthyFleetIgnoresUnmonitored(t *testing.T) {
	f := &healthFake{audits: map[string]string{"mini0": healthAuditJSON(nil, nil, "")}}
	roster := []fleetMember{{Name: "mini0", SSH: "mini0"}, {Name: "m1studio1", SSH: "m1studio1", Unmonitored: true, Reason: "r"}}
	audit := runFleetAudit(context.Background(), roster, f.run, fleetAuditOptions{Live: liveMini0, MainSHA: "aaaaaaaaaaaa",
		LiveChecker: func(context.Context, hostAddr) error { return nil }}, time.Second)
	if !audit.Clean {
		t.Fatalf("an unmonitored machine must not make the audit dirty: %+v", audit.Drift)
	}
	h := buildFleetHealth(&fleetReport{Audit: audit})
	if h.State != healthHealthy || h.Counts["unmonitored"] != 1 {
		t.Fatalf("rollup = %s %v", h.State, h.Counts)
	}
}

// staticRegistry is a registry source for runFleetDoctor tests.
type staticRegistry struct{ snap storeregistry.Snapshot }

func (s staticRegistry) Snapshot(context.Context) (storeregistry.Snapshot, bool, error) {
	return s.snap, true, nil
}
func (staticRegistry) ProjectID(context.Context, string) (string, error) { return "", nil }
func (staticRegistry) UnifiedDB(context.Context) string                  { return "" }
func (staticRegistry) Report(context.Context, storeregistry.Machine) error {
	return nil
}
func (staticRegistry) Machines(context.Context) ([]storeregistry.Machine, error) { return nil, nil }
func (staticRegistry) ReportChecks(context.Context, string, string, []storeregistry.Check) error {
	return nil
}
func (staticRegistry) Checks(context.Context) ([]storeregistry.Check, error) { return nil, nil }
func (staticRegistry) Role() (string, string)                                { return "direct", "" }

func TestFleetDoctorUnmonitoredAndTimeoutVerdicts(t *testing.T) {
	t.Setenv(envMachine, "doctor-host")
	src := staticRegistry{snap: storeregistry.Snapshot{State: storeregistry.State{Epoch: 22, Digest: "d22"}}}
	verify := `{"machine":"mini0","applied_epoch":22,"applied_digest":"d22","registry_epoch":22,"registry_digest":"d22","missing":{},"poller_installed":true,"poller_loaded":true,"os":"darwin"}`
	f := &healthFake{audits: map[string]string{"mini0": verify, "slow": "hang"}}
	roster := []fleetMember{{Name: "mini0", SSH: "mini0"}, {Name: "slow", SSH: "slow"},
		{Name: "m2mini0", SSH: "m2mini0", Unmonitored: true, Reason: unmonitoredDefaultReason}}
	rep, err := runFleetDoctor(context.Background(), src, nil, roster, nil, f.run, 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]fleetMachineResult{}
	for _, m := range rep.Machines {
		by[m.Name] = m
	}
	if by["m2mini0"].Verdict != verdictUnmonitored || by["mini0"].Verdict != verdictConverged {
		t.Errorf("verdicts = %+v", by)
	}
	if !by["slow"].TimedOut || !strings.Contains(by["slow"].Detail, "timed out after") {
		t.Errorf("slow = %+v", by["slow"])
	}
	if sliceHas(rep.Failing, "m2mini0") || !sliceHas(rep.Failing, "slow") {
		t.Errorf("failing = %v", rep.Failing)
	}
	if !strings.Contains(rep.Summary, "unmonitored, state unknown: m2mini0") {
		t.Errorf("summary hides the unmonitored machine: %q", rep.Summary)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "m2mini0 ") {
			t.Fatalf("contacted an unmonitored machine: %q", c)
		}
	}
	h := buildFleetHealth(rep)
	if h.State != healthUnknown || h.Counts["unmonitored"] != 1 {
		t.Errorf("rollup = %s %v", h.State, h.Counts)
	}
}

func TestRosterUnmonitoredEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fleet.yaml")
	mustWrite(t, path, "machines:\n  - name: mini0\n  - name: m2mini0\n    unmonitored: true\n  - name: m1studio1\n    unmonitored: true\n    reason: its own mate runs the check\norphan_scan:\n  credential: brain-orphan-scan\n  exclude: [\"127.0.0.1:13406\", \"mini1:13316\"]\n", 0o600)
	r, err := loadFleetRoster(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r) != 3 || !r[1].Unmonitored || r[1].Reason != unmonitoredDefaultReason || r[2].Reason != "its own mate runs the check" || r[0].Unmonitored {
		t.Fatalf("roster = %+v", r)
	}
	scan, err := loadFleetOrphanScan(path)
	if err != nil || scan.Credential != "brain-orphan-scan" || len(scan.Exclude) != 2 {
		t.Fatalf("orphan_scan = %+v err=%v", scan, err)
	}
	var names []string
	for _, m := range defaultFleetRoster {
		if m.Unmonitored {
			names = append(names, m.Name)
		}
	}
	if strings.Join(names, " ") != "m2mini0 m1studio1" {
		t.Errorf("default roster unmonitored = %v", names)
	}
}

// ---- the orphan scan's read-only login and exclude list ----

func TestOrphanExcludeNeverDialsKnownStrays(t *testing.T) {
	excl := []hostAddr{{Host: "127.0.0.1", Port: 13406}, {Host: "mini1", Port: 13316}}
	keep, excluded := excludeOrphanTargets([]orphanTarget{
		{Addr: hostAddr{Host: "127.0.0.1", Port: 13406}, Origin: "Dolt server running on mini0"},
		{Addr: hostAddr{Host: "mini1", Port: 13316}, Origin: "Dolt server running on mini1"},
		{Addr: hostAddr{Host: "old", Port: 3307}, Origin: "configured old host", Required: true},
	}, excl)
	if len(keep) != 1 || keep[0].Addr.Host != "old" || len(excluded) != 2 || !excluded[0].Excluded {
		t.Fatalf("keep=%+v excluded=%+v", keep, excluded)
	}

	// End to end: a stray the orchestrating machine reports is excluded, not
	// scanned (Self with no Local audit still goes through the runner).
	audit := strings.Replace(healthAuditJSON(nil, nil, ""), `"pins":[]`, `"pins":[],"local_servers":[{"host":"127.0.0.1","port":13406,"args":"dolt sql-server -P 13406"}],"server_scan":true`, 1)
	f := &healthFake{audits: map[string]string{"mini0": audit}}
	var scanned []string
	var mu sync.Mutex
	scanner := func(_ context.Context, a hostAddr) (map[string]map[string]struct{}, error) {
		mu.Lock()
		defer mu.Unlock()
		scanned = append(scanned, a.String())
		return map[string]map[string]struct{}{}, nil
	}
	rep := runFleetAudit(context.Background(), []fleetMember{{Name: "mini0", SSH: "mini0"}}, f.run, fleetAuditOptions{Live: liveMini0, MainSHA: "aaaaaaaaaaaa",
		Self: "mini0", Scanner: scanner, OrphanExclude: excl, OrphanCredential: "brain-orphan-scan",
		LiveChecker: func(context.Context, hostAddr) error { return nil }}, time.Second)
	for _, s := range scanned {
		if strings.HasSuffix(s, ":13406") {
			t.Fatalf("dialed an excluded server: %v", scanned)
		}
	}
	found := false
	for _, o := range rep.Orphans {
		found = found || (o.Excluded && strings.HasSuffix(o.Server, ":13406"))
	}
	if !found || !rep.Clean {
		t.Fatalf("orphans = %+v drift = %+v", rep.Orphans, rep.Drift)
	}
	var sb strings.Builder
	printFleetAudit(&sb, rep)
	if !strings.Contains(sb.String(), "excluded (known stray server, not dialed)") || !strings.Contains(sb.String(), "[brain-orphan-scan]") {
		t.Errorf("text report:\n%s", sb.String())
	}
}

func TestOrphanLoginReadsASectionAndNeverPrintsValues(t *testing.T) {
	// Values are generated per run so no credential-shaped literal lives in
	// the source.
	value := fmt.Sprintf("v%d", time.Now().UnixNano())
	user := fmt.Sprintf("u%d", time.Now().UnixNano())
	creds := filepath.Join(t.TempDir(), "credentials")
	writeSections := func(sections ...[3]string) {
		var b strings.Builder
		for _, s := range sections {
			fmt.Fprintf(&b, "[%s]\n", s[0])
			if s[1] != "" {
				fmt.Fprintf(&b, "user=%s\n", s[1])
			}
			fmt.Fprintf(&b, "%s=%s\n\n", "password", s[2])
		}
		mustWrite(t, creds, b.String(), 0o600)
	}
	writeSections([3]string{"100.84.99.99:3307", "", "other" + value}, [3]string{"brain-orphan-scan", user, value})
	t.Setenv("BEADS_CREDENTIALS_FILE", creds)

	l, err := orphanLogin("brain-orphan-scan")
	if err != nil || l == nil || l.user != user || l.password != value {
		t.Fatalf("login = %v err = %v", l, err)
	}
	printed := fmt.Sprintf("%v %+v %#v %s", l, l, l, l)
	raw, _ := json.Marshal(l)
	for _, leak := range []string{value, user} {
		if strings.Contains(printed, leak) || strings.Contains(string(raw), leak) {
			t.Fatalf("login leaked a value: %s / %s", printed, raw)
		}
	}

	if _, err := orphanLogin("absent-section"); err == nil || !strings.Contains(err.Error(), "[absent-section]") || strings.Contains(err.Error(), value) {
		t.Fatalf("missing section: %v", err)
	}
	writeSections([3]string{"no-user", "", value})
	if _, err := orphanLogin("no-user"); err == nil || !strings.Contains(err.Error(), "no user=") || strings.Contains(err.Error(), value) {
		t.Fatalf("section without user: %v", err)
	}
	if l, err := orphanLogin(""); l != nil || err != nil {
		t.Fatalf("no section named: %v %v", l, err)
	}
}

// ---- brain -C: the namespace comes from the target, or the command refuses ----

func TestChangeDirNamespace(t *testing.T) {
	data := t.TempDir()
	brainDir := filepath.Join(data, "brain", ".beads")
	mkBeads(t, brainDir, 0o700, "p-brain", "BD_NAME: \"brain\"\n")
	chores := filepath.Join(data, "chores", ".beads")
	mkBeads(t, chores, 0o700, "p-chores", "issue-prefix: \"chores\"\nBD_NAME: \"chores\"\n")
	bare := filepath.Join(data, "bare", ".beads")
	mkBeads(t, bare, 0o700, "p-bare", "issue-prefix: \"bare\"\n")

	// The captain's case: the brain wrapper exports BD_NAME=brain, -C names chores.
	if ns, err := changeDirNamespace(chores, brainDir, "brain"); err != nil || ns != "chores" {
		t.Fatalf("chores: ns=%q err=%v", ns, err)
	}
	// No BD_NAME in the target and the inherited one names another store: refuse.
	_, err := changeDirNamespace(bare, brainDir, "brain")
	if err == nil || !strings.Contains(err.Error(), "BD_NAME=brain") || !strings.Contains(err.Error(), "BD_NAME: <store>") {
		t.Fatalf("bare target under another store's BD_NAME: %v", err)
	}
	// The wrapper's own directory, or no BD_NAME at all: leave it alone.
	if ns, err := changeDirNamespace(bare, bare, "bare"); err != nil || ns != "" {
		t.Fatalf("same dir: ns=%q err=%v", ns, err)
	}
	if ns, err := changeDirNamespace(bare, "", ""); err != nil || ns != "" {
		t.Fatalf("plain bd: ns=%q err=%v", ns, err)
	}
}

func TestApplyChangeDirSelectionSetsAndRestoresBDName(t *testing.T) {
	data := t.TempDir()
	brainDir := filepath.Join(data, "brain", ".beads")
	mkBeads(t, brainDir, 0o700, "p-brain", "BD_NAME: \"brain\"\n")
	choresRoot := filepath.Join(data, "chores")
	mkBeads(t, filepath.Join(choresRoot, ".beads"), 0o700, "p-chores", "BD_NAME: \"chores\"\n")
	t.Setenv("BEADS_DIR", brainDir)
	t.Setenv("BD_NAME", "brain")
	orig := changeDir
	t.Cleanup(func() { changeDir = orig; changeDirEnvSnapshot = nil })

	changeDir = choresRoot
	if err := applyChangeDirSelection(); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("BD_NAME"); got != "chores" {
		t.Errorf("BD_NAME after -C = %q, want chores", got)
	}
	restoreChangeDirSelection()
	if os.Getenv("BD_NAME") != "brain" || os.Getenv("BEADS_DIR") != brainDir {
		t.Errorf("restore: BD_NAME=%q BEADS_DIR=%q", os.Getenv("BD_NAME"), os.Getenv("BEADS_DIR"))
	}
}
