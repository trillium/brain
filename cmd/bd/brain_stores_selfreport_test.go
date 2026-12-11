package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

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
		"<string>/Users/someone/.local/bin/brain</string>\n    <string>stores</string>\n    <string>verify-host</string>\n    <string>--report</string>\n    <string>--quiet</string>",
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
	origLoaded := hostCheckLoaded
	t.Cleanup(func() { hostCheckLoaded = origLoaded })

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

func TestBuildLineIsTheFullBuildNotTheBareVersion(t *testing.T) {
	line := buildLine()
	if strings.HasPrefix(line, "bd version ") || line == Version || !strings.Contains(line, "(") {
		t.Fatalf("buildLine %q must be the 'bd version' line without its prefix, with the build in parentheses", line)
	}
	if got := strings.TrimPrefix(buildVersionLine(), "bd version "); got != line {
		t.Fatalf("buildLine %q != version line %q", line, got)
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

func TestSyncHeartbeatRecordsTheFullBuildLine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	src := &capturingSource{}
	reportToDatabase(context.Background(), src, "m2mini0", "direct", &syncReport{}, storeregistry.Snapshot{})
	if src.machine.BdVersion != buildLine() || src.machine.BdVersion == Version {
		t.Fatalf("bd_version %q must be the full build line %q, not the bare %q", src.machine.BdVersion, buildLine(), Version)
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
