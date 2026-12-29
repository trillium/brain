package scripts_test

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Intent: the 7 AM first-mate job starts a fix only for a check that is newly
// failing or a Mac that is newly silent, and stays quiet otherwise (BRAI-3
// part firstmate-pass). The views are shaped like real
// 'brain stores doctor --fleet --no-ssh --json' output.
const (
	viewVerified = `{"self_reports":[
	 {"machine":"mini0","verdict":"verified","detail":"144 checks pass","reported_at":"2026-12-29 15:21:51"},
	 {"machine":"omarchy","verdict":"asleep","detail":"no sync and no self-report for 2h0m0s"}]}`
	viewOneFailing = `{"self_reports":[
	 {"machine":"mini0","verdict":"failing","detail":"1 check fails","failing":[
	  {"machine":"mini0","check":"agent-path","store":"task","status":"fail","message":"bd resolves to /opt/homebrew/bin/bd","fix":"brain stores rewrite-wrappers","first_failed_at":"2026-12-29 14:00:00","last_checked_at":"2026-12-29 15:00:00","build":"1.3.4+brain.0.6.0"}]},
	 {"machine":"mini1","verdict":"verified","detail":"144 checks pass"}]}`
	viewFailingAndSilent = `{"self_reports":[
	 {"machine":"mini0","verdict":"failing","failing":[
	  {"machine":"mini0","check":"agent-path","store":"task","status":"fail","message":"bd resolves to /opt/homebrew/bin/bd","fix":"brain stores rewrite-wrappers"}]},
	 {"machine":"mini1","verdict":"silent","detail":"no sync and no self-report for 30h0m0s"}]}`
)

func runPass(t *testing.T, state, view string) (stdout string, code int) {
	t.Helper()
	cmd := exec.Command("python3", "-I", filepath.Join(repoRoot(t), "scripts", "fleet-morning-pass.py"), "--state", state)
	cmd.Stdin = strings.NewReader(view)
	out, err := cmd.Output()
	if ee, ok := err.(*exec.ExitError); ok {
		return string(out), ee.ExitCode()
	} else if err != nil {
		t.Skipf("python3 unavailable: %v", err)
	}
	return string(out), 0
}

func newFindings(t *testing.T, out string) []map[string]any {
	t.Helper()
	var v struct {
		New []map[string]any `json:"new"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("output is not JSON: %q: %v", out, err)
	}
	return v.New
}

func TestFleetMorningPassReportsOnlyNewFindings(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state.json")

	if out, code := runPass(t, state, viewVerified); out != "" || code != 0 {
		t.Fatalf("all verified (asleep ignored) must be silent, got %q exit %d", out, code)
	}

	out, _ := runPass(t, state, viewOneFailing)
	got := newFindings(t, out)
	if len(got) != 1 || got[0]["machine"] != "mini0" || got[0]["check"] != "agent-path" || got[0]["store"] != "task" ||
		got[0]["fix"] != "brain stores rewrite-wrappers" {
		t.Fatalf("a newly failing check must carry its fix, got %v", got)
	}

	if out, _ := runPass(t, state, viewOneFailing); out != "" {
		t.Fatalf("the same failure the next morning is not new, got %q", out)
	}

	out, _ = runPass(t, state, viewFailingAndSilent)
	got = newFindings(t, out)
	if len(got) != 1 || got[0]["machine"] != "mini1" || got[0]["check"] != "silent" {
		t.Fatalf("only the newly silent Mac is new, got %v", got)
	}

	if out, _ := runPass(t, state, viewVerified); out != "" {
		t.Fatalf("a cleared fleet is silent, got %q", out)
	}
	out, _ = runPass(t, state, viewOneFailing)
	if len(newFindings(t, out)) != 1 {
		t.Fatalf("a failure that cleared and returned is new again, got %q", out)
	}
}

func TestFleetMorningPassRejectsOtherInput(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state.json")
	if _, code := runPass(t, state, `{"error":"cannot read the registry"}`); code != 2 {
		t.Fatalf("input without self_reports must exit 2, got %d", code)
	}
}
