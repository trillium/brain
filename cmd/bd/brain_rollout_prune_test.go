package main

// brain rollout's install kept every bd.pre-<sha> copy it ever made beside the
// binary, about 200 MB on each machine for every bd pin change. These tests run
// the real install script through the binary step, against a temporary HOME
// laid out like a fleet Mac (a bd shim that execs bd.real, no pin), and check
// what is left beside the binary.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/steveyegge/beads/internal/storeregistry"
)

// Version strings in the form bd prints, with commits from this repository.
const (
	pruneInstalledVer = "1.3.4+brain.0.6.0 (d94bb63ff)"
	pruneCandidateVer = "1.3.4+brain.0.6.0 (822257d2f)"
)

type pruneMachine struct {
	t       *testing.T
	bin     string // ~/.local/bin
	records *fakeRecords
}

func newPruneMachine(t *testing.T) *pruneMachine {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("BRAIN_REMOTE", "")
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	m := &pruneMachine{t: t, bin: bin, records: &fakeRecords{}}
	m.write("bd", "#!/bin/sh\nexec \"$HOME/.local/bin/bd.real\" \"$@\"\n")
	m.write("bd.real", fakeBdScript(pruneInstalledVer))
	// A binary copied out of the nix store with its times kept has mtime 1, so
	// its bd.pre copy (cp -p) would sort as the oldest by mtime.
	nixTime := time.Unix(1, 0)
	if err := os.Chtimes(filepath.Join(bin, "bd.real"), nixTime, nixTime); err != nil {
		t.Fatal(err)
	}
	return m
}

func (m *pruneMachine) path(name string) string { return filepath.Join(m.bin, name) }

func (m *pruneMachine) write(name, body string) {
	m.t.Helper()
	if err := os.WriteFile(m.path(name), []byte(body), 0o755); err != nil {
		m.t.Fatal(err)
	}
}

// copiesOldestFirst writes the bd.pre-* copies so that each took its name
// after the one before it, as successive installs leave them. A status-change
// time cannot be set, and a file clock coarser than the writes (Linux stamps
// files once a tick) can give two copies the same one, which ls breaks by name;
// chmod restamps a file with the current clock until ls -tc puts it first.
func (m *pruneMachine) copiesOldestFirst(names ...string) {
	m.t.Helper()
	for i, n := range names {
		if _, err := os.Stat(m.path(n)); err != nil {
			m.write(n, fakeBdScript("1.3.4+brain.0.6.0 ("+strings.TrimPrefix(n, "bd.pre-")+")"))
		}
		for i > 0 && !m.listedBefore(n, names[i-1]) {
			if err := os.Chmod(m.path(n), 0o755); err != nil {
				m.t.Fatal(err)
			}
		}
	}
}

func (m *pruneMachine) listedBefore(a, b string) bool {
	m.t.Helper()
	out, err := exec.Command("ls", "-tc", m.bin).Output()
	if err != nil {
		m.t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	return slices.Index(lines, a) < slices.Index(lines, b)
}

func (m *pruneMachine) left() []string {
	m.t.Helper()
	entries, err := os.ReadDir(m.bin)
	if err != nil {
		m.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "bd.p") {
			names = append(names, e.Name())
		}
	}
	return names
}

// rollout runs the install's own steps on this machine: the record, the
// probe, the pin and the binary step, all through the real shell.
func (m *pruneMachine) rollout(apply bool) *rolloutReport {
	m.t.Helper()
	cand := filepath.Join(m.t.TempDir(), "bd-candidate")
	if err := os.WriteFile(cand, []byte(fakeBdScript(pruneCandidateVer)), 0o755); err != nil {
		m.t.Fatal(err)
	}
	r := &rolloutRun{
		Apply:   apply,
		Cand:    &rolloutCandidate{Path: cand, Version: pruneCandidateVer, Size: int64(len(fakeBdScript(pruneCandidateVer)))},
		Exec:    sshRolloutExec{self: "here"},
		Records: m.records,
		Self:    "here",
		Actor:   "rollout:test",
	}
	steps := []rolloutStep{stepRecords(), stepReach(), stepMode(), stepPin(), stepBinary()}
	rep := runRollout(context.Background(), r, roster("here"), steps)
	if len(rep.Failures) > 0 {
		m.t.Fatalf("the rollout failed at %s: %s", rep.Failures[0].Step, rep.Failures[0].Reason)
	}
	return rep
}

// apply runs the rollout with --apply and checks the candidate is installed.
func (m *pruneMachine) apply() *rolloutReport {
	m.t.Helper()
	rep := m.rollout(true)
	if got, _ := os.ReadFile(m.path("bd.real")); string(got) != fakeBdScript(pruneCandidateVer) {
		m.t.Fatal("the candidate is not installed")
	}
	return rep
}

func binaryDetail(rep *rolloutReport) string {
	for _, s := range machineReport(rep, "here").Steps {
		if s.Step == "binary" {
			return s.Detail
		}
	}
	return ""
}

func TestRolloutApply_InstallLeavesTheNewestThreePreCopiesAndTheRollbackOnes(t *testing.T) {
	t.Run("older copies beyond the newest three go, the recorded one stays", func(t *testing.T) {
		m := newPruneMachine(t)
		m.write("bd.post-6e390b926", fakeBdScript("1.3.4+brain.0.6.0 (6e390b926)"))
		m.copiesOldestFirst("bd.pre-6e390b926", "bd.pre-d276bd216", "bd.pre-07bd06837", "bd.pre-ddc4e1301", "bd.pre-789b6e1e2")
		recorded := m.path("bd.pre-6e390b926")
		m.records.rows = map[string]storeregistry.Rollout{"here": {Machine: "here", PreviousBinary: recorded}}

		rep := m.apply()

		// Newest first: the copy of the binary just replaced, then the two newest
		// older copies; the oldest stays because the record names it for rollback.
		want := []string{"bd.post-6e390b926", "bd.pre-6e390b926", "bd.pre-789b6e1e2", "bd.pre-d94bb63ff", "bd.pre-ddc4e1301"}
		if got := m.left(); !slices.Equal(got, want) {
			t.Fatalf("left beside the binary:\n got %v\nwant %v", got, want)
		}
		detail := binaryDetail(rep)
		for _, gone := range []string{"bd.pre-d276bd216", "bd.pre-07bd06837"} {
			if !strings.Contains(detail, m.path(gone)) {
				t.Errorf("the binary step does not say it removed %s: %q", gone, detail)
			}
		}
		if !strings.Contains(detail, "removed 2 older bd.pre-* copies") {
			t.Errorf("the binary step does not count what it removed: %q", detail)
		}
	})

	t.Run("a copy it keeps again as the rollback copy stays however old", func(t *testing.T) {
		m := newPruneMachine(t)
		// The binary was installed before: its copy is already there, the same
		// bytes, so the install keeps that copy instead of making a new one.
		m.write("bd.pre-d94bb63ff", fakeBdScript(pruneInstalledVer))
		m.copiesOldestFirst("bd.pre-d94bb63ff", "bd.pre-d276bd216", "bd.pre-07bd06837", "bd.pre-ddc4e1301", "bd.pre-789b6e1e2")

		rep := m.apply()

		want := []string{"bd.pre-07bd06837", "bd.pre-789b6e1e2", "bd.pre-d94bb63ff", "bd.pre-ddc4e1301"}
		if got := m.left(); !slices.Equal(got, want) {
			t.Fatalf("left beside the binary:\n got %v\nwant %v", got, want)
		}
		if detail := binaryDetail(rep); !strings.Contains(detail, "removed 1 older bd.pre-* copies: "+m.path("bd.pre-d276bd216")) {
			t.Errorf("the binary step does not say what it removed: %q", detail)
		}
	})
}

func TestRolloutPlan_SaysHowManyPreCopiesTheInstallLeaves(t *testing.T) {
	m := newPruneMachine(t)
	m.copiesOldestFirst("bd.pre-6e390b926", "bd.pre-d276bd216", "bd.pre-07bd06837", "bd.pre-ddc4e1301", "bd.pre-789b6e1e2")
	recorded := m.path("bd.pre-6e390b926")
	m.records.rows = map[string]storeregistry.Rollout{"here": {Machine: "here", PreviousBinary: recorded}}

	rep := m.rollout(false)

	want := "; 5 bd.pre-* copies are there now, and the install leaves the newest 3 and the recorded rollback copy " + recorded
	if detail := binaryDetail(rep); !strings.HasSuffix(detail, want) {
		t.Fatalf("the plan's binary line:\n got %q\nwant it to end %q", detail, want)
	}
	if got := len(m.left()); got != 5 {
		t.Fatalf("a plan removed copies: %d of 5 left", got)
	}
}

func TestRolloutApply_ACopyItCannotRemoveLeavesTheInstallInPlace(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("chflags uchg, which stops a file's owner from removing it, is macOS only")
	}
	m := newPruneMachine(t)
	// chflags restamps the file, so the oldest copy is flagged before the
	// newer ones are written.
	stuck := m.path("bd.pre-6e390b926")
	m.write("bd.pre-6e390b926", fakeBdScript("1.3.4+brain.0.6.0 (6e390b926)"))
	if out, err := exec.Command("chflags", "uchg", stuck).CombinedOutput(); err != nil {
		t.Fatalf("chflags: %v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("chflags", "nouchg", stuck).Run() })
	m.copiesOldestFirst("bd.pre-6e390b926", "bd.pre-d276bd216", "bd.pre-07bd06837", "bd.pre-ddc4e1301")

	rep := m.apply()

	detail := binaryDetail(rep)
	if !strings.Contains(detail, "could not remove "+stuck) {
		t.Fatalf("the binary step does not name the copy it could not remove: %q", detail)
	}
	want := []string{"bd.pre-07bd06837", "bd.pre-6e390b926", "bd.pre-d94bb63ff", "bd.pre-ddc4e1301"}
	if got := m.left(); !slices.Equal(got, want) {
		t.Fatalf("left beside the binary:\n got %v\nwant %v", got, want)
	}
}
