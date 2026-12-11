package searchsources

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Intent: BRAI-43 search-sources — declared sources are run with one JSON
// document on stdin and answer a JSON array of rows; every failure is a
// Result naming why, never a panic or a block.

func writeSource(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name+".toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// prints is a source that answers exactly out on stdout.
func prints(out string) string {
	return "run = '''\ncat <<'EOF'\n" + out + "\nEOF\n'''\n"
}

func load(t *testing.T, name, body string) Definition {
	t.Helper()
	dir := t.TempDir()
	writeSource(t, dir, name, body)
	def, lerr := LoadFile(filepath.Join(dir, name+".toml"))
	if lerr != nil {
		t.Fatalf("load: %v", lerr)
	}
	return def
}

func TestRunRowsReceivesRequestOnStdin(t *testing.T) {
	def := load(t, "stand-in", `run = '''
req=$(cat)
case "$req" in
  *'"query":"dolt migration"'*'"limit":3'*'"store":"task"'*'"command":"search"'*) ;;
  *) echo "unexpected request: $req" >&2; exit 9 ;;
esac
echo '[{"id":"ina-1","title":"Dolt migration plan","status":"in_progress","type":"task","priority":1,"url":"https://example.test/1"},{"id":"ina-2","title":"Other","status":"closed"}]'
'''
limit = 3
`)
	res := Run(context.Background(), def, Request{Query: "dolt migration", Store: "task", Command: "search"})
	if res.Err != "" {
		t.Fatalf("err: %s", res.Err)
	}
	if len(res.Rows) != 2 || res.Rows[0].ID != "ina-1" || *res.Rows[0].Priority != 1 || res.Rows[0].URL == "" || res.Rows[1].Priority != nil {
		t.Fatalf("rows = %+v", res.Rows)
	}
}

func TestRunCapsRowsAtLimit(t *testing.T) {
	def := load(t, "many", prints(`[{"id":"a","title":"a","status":"open"},{"id":"b","title":"b","status":"open"}]`)+"limit = 1\n")
	res := Run(context.Background(), def, Request{Query: "x"})
	if res.Err != "" || len(res.Rows) != 1 {
		t.Fatalf("res = %+v", res)
	}
}

func TestRunEmptyAnswerIsNotAnError(t *testing.T) {
	def := load(t, "empty", "run = 'echo []'\n")
	res := Run(context.Background(), def, Request{Query: "x"})
	if res.Err != "" || len(res.Rows) != 0 {
		t.Fatalf("res = %+v", res)
	}
}

func TestRunFailuresNameWhy(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{"badexit", "run = 'echo offline >&2; exit 7'\n", "exited 7: offline"},
		{"timeout", "run = 'sleep 5'\ntimeout = '200ms'\n", "timed out after 200ms"},
		{"notjson", "run = 'echo not json'\n", "bad JSON"},
		{"notarray", "run = 'echo {}'\n", "bad JSON"},
		{"trailing", prints("[] x"), "text after the array"},
		{"norowid", prints(`[{"title":"t","status":"open"}]`), "row 1 has no id"},
		{"nostatus", prints(`[{"id":"a","title":"t"}]`), "has no status"},
		{"badprio", prints(`[{"id":"a","title":"t","status":"open","priority":9}]`), "priority 9"},
		{"nostart", "run = '/nonexistent/program-xyz'\n", "exited 127"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			def := load(t, c.name, c.body)
			start := time.Now()
			res := Run(context.Background(), def, Request{Query: "x"})
			if !strings.Contains(res.Err, c.want) {
				t.Fatalf("err = %q, want it to contain %q", res.Err, c.want)
			}
			if time.Since(start) > 4*time.Second {
				t.Fatalf("took %s", time.Since(start))
			}
		})
	}
}

func TestRunSourceGetsNoStoreCoordinates(t *testing.T) {
	t.Setenv("BEADS_DOLT_SERVER_PORT", "3307")
	t.Setenv("BRAIN_SOURCES_DIR", "/somewhere")
	def := load(t, "env", `run = 'if [ -n "$BEADS_DOLT_SERVER_PORT$BRAIN_SOURCES_DIR" ]; then echo leaked >&2; exit 3; fi; echo []'`+"\n")
	if res := Run(context.Background(), def, Request{Query: "x"}); res.Err != "" {
		t.Fatalf("err = %s", res.Err)
	}
}

func TestLoadFileRefusesByName(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{"unk", "run = 'true'\nlimt = 3\n", "unknown key(s) limt"},
		{"norun", "about = 'x'\n", "no run command"},
		{"badtimeout", "run = 'true'\ntimeout = 'soon'\n", `bad timeout "soon"`},
		{"negtimeout", "run = 'true'\ntimeout = '-1s'\n", "must be positive"},
		{"zerolimit", "run = 'true'\nlimit = 0\n", "limit 0 out of range"},
		{"hugelimit", "run = 'true'\nlimit = 101\n", "limit 101 out of range"},
		{"badtoml", "run = \n", "parsing TOML"},
		{"strlimit", "run = 'true'\nlimit = 'ten'\n", "parsing TOML"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeSource(t, dir, c.name, c.body)
			_, lerr := LoadFile(filepath.Join(dir, c.name+".toml"))
			if lerr == nil || !strings.Contains(lerr.Problem, c.want) || lerr.Source != c.name {
				t.Fatalf("lerr = %+v, want %q naming %s", lerr, c.want, c.name)
			}
		})
	}
}

func TestLoadFileDefaults(t *testing.T) {
	def := load(t, "plain", "run = 'true'\n")
	if def.Timeout != 5*time.Second || def.Limit != 10 {
		t.Fatalf("defaults = %s, %d; want 5s, 10", def.Timeout, def.Limit)
	}
}

func TestLoadAllReportsBadFilesBesideGoodOnes(t *testing.T) {
	dir := t.TempDir()
	writeSource(t, dir, "good", "run = 'true'\n")
	writeSource(t, dir, "bad", "oops = 1\n")
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	defs, errs := LoadAll(dir)
	if len(defs) != 1 || defs[0].Name != "good" || len(errs) != 2 {
		t.Fatalf("defs=%+v errs=%v", defs, errs)
	}
}

func TestLoadAllMissingDirIsEmpty(t *testing.T) {
	defs, errs := LoadAll(filepath.Join(t.TempDir(), "absent"))
	if defs != nil || errs != nil {
		t.Fatalf("defs=%v errs=%v", defs, errs)
	}
}

func TestDirHonorsOverride(t *testing.T) {
	t.Setenv(EnvDir, "/x/y")
	if Dir() != "/x/y" {
		t.Fatalf("Dir() = %s", Dir())
	}
	t.Setenv(EnvDir, "")
	t.Setenv("HOME", "/home/u")
	if Dir() != "/home/u/.config/brain/sources.d" {
		t.Fatalf("Dir() = %s", Dir())
	}
}

func TestRunAllRunsSourcesTogether(t *testing.T) {
	a := load(t, "a", "run = 'sleep 1; echo []'\n")
	b := load(t, "b", "run = 'sleep 1; echo []'\n")
	start := time.Now()
	results := RunAll(context.Background(), []Definition{a, b}, Request{Query: "x"})()
	if d := time.Since(start); d > 1800*time.Millisecond {
		t.Fatalf("two 1s sources took %s; they must run alongside each other", d)
	}
	if len(results) != 2 || results[0].Name != "a" || results[1].Name != "b" {
		t.Fatalf("results = %+v", results)
	}
}

// A timeout must end the programs a multi-line run script started, not only
// the shell, and must not hold the search past the timeout.
func TestTimeoutKillsTheWholeProcessGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	def := load(t, "leaky", "run = '''\nsleep 30 &\necho $! > "+pidFile+"\nwait\n'''\ntimeout = '300ms'\n")
	start := time.Now()
	res := Run(context.Background(), def, Request{Query: "x"})
	if !strings.Contains(res.Err, "timed out") {
		t.Fatalf("err = %q", res.Err)
	}
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Fatalf("search held %s past a 300ms timeout", d)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("child never recorded its pid: %v", err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	deadline := time.Now().Add(2 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("child %d still running after the timeout", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
