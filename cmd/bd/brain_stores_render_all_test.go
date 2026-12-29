package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Guards a reported bug: 'brain stores render-all' run through the brain
// wrapper, which exports BRAIN_KNOWLEDGE_ROOT=$HOME/data/brain, wrote every
// store's markdown into brain's folder, because each store's 'bd render-all'
// inherited that variable and brainKnowledgeRoot takes it first.
func TestRenderAllStoreEnv_RendersIntoTheStoresOwnFolderUnderTheBrainWrapper(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BD_NAME", "brain")
	t.Setenv("BEADS_DIR", filepath.Join(home, "data", "brain", ".beads"))
	t.Setenv("BRAIN_KNOWLEDGE_ROOT", filepath.Join(home, "data", "brain"))

	env := renderAllStoreEnv(filepath.Join(home, "data", "inbox", ".beads"), "inbox")

	useChildEnv(t, env, "BD_NAME", "BEADS_DIR", "BRAIN_KNOWLEDGE_ROOT")
	if got, want := brainKnowledgeRoot(), filepath.Join(home, "data", "inbox"); got != want {
		t.Fatalf("inbox's render-all renders into %q, want inbox's own folder %q", got, want)
	}
}

// useChildEnv makes names hold, in this process, the values a child started
// with env would see: the last entry for a name wins, as in os/exec, and a name
// env leaves out is unset.
func useChildEnv(t *testing.T, env []string, names ...string) {
	t.Helper()
	for _, name := range names {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		if slices.Contains(names, name) {
			t.Setenv(name, value)
		}
	}
}
