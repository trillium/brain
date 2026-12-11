package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Intent: BRAI-43 search-sources — each source prints as === name === after
// the store results in brain's row format; failures print one line in their
// section; sources run with no flag.

func writeSourceFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name+".toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSearchSourcesPrintAfterStoreInRowFormat(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BRAIN_SOURCES_DIR", dir)
	writeSourceFile(t, dir, "rows", "run = '''\ncat >/dev/null\ncat <<'J'\n[{\"id\":\"ina-1\",\"title\":\"Dolt plan\",\"status\":\"in_progress\",\"priority\":1},{\"id\":\"ina-2\",\"title\":\"No priority\",\"status\":\"open\"}]\nJ\n'''\n")
	writeSourceFile(t, dir, "empty", "run = 'echo []'\n")
	writeSourceFile(t, dir, "down", "run = 'echo upstream offline >&2; exit 3'\n")
	writeSourceFile(t, dir, "typo", "run = 'true'\nlimt = 2\n")

	sections := startSearchSources(nil, "dolt", "search")() //nolint:staticcheck // nil ctx is the no-root-context case
	out := captureStdout(t, func() error { printSourceSections(sections, true); return nil })

	for _, want := range []string{
		"\n=== rows ===\n",
		"ina-1  P1  Dolt plan\n",
		"ina-2  No priority\n",
		"=== down ===\nsource failed: exited 3: upstream offline\n",
		"=== typo ===\nsource failed: cannot load ",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "=== empty ===") {
		t.Errorf("an empty answer printed a section:\n%s", out)
	}
	if strings.Contains(out, "P0") {
		t.Errorf("a row with no priority printed one:\n%s", out)
	}
}

func TestSearchSourcesAbsentDirRunsNothing(t *testing.T) {
	t.Setenv("BRAIN_SOURCES_DIR", filepath.Join(t.TempDir(), "absent"))
	if got := startSearchSources(nil, "x", "search")(); got != nil { //nolint:staticcheck // nil ctx is the no-root-context case
		t.Fatalf("sections = %+v, want none", got)
	}
}
