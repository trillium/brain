package main

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/steveyegge/beads/internal/storeregistry"
)

// These tests reproduce a past incident: an agent started with Homebrew's bin first
// ran stock bd behind every generated wrapper while the checker, whose own
// PATH listed ~/.local/bin first, reported the host healthy.

const (
	pinGuard     = "_bd_got=$(\"$BD_BIN\" --version 2>/dev/null | sed -n '1s/^bd version //p')\nif [ \"$_bd_got\" != \"$BD_WANT\" ]; then echo \"bead: bd is '$_bd_got', wanted '$BD_WANT'\" >&2; exit 78; fi\nunset _bd_got\n"
	pinTextBrain = "BD_BIN=\"$HOME/.local/bin/bd\"\nBD_WANT='1.3.4 (d276bd216)'\n" + pinGuard
	homebrewBd   = "#!/bin/sh\ncase \"$1\" in\n  version) echo '{\"version\":\"1.3.4\"}';;\n  --version) echo 'bd version 1.3.4 (Homebrew)';;\n  *) exit 1;;\nesac\n"
	brainBd      = "#!/bin/sh\ncase \"$1\" in\n  version) echo '{\"version\":\"1.3.4\",\"brain\":\"0.6.0\",\"commit\":\"d276bd216\"}';;\n  --version) echo 'bd version 1.3.4 (d276bd216)';;\n  store-prefix) echo '{\"store\":\"task\",\"mint_prefix\":\"task\",\"db_issue_prefix\":\"lifespan\"}';;\n  *) exit 1;;\nesac\n"
)

func writeVerifyExec(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// scr1153Host is a fixture home whose task wrapper is the legacy one 'brain
// stores sync' generated before the exec guard (it runs the PATH's bd), with the brain build at ~/.local/bin/bd and Homebrew's bd
// under root/opt/homebrew/bin.
func scr1153Host(t *testing.T) (home, root string) {
	t.Helper()
	home = verifyHome(t, map[string]string{"task": "task"})
	root = t.TempDir()
	e := storeregistry.Entry{Name: "task", Kind: storeregistry.KindStore, Store: "task", State: storeregistry.StateActive,
		RelPath: "data/task/.beads", WrapperKind: storeregistry.WrapperServer}
	writeTaskWrapper(t, home, e, false)
	writeVerifyExec(t, filepath.Join(home, ".local", "bin", "bd"), brainBd)
	writeVerifyExec(t, filepath.Join(root, "opt", "homebrew", "bin", "bd"), homebrewBd)
	if err := os.MkdirAll(filepath.Join(home, ".config", "brain"), 0o755); err != nil {
		t.Fatal(err)
	}
	hostCfg := "BEADS_DOLT_SERVER_HOST=127.0.0.1\nBEADS_DOLT_SERVER_PORT=3307\n"
	if err := os.WriteFile(filepath.Join(home, ".config", "brain", "store-host.env"), []byte(hostCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return home, root
}

// writeTaskWrapper writes the sync wrapper for e. A legacy wrapper is the one
// builds before the exec guard generated, which still sits on hosts that have
// not rolled out a newer build: it runs ${BD_BIN:-bd}, so the PATH picks the bd.
func writeTaskWrapper(t *testing.T, home string, e storeregistry.Entry, hardened bool) {
	t.Helper()
	body := syncWrapperBody(e, shimEnv{Home: home})
	if !hardened {
		if !strings.Contains(body, wrapperExecBlock) {
			t.Fatal("the generated wrapper no longer ends in wrapperExecBlock")
		}
		body = strings.Replace(body, wrapperExecBlock, "exec \"${BD_BIN:-bd}\" \"$@\"\n", 1)
	}
	if err := writeWrapperFile(filepath.Join(home, ".local", "bin", "task"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func runVerifyPaths(t *testing.T, home, root, checkerPath string, agents []verifyAgentPath) verifyHostReport {
	t.Helper()
	opts := verifyHostOpts{
		EnvRun:     execVerifyEnvRunner,
		BaseEnv:    []string{"LANG=C"},
		JobPath:    checkerPath,
		AgentPaths: func() ([]verifyAgentPath, error) { return agents, nil },
		Root:       root,
	}
	return verifyHostWith(context.Background(), home, 20*time.Second, execVerifyRunner, opts)
}

func pathFinding(rep verifyHostReport, n int) string {
	for _, c := range rep.Checks {
		if c.Check == verifyCheckAgentPath && c.Status == "fail" && strings.Contains(c.Message, "PATH ("+string(rune('0'+n))+")") {
			return c.Message
		}
	}
	return ""
}

func TestVerifyHostFailsWhenHomebrewBdWinsUnderAgentPath(t *testing.T) {
	home, root := scr1153Host(t)
	// The checker's own PATH lists ~/.local/bin first, as when the incident happened.
	rep := runVerifyPaths(t, home, root, filepath.Join(home, ".local", "bin")+":/usr/bin:/bin", nil)
	if rep.OK {
		t.Fatalf("verify-host passed although PATH (1) runs Homebrew's bd: %+v", rep.Checks)
	}
	msg := pathFinding(rep, 1)
	if !strings.Contains(msg, "stock bd") || !strings.Contains(msg, filepath.Join(root, "opt", "homebrew", "bin", "bd")) {
		t.Fatalf("finding for PATH (1) must name the stock bd and the Homebrew file that wins: %q", msg)
	}
	if len(rep.Paths) < 4 || rep.Paths[0].Verdict != "fail" || rep.Paths[1].Verdict != "ok" {
		t.Fatalf("per-PATH results wrong (want PATH 1 fail, PATH 2 ok): %+v", rep.Paths)
	}
}

func TestVerifyHostPassesWithPinTextAndBrainBd(t *testing.T) {
	home, root := scr1153Host(t)
	if err := os.WriteFile(filepath.Join(home, ".local", "bin", ".bd-pin.sh"), []byte(pinTextBrain), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := runVerifyPaths(t, home, root, filepath.Join(home, ".local", "bin")+":/usr/bin:/bin", nil)
	if !rep.OK {
		t.Fatalf("pinned host must pass under every PATH: %+v", rep.Failing)
	}
	for _, p := range rep.Paths {
		if p.Verdict != "ok" || len(p.Wrappers) != 1 || p.Wrappers[0].Version != "1.3.4" {
			t.Fatalf("PATH %d: %+v", p.Number, p)
		}
	}
}

func TestVerifyHostNamesStaleWrapperCopyOnAnAgentPath(t *testing.T) {
	home, root := scr1153Host(t)
	if err := os.WriteFile(filepath.Join(home, ".local", "bin", ".bd-pin.sh"), []byte(pinTextBrain), 0o644); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(home, ".pi", "agent", "bin")
	writeVerifyExec(t, filepath.Join(stale, "task"), "#!/bin/sh\nexec bd \"$@\"\n")
	agentPath := stale + ":" + filepath.Join(home, ".local", "bin") + ":/usr/bin:/bin"
	rep := runVerifyPaths(t, home, root, filepath.Join(home, ".local", "bin")+":/usr/bin:/bin",
		[]verifyAgentPath{{Agent: "pi", PID: 7, Path: agentPath}})
	if rep.OK {
		t.Fatal("a stale wrapper copy that wins on an agent PATH must fail")
	}
	if pathFinding(rep, 1) != "" || pathFinding(rep, 2) != "" {
		t.Fatal("the pinned brain build must pass PATH (1) and (2)")
	}
	var got *verifyPathResult
	for i := range rep.Paths {
		if rep.Paths[i].Source == "agent-process" {
			got = &rep.Paths[i]
		}
	}
	if got == nil || got.Verdict != "fail" || !strings.Contains(strings.Join(got.Findings, "\n"), filepath.Join(stale, "task")) {
		t.Fatalf("agent-process PATH must fail naming %s: %+v", filepath.Join(stale, "task"), got)
	}
	for _, p := range rep.Paths {
		if p.Source != "agent-process" && p.Verdict != "ok" {
			t.Fatalf("the stale copy is on one PATH only; PATH %d failed: %+v", p.Number, p.Findings)
		}
	}
}

func TestVerifyHostNamesRefusalUnderAPath(t *testing.T) {
	home, root := scr1153Host(t)
	if err := os.WriteFile(filepath.Join(home, ".local", "bin", ".bd-pin.sh"), []byte(pinTextBrain), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(home, ".config", "brain", "store-host.env")); err != nil {
		t.Fatal(err)
	}
	rep := runVerifyPaths(t, home, root, filepath.Join(home, ".local", "bin")+":/usr/bin:/bin", nil)
	msg := pathFinding(rep, 2)
	if !strings.Contains(msg, "refused to run (exit 78)") || !strings.Contains(msg, "missing shared store host config") {
		t.Fatalf("an exit 78 refusal must be named: %q", msg)
	}
}

func TestVerifyHostFailsWhenWrapperAnswersOtherThanPin(t *testing.T) {
	home, root := scr1153Host(t)
	pin := "BD_BIN=\"$HOME/.local/bin/bd\"\nBD_WANT='1.3.4 (aaaaaaaaa)'\n" + pinGuard
	if err := os.WriteFile(filepath.Join(home, ".local", "bin", ".bd-pin.sh"), []byte(pin), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := runVerifyPaths(t, home, root, filepath.Join(home, ".local", "bin")+":/usr/bin:/bin", nil)
	// The real pin refuses (exit 78) when the build differs from BD_WANT.
	if msg := pathFinding(rep, 2); !strings.Contains(msg, "exit 78") || !strings.Contains(msg, "wanted '1.3.4 (aaaaaaaaa)'") {
		t.Fatalf("a build that differs from BD_WANT must fail naming the pin's refusal: %q", msg)
	}
}

func TestPathFromEnvironKeepsOnlyPathAndHome(t *testing.T) {
	path, home, ok := pathFromEnviron([]byte("TOKEN=secret\x00PATH=/a:/b\x00HOME=/h\x00"))
	if !ok || path != "/a:/b" || home != "/h" {
		t.Fatalf("path = %q, home = %q, %v", path, home, ok)
	}
}

func TestParseProcArgs2ReadsArgvPathAndHomeOnly(t *testing.T) {
	buf := binary.NativeEndian.AppendUint32(nil, 2)
	buf = append(buf, "/usr/local/bin/node\x00\x00\x00"...)
	buf = append(buf, "node\x00/home/u/.pi/agent/pi.js\x00"...)
	buf = append(buf, "TOKEN=secret\x00PATH=/opt/homebrew/bin:/usr/bin\x00HOME=/home/u\x00"...)
	argv, path, home, ok := parseProcArgs2(buf)
	if !ok || path != "/opt/homebrew/bin:/usr/bin" || home != "/home/u" || len(argv) != 2 || agentNameFromArgv(argv) != "pi" {
		t.Fatalf("argv=%v path=%q home=%q ok=%v name=%q", argv, path, home, ok, agentNameFromArgv(argv))
	}
	if slices.ContainsFunc(argv, func(a string) bool { return strings.Contains(a, "secret") }) {
		t.Fatalf("an environment value leaked into argv: %v", argv)
	}
}

func TestDistinctAgentPathsGroupsAgentsBySharedPath(t *testing.T) {
	g := distinctAgentPaths([]verifyAgentPath{
		{Agent: "claude", PID: 2, Path: "/a"}, {Agent: "codex", PID: 3, Path: "/a"}, {Agent: "pi", PID: 1, Path: "/b"},
	})
	if len(g) != 2 || g[0].Path != "/b" || strings.Join(g[1].Agents, ",") != "claude,codex" {
		t.Fatalf("groups: %+v", g)
	}
}

func TestVerifyHostFindingsCarryTheirOwnFixAndAStableKey(t *testing.T) {
	home, root := scr1153Host(t)
	if err := os.WriteFile(filepath.Join(home, ".local", "bin", ".bd-pin.sh"), []byte(pinTextBrain), 0o644); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(home, ".pi", "agent", "bin")
	writeVerifyExec(t, filepath.Join(stale, "task"), "#!/bin/sh\nexec bd \"$@\"\n")
	agent := []verifyAgentPath{{Agent: "pi", PID: 7, Path: stale + ":/usr/bin:/bin"}, {Agent: "codex", PID: 8, Path: "/usr/bin:/bin"}}
	first := runVerifyPaths(t, home, root, filepath.Join(home, ".local", "bin")+":/usr/bin:/bin", agent)
	agent[0].PID = 4242
	second := runVerifyPaths(t, home, root, filepath.Join(home, ".local", "bin")+":/usr/bin:/bin", agent)
	slices.Sort(first.Failing)
	slices.Sort(second.Failing)
	if strings.Join(first.Failing, " ") != strings.Join(second.Failing, " ") {
		t.Fatalf("failing keys changed with the process id: %v vs %v", first.Failing, second.Failing)
	}
	fixes := map[string]string{}
	for _, c := range first.Checks {
		if c.Status != "fail" {
			continue
		}
		if strings.ContainsAny(c.Check+c.Store, " \t") {
			t.Fatalf("failing key %q has whitespace", c.Check+":"+c.Store)
		}
		fixes[c.Store] = c.Fix
	}
	if _, failed := fixes["usr-local-first"]; failed {
		t.Fatal("the bare PATH runs the pinned wrapper by full path and must pass")
	}
	var missingFix, missingMsg string
	for _, c := range first.Checks {
		if c.Status == "fail" && strings.HasPrefix(c.Store, "agent-process-") && strings.Contains(c.Message, "not on this PATH") {
			missingFix, missingMsg = c.Fix, c.Message
		}
	}
	if missingMsg == "" || !strings.Contains(missingFix, "add ~/.local/bin to the PATH") {
		t.Fatalf("an agent PATH without ~/.local/bin must say the store command is not on it, with the add-to-PATH fix: %q / %q", missingMsg, missingFix)
	}
	var agentFix string
	for _, c := range first.Checks {
		if c.Status == "fail" && strings.Contains(c.Message, "resolves to "+filepath.Join(stale, "task")) {
			agentFix = c.Fix
		}
	}
	if !strings.Contains(agentFix, "remove or rename "+filepath.Join(stale, "task")) {
		t.Fatalf("a stale copy's fix must name the copy: %q", agentFix)
	}
}

func TestVerifyHostComparesBuildToPinWhenThePinHasNoGuard(t *testing.T) {
	home, root := scr1153Host(t)
	// A pin that only names the wanted build: nothing but the checker compares.
	pin := "BD_BIN=\"$HOME/.local/bin/bd\"\nBD_WANT='1.3.4 (aaaaaaaaa)'\n"
	if err := os.WriteFile(filepath.Join(home, ".local", "bin", ".bd-pin.sh"), []byte(pin), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := runVerifyPaths(t, home, root, filepath.Join(home, ".local", "bin")+":/usr/bin:/bin", nil)
	if msg := pathFinding(rep, 2); !strings.Contains(msg, `wants "1.3.4 (aaaaaaaaa)"`) {
		t.Fatalf("the checker must compare the answer with BD_WANT: %q", msg)
	}
}

func TestVerifyHostMissingWrapperIsNotAnAddToPathFix(t *testing.T) {
	home, root := scr1153Host(t)
	if err := os.WriteFile(filepath.Join(home, ".local", "bin", ".bd-pin.sh"), []byte(pinTextBrain), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"task", ".task.sh"} {
		_ = os.Remove(filepath.Join(home, ".local", "bin", f))
	}
	rep := runVerifyPaths(t, home, root, filepath.Join(home, ".local", "bin")+":/usr/bin:/bin", nil)
	found := false
	for _, c := range rep.Checks {
		if c.Check == verifyCheckAgentPath && c.Store == "agent-homebrew" && c.Status == "fail" {
			found = true
			if !strings.Contains(c.Fix, "rewrite-wrappers") || strings.Contains(c.Fix, "add ~/.local/bin") {
				t.Fatalf("a missing wrapper needs the rewrite fix: %q", c.Fix)
			}
		}
	}
	if !found {
		t.Fatal("a missing wrapper must fail under PATH (1)")
	}
}

func TestVerifyHostRunsWrapperByFullPathUnderTheBareSystemPath(t *testing.T) {
	home, root := scr1153Host(t)
	// No pin: the wrapper execs whatever bd the bare PATH finds.
	bare := func() string {
		rep := runVerifyPaths(t, home, root, filepath.Join(home, ".local", "bin")+":/usr/bin:/bin", nil)
		return pathFinding(rep, 3)
	}
	if msg := bare(); !strings.Contains(msg, "did not answer 'version --json'") {
		t.Fatalf("no bd on the bare PATH must fail the wrapper run: %q", msg)
	}
	writeVerifyExec(t, filepath.Join(root, "usr", "local", "bin", "bd"), homebrewBd)
	if msg := bare(); !strings.Contains(msg, "stock bd") {
		t.Fatalf("stock bd on the bare PATH must fail: %q", msg)
	}
	writeVerifyExec(t, filepath.Join(root, "usr", "local", "bin", "bd"), brainBd)
	if msg := bare(); msg != "" {
		t.Fatalf("the brain build on the bare PATH must pass: %q", msg)
	}
}

func TestVerifyHostIgnoresStaleWrapperCopyLaterOnThePath(t *testing.T) {
	home, root := scr1153Host(t)
	if err := os.WriteFile(filepath.Join(home, ".local", "bin", ".bd-pin.sh"), []byte(pinTextBrain), 0o644); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(home, ".pi", "agent", "bin")
	writeVerifyExec(t, filepath.Join(stale, "task"), "#!/bin/sh\nexec bd \"$@\"\n")
	later := filepath.Join(home, ".local", "bin") + ":" + stale + ":/usr/bin:/bin"
	rep := runVerifyPaths(t, home, root, filepath.Join(home, ".local", "bin")+":/usr/bin:/bin",
		[]verifyAgentPath{{Agent: "pi", PID: 7, Path: later}})
	if !rep.OK {
		t.Fatalf("a stale copy behind ~/.local/bin never runs and must not fail: %+v", rep.Failing)
	}
}

func TestVerifyHostCurrentWrapperIgnoresHomebrewFirstPath(t *testing.T) {
	home, root := scr1153Host(t)
	e := storeregistry.Entry{Name: "task", Kind: storeregistry.KindStore, Store: "task", State: storeregistry.StateActive,
		RelPath: "data/task/.beads", WrapperKind: storeregistry.WrapperServer}
	writeTaskWrapper(t, home, e, true)
	local := filepath.Join(home, ".local", "bin")
	// No pin: the current wrapper runs ~/.local/bin/bd whatever the PATH lists first.
	if rep := runVerifyPaths(t, home, root, local+":/usr/bin:/bin", nil); !rep.OK {
		t.Fatalf("a current wrapper runs the brain build under every PATH: %+v", rep.Failing)
	}
	// Its own guard refuses a Homebrew build; the finding names the refusal.
	writeVerifyExec(t, filepath.Join(local, "bd"), homebrewBd)
	rep := runVerifyPaths(t, home, root, local+":/usr/bin:/bin", nil)
	if msg := pathFinding(rep, 1); !strings.Contains(msg, "refused to run (exit 78)") || !strings.Contains(msg, "Homebrew bd") {
		t.Fatalf("the refusal must be named: %q", msg)
	}
}

// A link in Homebrew's bin to the generated wrapper (a machine had
// /opt/homebrew/bin/brain -> ~/.local/bin/brain) runs exactly that wrapper. It
// was reported as a shadowing copy under the Homebrew-first PATH.
func TestVerifyHostCountsALinkToTheWrapperAsTheWrapper(t *testing.T) {
	home, root := scr1153Host(t)
	if err := os.WriteFile(filepath.Join(home, ".local", "bin", ".bd-pin.sh"), []byte(pinTextBrain), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "opt", "homebrew", "bin", "task")
	if err := os.Symlink(filepath.Join(home, ".local", "bin", "task"), link); err != nil {
		t.Fatal(err)
	}
	rep := runVerifyPaths(t, home, root, filepath.Join(home, ".local", "bin")+":/usr/bin:/bin", nil)
	if !rep.OK || rep.Paths[0].Verdict != "ok" {
		t.Fatalf("a link to the wrapper must pass PATH (1): %q / %+v", pathFinding(rep, 1), rep.Failing)
	}

	// A copy of the wrapper is not the wrapper, even with the same text.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	writeVerifyExec(t, link, "#!/bin/sh\nexec bd \"$@\"\n")
	rep = runVerifyPaths(t, home, root, filepath.Join(home, ".local", "bin")+":/usr/bin:/bin", nil)
	if msg := pathFinding(rep, 1); !strings.Contains(msg, "resolves to "+link) {
		t.Fatalf("a copy in Homebrew's bin must still fail PATH (1) naming it: %q", msg)
	}
}

// A sealed evaluation run started pi with its own HOME and a PATH without
// ~/.local/bin; its PATH was judged as if it were an agent of this user.
func TestVerifyHostSkipsAnAgentWithItsOwnHome(t *testing.T) {
	home, root := scr1153Host(t)
	if err := os.WriteFile(filepath.Join(home, ".local", "bin", ".bd-pin.sh"), []byte(pinTextBrain), 0o644); err != nil {
		t.Fatal(err)
	}
	sealedHome := filepath.Join(t.TempDir(), "run", "home")
	sealedPath := filepath.Join(root, "opt", "homebrew", "bin") + ":/usr/bin:/bin:/usr/sbin:/sbin"
	agentPaths := func(agentHome string) *verifyPathResult {
		rep := runVerifyPaths(t, home, root, filepath.Join(home, ".local", "bin")+":/usr/bin:/bin",
			[]verifyAgentPath{{Agent: "pi", PID: 9956, Path: sealedPath, Home: agentHome}})
		for i := range rep.Paths {
			if rep.Paths[i].Source == "agent-process" {
				return &rep.Paths[i]
			}
		}
		t.Fatal("the agent's PATH is missing from the report")
		return nil
	}
	got := agentPaths(sealedHome)
	if got.Verdict != "skipped" || len(got.Findings) != 0 || !strings.Contains(got.Note, "HOME="+sealedHome) {
		t.Fatalf("an agent with its own HOME must be listed as skipped, naming that HOME: %+v", got)
	}
	got = agentPaths(home)
	if got.Verdict != "fail" || !strings.Contains(strings.Join(got.Findings, "\n"), `store command "task" is not on this PATH`) {
		t.Fatalf("the same PATH under this user's HOME must still fail: %+v", got)
	}
}

// inboxWrapperHandWritten is the store identity block of a hand-written inbox
// wrapper on a fleet Mac: it sets BEADS_DIR, BD_NAME and BRAIN_KNOWLEDGE_ROOT
// only when unset, so a caller's values win ("pre-set env wins").
const inboxWrapperHandWritten = `#!/bin/sh
if [ -z "${BEADS_DIR+x}" ]; then
  BEADS_DIR="$HOME/data/inbox/.beads"
fi
export BEADS_DIR
if [ -z "${BD_NAME+x}" ]; then BD_NAME="inbox"; fi
export BD_NAME
if [ -z "${BRAIN_KNOWLEDGE_ROOT+x}" ]; then BRAIN_KNOWLEDGE_ROOT="${BEADS_DIR%/*}"; fi
export BRAIN_KNOWLEDGE_ROOT
exec "$HOME/.local/bin/bd" "$@"
`

// Run through the brain wrapper, verify-host reported inbox minting under
// prefix brain, because the inbox wrapper kept the BD_NAME and BEADS_DIR the
// checker inherited. Every store command it runs must start without them.
func TestVerifyHostProbesStoresWithoutTheCheckersStoreIdentity(t *testing.T) {
	home := verifyHome(t, map[string]string{"inbox": ""})
	local := filepath.Join(home, ".local", "bin")
	writeVerifyExec(t, filepath.Join(local, "inbox"), inboxWrapperHandWritten)
	// Like bd, this one mints under the store BD_NAME names; it logs the
	// identity and LANG each run received.
	writeVerifyExec(t, filepath.Join(local, "bd"), "#!/bin/sh\n"+
		"echo \"$BD_NAME|$BEADS_DIR|$LANG\" >> \"$HOME/seen-env\"\n"+
		"case \"$1\" in\n"+
		"  version) echo '{\"version\":\"1.3.4\",\"brain\":\"0.6.0\",\"commit\":\"07bd06837\"}';;\n"+
		"  --version) echo 'bd version 1.3.4 (07bd06837)';;\n"+
		"  store-prefix) echo \"{\\\"store\\\":\\\"$BD_NAME\\\",\\\"mint_prefix\\\":\\\"$BD_NAME\\\",\\\"db_issue_prefix\\\":\\\"lifespan\\\"}\";;\n"+
		"  *) exit 1;;\n"+
		"esac\n")
	opts := verifyHostOpts{
		EnvRun: execVerifyEnvRunner,
		// What ~/.local/bin/brain exports before it runs 'stores verify-host'.
		BaseEnv:    []string{"LANG=C", "BD_NAME=brain", "BEADS_DIR=" + filepath.Join(home, "data", "brain", ".beads")},
		JobPath:    local + ":/usr/bin:/bin",
		AgentPaths: func() ([]verifyAgentPath, error) { return nil, nil },
		Root:       t.TempDir(),
	}
	rep := verifyHostWith(context.Background(), home, 20*time.Second, execVerifyRunner, opts)

	if len(rep.Stores) != 1 || !rep.Stores[0].Probed || rep.Stores[0].MintPrefix != "inbox" {
		t.Fatalf("inbox must mint under inbox: %+v", rep.Stores)
	}
	if !rep.OK {
		t.Fatalf("the host must verify: %+v", rep.Failing)
	}
	seen, err := os.ReadFile(filepath.Join(home, "seen-env"))
	if err != nil {
		t.Fatal(err)
	}
	want := "inbox|" + filepath.Join(home, "data", "inbox", ".beads") + "|C"
	for i, line := range strings.Split(strings.TrimSpace(string(seen)), "\n") {
		if line != want {
			t.Fatalf("run %d saw %q, want %q", i+1, line, want)
		}
	}
}
