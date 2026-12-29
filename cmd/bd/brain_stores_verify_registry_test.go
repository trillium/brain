package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/steveyegge/beads/internal/storeregistry"
)

// registryChecks returns every registry check of rep, passing or failing.
func registryChecks(rep verifyHostReport) []verifyCheck {
	var out []verifyCheck
	for _, c := range rep.Checks {
		if c.Check == verifyCheckRegistry {
			out = append(out, c)
		}
	}
	return out
}

func verifyHealthyRun(t *testing.T, home string, stores ...string) verifyHostReport {
	t.Helper()
	mint := map[string]string{}
	for _, s := range stores {
		mint[s] = probeJSON(s, "lifespan")
	}
	var calls []string
	return verifyHost(context.Background(), home, time.Second, fakeRun(brainVersion, mint, &calls))
}

// A Mac's ~/.config/trillium-stores/stores.yaml was a separate two-month-old
// copy that listed two stores the shared registry had removed, with another
// Mac's paths. verify-host reported their wrappers as missing and the copy's
// entries as disagreeing, with fixes ('brain stores rewrite-wrappers', 'brain
// stores sync') that never touch that file. The finding must say the copy is
// stale and how, and its fix must make the file the link it should be.
func TestVerifyHostNamesAStaleSeparateRegistryCopy(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": "", "ability": ""})
	writeVerifyRegistryCacheStates(t, home, map[string]string{
		"task": storeregistry.StateActive, "ability": storeregistry.StateActive,
		"advisor": storeregistry.StateRemoved, "chores": storeregistry.StateRemoved,
	})
	copyPath := filepath.Join(home, ".config", "trillium-stores", "stores.yaml")
	if err := os.Remove(copyPath); err != nil {
		t.Fatal(err)
	}
	stale := "stores:\n" +
		"    advisor:\n        path: /Users/other/data/advisor/.beads\n" +
		"    chores:\n        path: /Users/other/data/chores/.beads\n" +
		"    task:\n        path: /Users/other/data/tasks/.beads\n"
	if err := os.WriteFile(copyPath, []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}

	rep := verifyHealthyRun(t, home, "task", "ability")
	if len(rep.Failing) != 1 || rep.Failing[0] != verifyCheckRegistry {
		t.Fatalf("failing = %v, want only the registry: %+v", rep.Failing, rep.Checks)
	}
	c := findCheck(rep, verifyCheckRegistry, "")
	brainPath := filepath.Join(home, ".config", "brain", "stores.yaml")
	for _, want := range []string{
		copyPath + " is a separate file, not a link to " + brainPath,
		"it lists advisor and chores, which the shared registry removed",
		"it lacks 1 store (ability)",
		"it has another entry for 1 store (task) (task: path /Users/other/data/tasks/.beads here, " + filepath.Join(home, "data", "task", ".beads") + " in the brain registry)",
	} {
		if !strings.Contains(c.Message, want) {
			t.Errorf("finding %q lacks %q", c.Message, want)
		}
	}
	wantFix := "mv " + copyPath + " " + copyPath + ".stale && ln -s ../brain/stores.yaml " + copyPath
	if !strings.Contains(c.Fix, wantFix) {
		t.Errorf("fix = %q, want it to contain %q", c.Fix, wantFix)
	}
	for _, wrong := range []string{"sync", "rewrite-wrappers"} {
		if strings.Contains(c.Fix, wrong) {
			t.Errorf("fix %q names %q, which never writes this file", c.Fix, wrong)
		}
	}
}

// The shared registry name is healthy when it leads to the brain registry: a
// link, a chain of links (home-manager links it to a file in its store, which
// links to the brain registry), or a separate copy that agrees.
func TestVerifyHostPassesTheSharedRegistryNameThatLeadsToTheBrainRegistry(t *testing.T) {
	cases := []struct {
		name string
		set  func(t *testing.T, home string)
		want string
	}{
		{"relative link", func(*testing.T, string) {}, "is a link to"},
		{"chain of links", func(t *testing.T, home string) {
			hop := filepath.Join(home, "hm-files", "hm_stores.yaml")
			if err := os.MkdirAll(filepath.Dir(hop), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(home, ".config", "brain", "stores.yaml"), hop); err != nil {
				t.Fatal(err)
			}
			linkVerifySharedRegistry(t, home, hop)
		}, "is a link to"},
		{"separate copy that agrees", func(t *testing.T, home string) {
			data, err := os.ReadFile(filepath.Join(home, ".config", "brain", "stores.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			copyPath := filepath.Join(home, ".config", "trillium-stores", "stores.yaml")
			if err := os.Remove(copyPath); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(copyPath, append([]byte("# copied by hand\n"), data...), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "a separate copy that agrees with"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := verifyHome(t, map[string]string{"task": ""})
			tc.set(t, home)
			rep := verifyHealthyRun(t, home, "task")
			if !rep.OK {
				t.Fatalf("failing = %v: %+v", rep.Failing, rep.Checks)
			}
			copyPath := filepath.Join(home, ".config", "trillium-stores", "stores.yaml")
			found := false
			for _, c := range registryChecks(rep) {
				if strings.HasPrefix(c.Message, copyPath) && strings.Contains(c.Message, tc.want) {
					found = true
				}
			}
			if !found {
				t.Fatalf("no registry check says %s %q: %+v", copyPath, tc.want, registryChecks(rep))
			}
		})
	}
}

// A link that leads to the brain registry is already the healthy form: when the
// brain registry itself is missing, only that file's own fix applies.
func TestVerifyHostDoesNotRelinkALinkToAMissingBrainRegistry(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": ""})
	brainPath := filepath.Join(home, ".config", "brain", "stores.yaml")
	if err := os.Remove(brainPath); err != nil {
		t.Fatal(err)
	}
	rep := verifyHealthyRun(t, home, "task")
	var fails []verifyCheck
	for _, c := range registryChecks(rep) {
		if c.Status == "fail" {
			fails = append(fails, c)
		}
	}
	if len(fails) != 1 || !strings.HasPrefix(fails[0].Message, brainPath+" is missing") || !strings.Contains(fails[0].Fix, "brain stores sync") {
		t.Fatalf("want one finding, the brain registry missing with its sync fix: %+v", fails)
	}
}
