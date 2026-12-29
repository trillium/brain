package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/steveyegge/beads/internal/storeregistry"
	"github.com/steveyegge/beads/internal/storeregistry/regtest"
)

// Source: the captain's ask (BRAI-3) that each machine report its own store-command
// problems to the shared database so a fleet check needs no ssh and no back discovery.

// plistValue returns the string after <key>name</key> in a rendered plist.
func plistValue(t *testing.T, plist, key string) string {
	t.Helper()
	m := regexp.MustCompile(`<key>` + key + `</key>\s*<string>([^<]*)</string>`).FindStringSubmatch(plist)
	if m == nil {
		t.Fatalf("plist has no string key %s:\n%s", key, plist)
	}
	return m[1]
}

func TestHostCheckPlistRunsTheReportHourlyAtLowPriority(t *testing.T) {
	home := "/Users/someone"
	body, err := renderHostCheckPlist(home, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<string>com.brain.host-check</string>",
		"<string>/Users/someone/.local/bin/brain</string>\n    <string>stores</string>\n    <string>verify-host</string>\n    <string>--report</string>\n    <string>--quiet</string>\n    <string>--timeout</string>\n    <string>" + hostCheckTimeout.String() + "</string>",
		"<key>RunAtLoad</key>\n  <true/>",
		"<key>StartInterval</key>\n  <integer>3600</integer>",
		"<key>ProcessType</key>\n  <string>Background</string>",
		"<key>LowPriorityIO</key>\n  <true/>",
		"<key>Nice</key>\n  <integer>10</integer>",
		"<string>/Users/someone/Library/Logs/brain/host-check.log</string>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("host-check plist missing %q:\n%s", want, body)
		}
	}
	// The job runs at background priority; a busy machine held healthy
	// wrappers past the interactive limit, so the job allows longer.
	if hostCheckTimeout <= defaultStoreProbeTimeout {
		t.Errorf("the hourly job's per-command limit %s must exceed the interactive %s", hostCheckTimeout, defaultStoreProbeTimeout)
	}
	sync, _ := renderPollerPlist(home, "", 300)
	if strings.Contains(sync, "<key>Nice</key>") {
		t.Error("the sync poller's plist must stay as it was")
	}
	if _, err := renderHostCheckPlist(home, "brain"); err == nil {
		t.Error("a relative wrapper path must be refused")
	}
	if p, err := exec.LookPath("plutil"); err == nil {
		f := filepath.Join(t.TempDir(), "x.plist")
		mustWrite(t, f, body, 0o644)
		if out, err := exec.Command(p, "-lint", f).CombinedOutput(); err != nil {
			t.Errorf("plutil -lint: %v\n%s", err, out)
		}
	}
}

func TestPollerPrintInstallStatusUninstallCoverTheHostCheck(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	wrapper := filepath.Join(home, "brain")
	mustWrite(t, wrapper, "#!/bin/sh\n", 0o755)
	origLoaded, origSync := hostCheckLoaded, pollerLoaded
	t.Cleanup(func() { hostCheckLoaded, pollerLoaded = origLoaded, origSync })

	printed, err := pollerPrintText(home, wrapper, 300)
	if err != nil || !strings.Contains(printed, "<string>"+pollerLabel+"</string>") || !strings.Contains(printed, "<string>"+hostCheckLabel+"</string>") ||
		!strings.Contains(printed, "<integer>3600</integer>") || !strings.Contains(printed, "<integer>300</integer>") {
		t.Fatalf("print shows both plists, the sync at 300s and the host check at 3600s: %v\n%s", err, printed)
	}

	msg, err := installPoller(wrapper, 300, true, true)
	if err != nil || !strings.Contains(msg, pollerLabel+".plist") || !strings.Contains(msg, hostCheckLabel+".plist") {
		t.Fatalf("a dry run names both launch agents: %q %v", msg, err)
	}
	if _, err := os.Stat(filepath.Join(home, "Library")); err == nil {
		t.Fatal("--dry-run wrote files")
	}

	if _, err := installPoller(wrapper, 300, true, false); err != nil {
		t.Fatal(err)
	}
	if !pollerInstalled() || !hostCheckInstalled() {
		t.Fatal("install must write both launch agents")
	}
	written, _ := os.ReadFile(hostCheckPlistFile())
	if got := plistValue(t, string(written), "Label"); got != hostCheckLabel {
		t.Fatalf("label %q", got)
	}
	if !strings.Contains(string(written), "<string>"+wrapper+"</string>") {
		t.Errorf("the job runs the wrapper it was given:\n%s", written)
	}

	// status is healthy only when both agents are installed and loaded
	pollerLoaded, hostCheckLoaded = func() bool { return true }, func() bool { return true }
	var st bytes.Buffer
	if !printPollerStatus(&st) || !strings.Contains(st.String(), hostCheckLabel+": installed=true loaded=true") {
		t.Fatalf("both installed and loaded must be healthy: %s", st.String())
	}
	hostCheckLoaded = func() bool { return false }
	st.Reset()
	if printPollerStatus(&st) || !strings.Contains(st.String(), hostCheckLabel+": installed=true loaded=false") {
		t.Fatalf("an unloaded host check must make status fail: %s", st.String())
	}
	if err := os.Remove(hostCheckPlistFile()); err != nil {
		t.Fatal(err)
	}
	hostCheckLoaded = func() bool { return true }
	if printPollerStatus(&st) {
		t.Fatal("a missing host check plist must make status fail")
	}
	mustWrite(t, hostCheckPlistFile(), "<plist/>\n", 0o644)

	pollerNoLoad, pollerDryRun = true, false
	brainStoresPollerUninstallCmd.Run(brainStoresPollerUninstallCmd, nil)
	pollerNoLoad = false
	if pollerInstalled() || hostCheckInstalled() {
		t.Fatal("uninstall must remove both launch agents")
	}
}

// The review note of BRAI-8 (finding job-path-under-launchd): the checker job's
// own PATH is one of the PATHs verify-host judges, and launchd's default lists no
// store command.
func TestLaunchdJobPathIsJudgedOnceAndTheRenderedPlistPathPasses(t *testing.T) {
	home, root := scr1153Host(t)
	mustWrite(t, filepath.Join(home, ".local", "bin", ".bd-pin.sh"), pinTextBrain, 0o644)
	jobResult := func(rep verifyHostReport) verifyPathResult {
		for _, p := range rep.Paths {
			if p.Source == "job" {
				return p
			}
		}
		t.Fatalf("no job PATH verdict in %+v", rep.Paths)
		return verifyPathResult{}
	}

	// the PATH the rendered host-check plist gives its job
	plist, err := renderHostCheckPlist(home, "")
	if err != nil {
		t.Fatal(err)
	}
	jobPath := plistValue(t, plist, "PATH")
	if !strings.HasPrefix(jobPath, filepath.Join(home, ".local", "bin")+":") {
		t.Fatalf("the plist's PATH must list ~/.local/bin first: %s", jobPath)
	}
	rep := runVerifyPaths(t, home, root, jobPath, nil)
	if j := jobResult(rep); j.Verdict != "ok" {
		t.Fatalf("the job's own plist PATH must pass: %+v", j)
	}
	if !rep.OK {
		t.Fatalf("a healthy host run by its own launch agent must verify: %v", rep.Failing)
	}

	// a job loaded without a PATH gets launchd's default: one finding, not one per store
	rep = runVerifyPaths(t, home, root, launchdDefaultPath, nil)
	j := jobResult(rep)
	if j.Verdict != "fail" || len(j.Findings) != 1 || !strings.Contains(j.Findings[0], "launchd's default PATH") ||
		strings.Contains(j.Findings[0], "not on this PATH") || !strings.Contains(j.Fixes[0], "brain stores poller install") {
		t.Fatalf("launchd's default PATH must give one finding that names the cause and the fix: %+v", j)
	}
	if rep.OK {
		t.Fatal("verify-host must fail for a job with no usable PATH")
	}
}

func TestVerifyChecksForReportKeepsOneRowPerKeyAndDropsFixesFromPasses(t *testing.T) {
	rep := verifyHostReport{Checks: []verifyCheck{
		{Check: "registry", Status: "ok", Message: "a present"},
		{Check: "registry", Status: "fail", Message: "b missing", Fix: "sync"},
		{Check: "agent-path", Store: "agent-process-1", Status: "fail", Message: "task not on PATH", Fix: "add to PATH"},
		{Check: "agent-path", Store: "agent-process-1", Status: "fail", Message: "idea not on PATH", Fix: "add to PATH"},
		{Check: "wrapper", Store: "task", Status: "ok", Message: "present", Fix: "stale"},
		{Check: "mint-prefix", Store: "task", Status: "fail", Message: strings.Repeat("x", 5000), Fix: "f"},
	}}
	rows := verifyChecksForReport("m2mini0", rep)
	byKey := map[string]storeregistry.Check{}
	for _, r := range rows {
		k := r.Check + ":" + r.Store
		if _, dup := byKey[k]; dup {
			t.Fatalf("duplicate key %s", k)
		}
		byKey[k] = r
		if r.Machine != "m2mini0" {
			t.Errorf("machine %q", r.Machine)
		}
	}
	if r := byKey["registry:"]; r.Status != "fail" || r.Message != "b missing" || r.Fix != "sync" {
		t.Errorf("a failure replaces a pass under one key: %+v", r)
	}
	if r := byKey["agent-path:agent-process-1"]; r.Message != "task not on PATH | idea not on PATH" || r.Fix != "add to PATH" {
		t.Errorf("findings under one key are joined once: %+v", r)
	}
	if r := byKey["wrapper:task"]; r.Status != "ok" || r.Fix != "" {
		t.Errorf("a passing row carries no fix: %+v", r)
	}
	if r := byKey["mint-prefix:task"]; len(r.Message) > maxReportedText {
		t.Errorf("message not clipped: %d", len(r.Message))
	}
}

func TestBuildLineIsTheCompactIdentityThatFitsTheColumn(t *testing.T) {
	defer func(v, bv, b, c, br, l string) {
		Version, BrainVersion, Build, Commit, Branch, Landed = v, bv, b, c, br, l
	}(Version, BrainVersion, Build, Commit, Branch, Landed)
	Version, BrainVersion, Build, Commit, Branch, Landed = "1.3.4", "0.6.0", "release", "d276bd2169abcdef0123456789abcdef01234567", "inf/some-long-working-branch-name", "no"
	// Homebrew's stock bd prints a bare 1.3.4; this identity must tell the brain build apart.
	if got, want := buildLine(), "1.3.4+brain.0.6.0 (release: d276bd2169ab)"; got != want {
		t.Fatalf("buildLine = %q, want %q (no branch, no UNLANDED sentence)", got, want)
	}
	// the line 'bd version' prints is longer than the 64-byte column; the identity is not
	if printed := buildVersionLine(); len(printed) <= 64 || !strings.HasPrefix(printed, "bd version 1.3.4+brain.0.6.0 (release: inf/some-long-working-branch-name@d276bd2169ab)") {
		t.Fatalf("version line %q", printed)
	}
	Build = strings.Repeat("x", 200)
	if got := buildLine(); len(got) > 64 || !strings.HasSuffix(got, "…") {
		t.Fatalf("an over-long identity must be clipped to the column width: %d %q", len(got), got)
	}
	Build, Commit = "dev", ""
	if got, want := buildLine(), "1.3.4+brain.0.6.0 (dev)"; got != want {
		t.Fatalf("buildLine without a commit = %q, want %q", got, want)
	}
}

// capturingSource records what sync reports; everything else is unused.
type capturingSource struct {
	registrySource
	machine storeregistry.Machine
}

func (c *capturingSource) Role() (string, string) { return "direct", "" }
func (c *capturingSource) Report(_ context.Context, m storeregistry.Machine) error {
	c.machine = m
	return nil
}

func TestSyncHeartbeatRecordsTheBuildIdentity(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	src := &capturingSource{}
	reportToDatabase(context.Background(), src, "m2mini0", "direct", &syncReport{}, storeregistry.Snapshot{})
	if src.machine.BdVersion != buildLine() || src.machine.BdVersion == Version || len(src.machine.BdVersion) > 64 {
		t.Fatalf("bd_version %q must be the build identity %q, not the bare %q, and fit the 64-byte column", src.machine.BdVersion, buildLine(), Version)
	}
}

// fleetSource lets the fleet view read from the throwaway database.
func fleetSource(db *sql.DB) registrySource { return dbSource{db: db} }

func TestSelfReportEndToEndThroughTheDatabase(t *testing.T) {
	srv := regtest.New(t)
	ctx := context.Background()
	t.Setenv("HOME", t.TempDir())
	t.Setenv(envRemoteOff, "off")
	orig := registryDBFunc
	registryDBFunc = func() (*sql.DB, error) { return srv.DB, nil }
	t.Cleanup(func() { registryDBFunc = orig })

	// m2mini0 runs a host whose Homebrew bd wins under an agent's PATH.
	home, root := scr1153Host(t)
	t.Setenv(envMachine, "m2mini0")
	agent := []verifyAgentPath{{Agent: "claude", PID: 9, Path: filepath.Join(root, "opt", "homebrew", "bin") + ":/usr/bin:/bin"}}
	broken := runVerifyPaths(t, home, root, filepath.Join(home, ".local", "bin")+":/usr/bin:/bin", agent)
	if broken.OK {
		t.Fatal("fixture host must fail")
	}
	if err := reportVerifyHost(ctx, broken); err != nil {
		t.Fatal(err)
	}
	src := fleetSource(srv.DB)
	// heartbeats: m2mini0 and m1studio1 sync now; m1studio1 never self-reported
	for _, m := range []string{"m2mini0", "m1studio1"} {
		if err := src.Report(ctx, storeregistry.Machine{Machine: m, Role: "direct", AppliedEpoch: 1, AppliedDigest: "d", BdVersion: "1.3.4"}); err != nil {
			t.Fatal(err)
		}
	}

	vs, err := readSelfReports(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]storeregistry.FleetVerdict{}
	for _, v := range vs {
		got[v.Machine] = v
	}
	if got["m2mini0"].Verdict != storeregistry.VerdictFailing || got["m1studio1"].Verdict != storeregistry.VerdictSilent {
		t.Fatalf("verdicts = %+v", got)
	}
	if selfReportsClean(vs) {
		t.Fatal("a failing and a silent machine are drift")
	}
	var out bytes.Buffer
	printSelfReports(&out, vs)
	for _, want := range []string{"m2mini0", "FAILING", "agent-path", "stock bd", "fix:", "m1studio1", "SILENT", "never self-reported", buildLine()} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report missing %q:\n%s", want, out.String())
		}
	}
	rows, _ := storeregistry.ReadChecks(ctx, srv.DB)
	for _, r := range rows {
		if r.Build != buildLine() {
			t.Fatalf("every row carries the checker's own build line: %+v", r)
		}
	}

	// the operator fixes the host; the next hourly report clears the failure
	mustWrite(t, filepath.Join(home, ".local", "bin", ".bd-pin.sh"), pinTextBrain, 0o644)
	healed := runVerifyPaths(t, home, root, filepath.Join(home, ".local", "bin")+":/usr/bin:/bin", nil)
	if !healed.OK {
		t.Fatalf("healed host must verify: %v", healed.Failing)
	}
	if err := reportVerifyHost(ctx, healed); err != nil {
		t.Fatal(err)
	}
	// a retired machine drops out of the verdicts
	if err := storeregistry.RetireMachine(ctx, srv.DB, "m1studio1"); err != nil {
		t.Fatal(err)
	}
	vs, _ = readSelfReports(ctx, src)
	if len(vs) != 1 || vs[0].Machine != "m2mini0" || vs[0].Verdict != storeregistry.VerdictVerified || !selfReportsClean(vs) {
		t.Fatalf("after the fix and the retirement: %+v", vs)
	}
}

// brokenChecksSource reads the registry normally but cannot read the check rows.
type brokenChecksSource struct{ dbSource }

func (brokenChecksSource) Checks(context.Context) ([]storeregistry.Check, error) {
	return nil, errors.New("brain_registry_checks: connection reset")
}

func TestFleetDoctorDoesNotCallUnreadableSelfReportsClean(t *testing.T) {
	f := newFleet(t)
	a := f.addMachine("mini0")
	f.adopt(a)
	rep := fleetDoctorVia(t, brokenChecksSource{dbSource{db: a.db}}, a.db, a)
	if rep.SelfReportsClean {
		t.Fatal("an unreadable self-report table must not count as clean: doctor --fleet would exit 0")
	}
	found := false
	for _, p := range rep.Consistent {
		found = found || strings.Contains(p, "the self-reports are unreadable")
	}
	if !found {
		t.Fatalf("the read error must reach the report even on a machine with its own database connection: %v", rep.Consistent)
	}
}

func TestSyncHeartbeatOfAnUnlandedBuildFitsTheMachinesTable(t *testing.T) {
	f := newFleet(t)
	a := f.addMachine("mini0")
	f.adopt(a)
	defer func(l, br string) { Landed, Branch = l, br }(Landed, Branch)
	Landed, Branch = "no", "inf/a-branch-name-that-is-long-enough-to-matter-for-a-column"
	reportToDatabase(context.Background(), dbSource{db: a.db}, "mini0", "direct", &syncReport{}, storeregistry.Snapshot{})
	ms, err := storeregistry.ReadMachines(context.Background(), a.db)
	if err != nil || len(ms) != 1 || ms[0].BdVersion != buildLine() {
		t.Fatalf("an unlanded build's heartbeat must be written (Dolt refuses a value over the column): %+v %v", ms, err)
	}
}

// hostStdout runs a command's Run and returns what it printed.
func hostStdout(t *testing.T, run func()) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	run()
	_ = w.Close()
	os.Stdout = orig
	var b bytes.Buffer
	_, _ = b.ReadFrom(r)
	return b.String()
}

// A client machine (the MacBook) has no database connection: it reports through
// its relay host and reads every machine's rows back from it.
func TestClientReportsAndReadsSelfChecksThroughItsRelayHost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub")
	}
	f := newFleet(t)
	a := f.addMachine("mini0")
	f.adopt(a)
	ctx := context.Background()
	if rootCtx == nil {
		rootCtx = ctx
		t.Cleanup(func() { rootCtx = nil })
	}

	dir := t.TempDir()
	ssh := filepath.Join(dir, "ssh")
	// The stand-in ssh re-parses the remote command line the way the host's shell
	// would, so the client's quoting is exercised; the payload goes to a file the
	// test then hands to the host's own verb.
	mustWrite(t, ssh, `#!/bin/sh
for cmdline; do :; done
case "$cmdline" in
  *"'registry' 'report-checks'"*)
    eval "set -- $cmdline"
    for payload; do :; done
    printf '%s' "$payload" > "$FAKE_PAYLOAD" ;;
  *"'registry' 'checks'"*) cat "$FAKE_CHECKS" ;;
  *"'registry' 'export'"*) cat "$FAKE_EXPORT" ;;
  *) echo "unexpected: $cmdline" >&2; exit 9 ;;
esac
`, 0o755)
	client := t.TempDir()
	mustWrite(t, filepath.Join(client, ".config/brain/remote.yaml"), "host: me@relay\n", 0o644)
	t.Setenv("HOME", client)
	t.Setenv(envMachine, "macbook")
	t.Setenv(envRemoteSSH, ssh)
	t.Setenv("FAKE_PAYLOAD", filepath.Join(dir, "payload.json"))
	t.Setenv("FAKE_CHECKS", filepath.Join(dir, "checks.json"))
	t.Setenv("FAKE_EXPORT", filepath.Join(dir, "export.json"))
	_ = os.Unsetenv(envRemoteOff)
	src, ok := clientSourceIfConfigured()
	if !ok {
		t.Fatal("remote.yaml makes this machine a client")
	}
	if role, _ := src.Role(); role != "client" {
		t.Fatalf("role %q", role)
	}

	// 1. the client reports a failing check
	rep := verifyHostReport{Checks: []verifyCheck{
		{Check: "agent-path", Store: "agent-process-1", Status: "fail", Message: "task resolves to /opt/homebrew/bin/task", Fix: "put ~/.local/bin first"},
		{Check: "registry", Status: "ok", Message: "stores.yaml present"},
	}}
	if err := reportVerifyHost(ctx, rep); err != nil {
		t.Fatal(err)
	}
	payload, err := os.ReadFile(filepath.Join(dir, "payload.json"))
	if err != nil || !strings.Contains(string(payload), `"machine":"macbook"`) || !strings.Contains(string(payload), buildLine()) {
		t.Fatalf("the relay host must receive the machine, the rows and the checker's build: %v %s", err, payload)
	}

	// 2. the relay host applies it with its own verb, against the database
	a.use()
	registryChecksJSON = string(payload)
	brainStoresRegistryReportChecksCmd.Run(brainStoresRegistryReportChecksCmd, nil)
	if err := storeregistry.ReportMachine(ctx, a.db, storeregistry.Machine{Machine: "macbook", Role: "client", AppliedEpoch: 1, AppliedDigest: "d", BdVersion: buildLine()}, time.Now()); err != nil {
		t.Fatal(err)
	}
	checksOut := hostStdout(t, func() { brainStoresRegistryChecksCmd.Run(brainStoresRegistryChecksCmd, nil) })
	exportOut := hostStdout(t, func() { brainStoresRegistryExportCmd.Run(brainStoresRegistryExportCmd, nil) })
	mustWrite(t, filepath.Join(dir, "checks.json"), checksOut, 0o644)
	mustWrite(t, filepath.Join(dir, "export.json"), exportOut, 0o644)
	if strings.Contains(exportOut, `"checks"`) {
		t.Error("the export every client reads each sync must not carry check rows")
	}

	// 3. the client reads the verdicts back through the relay host
	t.Setenv("HOME", client)
	t.Setenv(envMachine, "macbook")
	vs, err := readSelfReports(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	var mac storeregistry.FleetVerdict
	for _, v := range vs {
		if v.Machine == "macbook" {
			mac = v
		}
	}
	if mac.Verdict != storeregistry.VerdictFailing || len(mac.Failing) != 1 || mac.Failing[0].Fix != "put ~/.local/bin first" ||
		mac.Build != buildLine() || selfReportsClean(vs) {
		t.Fatalf("the client's own failing check must come back through the relay: %+v", vs)
	}
}
