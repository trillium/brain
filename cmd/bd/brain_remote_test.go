package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// fakeSSH writes a stand-in for ssh that behaves like the real one where it
// matters: it skips the options, takes the host, joins the remaining words
// with spaces and hands the result to a shell, so every quoting mistake in the
// client shows up exactly as it would against a real host. A host named
// "unreachable" fails the way ssh does (exit 255). Each call's argv is logged.
func fakeSSH(t *testing.T, dir string) (script, log string) {
	t.Helper()
	log = filepath.Join(dir, "ssh.log")
	script = filepath.Join(dir, "fakessh")
	body := `#!/bin/sh
printf '%s\n' "$*" >> ` + remoteQuote(log) + `
host=
while [ $# -gt 0 ]; do
  case "$1" in
    -o) shift 2 ;;
    -O) shift 2; exit 0 ;;
    -t|-T) shift ;;
    --) shift; break ;;
    *) host=$1; shift ;;
  esac
done
if [ "$host" = unreachable ]; then
  echo "ssh: connect to host unreachable port 22: No route to host" >&2
  exit 255
fi
if [ "$host" = silent ]; then
  exit 255
fi
if [ "$host" = badkey ]; then
  printf 'ControlSocket /tmp/cm-badkey already exists, disabling multiplexing\r\n' >&2
  printf 'Host key verification failed.\r\n' >&2
  exit 255
fi
if [ "$host" = racy ]; then
  printf 'ControlSocket /tmp/cm-racy already exists, disabling multiplexing\r\n' >&2
  printf 'mux_client_request_session: read from master failed: Broken pipe\r\n' >&2
fi
exec sh -c "$*"
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil { //nolint:gosec // test helper
		t.Fatal(err)
	}
	return script, log
}

// remoteEnv points HOME and ssh at a sandbox and returns the host's bin dir.
func remoteEnv(t *testing.T) (home, hostBin string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	script, _ := fakeSSH(t, t.TempDir())
	t.Setenv(envRemoteSSH, script)
	t.Setenv(envRemoteOff, "")
	t.Setenv(envRemoteHost, "")
	t.Setenv(envRemoteStore, "")
	hostBin = filepath.Join(t.TempDir(), "hostbin")
	if err := os.MkdirAll(hostBin, 0o755); err != nil { //nolint:gosec // test dir
		t.Fatal(err)
	}
	return home, hostBin
}

func writeExec(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil { //nolint:gosec // test helper
		t.Fatal(err)
	}
}

func TestRemoteQuoteRoundTrips(t *testing.T) {
	cases := []string{
		"", "plain", "two words", "it's a title", "'", "''", `a"b`, `back\slash`, `\`,
		"$HOME", "`id`", "$(id)", "*", "a;b|c&d", "line1\nline2", "tab\there", "--flag", "-n",
		"ünïcode ✓", "trailing space ", " leading", "a'b'c'd",
	}
	for _, in := range cases {
		out, err := exec.Command("sh", "-c", "printf %s "+remoteQuote(in)).Output() //nolint:gosec // test
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if string(out) != in {
			t.Errorf("remoteQuote(%q) round-trips to %q", in, out)
		}
	}
}

func TestRemoteConfigValidate(t *testing.T) {
	ok := []remoteConfig{
		{Host: "me@macbook.hippo-tilapia.ts.net"},
		{Host: "100.74.138.74"},
		{Host: "mini", BinDir: "~/bin", SSHOptions: []string{"IdentityFile=~/.ssh/brain"}},
		{Host: "me@[fe80::1]"},
	}
	for _, c := range ok {
		if err := c.validate(); err != nil {
			t.Errorf("%+v: unexpected error %v", c, err)
		}
	}
	bad := []remoteConfig{
		{},
		{Host: "-oProxyCommand=evil"},
		{Host: "host name"},
		{Host: "host;rm"},
		{Host: "h", BinDir: `/x"; rm -rf ~; "`},
		{Host: "h", BinDir: "/a b"},
		{Host: "h", SSHOptions: []string{"ProxyCommand=a b"}},
		{Host: "h", SSHOptions: []string{"-oFoo"}},
	}
	for _, c := range bad {
		if err := c.validate(); err == nil {
			t.Errorf("%+v: expected a validation error", c)
		}
	}
	if got := (&remoteConfig{BinDir: "~/bin"}).binDir(); got != "$HOME/bin" {
		t.Errorf("binDir ~ expansion = %q", got)
	}
	if got := (&remoteConfig{}).binDir(); got != defaultRemoteBinDir {
		t.Errorf("default binDir = %q", got)
	}
}

func TestRemoteConfigSaveLoadAndEnvOverride(t *testing.T) {
	remoteEnv(t)
	cfg, err := loadRemoteConfig()
	if err != nil || cfg.Host != "" {
		t.Fatalf("no file should load as empty config, got %+v, %v", cfg, err)
	}
	want := &remoteConfig{Host: "me@host", BinDir: "$HOME/bin", ConnectTimeout: 9, SSHOptions: []string{"Port=2222"}}
	if err := saveRemoteConfig(want); err != nil {
		t.Fatal(err)
	}
	got, err := loadRemoteConfig()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip: got %+v (%v), want %+v", got, err, want)
	}
	t.Setenv(envRemoteHost, "other@host")
	got, _ = loadRemoteConfig()
	if got.Host != "other@host" || got.BinDir != "$HOME/bin" {
		t.Fatalf("env override: %+v", got)
	}
}

func TestSSHArgsMultiplexAndTTY(t *testing.T) {
	remoteEnv(t)
	cfg := &remoteConfig{Host: "me@host"}
	args := strings.Join(cfg.sshArgs(false, "task", []string{"list"}), " ")
	for _, want := range []string{"BatchMode=yes", "ControlMaster=auto", "ControlPersist=10m", "ControlPath=", "ConnectTimeout=5", " -T ", " me@host -- "} {
		if !strings.Contains(args, want) {
			t.Errorf("ssh args missing %q: %s", want, args)
		}
	}
	if strings.Contains(args, " -t ") {
		t.Errorf("non-tty call must not request a tty: %s", args)
	}
	if !strings.Contains(strings.Join(cfg.sshArgs(true, "task", nil), " "), " -t ") {
		t.Error("tty call must request a tty")
	}
}

func TestRemoteForwardingActive(t *testing.T) {
	remoteEnv(t)
	if _, _, active, err := remoteForwardingActive([]string{"list"}); active || err != nil {
		t.Fatalf("no config must not forward: active=%v err=%v", active, err)
	}
	if err := saveRemoteConfig(&remoteConfig{Host: "me@host"}); err != nil {
		t.Fatal(err)
	}
	cfg, name, active, err := remoteForwardingActive([]string{"search", "x"})
	if !active || err != nil || name != "brain" || cfg.Host != "me@host" {
		t.Fatalf("brain command: %+v %q %v %v", cfg, name, active, err)
	}
	// 'brain remote …' is always local…
	if _, _, active, _ := remoteForwardingActive([]string{"remote", "status"}); active {
		t.Error("'brain remote' must run locally")
	}
	// …but 'task remote' belongs to the host's task command.
	t.Setenv(envRemoteStore, "task")
	if _, name, active, _ := remoteForwardingActive([]string{"remote"}); !active || name != "task" {
		t.Errorf("store wrapper must forward everything: %q %v", name, active)
	}
	t.Setenv(envRemoteStore, "../evil")
	if _, _, _, err := remoteForwardingActive([]string{"x"}); err == nil {
		t.Error("a store name with a path separator must be rejected")
	}
	t.Setenv(envRemoteStore, "")
	t.Setenv(envRemoteOff, "off")
	if _, _, active, _ := remoteForwardingActive([]string{"list"}); active {
		t.Error("BRAIN_REMOTE=off must disable forwarding")
	}
	t.Setenv(envRemoteOff, "")
	t.Setenv(envRemoteHost, "-oProxyCommand=x")
	if _, _, _, err := remoteForwardingActive([]string{"list"}); err == nil {
		t.Error("an option-looking host must be rejected")
	}
}

// An explicit BEADS_DIR naming a local beads project must win over a client
// config in HOME: the store it names is opened here, not forwarded to the host.
func TestRemoteForwardingYieldsToLocalBeadsDir(t *testing.T) {
	remoteEnv(t)
	if err := saveRemoteConfig(&remoteConfig{Host: "me@host"}); err != nil {
		t.Fatal(err)
	}

	// Not set: the client config forwards as before.
	t.Setenv("BEADS_DIR", "")
	if _, _, active, _ := remoteForwardingActive([]string{"list"}); !active {
		t.Fatal("no BEADS_DIR must still forward")
	}

	// Set to a directory without project files: not a local store, still forwards.
	empty := filepath.Join(t.TempDir(), ".beads")
	if err := os.MkdirAll(empty, 0o755); err != nil { //nolint:gosec // test dir
		t.Fatal(err)
	}
	t.Setenv("BEADS_DIR", empty)
	if _, _, active, _ := remoteForwardingActive([]string{"list"}); !active {
		t.Fatal("BEADS_DIR without project files must still forward")
	}

	// Set to a local beads project: runs here.
	local := filepath.Join(t.TempDir(), ".beads")
	if err := os.MkdirAll(local, 0o755); err != nil { //nolint:gosec // test dir
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "metadata.json"), []byte("{}"), 0o644); err != nil { //nolint:gosec // test file
		t.Fatal(err)
	}
	t.Setenv("BEADS_DIR", local)
	if _, _, active, err := remoteForwardingActive([]string{"list"}); active || err != nil {
		t.Fatalf("BEADS_DIR with a local project must not forward: active=%v err=%v", active, err)
	}
}

// A bare client call that writes (create, update, close, delete, import, or an
// alias of one) is refused when nothing here names a store: no BEADS_DIR and no
// .beads workspace found from the working directory. Forwarding it would let
// the host's default store absorb the write. Reads, store wrappers, and bare
// writes that do name a store forward as before.
func TestRemoteForwardingRefusesBareWritesWithoutWorkspace(t *testing.T) {
	remoteEnv(t)
	if err := saveRemoteConfig(&remoteConfig{Host: "me@host"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEADS_DIR", "")
	t.Chdir(t.TempDir()) // no .beads here or above

	for _, args := range [][]string{
		{"create", "sl1eq probe"},
		{"new", "sl1eq probe"},
		{"update", "brain-1", "--status", "closed"},
		{"close", "brain-1"},
		{"done", "brain-1"},
		{"delete", "brain-1", "--force"},
		{"import", "-"},
		{"--json", "create", "sl1eq probe"},
	} {
		_, _, active, err := remoteForwardingActive(args)
		if active || err == nil || err.Error() != noWorkspaceWriteMsg {
			t.Errorf("%q: want refusal %q, got active=%v err=%v", args, noWorkspaceWriteMsg, active, err)
		}
	}
	// The refusal is the whole answer: handled, exit 2, and ssh never ran.
	if handled, code := maybeForwardRemote([]string{"create", "sl1eq probe"}); !handled || code != 2 {
		t.Errorf("maybeForwardRemote: handled=%v code=%d, want handled with exit 2", handled, code)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(os.Getenv(envRemoteSSH)), "ssh.log")); err == nil {
		t.Error("a refused write must not reach ssh")
	}

	// Reads still forward from the same place.
	for _, args := range [][]string{{"list"}, {"show", "brain-1"}, {"search", "x"}, {"--version"}, nil} {
		if _, name, active, err := remoteForwardingActive(args); !active || err != nil || name != "brain" {
			t.Errorf("%q: read must forward: active=%v name=%q err=%v", args, active, name, err)
		}
	}

	// A store wrapper names its store, so it forwards every verb.
	t.Setenv(envRemoteStore, "task")
	if _, name, active, err := remoteForwardingActive([]string{"create", "x"}); !active || err != nil || name != "task" {
		t.Errorf("wrapper write must forward: active=%v name=%q err=%v", active, name, err)
	}
	t.Setenv(envRemoteStore, "")

	// A BEADS_DIR that is not a local project cannot be honored on the host,
	// which would answer through its default store, so the bare write is refused.
	t.Setenv("BEADS_DIR", filepath.Join(t.TempDir(), ".beads"))
	if _, _, active, err := remoteForwardingActive([]string{"create", "x"}); active || err == nil || err.Error() != noWorkspaceWriteMsg {
		t.Errorf("write with non-project BEADS_DIR must refuse: active=%v err=%v", active, err)
	}
	if _, name, active, err := remoteForwardingActive([]string{"list"}); !active || err != nil || name != "brain" {
		t.Errorf("read with non-project BEADS_DIR must forward: active=%v name=%q err=%v", active, name, err)
	}
	t.Setenv("BEADS_DIR", "")

	// A .beads workspace above the working directory names one as well.
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, ".beads"), 0o755); err != nil { //nolint:gosec // test dir
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ".beads", "metadata.json"), []byte("{}"), 0o644); err != nil { //nolint:gosec // test file
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws, "sub"), 0o755); err != nil { //nolint:gosec // test dir
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(ws, "sub"))
	if _, _, active, err := remoteForwardingActive([]string{"create", "x"}); active || err != nil {
		t.Errorf("write inside a workspace must run locally: active=%v err=%v", active, err)
	}
}

// hostTask installs a fake "task" command on the fake host. It prints each
// argument in brackets, echoes stdin, reports whether it was told not to
// forward onward, and exits with the status named by $TASK_EXIT or 7.
func hostTask(t *testing.T, hostBin string) {
	t.Helper()
	writeExec(t, filepath.Join(hostBin, "task"), `#!/bin/sh
for a in "$@"; do printf '[%s]\n' "$a"; done
printf 'off=%s\n' "$BRAIN_REMOTE"
case ":$PATH:" in *":`+hostBin+`:"*) pb=yes;; *) pb=no;; esac
printf 'path-has-bin=%s\n' "$pb"
if [ "${1:-}" = stdin ]; then printf 'stdin=<%s>\n' "$(cat)"; fi
echo oops >&2
exit 7
`)
}

func runForward(t *testing.T, cfg *remoteConfig, name string, args []string, stdin string) (stdout, stderr string, code int) {
	t.Helper()
	dir := t.TempDir()
	in, err := os.Create(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := in.WriteString(stdin); err != nil {
		t.Fatal(err)
	}
	if _, err := in.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	out, _ := os.Create(filepath.Join(dir, "out"))
	errf, _ := os.Create(filepath.Join(dir, "err"))
	code = forwardRemote(cfg, name, args, false, in, out, errf)
	ob, _ := os.ReadFile(out.Name())
	eb, _ := os.ReadFile(errf.Name())
	return string(ob), string(eb), code
}

func TestForwardPreservesArgsStdinAndExitCode(t *testing.T) {
	_, hostBin := remoteEnv(t)
	hostTask(t, hostBin)
	cfg := &remoteConfig{Host: "me@host", BinDir: hostBin}

	args := []string{"create", "Don't panic: it's a \"quoted\" title", "", "$HOME", "*", "a;b", "two  spaces", "multi\nline", `back\slash`, "--priority=1"}
	stdout, stderr, code := runForward(t, cfg, "task", args, "")
	if code != 7 {
		t.Errorf("exit code = %d, want 7 (the host command's status)", code)
	}
	if !strings.Contains(stderr, "oops") {
		t.Errorf("stderr not relayed: %q", stderr)
	}
	var want strings.Builder
	for _, a := range args {
		want.WriteString("[" + a + "]\n")
	}
	if !strings.HasPrefix(stdout, want.String()) {
		t.Errorf("arguments were altered in transit.\n got: %q\nwant prefix: %q", stdout, want.String())
	}
	for _, line := range []string{"off=off", "path-has-bin=yes"} {
		if !strings.Contains(stdout, line) {
			t.Errorf("host environment missing %q in %q", line, stdout)
		}
	}

	stdout, _, _ = runForward(t, cfg, "task", []string{"stdin"}, "body line 1\nit's body line 2\n")
	if !strings.Contains(stdout, "stdin=<body line 1\nit's body line 2>") {
		t.Errorf("stdin not relayed: %q", stdout)
	}
}

func TestLocalFileFlagsRewriteOnlyTextFileFlags(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "body.md")
	if err := os.WriteFile(path, []byte("it's \"quoted\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func(t *testing.T, r io.Reader) string {
		t.Helper()
		if r == nil {
			return "<none>"
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	cases := []struct {
		name    string
		args    []string
		want    []string
		payload string
	}{
		{"body-file", []string{"create", "T", "--body-file", path}, []string{"create", "T", "--body-file", "-"}, "it's \"quoted\"\n"},
		{"body-file=", []string{"update", "ID", "--body-file=" + path}, []string{"update", "ID", "--body-file", "-"}, "it's \"quoted\"\n"},
		{"description-file", []string{"create", "T", "--description-file", path}, []string{"create", "T", "--description-file", "-"}, "it's \"quoted\"\n"},
		{"comment --file", []string{"comment", "ID", "--file", path}, []string{"comment", "ID", "--file", "-"}, "it's \"quoted\"\n"},
		{"root --actor before the command", []string{"--actor", "me", "comment", "ID", "--file", path}, []string{"--actor", "me", "comment", "ID", "--file", "-"}, "it's \"quoted\"\n"},
		{"root -C before the command", []string{"-C", dir, "comment", "ID", "--file", path}, []string{"-C", dir, "comment", "ID", "--file", "-"}, "it's \"quoted\"\n"},
		{"comments add combined -f<path>", []string{"comments", "add", "ID", "-f" + path}, []string{"comments", "add", "ID", "--", "it's \"quoted\"\n"}, "<none>"},
		{"comments add file replaces typed text", []string{"comments", "add", "ID", "typed", "-f", path}, []string{"comments", "add", "ID", "--", "it's \"quoted\"\n"}, "<none>"},
		{"comments add file replaces every typed word", []string{"comments", "add", "ID", "fix", "the", "bug", "-f", path}, []string{"comments", "add", "ID", "--", "it's \"quoted\"\n"}, "<none>"},
		{"comments add file replaces text after --", []string{"comments", "add", "ID", "-f", path, "--", "typed"}, []string{"comments", "add", "ID", "--", "it's \"quoted\"\n"}, "<none>"},
		{"comments add -- makes -f literal text", []string{"comments", "add", "ID", "--", "typed", "-f", path}, []string{"comments", "add", "ID", "--", "typed", "-f", path}, "<none>"},
		{"comments list --body-file is not a comment body", []string{"comments", "list", "--body-file", path}, []string{"comments", "list", "--body-file", "-"}, "it's \"quoted\"\n"},
		{"note --file=", []string{"note", "ID", "--file=" + path}, []string{"note", "ID", "--file", "-"}, "it's \"quoted\"\n"},
		{"comments add -f goes inline", []string{"comments", "add", "ID", "-f", path, "--author", "me"}, []string{"comments", "add", "ID", "--author", "me", "--", "it's \"quoted\"\n"}, "<none>"},
		{"create --file is a markdown batch", []string{"create", "--file", "batch.md"}, []string{"create", "--file", "batch.md"}, "<none>"},
		{"dep add --file is an edge list", []string{"dep", "add", "--file", "edges.jsonl"}, []string{"dep", "add", "--file", "edges.jsonl"}, "<none>"},
		{"stdin dash passes through", []string{"comment", "ID", "--file", "-"}, []string{"comment", "ID", "--file", "-"}, "<none>"},
		{"flag without value is left for bd", []string{"create", "T", "--body-file"}, []string{"create", "T", "--body-file"}, "<none>"},
		{"args after -- are untouched", []string{"comment", "ID", "--", "--body-file", path}, []string{"comment", "ID", "--", "--body-file", path}, "<none>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, payload, err := localFileFlags(tc.args)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") {
				t.Errorf("args = %q, want %q", got, tc.want)
			}
			if p := read(t, payload); p != tc.payload {
				t.Errorf("payload = %q, want %q", p, tc.payload)
			}
		})
	}

	missing := filepath.Join(dir, "missing.md")
	if _, _, err := localFileFlags([]string{"comment", "ID", "--file", missing}); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("missing local file: err = %v, want one naming %s", err, missing)
	}
	if _, _, err := localFileFlags([]string{"create", "T", "--body-file", path, "--description-file", path}); err == nil {
		t.Errorf("two file flags with one stdin payload should be refused")
	}
}

func TestForwardSendsLocalFileContentOnStdin(t *testing.T) {
	_, hostBin := remoteEnv(t)
	hostTask(t, hostBin)
	cfg := &remoteConfig{Host: "me@host", BinDir: hostBin}

	local := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(local, []byte("line 1\nit's \"quoted\" $HOME\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The caller's own stdin must not leak in; the file's bytes are the input.
	stdout, stderr, code := runForward(t, cfg, "task", []string{"stdin", "--body-file", local}, "caller stdin")
	if code != 7 {
		t.Errorf("exit code = %d, want 7 (the host command's status); stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "[--body-file]\n[-]\n") {
		t.Errorf("flag was not rewritten to stdin: %q", stdout)
	}
	if !strings.Contains(stdout, "stdin=<line 1\nit's \"quoted\" $HOME>") {
		t.Errorf("host did not receive the file contents on stdin: %q", stdout)
	}
	if strings.Contains(stdout, local) {
		t.Errorf("local path leaked to the host: %q", stdout)
	}
}

func TestForwardCommentsAddFileWinsOverTypedText(t *testing.T) {
	_, hostBin := remoteEnv(t)
	hostTask(t, hostBin)
	cfg := &remoteConfig{Host: "me@host", BinDir: hostBin}

	local := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(local, []byte("file text"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, _, _ := runForward(t, cfg, "task", []string{"comments", "add", "ID", "fix", "the", "bug", "-f", local}, "")
	if !strings.Contains(stdout, "[ID]\n[--]\n[file text]\n") {
		t.Errorf("host did not receive the file text as the comment body: %q", stdout)
	}
	for _, leftover := range []string{"[fix]", "[the]", "[bug]"} {
		if strings.Contains(stdout, leftover) {
			t.Errorf("typed text %s reached the host alongside the file: %q", leftover, stdout)
		}
	}
}

func TestForwardRefusesTwoCommentFilesBeforeHostRuns(t *testing.T) {
	_, hostBin := remoteEnv(t)
	hostTask(t, hostBin)
	cfg := &remoteConfig{Host: "me@host", BinDir: hostBin}

	dir := t.TempDir()
	a := filepath.Join(dir, "a.md")
	b := filepath.Join(dir, "b.md")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte("text\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stdout, stderr, code := runForward(t, cfg, "task", []string{"comments", "add", "ID", "-f", a, "--file", b}, "")
	if code != 1 {
		t.Errorf("exit code = %d, want 1; stderr %q", code, stderr)
	}
	if !strings.Contains(stderr, "only one file flag can be forwarded per command") {
		t.Errorf("stderr lacks the refusal: %q", stderr)
	}
	if stdout != "" {
		t.Errorf("host ran despite the refusal: %q", stdout)
	}
}

func TestForwardUnreachableHostSaysSo(t *testing.T) {
	remoteEnv(t)
	cfg := &remoteConfig{Host: "unreachable"}
	stdout, stderr, code := runForward(t, cfg, "task", []string{"list"}, "")
	if code != sshConnectFailed {
		t.Errorf("exit code = %d, want %d", code, sshConnectFailed)
	}
	if stdout != "" {
		t.Errorf("unexpected stdout %q", stdout)
	}
	for _, want := range []string{"cannot reach the brain host unreachable", "BRAIN_REMOTE=off", "remote.yaml"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q: %q", want, stderr)
		}
	}
}

func TestSSHSilentFailureStillNamesHost(t *testing.T) {
	remoteEnv(t)
	cfg := &remoteConfig{Host: "silent"}
	stdout, stderr, code := runForward(t, cfg, "task", []string{"list"}, "")
	if code != sshConnectFailed {
		t.Errorf("exit code = %d, want %d", code, sshConnectFailed)
	}
	if stdout != "" {
		t.Errorf("unexpected stdout %q", stdout)
	}
	for _, want := range []string{"cannot reach the brain host silent", "ssh exit 255"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q: %q", want, stderr)
		}
	}
}

func TestSSHMuxRaceLinesDropped(t *testing.T) {
	_, hostBin := remoteEnv(t)
	writeExec(t, filepath.Join(hostBin, "task"), "#!/bin/sh\necho listed\necho 'host warning' >&2\n")
	cfg := &remoteConfig{Host: "racy", BinDir: hostBin}
	stdout, stderr, code := runForward(t, cfg, "task", []string{"list"}, "")
	if code != 0 {
		t.Errorf("exit code = %d, want 0; stderr %q", code, stderr)
	}
	if stdout != "listed\n" {
		t.Errorf("stdout = %q", stdout)
	}
	if stderr != "host warning\n" {
		t.Errorf("stderr = %q, want only the host command's own line", stderr)
	}
}

func TestSSHRealErrorKeptBesideRaceLine(t *testing.T) {
	remoteEnv(t)
	cfg := &remoteConfig{Host: "badkey"}
	_, stderr, code := runForward(t, cfg, "task", []string{"list"}, "")
	if code != sshConnectFailed {
		t.Errorf("exit code = %d, want %d", code, sshConnectFailed)
	}
	for _, want := range []string{"Host key verification failed.", "cannot reach the brain host badkey"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q: %q", want, stderr)
		}
	}
	if strings.Contains(stderr, "disabling multiplexing") {
		t.Errorf("race line not dropped: %q", stderr)
	}
}

func TestMuxNoiseFilterSplitWrites(t *testing.T) {
	in := "ControlSocket /tmp/cm already exists, disabling multiplexing\r\nprompt? mux_client_x\nmux_client_y: z\r\nControlS"
	for _, size := range []int{1, 3, 7, len(in)} {
		var out strings.Builder
		f := &muxNoiseFilter{dst: &out}
		for i := 0; i < len(in); i += size {
			if _, err := f.Write([]byte(in[i:min(i+size, len(in))])); err != nil {
				t.Fatal(err)
			}
		}
		f.flush()
		if want := "prompt? mux_client_x\nControlS"; out.String() != want {
			t.Errorf("chunk %d: got %q, want %q", size, out.String(), want)
		}
	}
	var out strings.Builder
	f := &muxNoiseFilter{dst: &out}
	_, _ = f.Write([]byte("Continue? [y/N] "))
	if out.String() != "Continue? [y/N] " {
		t.Errorf("partial prompt held back: %q", out.String())
	}
}

func TestWrapperInstallRules(t *testing.T) {
	dir := t.TempDir()
	self := filepath.Join(dir, "brain")
	writeExec(t, self, "#!/bin/sh\n")

	foreign := filepath.Join(dir, "week")
	writeExec(t, foreign, "#!/bin/sh\necho mine\n")
	bd := filepath.Join(dir, "bd")
	writeExec(t, bd, "#!/bin/sh\necho real bd\n")

	names := []string{"bd", "brain", "day", "task", "week"}
	got, err := installRemoteWrappers(dir, self, dir+".bak", names, false, false)
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string]string{}
	for _, a := range got {
		actions[a.Name] = a.Action
	}
	want := map[string]string{"bd": "skipped", "brain": "skipped", "day": "created", "task": "created", "week": "skipped"}
	if !reflect.DeepEqual(actions, want) {
		t.Fatalf("actions = %v, want %v", actions, want)
	}
	if b, _ := os.ReadFile(bd); !strings.Contains(string(b), "real bd") {
		t.Error("bd was overwritten")
	}
	if b, _ := os.ReadFile(foreign); !strings.Contains(string(b), "mine") {
		t.Error("a foreign file was overwritten without --force")
	}
	if !isRemoteWrapper(filepath.Join(dir, "task")) {
		t.Error("task wrapper lacks the marker")
	}

	// Re-running is a no-op; --force takes over the foreign file but still never bd.
	got, _ = installRemoteWrappers(dir, self, dir+".bak", names, false, false)
	for _, a := range got {
		if a.Name == "task" && a.Action != "unchanged" {
			t.Errorf("second install of task = %s, want unchanged", a.Action)
		}
	}
	got, _ = installRemoteWrappers(dir, self, dir+".bak", names, true, false)
	for _, a := range got {
		if a.Name == "week" && a.Action != "updated" {
			t.Errorf("--force on week = %s, want updated", a.Action)
		}
		if a.Name == "bd" && a.Action != "skipped" {
			t.Errorf("--force must never write bd, got %s", a.Action)
		}
	}
	if b, _ := os.ReadFile(bd); !strings.Contains(string(b), "real bd") {
		t.Error("bd was overwritten by --force")
	}

	// Dry run writes nothing.
	dry := t.TempDir()
	if _, err := installRemoteWrappers(dry, self, "", []string{"task"}, false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dry, "task")); err == nil {
		t.Error("dry run wrote a wrapper")
	}

	// Prune removes only generated wrappers that are no longer wanted.
	pruned := pruneRemoteWrappers(dir, []string{"day", "task"}, false)
	var removed []string
	for _, p := range pruned {
		removed = append(removed, p.Name)
	}
	if !reflect.DeepEqual(removed, []string{"week"}) { // week was --force-replaced, so it is generated now
		t.Errorf("pruned %v, want [week]", removed)
	}
	if _, err := os.Stat(bd); err != nil {
		t.Error("prune removed bd")
	}
	if _, err := os.Stat(self); err != nil {
		t.Error("prune removed the brain binary")
	}
}

func TestInstalledWrapperForwardsAsItsStore(t *testing.T) {
	dir := t.TempDir()
	fakeBrain := filepath.Join(dir, "brain")
	writeExec(t, fakeBrain, "#!/bin/sh\nprintf 'store=%s\\n' \"$"+envRemoteStore+"\"\nfor a in \"$@\"; do printf '[%s]\\n' \"$a\"; done\n")
	if _, err := installRemoteWrappers(dir, fakeBrain, "", []string{"inbox"}, false, false); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(filepath.Join(dir, "inbox"), "list", "it's here", "").Output() //nolint:gosec // test
	if err != nil {
		t.Fatal(err)
	}
	want := "store=inbox\n[list]\n[it's here]\n[]\n"
	if string(out) != want {
		t.Errorf("wrapper output %q, want %q", out, want)
	}
}

func TestParseStoreRegistryJSON(t *testing.T) {
	in := []byte("notice: registry migrated\n[\n {\"name\":\"task\",\"path\":\"/x\"},\n {\"name\":\"day\"},\n {\"name\":\"../bad\"},\n {\"name\":\"bd\"}\n]\n")
	got, err := parseStoreRegistryJSON(in)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"bd", "day", "task"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if _, err := parseStoreRegistryJSON([]byte("no stores here")); err == nil {
		t.Error("expected an error when the host prints no JSON")
	}
}

func TestHostStoreNamesReadsHostRegistryAndWrappers(t *testing.T) {
	_, hostBin := remoteEnv(t)
	writeExec(t, filepath.Join(hostBin, "brain"), `#!/bin/sh
if [ "$1 $2 $3" = "stores list --json" ]; then
  echo '[{"name":"day"},{"name":"inbox"},{"name":"task"},{"name":"ghost"}]'
fi
`)
	for _, n := range []string{"day", "inbox", "task"} {
		writeExec(t, filepath.Join(hostBin, n), "#!/bin/sh\n")
	}
	cfg := &remoteConfig{Host: "me@host", BinDir: hostBin}
	names, missing, err := hostStoreNames(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"day", "inbox", "task"}; !reflect.DeepEqual(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
	if want := []string{"ghost"}; !reflect.DeepEqual(missing, want) {
		t.Errorf("missing = %v, want %v", missing, want)
	}
}

func TestShadowNotes(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	writeExec(t, filepath.Join(a, "task"), "#!/bin/sh\n")
	writeExec(t, filepath.Join(b, "task"), "#!/bin/sh\n")
	writeExec(t, filepath.Join(b, "day"), "#!/bin/sh\n")
	path := a + string(os.PathListSeparator) + b

	notes := shadowNotes(a, []string{"task", "day", "nothing"}, path)
	if len(notes) != 2 || !strings.Contains(notes[0], "shadows "+filepath.Join(b, "task")) || !strings.Contains(notes[1], "shadows "+filepath.Join(b, "day")) {
		t.Errorf("first on PATH: %v", notes)
	}
	notes = shadowNotes(b, []string{"task", "day"}, path)
	if len(notes) != 1 || !strings.Contains(notes[0], "is shadowed by "+filepath.Join(a, "task")) {
		t.Errorf("later on PATH: %v", notes)
	}
}

func TestBrainRemoteVerbsSkipStoreAndDoltRemoteDoesNot(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"remote", "set"})
	if err != nil || !isBrainRemoteVerb(cmd) {
		t.Fatalf("brain remote set must be a brain remote verb (%v)", err)
	}
	dolt, _, err := rootCmd.Find([]string{"dolt", "remote", "add"})
	if err == nil && isBrainRemoteVerb(dolt) {
		t.Error("'dolt remote add' must keep opening its store")
	}
}

func TestRemoteInstallCommandEndToEnd(t *testing.T) {
	home, hostBin := remoteEnv(t)
	writeExec(t, filepath.Join(hostBin, "brain"), "#!/bin/sh\n[ \"$2\" = rewrite-wrappers ] && { echo '{\"total\":2,\"failed\":0,\"stores\":[{\"name\":\"task\",\"status\":\"ok\"},{\"name\":\"inbox\",\"status\":\"ok\"}]}'; exit 0; }\necho '[{\"name\":\"task\"},{\"name\":\"inbox\"}]'\n")
	writeExec(t, filepath.Join(hostBin, "task"), "#!/bin/sh\n")
	writeExec(t, filepath.Join(hostBin, "inbox"), "#!/bin/sh\n")
	if err := saveRemoteConfig(&remoteConfig{Host: "me@host", BinDir: hostBin}); err != nil {
		t.Fatal(err)
	}
	clientBin := filepath.Join(home, "bin")
	remoteInstallDir, remoteInstallBin = clientBin, filepath.Join(clientBin, "bd")
	if err := os.MkdirAll(clientBin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeExec(t, remoteInstallBin, "#!/bin/sh\n") // the real binary the wrappers will exec
	t.Cleanup(func() { remoteInstallDir, remoteInstallBin = "", "" })
	brainRemoteInstallCmd.Run(brainRemoteInstallCmd, nil)
	for _, n := range []string{"task", "inbox"} {
		if !isRemoteWrapper(filepath.Join(clientBin, n)) {
			t.Errorf("%s wrapper not installed", n)
		}
	}
}

func TestHostCommandExiting255IsNotReportedAsUnreachable(t *testing.T) {
	_, hostBin := remoteEnv(t)
	writeExec(t, filepath.Join(hostBin, "task"), "#!/bin/sh\necho 'boom: the command failed' >&2\nexit 255\n")
	cfg := &remoteConfig{Host: "me@host", BinDir: hostBin}
	_, stderr, code := runForward(t, cfg, "task", []string{"x"}, "")
	if code != 255 {
		t.Errorf("exit code = %d, want 255", code)
	}
	if strings.Contains(stderr, "cannot reach") || !strings.Contains(stderr, "boom") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestLooksLikeSSHFailure(t *testing.T) {
	for _, s := range []string{
		"ssh: connect to host 100.64.0.99 port 22: Operation timed out",
		"ssh: Could not resolve hostname nope.invalid: nodename nor servname provided",
		"me@host: Permission denied (publickey).",
		"Host key verification failed.",
		"kex_exchange_identification: read: Connection reset by peer",
	} {
		if !looksLikeSSHFailure([]byte(s)) {
			t.Errorf("%q should read as an ssh failure", s)
		}
	}
	for _, s := range []string{"", "Error: no issue found matching \"x\"", "boom", "Write failed: Broken pipe"} {
		if looksLikeSSHFailure([]byte(s)) {
			t.Errorf("%q should not read as an ssh failure", s)
		}
	}
}

// legacyWrapper is the shape 'brain stores create' wrote before client mode.
func legacyWrapper(name string) string {
	return "#!/bin/sh\n# Auto-generated by 'brain stores create " + name + "'.\n" +
		"export BEADS_DIR=\"/Users/x/data/" + name + "/.beads\"\n" +
		"export BD_NAME=\"" + name + "\"\n" +
		"export BRAIN_KNOWLEDGE_ROOT=\"/Users/x/data/" + name + "\"\n" +
		"export BRAIN_EXFIL_FLAT=1\n" +
		"export BEADS_DOLT_SERVER_PORT=3307\n" +
		"exec bd \"$@\"\n"
}

func TestIsLegacyStoreWrapper(t *testing.T) {
	cases := []struct {
		name, body string
		want       bool
	}{
		{"legacy", legacyWrapper("status"), true},
		{"bash shebang", strings.Replace(legacyWrapper("status"), "#!/bin/sh", "#!/bin/bash", 1), true},
		{"exec by path", strings.Replace(legacyWrapper("status"), "exec bd", "exec \"$HOME/.local/bin/bd\"", 1), true},
		{"generated remote wrapper", remoteWrapperBody("status", "/x/brain"), false},
		{"extra logic", strings.Replace(legacyWrapper("status"), "exec bd", "[ -n \"$X\" ] && echo hi\nexec bd", 1), false},
		{"commands after exec", legacyWrapper("status") + "echo done\n", false},
		{"no BD_NAME", strings.Replace(legacyWrapper("status"), "export BD_NAME=\"status\"\n", "", 1), false},
		{"no exec", strings.Replace(legacyWrapper("status"), "exec bd \"$@\"\n", "", 1), false},
		{"exec other tool", strings.Replace(legacyWrapper("status"), "exec bd", "exec rm", 1), false},
		{"carries the remote pin", legacyWrapper("status") + envRemoteStore + "=x\n", false},
		{"not a shell script", "\x7fELF binary", false},
	}
	for _, c := range cases {
		p := filepath.Join(t.TempDir(), "w")
		writeExec(t, p, c.body)
		if got := isLegacyStoreWrapper(p); got != c.want {
			t.Errorf("%s: isLegacyStoreWrapper = %v, want %v", c.name, got, c.want)
		}
	}
	if isLegacyStoreWrapper(filepath.Join(t.TempDir(), "missing")) {
		t.Error("a missing file is not a legacy wrapper")
	}
}

// offlineBrain stands in for the brain binary behind client wrappers: it
// answers 'list' the way the host would for the store named in
// BRAIN_REMOTE_STORE. status is deliberately misrouted into the brain store,
// robots uses an alias prefix, and "quiet" is an empty store.
const offlineBrain = `#!/bin/sh
s=${BRAIN_REMOTE_STORE:-brain}
case "$s" in
  status) echo '[{"id":"brain-abc"}]' ;;
  quiet)  echo '[]' ;;
  robots) echo '[{"id":"agent-q1"}]' ;;
  *)      echo "[{\"id\":\"$s-x9.1\"}]" ;;
esac
`

// TestInstallSwitchesEveryStoreWrapper is the guard behind "the remote switch
// must move every store": legacy local wrappers are replaced (with backup)
// without --force, foreign files are not, bd is untouched, a re-run changes
// nothing, and afterwards no store wrapper lacks BRAIN_REMOTE_STORE.
func TestInstallSwitchesEveryStoreWrapper(t *testing.T) {
	dir := t.TempDir()
	backup := filepath.Join(t.TempDir(), "bak")
	self := filepath.Join(dir, "brain")
	writeExec(t, self, "#!/bin/sh\n")
	bd := filepath.Join(dir, "bd")
	writeExec(t, bd, legacyWrapper("bd")) // even a legacy-shaped bd is never touched
	foreign := filepath.Join(dir, "week")
	foreignBody := "#!/bin/sh\nif [ -n \"$X\" ]; then echo custom; fi\nexec bd \"$@\"\n"
	writeExec(t, foreign, foreignBody)
	legacy := []string{"status", "runbooks", "chatgpt", "goal"}
	for _, n := range legacy {
		writeExec(t, filepath.Join(dir, n), legacyWrapper(n))
	}
	names := []string{"bd", "brain", "chatgpt", "goal", "inbox", "runbooks", "status", "week"}

	got, err := installRemoteWrappers(dir, self, backup, names, false, false)
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string]installAction{}
	for _, a := range got {
		actions[a.Name] = a
	}
	for _, n := range legacy {
		a := actions[n]
		if a.Action != "replaced" || a.Backup == "" {
			t.Errorf("%s: action=%s backup=%q, want replaced with a backup", n, a.Action, a.Backup)
		}
		if b, _ := os.ReadFile(a.Backup); string(b) != legacyWrapper(n) {
			t.Errorf("%s: backup does not hold the original wrapper: %q", n, b)
		}
	}
	if a := actions["inbox"]; a.Action != "created" || a.Backup != "" {
		t.Errorf("inbox = %+v, want created with no backup", a)
	}
	if a := actions["week"]; a.Action != "skipped" {
		t.Errorf("foreign file without --force = %s, want skipped", a.Action)
	}
	if b, _ := os.ReadFile(foreign); string(b) != foreignBody {
		t.Error("foreign file was modified without --force")
	}
	if b, _ := os.ReadFile(bd); string(b) != legacyWrapper("bd") {
		t.Error("bd was modified")
	}
	// Every store wrapper we were asked to switch now pins its own store.
	for _, n := range []string{"chatgpt", "goal", "inbox", "runbooks", "status"} {
		if !wrapperPinsStore(filepath.Join(dir, n), n) {
			t.Errorf("%s lacks %s after install", n, envRemoteStore)
		}
	}

	// A second run is a no-op and takes no new backup.
	second := filepath.Join(t.TempDir(), "bak2")
	got, err = installRemoteWrappers(dir, self, second, names, false, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range got {
		if a.Action == "created" || a.Action == "updated" || a.Action == "replaced" {
			t.Errorf("re-run changed %s: %s", a.Name, a.Action)
		}
	}
	if _, err := os.Stat(second); err == nil {
		t.Error("re-run created a backup directory")
	}

	// --force takes the foreign file too, backing it up first.
	got, _ = installRemoteWrappers(dir, self, second, names, true, false)
	for _, a := range got {
		if a.Name != "week" {
			continue
		}
		if a.Action != "updated" || a.Backup == "" {
			t.Errorf("--force on week = %+v, want updated with backup", a)
		}
		if b, _ := os.ReadFile(a.Backup); string(b) != foreignBody {
			t.Errorf("week backup = %q", b)
		}
	}

	// Dry run reports replacements without writing or backing up.
	dryDir := t.TempDir()
	writeExec(t, filepath.Join(dryDir, "status"), legacyWrapper("status"))
	dryBak := filepath.Join(t.TempDir(), "drybak")
	got, _ = installRemoteWrappers(dryDir, self, dryBak, []string{"status"}, false, true)
	if len(got) != 1 || got[0].Action != "replaced" {
		t.Errorf("dry run = %+v, want replaced", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dryDir, "status")); string(b) != legacyWrapper("status") {
		t.Error("dry run rewrote the wrapper")
	}
	if _, err := os.Stat(dryBak); err == nil {
		t.Error("dry run wrote a backup")
	}
}

// TestInstallCommandReplacesLegacyAndKeepsBinaries runs the real command
// against a sandboxed host and checks the on-disk result and the backup.
func TestInstallCommandReplacesLegacyAndKeepsBinaries(t *testing.T) {
	home, hostBin := remoteEnv(t)
	writeExec(t, filepath.Join(hostBin, "brain"), "#!/bin/sh\n[ \"$2\" = rewrite-wrappers ] && { echo '{\"total\":2,\"failed\":0,\"stores\":[{\"name\":\"status\",\"status\":\"ok\"},{\"name\":\"inbox\",\"status\":\"ok\"}]}'; exit 0; }\necho '[{\"name\":\"status\"},{\"name\":\"inbox\"}]'\n")
	writeExec(t, filepath.Join(hostBin, "status"), "#!/bin/sh\n")
	writeExec(t, filepath.Join(hostBin, "inbox"), "#!/bin/sh\n")
	if err := saveRemoteConfig(&remoteConfig{Host: "me@host", BinDir: hostBin}); err != nil {
		t.Fatal(err)
	}
	clientBin := filepath.Join(home, "bin")
	if err := os.MkdirAll(clientBin, 0o755); err != nil { //nolint:gosec // test dir
		t.Fatal(err)
	}
	brainBin := filepath.Join(clientBin, "brain")
	writeExec(t, brainBin, "#!/bin/sh\n")
	writeExec(t, filepath.Join(clientBin, "bd"), "#!/bin/sh\necho real bd\n")
	writeExec(t, filepath.Join(clientBin, "status"), legacyWrapper("status"))
	remoteInstallDir, remoteInstallBin = clientBin, brainBin
	t.Cleanup(func() { remoteInstallDir, remoteInstallBin = "", "" })
	brainRemoteInstallCmd.Run(brainRemoteInstallCmd, nil)

	if !wrapperPinsStore(filepath.Join(clientBin, "status"), "status") || !wrapperPinsStore(filepath.Join(clientBin, "inbox"), "inbox") {
		t.Error("wrappers were not switched to the host")
	}
	backups, _ := filepath.Glob(clientBin + ".bak-remote-*")
	if len(backups) != 1 {
		t.Fatalf("backup dirs = %v, want exactly one", backups)
	}
	if b, _ := os.ReadFile(filepath.Join(backups[0], "status")); string(b) != legacyWrapper("status") {
		t.Errorf("backup of status = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(clientBin, "bd")); !strings.Contains(string(b), "real bd") {
		t.Error("bd was modified")
	}
	if b, _ := os.ReadFile(brainBin); string(b) != "#!/bin/sh\n" {
		t.Error("the brain binary was modified")
	}
}

// TestVerifyEveryStoreResolvesToItsOwnPrefix drives real installed wrappers
// through runStoreList, offline: a misrouted store, an alias prefix, an empty
// store and a leftover legacy wrapper must each be reported correctly.
func TestVerifyEveryStoreResolvesToItsOwnPrefix(t *testing.T) {
	dir := t.TempDir()
	self := filepath.Join(dir, "brain")
	writeExec(t, self, offlineBrain)
	names := []string{"brain", "inbox", "quiet", "robots", "status", "task", "goal"}
	if _, err := installRemoteWrappers(dir, self, "", names, false, false); err != nil {
		t.Fatal(err)
	}
	writeExec(t, filepath.Join(dir, "goal"), legacyWrapper("goal")) // never switched
	writeExec(t, filepath.Join(dir, "stray"), legacyWrapper("stray"))
	writeExec(t, filepath.Join(dir, "task.pre-remote-route.bak"), legacyWrapper("task")) // a backup, not a command

	rows := verifyClientWrappers(dir, self, names, true, runStoreList(t.Context(), 10*time.Second))
	got := map[string]verifyRow{}
	for _, r := range rows {
		got[r.Name] = r
	}
	for _, n := range []string{"brain", "inbox", "task"} {
		if r := got[n]; r.Status != "ok" || r.Prefix != n {
			t.Errorf("%s = %+v, want ok with its own prefix", n, r)
		}
	}
	if r := got["quiet"]; r.Status != "empty" {
		t.Errorf("quiet = %+v, want empty", r)
	}
	if r := got["robots"]; r.Status != "ok" || r.Prefix != "agent" {
		t.Errorf("robots = %+v, want ok with alias prefix agent", r)
	}
	if r := got["status"]; r.Status != "fail" || !strings.Contains(r.Note, "brain store") {
		t.Errorf("status = %+v, want fail naming the brain store", r)
	}
	if r := got["goal"]; r.Status != "fail" || !strings.Contains(r.Note, "legacy") {
		t.Errorf("goal = %+v, want fail as a legacy wrapper", r)
	}
	if r := got["stray"]; r.Status != "fail" || !strings.Contains(r.Note, "--also stray") {
		t.Errorf("stray legacy wrapper = %+v, want fail suggesting --also", r)
	}
	if _, ok := got["task.pre-remote-route.bak"]; ok {
		t.Error("a dotted backup file was reported as a command")
	}

	// On the host itself (not a client) the pin check is skipped.
	hostRows := verifyClientWrappers(dir, self, []string{"goal"}, false, func(string) (string, error) { return "goal", nil })
	if len(hostRows) != 1 || hostRows[0].Status != "ok" {
		t.Errorf("host-mode goal = %+v, want ok", hostRows)
	}
}

func TestIDPrefix(t *testing.T) {
	for id, want := range map[string]string{"task-oxsbt": "task", "tech_talks-1f.2": "tech_talks", "nightshift-tasks-ab": "nightshift-tasks", "nodash": ""} {
		if got := idPrefix(id); got != want {
			t.Errorf("idPrefix(%q) = %q, want %q", id, got, want)
		}
	}
}

// Run through the brain wrapper on the host, 'brain remote verify' listed the
// brain store for inbox, because the inbox wrapper kept the BD_NAME and
// BEADS_DIR verify inherited, so inbox's row showed brain- ids and failed as
// routed into the brain store. The list must start without them.
func TestRunStoreListOnce_WrapperRunsWithoutTheCallersStoreIdentity(t *testing.T) {
	home, inbox := callerIdentityHome(t)

	_, err := runStoreListOnce(t.Context(), 10*time.Second)(filepath.Join(home, ".local", "bin", "inbox"))

	if err != nil {
		t.Fatal(err)
	}
	requireOwnStoreIdentity(t, home, inbox, 1)
}
