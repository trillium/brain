//go:build cgo

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// policyRun runs bd and returns combined output and whether it succeeded.
func policyRun(t *testing.T, bd, dir string, stdin string, args ...string) (string, bool) {
	t.Helper()
	cmd := exec.Command(bd, args...)
	cmd.Dir = dir
	cmd.Env = bdEnv(dir)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err == nil
}

func policyMustFail(t *testing.T, bd, dir, stdin string, wantInOutput string, args ...string) {
	t.Helper()
	out, ok := policyRun(t, bd, dir, stdin, args...)
	if ok {
		t.Fatalf("bd %s should have been refused, got:\n%s", strings.Join(args, " "), out)
	}
	if !strings.Contains(out, wantInOutput) {
		t.Fatalf("bd %s refusal should mention %q, got:\n%s", strings.Join(args, " "), wantInOutput, out)
	}
}

func policyMustPass(t *testing.T, bd, dir, stdin string, args ...string) string {
	t.Helper()
	out, ok := policyRun(t, bd, dir, stdin, args...)
	if !ok {
		t.Fatalf("bd %s should have worked, got:\n%s", strings.Join(args, " "), out)
	}
	return out
}

func policyLabels(t *testing.T, bd, dir, id string) []string {
	t.Helper()
	return bdLabelListJSON(t, bd, dir, id)
}

// TestEmbeddedLabelRequirePrefix drives labels.require-prefix through every
// create route and every label-removal route on the real binary.
func TestEmbeddedLabelRequirePrefix(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "lp")

	// An unlabeled bead filed before the rule exists: the legacy case.
	legacy := bdCreate(t, bd, dir, "legacy unlabeled", "-d", "d", "-l", "bug")

	const fix = "--labels project:"

	t.Run("off_by_default", func(t *testing.T) {
		policyMustPass(t, bd, dir, "", "create", "plain bead", "-d", "d")
		policyMustPass(t, bd, dir, "", "q", "plain quick")
	})

	bdConfig(t, bd, dir, "set", "labels.require-prefix", "project:")

	t.Run("create", func(t *testing.T) {
		policyMustFail(t, bd, dir, "", fix, "create", "no label", "-d", "d")
		policyMustFail(t, bd, dir, "", fix, "create", "other label", "-d", "d", "-l", "bug")
		policyMustFail(t, bd, dir, "", fix, "create", "empty name", "-d", "d", "-l", "project:")
		policyMustFail(t, bd, dir, "", fix, "create", "no label dry", "-d", "d", "--dry-run")
		policyMustPass(t, bd, dir, "", "create", "ok", "-d", "d", "-l", "project:brain")
		policyMustPass(t, bd, dir, "", "create", "wisp is exempt", "-d", "d", "--ephemeral")
	})

	t.Run("create_inherits_parent_label", func(t *testing.T) {
		parent := bdCreate(t, bd, dir, "parent", "-d", "d", "-l", "project:brain")
		policyMustPass(t, bd, dir, "", "create", "child", "-d", "d", "--parent", parent.ID)
		policyMustFail(t, bd, dir, "", fix, "create", "child opts out", "-d", "d", "--parent", parent.ID, "--no-inherit-labels")
	})

	t.Run("quick", func(t *testing.T) {
		policyMustFail(t, bd, dir, "", fix, "q", "quick no label")
		policyMustPass(t, bd, dir, "", "q", "quick ok", "-l", "project:brain")
	})

	t.Run("create_file", func(t *testing.T) {
		bad := filepath.Join(dir, "bad.md")
		good := filepath.Join(dir, "good.md")
		if err := os.WriteFile(bad, []byte("## Unlabeled one\n\n### Description\nx\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(good, []byte("## Labeled one\n\n### Description\nx\n\n### Labels\nproject:brain\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		policyMustFail(t, bd, dir, "", fix, "create", "--file", bad)
		policyMustPass(t, bd, dir, "", "create", "--file", good)
	})

	t.Run("create_graph", func(t *testing.T) {
		bad := filepath.Join(dir, "bad-graph.json")
		good := filepath.Join(dir, "good-graph.json")
		if err := os.WriteFile(bad, []byte(`{"nodes":[{"key":"a","title":"graph a","type":"task","labels":["project:brain"]},{"key":"b","title":"graph b","type":"task"}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(good, []byte(`{"nodes":[{"key":"a","title":"graph a","type":"task","labels":["project:brain"]},{"key":"b","title":"graph b","type":"task","labels":["project:brain"]}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		policyMustFail(t, bd, dir, "", fix, "create", "--graph", bad)
		policyMustPass(t, bd, dir, "", "create", "--graph", good)
	})

	t.Run("todo_add", func(t *testing.T) {
		policyMustFail(t, bd, dir, "", "bd create --labels project:", "todo", "add", "a todo")
	})

	t.Run("batch_create", func(t *testing.T) {
		policyMustFail(t, bd, dir, "create task 2 batch made\n", "bd create --labels project:", "batch")
	})

	t.Run("import", func(t *testing.T) {
		bad := filepath.Join(dir, "bad.jsonl")
		line := `{"id":"lp-imp1","title":"imported","status":"open","priority":2,"issue_type":"task"}` + "\n"
		if err := os.WriteFile(bad, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
		policyMustFail(t, bd, dir, "", "lp-imp1", "import", bad)

		good := filepath.Join(dir, "good.jsonl")
		line = `{"id":"lp-imp2","title":"imported","status":"open","priority":2,"issue_type":"task","labels":["project:brain"]}` + "\n"
		if err := os.WriteFile(good, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
		policyMustPass(t, bd, dir, "", "import", good)
	})

	t.Run("label_remove", func(t *testing.T) {
		one := bdCreate(t, bd, dir, "one project", "-d", "d", "-l", "project:a,bug")
		policyMustFail(t, bd, dir, "", "last project label", "label", "remove", one.ID, "project:a")
		if got := policyLabels(t, bd, dir, one.ID); !strings.Contains(strings.Join(got, ","), "project:a") {
			t.Fatalf("refused removal must leave the label in place, got %v", got)
		}
		// Non-project labels stay removable.
		policyMustPass(t, bd, dir, "", "label", "remove", one.ID, "bug")
		// With a second project label the first can go.
		policyMustPass(t, bd, dir, "", "label", "add", one.ID, "project:b")
		policyMustPass(t, bd, dir, "", "label", "remove", one.ID, "project:a")
		policyMustFail(t, bd, dir, "", "last project label", "label", "remove", one.ID, "project:b")
	})

	t.Run("update_labels", func(t *testing.T) {
		u := bdCreate(t, bd, dir, "update me", "-d", "d", "-l", "project:a")
		policyMustFail(t, bd, dir, "", "last project label", "update", u.ID, "--remove-label", "project:a")
		policyMustFail(t, bd, dir, "", "last project label", "update", u.ID, "--set-labels", "bug")
		policyMustFail(t, bd, dir, "", "last project label", "update", u.ID, "--set-labels", "")
		// Swapping in one step is the sanctioned move.
		policyMustPass(t, bd, dir, "", "update", u.ID, "--set-labels", "project:b")
		policyMustPass(t, bd, dir, "", "update", u.ID, "--add-label", "project:c", "--remove-label", "project:b")
	})

	t.Run("legacy_unlabeled_stays_editable", func(t *testing.T) {
		policyMustPass(t, bd, dir, "", "label", "remove", legacy.ID, "bug")
		policyMustPass(t, bd, dir, "", "update", legacy.ID, "--title", "legacy renamed")
	})

	t.Run("rule_can_be_turned_off", func(t *testing.T) {
		bdConfig(t, bd, dir, "set", "labels.require-prefix", "")
		policyMustPass(t, bd, dir, "", "create", "free again", "-d", "d")
	})
}
