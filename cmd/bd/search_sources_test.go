package main

import (
	"encoding/json"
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

func TestSearchSourcesRenderRowsEmptyAndFailures(t *testing.T) {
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

// The documented request (query, limit, store, command) reaches the source:
// the stand-in echoes what it read into a row's title.
func TestSearchSourcesReceiveTheDocumentedRequest(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BRAIN_SOURCES_DIR", dir)
	t.Setenv("BD_NAME", "task")
	writeSourceFile(t, dir, "echo", "limit = 7\nrun = '''\nreq=$(cat)\nesc=$(printf '%s' \"$req\" | sed 's/\"/\\\\\"/g')\nprintf '[{\"id\":\"e-1\",\"title\":\"%s\",\"status\":\"open\"}]' \"$esc\"\n'''\n")

	for _, command := range []string{"search", "search --federated"} {
		sections := startSearchSources(nil, "dolt migration", command)() //nolint:staticcheck // nil ctx is the no-root-context case
		if len(sections) != 1 || sections[0].Error != "" || len(sections[0].Issues) != 1 {
			t.Fatalf("%s: sections = %+v", command, sections)
		}
		var req struct {
			Query   string `json:"query"`
			Limit   int    `json:"limit"`
			Store   string `json:"store"`
			Command string `json:"command"`
		}
		if err := json.Unmarshal([]byte(sections[0].Issues[0].Title), &req); err != nil {
			t.Fatalf("%s: request %q: %v", command, sections[0].Issues[0].Title, err)
		}
		if req.Query != "dolt migration" || req.Limit != 7 || req.Store != "task" || req.Command != command {
			t.Fatalf("%s: request = %+v", command, req)
		}
	}
}

// A search started from inside a hook or source must not start the sources
// again, or a source that runs brain search would spawn itself without end.
func TestSearchSourcesSkippedInsideHook(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BRAIN_SOURCES_DIR", dir)
	writeSourceFile(t, dir, "rows", "run = 'echo \"[]\"'\n")
	t.Setenv("BD_INSIDE_HOOK", "1")
	if got := startSearchSources(nil, "x", "search")(); got != nil { //nolint:staticcheck // nil ctx is the no-root-context case
		t.Fatalf("sections inside a hook = %+v, want none", got)
	}
}

// A source's priority 0 stays in the JSON; the text shows P0 for it too.
func TestSourceRowKeepsPriorityZeroInJSON(t *testing.T) {
	zero := 0
	raw, err := json.Marshal(sourceRow{ID: "a", Title: "t", Status: "open", Priority: &zero})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"priority":0`) {
		t.Fatalf("json = %s", raw)
	}
	none, _ := json.Marshal(sourceRow{ID: "a", Title: "t", Status: "open"})
	if strings.Contains(string(none), "priority") {
		t.Fatalf("a row with no priority carries one: %s", none)
	}
}
