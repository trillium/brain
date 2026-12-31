package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/steveyegge/beads/internal/storeregistry"
)

func TestOffHostWrapperExportsNoExfil(t *testing.T) {
	e := storeregistry.New("task")
	off := syncWrapperBody(e, shimEnv{Home: "/home/u", OffHost: true})
	if !strings.Contains(off, "export BRAIN_NO_EXFIL=1\n") {
		t.Errorf("an off-host wrapper must not render markdown:\n%s", off)
	}
	on := syncWrapperBody(e, shimEnv{Home: "/home/u"})
	if strings.Contains(on, "BRAIN_NO_EXFIL") {
		t.Errorf("the host's own wrapper keeps rendering markdown:\n%s", on)
	}
	emb := syncWrapperBody(storeregistry.Entry{Name: "emb", Kind: storeregistry.KindStore, Store: "emb",
		State: storeregistry.StateActive, RelPath: "data/emb/.beads", WrapperKind: storeregistry.WrapperEmbedded},
		shimEnv{Home: "/home/u", OffHost: true})
	if strings.Contains(emb, "BRAIN_NO_EXFIL") {
		t.Errorf("an embedded store is local data, not a client of the host:\n%s", emb)
	}
	if off == on {
		t.Error("moving between host and client must rewrite the wrapper")
	}
	// Behaviour, not just text: the exported variable reaches the command.
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "bd"), "#!/bin/sh\necho \"exfil-off=${BRAIN_NO_EXFIL:-unset}\"\n", 0o755)
	wrapper := filepath.Join(dir, "task")
	mustWrite(t, wrapper, off, 0o755)
	cmd := exec.Command(wrapper)
	cmd.Env = []string{"HOME=" + dir, "PATH=/usr/bin:/bin", "BD_BIN=" + filepath.Join(dir, "bd"),
		"BEADS_DOLT_SERVER_HOST=127.0.0.1", "BEADS_DOLT_SERVER_PORT=3307"}
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "exfil-off=1" {
		t.Errorf("wrapper run: %q %v", out, err)
	}
}

func TestEffectiveStoreHostAndLocality(t *testing.T) {
	home := t.TempDir()
	if got := effectiveStoreHost(home, "10.0.0.5"); got != "10.0.0.5" {
		t.Errorf("without store-host.env the environment decides, got %q", got)
	}
	mustWrite(t, filepath.Join(home, ".config", "brain", "store-host.env"),
		"# comment\nexport BEADS_DOLT_SERVER_HOST=100.84.99.99\nexport BEADS_DOLT_SERVER_PORT=3307\nexport BEADS_DOLT_SERVER_USER=brain_app\n", 0o644)
	if got := effectiveStoreHost(home, ""); got != "100.84.99.99" {
		t.Errorf("without an env value store-host.env decides, got %q", got)
	}
	if got := effectiveStoreHost(home, "127.0.0.1"); got != "127.0.0.1" {
		t.Errorf("an env value wins over store-host.env, as in the wrapper, got %q", got)
	}
	for _, h := range []string{"", "127.0.0.1", "localhost", "::1", "127.0.0.2"} {
		if !hostIsLocal(h) {
			t.Errorf("hostIsLocal(%q) = false", h)
		}
	}
	if hostIsLocal("192.0.2.1") {
		t.Error("a TEST-NET address is not this machine")
	}
}

func TestPollerPlistStillHasItsArguments(t *testing.T) {
	body, err := renderPollerPlist("/Users/someone", "", 300)
	if err != nil {
		t.Fatal(err)
	}
	want := "<string>/Users/someone/.local/bin/brain</string>\n    <string>stores</string>\n    <string>sync</string>\n    <string>--quiet</string>\n    <string>--trigger</string>\n    <string>timer</string>\n  </array>"
	if !strings.Contains(body, want) {
		t.Errorf("poller arguments changed:\n%s", body)
	}
}

func TestRenderJobPlist(t *testing.T) {
	body, err := renderJobPlist("/Users/someone", "", 300)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<string>com.brain.host-render</string>",
		"<string>/Users/someone/.local/bin/brain</string>\n    <string>host</string>\n    <string>render</string>\n    <string>--quiet</string>\n  </array>",
		"<key>StartInterval</key>\n  <integer>300</integer>",
		"/Users/someone/Library/Logs/brain/host-render.log",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("plist missing %q:\n%s", want, body)
		}
	}
	if p, err := exec.LookPath("plutil"); err == nil {
		f := filepath.Join(t.TempDir(), "x.plist")
		mustWrite(t, f, body, 0o644)
		if out, err := exec.Command(p, "-lint", f).CombinedOutput(); err != nil {
			t.Errorf("plutil -lint: %v\n%s", err, out)
		}
	}
	if _, err := renderJobPlist("/Users/someone", "", 30); err == nil {
		t.Error("an interval under a minute must be refused")
	}
	t.Setenv("HOME", t.TempDir())
	if _, err := os.Stat(renderJobPlistFile()); err == nil {
		t.Error("nothing in the build or the tests installs the render job")
	}
}

func TestRenderStoresViaWrappersContinuesPastFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, ".local", "bin")
	mustWrite(t, filepath.Join(bin, "good"), "#!/bin/sh\n[ \"$1\" = render-all ] || exit 9\necho rendered >> \"$HOME/good.log\"\n", 0o755)
	mustWrite(t, filepath.Join(bin, "bad"), "#!/bin/sh\necho boom >&2\nexit 3\n", 0o755)
	mustWrite(t, filepath.Join(bin, "after"), "#!/bin/sh\necho rendered >> \"$HOME/after.log\"\n", 0o755)

	res := renderStoresViaWrappers(context.Background(), home, []string{"good", "bad", "missing", "after"}, 10*time.Second)
	ok := map[string]bool{}
	for _, r := range res {
		ok[r.Store] = r.OK
		if !r.OK && r.Error == "" {
			t.Errorf("%s failed without saying why", r.Store)
		}
	}
	if !ok["good"] || ok["bad"] || ok["missing"] || !ok["after"] {
		t.Errorf("results: %+v", res)
	}
	if !strings.Contains(res[1].Error, "boom") {
		t.Errorf("the wrapper's own message should surface: %q", res[1].Error)
	}
	if _, err := os.Stat(filepath.Join(home, "after.log")); err != nil {
		t.Error("a failing store must not stop the stores after it")
	}
}

func TestHostRenderRefusesOnAClient(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	mustWrite(t, filepath.Join(home, ".config", "brain", "store-host.env"),
		"export BEADS_DOLT_SERVER_HOST=192.0.2.1\n", 0o644)
	err := brainHostRenderCmd.RunE(brainHostRenderCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "the host renders the markdown") {
		t.Errorf("a client must not render: %v", err)
	}
}

// directStubSource is a direct-role registry source that needs no database.
type directStubSource struct{ registrySource }

func (directStubSource) Role() (string, string)           { return "direct", "" }
func (directStubSource) UnifiedDB(context.Context) string { return "" }

func TestNewShimEnvMarksAMachineOffHostByItsStoreHost(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("BEADS_DOLT_SERVER_HOST", "")
	if env := newShimEnv(context.Background(), directStubSource{}, "m"); env.OffHost {
		t.Error("no store-host.env: the Dolt server is local")
	}
	mustWrite(t, filepath.Join(home, ".config", "brain", "store-host.env"),
		"export BEADS_DOLT_SERVER_HOST=192.0.2.1\n", 0o644)
	if env := newShimEnv(context.Background(), directStubSource{}, "m"); !env.OffHost {
		t.Error("store-host.env names another machine: this machine is off-host")
	}
}

func TestRenderStoresViaWrappersRendersASharedRootOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, ".local", "bin")
	body := func(root string) string {
		return "#!/bin/sh\nexport BRAIN_KNOWLEDGE_ROOT=\"" + root + "\"\necho x >> \"$HOME/$(basename \"$0\").runs\"\n"
	}
	mustWrite(t, filepath.Join(bin, "brain"), body("$HOME/data/brain"), 0o755)
	mustWrite(t, filepath.Join(bin, "inbox"), body("$HOME/data/brain"), 0o755)
	mustWrite(t, filepath.Join(bin, "task"), body("$HOME/data/task"), 0o755)

	res := renderStoresViaWrappers(context.Background(), home, []string{"brain", "inbox", "task"}, 10*time.Second)
	for _, r := range res {
		if !r.OK {
			t.Errorf("%s: %s", r.Store, r.Error)
		}
	}
	if res[1].SharedWith != "brain" || res[0].SharedWith != "" || res[2].SharedWith != "" {
		t.Errorf("inbox should share brain's render and nothing else: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(home, "inbox.runs")); err == nil {
		t.Error("a store on an already-rendered root must not run again")
	}
	for _, n := range []string{"brain.runs", "task.runs"} {
		if _, err := os.Stat(filepath.Join(home, n)); err != nil {
			t.Errorf("%s: distinct root must render", n)
		}
	}
}

func TestRenderStoresViaWrappersPartialExfilIsAWarning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, ".local", "bin")
	mustWrite(t, filepath.Join(bin, "partial"),
		"#!/bin/sh\necho 'Exfiltrated 2380 / 2484 beads to /d/entries/ (104 failed)' >&2\nexit 1\n", 0o755)
	mustWrite(t, filepath.Join(bin, "none"),
		"#!/bin/sh\necho 'Exfiltrated 0 / 12 beads to /d/entries/ (12 failed)' >&2\nexit 1\n", 0o755)
	mustWrite(t, filepath.Join(bin, "crash"), "#!/bin/sh\necho 'panic: boom' >&2\nexit 2\n", 0o755)

	res := renderStoresViaWrappers(context.Background(), home, []string{"partial", "none", "crash"}, 10*time.Second)
	if !res[0].OK || !strings.Contains(res[0].Warning, "2380 / 2484") || res[0].Error != "" {
		t.Errorf("partial exfil is a warning, not a failure: %+v", res[0])
	}
	if res[1].OK {
		t.Errorf("zero beads written is a real failure: %+v", res[1])
	}
	if res[2].OK {
		t.Errorf("a crash is a real failure: %+v", res[2])
	}
}

func TestRenderStoresViaWrappersTimeoutStillFailsAStuckStore(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, ".local", "bin")
	mustWrite(t, filepath.Join(bin, "slow"),
		"#!/bin/sh\necho 'Exfiltrated 5 / 9 beads to /d/entries/ (4 failed)' >&2\nexec sleep 30\n", 0o755)
	res := renderStoresViaWrappers(context.Background(), home, []string{"slow"}, 300*time.Millisecond)
	if res[0].OK {
		t.Errorf("a store killed by the timeout is a failure even if it printed a summary: %+v", res[0])
	}
	if hostRenderDefaultTimeout < 15*time.Minute {
		t.Errorf("default timeout %v would kill large stores that are still rendering", hostRenderDefaultTimeout)
	}
	if f := brainHostRenderCmd.Flags().Lookup("timeout"); f == nil || f.DefValue != hostRenderDefaultTimeout.String() {
		t.Error("--timeout must default to hostRenderDefaultTimeout")
	}
}

// Run through the brain wrapper (the render job runs ~/.local/bin/brain host
// render), 'brain host render' rendered the brain store in inbox's place,
// because the inbox wrapper kept the BD_NAME, BEADS_DIR and
// BRAIN_KNOWLEDGE_ROOT render inherited. Given back only its own BD_NAME and
// BEADS_DIR, it would write inbox's beads into the brain store's markdown.
// Each store's render-all must start with none of the three.
func TestRenderStoresViaWrappers_WrapperRunsWithoutTheCallersStoreIdentity(t *testing.T) {
	home, inbox := callerIdentityHome(t)

	res := renderStoresViaWrappers(context.Background(), home, []string{"inbox"}, 10*time.Second)

	if len(res) != 1 || !res[0].OK {
		t.Fatalf("inbox must render: %+v", res)
	}
	requireOwnStoreIdentity(t, home, inbox, 1)
}
