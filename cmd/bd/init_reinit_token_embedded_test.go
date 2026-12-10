//go:build cgo

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestEmbeddedInitReinitDestroyTokenNamesWorkspacePrefix covers the process
// boundary the destroy-token defect lived in: non-interactive
// `bd init --reinit-local` compared the token against the raw --prefix flag,
// so without --prefix the documented DESTROY-<issue-prefix> was refused and a
// bare "DESTROY-" passed. The token must name the prefix stored in the
// database being re-initialized, which only a real init over a real database
// shows. The workspace folder is named tokdir and its prefix is tok,
// so a pass cannot come from the folder name.
func TestEmbeddedInitReinitDestroyTokenNamesWorkspacePrefix(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt init tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)

	newWorkspace := func(t *testing.T) string {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "tokdir")
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		initGitRepoAt(t, dir)
		runBDInit(t, bd, dir, "--prefix", "tok", "--skip-hooks", "--skip-agents")
		bdCreate(t, bd, dir, "existing issue")
		return dir
	}
	reinit := func(t *testing.T, dir string, args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command(bd, append([]string{"init", "--reinit-local", "--non-interactive", "--skip-hooks", "--skip-agents"}, args...)...)
		cmd.Dir = dir
		cmd.Env = bdEnv(dir)
		out, err := cmd.CombinedOutput()
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return string(out), exitErr.ExitCode()
		}
		if err != nil {
			t.Fatalf("bd init did not run: %v\n%s", err, out)
		}
		return string(out), 0
	}

	t.Run("bare_token_is_refused", func(t *testing.T) {
		dir := newWorkspace(t)
		out, code := reinit(t, dir, "--destroy-token=DESTROY-")
		if code != ExitDestroyTokenMissing {
			t.Fatalf("bare token: exit %d, want %d\n%s", code, ExitDestroyTokenMissing, out)
		}
	})

	t.Run("workspace_prefix_token_is_accepted_without_prefix_flag", func(t *testing.T) {
		dir := newWorkspace(t)
		out, code := reinit(t, dir, "--destroy-token=DESTROY-tok")
		if code != 0 {
			t.Fatalf("DESTROY-tok: exit %d, want 0\n%s", code, out)
		}
		if !strings.Contains(out, "Destroy token accepted") {
			t.Fatalf("re-init passed without reaching the destroy-token check:\n%s", out)
		}
	})

	// The remote guard runs before init takes its gate and checks the same
	// token, so with --discard-remote both guards must expect DESTROY-tok.
	t.Run("discard_remote_guard_expects_the_same_token", func(t *testing.T) {
		dir := newWorkspace(t)
		bare := filepath.Join(t.TempDir(), "remote.git")
		runGitForBootstrapTest(t, "", "init", "--bare", bare)
		runGitForBootstrapTest(t, dir, "commit", "--allow-empty", "-m", "init")
		runGitForBootstrapTest(t, dir, "remote", "add", "origin", bare)
		runGitForBootstrapTest(t, dir, "push", "origin", "HEAD:refs/heads/main", "HEAD:refs/dolt/data")

		out, code := reinit(t, dir, "--discard-remote", "--destroy-token=DESTROY-tok")
		if code != 0 {
			t.Fatalf("--discard-remote with DESTROY-tok: exit %d, want 0\n%s", code, out)
		}
	})
}
