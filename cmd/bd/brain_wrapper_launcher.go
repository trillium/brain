package main

// Compiled launchers for the store wrappers brain generates in ~/.local/bin.
//
// macOS 26 keeps 1 KB of kernel memory (zone data_shared.kalloc.1024) forever
// each time a '#!' script is launched by its path; only a reboot frees it. Every
// store command (bd-style wrappers such as 'day', alias wrappers, client
// forwarding wrappers) is such a script, and agents run them many times a
// minute. So the file on PATH is a tiny compiled launcher instead: it execs the
// script's own interpreter ('/bin/sh') with the script as its first argument,
// exactly what the kernel does for a '#!' line, so the kernel never launches a
// '#!' script by path. The script itself is unchanged and lives beside the bin
// directory in .brain-wrappers/<name>; it is not on PATH.
//
// Every reader of a wrapper goes through readWrapperFile, which returns the
// script for a launcher, so the rest of brain still sees the shell text. Where
// no C compiler is available (or BRAIN_WRAPPER_LAUNCHER=off), wrappers stay
// plain '#!' scripts at the PATH location, as before.

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

const (
	// wrapperScriptDirName holds the scripts behind launchers, inside the bin
	// directory but not on PATH itself.
	wrapperScriptDirName = ".brain-wrappers"
	// launcherSpecTag starts the identity string compiled into every launcher:
	// tag, interpreter, optional interpreter argument, script, tab-separated.
	launcherSpecTag = "BRAIN_WRAPPER_LAUNCHER_V1\t"
	// envWrapperLauncher: "on" | "off" | "" (default: on for macOS, where the
	// leak is, off elsewhere).
	envWrapperLauncher = "BRAIN_WRAPPER_LAUNCHER"
	// envWrapperCC names the C compiler to build launchers with (default cc).
	envWrapperCC = "BRAIN_WRAPPER_CC"
	// maxLauncherBytes bounds the files inspected as possible launchers; a
	// launcher is ~17 KB, a bd binary is hundreds of MB.
	maxLauncherBytes = 1 << 20
)

// launcherSource is the C program a launcher is compiled from. INTERP, ARG
// (may be empty), SCRIPT and SPEC are substituted as C string literals.
const launcherSource = `#include <errno.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

__attribute__((used)) static const char spec[] = SPEC;

int main(int argc, char **argv) {
	const char *interp = INTERP;
	const char *arg = ARG;
	const char *script = SCRIPT;
	char **av = calloc((size_t)argc + 3, sizeof(char *));
	int k = 0;
	if (!av) return 111;
	av[k++] = (char *)interp;
	if (arg[0] != '\0') av[k++] = (char *)arg;
	av[k++] = (char *)script;
	for (int i = 1; i < argc; i++) av[k++] = argv[i];
	av[k] = NULL;
	execv(interp, av);
	fprintf(stderr, "brain wrapper launcher: cannot run %s %s: %s\n(%s)\n", interp, script, strerror(errno), spec);
	return 127;
}
`

// wrapperFile is what is at a wrapper path.
type wrapperFile struct {
	// Body is the shell text: the file itself, or a launcher's script (nil
	// when that script is missing).
	Body []byte
	// Launcher is set when the file at the path is a compiled launcher.
	Launcher bool
	// Interp, Arg and Script are a launcher's compiled-in exec.
	Interp, Arg, Script string
}

// wrapperScriptPath is where the script behind the launcher at wrapperPath lives.
func wrapperScriptPath(wrapperPath string) string {
	return filepath.Join(filepath.Dir(wrapperPath), wrapperScriptDirName, filepath.Base(wrapperPath))
}

// parseLauncher reports the exec a launcher binary carries.
func parseLauncher(data []byte) (interp, arg, script string, ok bool) {
	if bytes.HasPrefix(data, []byte("#!")) {
		return "", "", "", false
	}
	i := bytes.Index(data, []byte(launcherSpecTag))
	if i < 0 {
		return "", "", "", false
	}
	rest := data[i+len(launcherSpecTag):]
	if j := bytes.IndexByte(rest, 0); j >= 0 {
		rest = rest[:j]
	}
	parts := strings.Split(string(rest), "\t")
	if len(parts) != 3 || parts[0] == "" || parts[2] == "" {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

// loadWrapperFile reads the wrapper at path, following a launcher to its script.
func loadWrapperFile(path string) (wrapperFile, error) {
	data, err := os.ReadFile(path) //nolint:gosec // a wrapper in our own bin directory
	if err != nil {
		return wrapperFile{}, err
	}
	if len(data) <= maxLauncherBytes {
		if interp, arg, script, ok := parseLauncher(data); ok {
			wf := wrapperFile{Launcher: true, Interp: interp, Arg: arg, Script: script}
			if body, rerr := os.ReadFile(script); rerr == nil { //nolint:gosec // the launcher's own script
				wf.Body = body
			}
			return wf, nil
		}
	}
	return wrapperFile{Body: data}, nil
}

// readWrapperFile returns a wrapper's shell text, through its launcher when it
// has one. A launcher whose script is gone reads as not existing.
func readWrapperFile(path string) ([]byte, error) {
	wf, err := loadWrapperFile(path)
	if err != nil {
		return nil, err
	}
	if wf.Launcher && wf.Body == nil {
		return nil, fmt.Errorf("%s: launcher script %s: %w", path, wf.Script, os.ErrNotExist)
	}
	return wf.Body, nil
}

// isGeneratedWrapperFile reports whether brain generated the file at path: a
// launcher (only brain builds them) or a script carrying a generated marker.
func isGeneratedWrapperFile(path string) bool {
	wf, err := loadWrapperFile(path)
	if err != nil {
		return false
	}
	return wf.Launcher || isGeneratedWrapperBody(wf.Body)
}

// shebangExec parses a script's '#!' line into the interpreter and at most one
// argument. ok is false when the line cannot be compiled into a launcher.
func shebangExec(body []byte) (interp, arg string, ok bool) {
	line, _, _ := bytes.Cut(body, []byte("\n"))
	if !bytes.HasPrefix(line, []byte("#!")) {
		return "", "", false
	}
	fields := strings.Fields(string(line[2:]))
	switch len(fields) {
	case 1:
		interp = fields[0]
	case 2:
		interp, arg = fields[0], fields[1]
	default:
		return "", "", false
	}
	if !filepath.IsAbs(interp) {
		return "", "", false
	}
	return interp, arg, true
}

var (
	launcherCCOnce sync.Once
	launcherCC     string
)

// resetLauncherToolchain forgets the compiler lookup (tests change the env).
func resetLauncherToolchain() {
	launcherCCOnce = sync.Once{}
	launcherCC = ""
}

// wrapperLaunchersWanted reports whether generated wrappers should be launchers.
func wrapperLaunchersWanted() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(envWrapperLauncher))) {
	case "off", "0", "false", "no":
		return false
	case "on", "1", "true", "yes":
		return true
	}
	return runtime.GOOS == "darwin"
}

// launcherCompiler returns the C compiler that builds launchers, or "" when
// there is none. On macOS /usr/bin/cc is a stub that offers to install the
// command line tools, so it only counts when a developer directory is set.
func launcherCompiler() string {
	launcherCCOnce.Do(func() {
		name := strings.TrimSpace(os.Getenv(envWrapperCC))
		if name == "" {
			name = "cc"
		}
		path, err := exec.LookPath(name)
		if err != nil {
			return
		}
		if runtime.GOOS == "darwin" && path == "/usr/bin/cc" {
			if exec.Command("/usr/bin/xcode-select", "-p").Run() != nil { //nolint:gosec // fixed system tool
				return
			}
		}
		launcherCC = path
	})
	return launcherCC
}

// launcherFor reports the launcher spec a wrapper body should get, or ok=false
// when the wrapper should stay a plain script (launchers off, no compiler, or a
// '#!' line or path the launcher cannot carry).
func launcherFor(wrapperPath string, body []byte) (interp, arg, script string, ok bool) {
	if !wrapperLaunchersWanted() || launcherCompiler() == "" {
		return "", "", "", false
	}
	interp, arg, ok = shebangExec(body)
	if !ok {
		return "", "", "", false
	}
	script = wrapperScriptPath(wrapperPath)
	if !filepath.IsAbs(script) {
		return "", "", "", false
	}
	for _, s := range []string{interp, arg, script} {
		if strings.ContainsAny(s, "\t\n\r\x00") {
			return "", "", "", false
		}
	}
	return interp, arg, script, true
}

// wrapperFormCurrent reports whether the file at wrapperPath already has the
// form writeWrapperFile would give body: a launcher for the right script and
// interpreter when launchers are in use, a plain script otherwise.
func wrapperFormCurrent(wrapperPath string, body []byte, cur wrapperFile) bool {
	interp, arg, script, want := launcherFor(wrapperPath, body)
	if !want {
		return !cur.Launcher
	}
	return cur.Launcher && cur.Interp == interp && cur.Arg == arg && cur.Script == script
}

// cString renders s as a C string literal.
func cString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' || c == '"':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '?':
			b.WriteString(`\?`) // never a trigraph
		case c < 0x20 || c >= 0x7f:
			fmt.Fprintf(&b, `\%03o`, c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// buildLauncher compiles a launcher for interp/arg/script into out.
func buildLauncher(interp, arg, script, out string) error {
	cc := launcherCompiler()
	if cc == "" {
		return errors.New("no C compiler for the wrapper launcher")
	}
	src := strings.NewReplacer(
		"SPEC;", cString(launcherSpecTag+interp+"\t"+arg+"\t"+script)+";",
		"= INTERP;", "= "+cString(interp)+";",
		"= ARG;", "= "+cString(arg)+";",
		"= SCRIPT;", "= "+cString(script)+";",
	).Replace(launcherSource)
	dir, err := os.MkdirTemp("", "brain-launcher-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	cfile := filepath.Join(dir, "launcher.c")
	if err := os.WriteFile(cfile, []byte(src), 0o600); err != nil {
		return err
	}
	bin := filepath.Join(dir, "launcher")
	cmd := exec.Command(cc, "-O2", "-o", bin, cfile) //nolint:gosec // our own generated source
	if outb, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("compiling the wrapper launcher: %v: %s", err, strings.TrimSpace(string(outb)))
	}
	data, err := os.ReadFile(bin) //nolint:gosec // just built
	if err != nil {
		return err
	}
	if gi, ga, gs, ok := parseLauncher(data); !ok || gi != interp || ga != arg || gs != script {
		return errors.New("the compiled wrapper launcher does not carry its exec (compiler stripped it)")
	}
	return writeFileAtomic(out, data, 0o755)
}

// writeWrapperFile installs a generated wrapper at path. With launchers in use
// the body goes to the script beside the bin directory and path becomes (or
// stays) the compiled launcher for it; otherwise path is the script itself and
// any script a launcher left behind is removed. Both steps replace files
// atomically, and the script is in place before the launcher points at it.
func writeWrapperFile(path string, body []byte, mode os.FileMode) error {
	interp, arg, script, ok := launcherFor(path, body)
	if ok {
		if err := writeFileAtomic(script, body, 0o644); err != nil {
			return err
		}
		if cur, err := loadWrapperFile(path); err == nil && cur.Launcher && cur.Interp == interp && cur.Arg == arg && cur.Script == script {
			return os.Chmod(path, mode)
		}
		if err := buildLauncher(interp, arg, script, path); err == nil {
			return os.Chmod(path, mode)
		}
		// No launcher could be built: fall back to the plain script, and stop
		// trying for the rest of this run so every later wrapper does too.
		launcherCCOnce.Do(func() {})
		launcherCC = ""
	}
	if err := writeFileAtomic(path, body, mode); err != nil {
		return err
	}
	removeWrapperScript(path)
	return nil
}

// removeWrapperScript deletes the script behind a launcher at path, if any.
func removeWrapperScript(path string) {
	if err := os.Remove(wrapperScriptPath(path)); err == nil {
		_ = os.Remove(filepath.Dir(wrapperScriptPath(path))) // only when now empty
	}
}

// removeWrapperFile deletes a generated wrapper and the script behind it.
func removeWrapperFile(path string) error {
	err := os.Remove(path)
	removeWrapperScript(path)
	return err
}
