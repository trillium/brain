package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/steveyegge/beads/internal/storeregistry"
)

// verifyHome builds a provisioned fake home: the brain registry, the shared
// registry name as a link to it, and for each store a wrapper plus a beads dir
// whose config.yaml names its prefix.
func verifyHome(t *testing.T, stores map[string]string) string {
	t.Helper()
	home := t.TempDir()
	var reg strings.Builder
	reg.WriteString("stores:\n")
	for name, prefix := range stores {
		beads := filepath.Join(home, "data", name, ".beads")
		if err := os.MkdirAll(beads, 0o755); err != nil {
			t.Fatal(err)
		}
		cfg := "BD_NAME: " + name + "\n"
		if prefix != "" {
			cfg = "issue-prefix: " + prefix + "\n" + cfg
		}
		if err := os.WriteFile(filepath.Join(beads, "config.yaml"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		reg.WriteString("  " + name + ":\n    path: " + beads + "\n")
		writeVerifyWrapper(t, home, name)
	}
	brainPath := filepath.Join(home, storesYamlPath)
	if err := os.MkdirAll(filepath.Dir(brainPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brainPath, []byte(reg.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	linkVerifySharedRegistry(t, home, "../brain/stores.yaml")
	return home
}

// linkVerifySharedRegistry makes the shared registry name a link to target.
func linkVerifySharedRegistry(t *testing.T, home, target string) {
	t.Helper()
	p := filepath.Join(home, sharedStoresYamlPath)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
}

func writeVerifyWrapper(t *testing.T, home, name string) {
	t.Helper()
	dir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// fakeRun answers bd's version and each wrapper's probe. mint maps a wrapper's
// base name to the probe JSON it prints; record collects every call.
func fakeRun(version string, mint map[string]string, calls *[]string) verifyRunner {
	return func(ctx context.Context, name string, args ...string) (string, string, error) {
		*calls = append(*calls, name+" "+strings.Join(args, " "))
		if len(args) > 0 && args[0] == "version" {
			return version, "", nil
		}
		out, ok := mint[filepath.Base(name)]
		if !ok {
			return "", "no probe for " + name, errors.New("exit status 1")
		}
		return out, "", nil
	}
}

const brainVersion = `{"version":"1.3.4","brain":"0.6.0"}`
const stockVersion = `{"version":"1.3.4"}`

func probeJSON(mint, db string) string {
	b, _ := json.Marshal(map[string]any{"store": "x", "mint_prefix": mint, "db_issue_prefix": db})
	return string(b)
}

func probeJSONOwned(mint, db string, owned bool) string {
	b, _ := json.Marshal(map[string]any{"store": "x", "mint_prefix": mint, "db_issue_prefix": db, "owned": owned})
	return string(b)
}

func envelopedProbeJSON(mint, db string) string {
	return envelopedJSON(probeJSON(mint, db))
}

func envelopedJSON(body string) string {
	b, _ := json.Marshal(map[string]any{"schema_version": JSONSchemaVersion, "data": json.RawMessage(body)})
	return string(b)
}

func findCheck(rep verifyHostReport, check, store string) *verifyCheck {
	for i := range rep.Checks {
		if rep.Checks[i].Check == check && rep.Checks[i].Store == store && rep.Checks[i].Status == "fail" {
			return &rep.Checks[i]
		}
	}
	return nil
}

func TestVerifyHostHealthy(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": "task", "ideas": "idea"})
	var calls []string
	rep := verifyHost(context.Background(), home, time.Second, fakeRun(brainVersion, map[string]string{
		"task": probeJSON("task", "lifespan"), "ideas": probeJSON("idea", "lifespan"),
	}, &calls))
	if !rep.OK || len(rep.Failing) != 0 {
		t.Fatalf("healthy host reported failures: %+v", rep.Checks)
	}
	// ideas mints idea-: the expected prefix is config.yaml's, not the name.
	for _, s := range rep.Stores {
		if s.Name == "ideas" && s.ExpectedPrefix != "idea" {
			t.Fatalf("ideas expected prefix = %q, want idea", s.ExpectedPrefix)
		}
		if !s.Probed || s.DBIssuePrefix != "lifespan" {
			t.Fatalf("store %s not probed or db prefix lost: %+v", s.Name, s)
		}
	}
}

func TestVerifyHostAcceptsEnvelopedProbe(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": "task"})
	var calls []string
	rep := verifyHost(context.Background(), home, time.Second, fakeRun(brainVersion, map[string]string{
		"task": envelopedProbeJSON("task", "lifespan"),
	}, &calls))
	if !rep.OK || len(rep.Failing) != 0 {
		t.Fatalf("enveloped probe reported failures: %+v", rep.Checks)
	}
}

func TestVerifyHostAcceptsEnvelopedVersion(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": "task"})
	var calls []string
	rep := verifyHost(context.Background(), home, time.Second, fakeRun(envelopedJSON(brainVersion), map[string]string{
		"task": probeJSON("task", "lifespan"),
	}, &calls))
	if !rep.OK || len(rep.Failing) != 0 {
		t.Fatalf("enveloped version reported failures: %+v", rep.Checks)
	}
}

func TestVerifyHostStockBd(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": "task"})
	var calls []string
	rep := verifyHost(context.Background(), home, time.Second, fakeRun(stockVersion, nil, &calls))
	if rep.OK {
		t.Fatal("a stock bd host verified")
	}
	c := findCheck(rep, verifyCheckBdBuild, "task")
	if c == nil || !strings.Contains(c.Message, "does not run the brain build") || !strings.Contains(c.Message, ".local/bin/task") {
		t.Fatalf("bd-build finding = %+v", c)
	}
	// Stock bd has no probe verb, and a real mint would leave a bead: no wrapper is run.
	for _, call := range calls {
		if strings.Contains(call, "store-prefix") {
			t.Fatalf("probed a wrapper under stock bd: %s", call)
		}
	}
}

func TestVerifyHostProbesWrapperPinnedToBrainBuild(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": "task"})
	var calls []string
	run := func(ctx context.Context, name string, args ...string) (string, string, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if args[0] == "version" {
			if filepath.Base(name) == "task" {
				return brainVersion, "", nil
			}
			return stockVersion, "", nil
		}
		return probeJSON("task", "lifespan"), "", nil
	}

	rep := verifyHost(context.Background(), home, time.Second, run)
	if !rep.OK {
		t.Fatalf("a wrapper pinned to the brain build failed verification: %+v", rep.Checks)
	}
	for _, call := range calls {
		if strings.HasPrefix(call, "bd version") {
			t.Fatalf("verified PATH bd instead of the wrapper: %s", call)
		}
	}
}

func TestVerifyHostMissingRegistry(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": "task"})
	if err := os.Remove(filepath.Join(home, ".config/trillium-stores/stores.yaml")); err != nil {
		t.Fatal(err)
	}
	var calls []string
	rep := verifyHost(context.Background(), home, time.Second, fakeRun(brainVersion, map[string]string{"task": probeJSON("task", "lifespan")}, &calls))
	c := findCheck(rep, verifyCheckRegistry, "")
	if rep.OK || c == nil || !strings.Contains(c.Message, "trillium-stores/stores.yaml is missing") {
		t.Fatalf("registry finding = %+v ok=%v", c, rep.OK)
	}
	// Nothing in brain writes the shared name, so 'brain stores sync' cannot
	// create it; the fix makes the link.
	wantLink := "ln -s ../brain/stores.yaml " + filepath.Join(home, ".config/trillium-stores/stores.yaml")
	if !strings.Contains(c.Fix, wantLink) || strings.Contains(c.Fix, "brain stores sync") {
		t.Fatalf("a missing shared registry name's fix = %q, want the link %q", c.Fix, wantLink)
	}
}

func TestVerifyHostMissingWrapper(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": "task", "robots": "agent"})
	if err := os.Remove(filepath.Join(home, ".local/bin/robots")); err != nil {
		t.Fatal(err)
	}
	// A backup copy of a wrapper is not the wrapper.
	writeVerifyWrapper(t, home, "robots.bak")
	var calls []string
	rep := verifyHost(context.Background(), home, time.Second, fakeRun(brainVersion, map[string]string{"task": probeJSON("task", "lifespan")}, &calls))
	c := findCheck(rep, verifyCheckWrapper, "robots")
	if rep.OK || c == nil || !strings.Contains(c.Message, `store "robots" has no executable wrapper`) {
		t.Fatalf("wrapper finding = %+v ok=%v", c, rep.OK)
	}
	if findCheck(rep, verifyCheckWrapper, "task") != nil {
		t.Fatal("a healthy store was flagged")
	}
}

func TestVerifyHostWrongMintPrefix(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": "task", "robots": "agent"})
	var calls []string
	rep := verifyHost(context.Background(), home, time.Second, fakeRun(brainVersion, map[string]string{
		"task": probeJSON("lifespan", "lifespan"), "robots": probeJSON("agent", "lifespan"),
	}, &calls))
	c := findCheck(rep, verifyCheckMint, "task")
	if rep.OK || c == nil {
		t.Fatalf("a wrong mint prefix verified: %+v", rep.Checks)
	}
	for _, want := range []string{`prefix "lifespan"`, `want "task"`, `database issue_prefix "lifespan"`} {
		if !strings.Contains(c.Message, want) {
			t.Fatalf("mint finding %q lacks %q", c.Message, want)
		}
	}
	if findCheck(rep, verifyCheckMint, "robots") != nil {
		t.Fatal("robots mints agent- and must pass")
	}
	if len(rep.Failing) != 1 || rep.Failing[0] != "mint-prefix:task" {
		t.Fatalf("failing = %v", rep.Failing)
	}
}

func TestVerifyHostRejectsUnownedMintPrefix(t *testing.T) {
	home := verifyHome(t, map[string]string{"robots": "agent"})
	var calls []string
	rep := verifyHost(context.Background(), home, time.Second, fakeRun(brainVersion, map[string]string{
		"robots": probeJSONOwned("agent", "lifespan", false),
	}, &calls))
	c := findCheck(rep, verifyCheckMint, "robots")
	if rep.OK || c == nil || !strings.Contains(c.Message, "unowned prefix") {
		t.Fatalf("an unowned mint prefix verified: %+v", rep.Checks)
	}
}

// A store that only a separate copy at the shared registry name lists is not
// one brain keeps a wrapper for, so it is named by the copy's registry finding
// instead of being judged. On a Mac whose copy went stale, its removed stores
// were reported as missing wrappers, with a fix that never touches the copy.
func TestVerifyHostDoesNotJudgeAStoreOnlyASeparateCopyLists(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": "task"})
	robots := filepath.Join(home, "data", "robots", ".beads")
	if err := os.MkdirAll(robots, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(robots, "config.yaml"), []byte("issue-prefix: agent\nBD_NAME: robots\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeVerifyWrapper(t, home, "robots")
	registry := "stores:\n  task:\n    path: " + filepath.Join(home, "data", "task", ".beads") + "\n  robots:\n    path: " + robots + "\n"
	shared := filepath.Join(home, ".config", "trillium-stores", "stores.yaml")
	if err := os.Remove(shared); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shared, []byte(registry), 0o644); err != nil {
		t.Fatal(err)
	}

	var calls []string
	rep := verifyHost(context.Background(), home, time.Second, fakeRun(brainVersion, map[string]string{
		"task": probeJSON("task", "lifespan"), "robots": probeJSON("lifespan", "lifespan"),
	}, &calls))
	for _, call := range calls {
		if strings.Contains(call, filepath.Join(".local", "bin", "robots")) {
			t.Fatalf("ran the wrapper of a store only the separate copy lists: %s", call)
		}
	}
	c := findCheck(rep, verifyCheckRegistry, "")
	if c == nil || !strings.Contains(c.Message, "it lists robots, which the brain registry does not") {
		t.Fatalf("the separate copy's registry finding must name robots: %+v", rep.Checks)
	}
	if len(rep.Failing) != 1 || rep.Failing[0] != verifyCheckRegistry {
		t.Fatalf("failing = %v, want only the registry", rep.Failing)
	}
}

func TestVerifyHostProbeFailureAndRefusal(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": "task", "robots": "agent"})
	var calls []string
	rep := verifyHost(context.Background(), home, time.Second, fakeRun(brainVersion, map[string]string{
		"robots": `{"error":"unified database refused a storeless mint","db_issue_prefix":"lifespan"}`,
	}, &calls))
	if c := findCheck(rep, verifyCheckMint, "task"); c == nil || !strings.Contains(c.Message, "failed") {
		t.Fatalf("a probe that printed nothing must fail: %+v", c)
	}
	if c := findCheck(rep, verifyCheckMint, "robots"); c == nil || !strings.Contains(c.Message, "refused") {
		t.Fatalf("a refusal must fail: %+v", c)
	}
}

func TestVerifyHostProbesOnlyWithReadOnlyVerb(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": "task"})
	var calls []string
	verifyHost(context.Background(), home, time.Second, fakeRun(brainVersion, map[string]string{"task": probeJSON("task", "lifespan")}, &calls))
	for _, c := range calls {
		if strings.Contains(c, "create") || strings.Contains(c, "delete") || strings.Contains(c, "close") {
			t.Fatalf("the verification ran a mutating command: %s", c)
		}
	}
}

func TestVerifyHostReportRendering(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": "task"})
	var calls []string
	rep := verifyHost(context.Background(), home, time.Second, fakeRun(brainVersion, map[string]string{"task": probeJSON("lifespan", "lifespan")}, &calls))

	var out, errb bytes.Buffer
	writeVerifyHostReport(&out, &errb, rep, true)
	var got verifyHostReport
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("--json output is not JSON: %v\n%s", err, out.String())
	}
	if got.OK || len(got.Failing) != 1 || errb.Len() != 0 {
		t.Fatalf("json report = %+v stderr=%q", got, errb.String())
	}

	out.Reset()
	errb.Reset()
	writeVerifyHostReport(&out, &errb, rep, false)
	text := errb.String()
	if !strings.Contains(text, "FAIL  mint-prefix") || !strings.Contains(text, "FAILING CHECKS: mint-prefix:task") || !strings.Contains(text, "fix:") {
		t.Fatalf("text report lacks the finding, its fix or the failing line:\n%s", text)
	}
}

// The hourly host-check log is read by its tail: every --quiet run must leave
// one line with its time, bd build and verdict (dotfiles-1251 / DOTF-1272).
func TestVerifyHostStampOneLinePerRun(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": "task"})
	var calls []string
	pass := verifyHost(context.Background(), home, time.Second, fakeRun(brainVersion, map[string]string{"task": probeJSON("task", "lifespan")}, &calls))
	fail := verifyHost(context.Background(), home, time.Second, fakeRun(brainVersion, map[string]string{"task": probeJSON("lifespan", "lifespan")}, &calls))
	at := time.Date(2026, 12, 29, 14, 18, 29, 0, time.UTC)
	build := "1.3.4+brain.0.6.0 (brain: ddc4e1301)"

	var out bytes.Buffer
	writeVerifyHostStamp(&out, at, build, pass)
	want := "2026-12-29T14:18:29Z host-check PASS build=1.3.4+brain.0.6.0 (brain: ddc4e1301)\n"
	if out.String() != want {
		t.Fatalf("pass stamp = %q, want %q", out.String(), want)
	}

	out.Reset()
	writeVerifyHostStamp(&out, at, build, fail)
	want = "2026-12-29T14:18:29Z host-check FAIL mint-prefix:task build=1.3.4+brain.0.6.0 (brain: ddc4e1301)\n"
	if out.String() != want {
		t.Fatalf("fail stamp = %q, want %q", out.String(), want)
	}
}

func TestVerifyExpectedPrefixFallbacks(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) storeEntry {
		d := t.TempDir()
		if body != "" {
			if err := os.WriteFile(filepath.Join(d, "config.yaml"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return storeEntry{Path: d}
	}
	_ = dir
	if got := verifyExpectedPrefix("ideas", write("issue-prefix: idea\nBD_NAME: ideas\n")); got != "idea" {
		t.Fatalf("issue-prefix must win, got %q", got)
	}
	if got := verifyExpectedPrefix("person", write("BD_NAME: persons\n")); got != "persons" {
		t.Fatalf("BD_NAME is the fallback, got %q", got)
	}
	if got := verifyExpectedPrefix("ops", write("")); got != "ops" {
		t.Fatalf("the registry name is the last resort, got %q", got)
	}
}

func TestVerifyHostIsStoreFree(t *testing.T) {
	if !storesCommandCanRunWithoutStore(brainStoresVerifyHostCmd) {
		t.Fatal("verify-host must run with no usable caller store")
	}
	if !registryRideAlongSkipped(brainStoresVerifyHostCmd) {
		t.Fatal("verify-host observes the registry itself and must not ride along a sync")
	}
}

// writeVerifyRegistryCache records the shared registry snapshot a machine last
// applied, the way 'brain stores sync' leaves it, listing names as active stores.
func writeVerifyRegistryCache(t *testing.T, home string, names ...string) {
	t.Helper()
	states := make(map[string]string, len(names))
	for _, n := range names {
		states[n] = storeregistry.StateActive
	}
	writeVerifyRegistryCacheStates(t, home, states)
}

// writeVerifyRegistryCacheStates is writeVerifyRegistryCache with each store's
// state given, so a snapshot can record removed stores.
func writeVerifyRegistryCacheStates(t *testing.T, home string, states map[string]string) {
	t.Helper()
	c := registryCache{Epoch: 36, Digest: "d", At: "2026-12-28T20:14:00Z"}
	for _, n := range sortedKeys(states) {
		c.Entries = append(c.Entries, storeregistry.Entry{Name: n, Kind: storeregistry.KindStore, Store: n, State: states[n],
			RelPath: "data/" + n + "/.beads", WrapperKind: storeregistry.WrapperServer, CreatedEpoch: 1, ChangedEpoch: 1})
	}
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, registryCachePath), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// 'brain stores create bhpilot --local-only --no-wrapper' registered a store
// that a hand-written command drives; verify-host failed it, every hour, for
// having no wrapper.
func TestVerifyHostPassesALocalOnlyStoreWithNoWrapper(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": "task", "bhpilot": "bhpilot"})
	if err := os.Remove(filepath.Join(home, ".local/bin/bhpilot")); err != nil {
		t.Fatal(err)
	}
	run := func() verifyHostReport {
		var calls []string
		return verifyHost(context.Background(), home, time.Second, fakeRun(brainVersion, map[string]string{"task": probeJSON("task", "lifespan")}, &calls))
	}

	writeVerifyRegistryCache(t, home, "task")
	if rep := run(); !rep.OK {
		t.Fatalf("a local-only store with no wrapper must pass: %+v", rep.Failing)
	}

	// The same missing wrapper is a fault for a store the shared registry
	// lists, since every machine generates that one.
	writeVerifyRegistryCache(t, home, "task", "bhpilot")
	if c := findCheck(run(), verifyCheckWrapper, "bhpilot"); c == nil {
		t.Fatal("a shared store with no wrapper must fail")
	}

	// With no snapshot, a local-only store cannot be told apart.
	if err := os.Remove(filepath.Join(home, registryCachePath)); err != nil {
		t.Fatal(err)
	}
	if c := findCheck(run(), verifyCheckWrapper, "bhpilot"); c == nil {
		t.Fatal("with no registry snapshot a missing wrapper must still fail")
	}
}

// On a machine at a load average near 200, the hourly job's runs of healthy
// wrappers ran past the limit and were reported as "does not run the brain
// build" and "failed: signal: killed".
func TestVerifyHostNamesATimeOutAsATimeOut(t *testing.T) {
	home := verifyHome(t, map[string]string{"task": "task"})
	const limit = 50 * time.Millisecond
	hang := func(verb string) verifyRunner {
		return func(ctx context.Context, name string, args ...string) (string, string, error) {
			if args[0] == verb {
				<-ctx.Done()
				return "", "", errors.New("signal: killed")
			}
			if args[0] == "version" {
				return brainVersion, "", nil
			}
			return probeJSON("task", "lifespan"), "", nil
		}
	}

	rep := verifyHost(context.Background(), home, limit, hang("version"))
	c := findCheck(rep, verifyCheckBdBuild, "task")
	if c == nil || !strings.Contains(c.Message, "within 50ms (timed out)") || strings.Contains(c.Message, "does not run the brain build") {
		t.Fatalf("a version run that ran out of time must be named as a time-out, not a wrong build: %+v", c)
	}
	if !strings.Contains(c.Fix, "rerun") || strings.Contains(c.Fix, "rewrite-wrappers") {
		t.Fatalf("a time-out's fix is a rerun, not a rewrite: %q", c.Fix)
	}

	rep = verifyHost(context.Background(), home, limit, hang("store-prefix"))
	c = findCheck(rep, verifyCheckMint, "task")
	if c == nil || !strings.Contains(c.Message, "did not finish within 50ms (timed out)") {
		t.Fatalf("a mint probe that ran out of time must be named as a time-out: %+v", c)
	}
}
