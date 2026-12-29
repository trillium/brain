package main

// Source: a fleet Mac whose nix-darwin configuration runs 'brain stores sync'
// as the system daemon system/com.brain.stores-sync got brain's own user agent
// of the same label installed beside it by 'brain stores sync' and
// 'brain stores poller install', so two jobs ran every sync. Brain must count
// the daemon as the poller there and install only com.brain.host-check.

import (
	"bytes"
	"context"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// nixDarwinDaemonPlist is the daemon plist nix-darwin's launchd.daemons writes
// on a fleet Mac (read from /Library/LaunchDaemons on one), for account name.
func nixDarwinDaemonPlist(name string) string {
	home := "/Users/" + name
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple Computer//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>EnvironmentVariables</key>
	<dict>
		<key>HOME</key>
		<string>` + home + `</string>
		<key>PATH</key>
		<string>` + home + `/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin</string>
		<key>USER</key>
		<string>` + name + `</string>
	</dict>
	<key>Label</key>
	<string>com.brain.stores-sync</string>
	<key>LowPriorityIO</key>
	<true/>
	<key>ProcessType</key>
	<string>Background</string>
	<key>ProgramArguments</key>
	<array>
		<string>/bin/sh</string>
		<string>-c</string>
		<string>/bin/wait4path /nix/store &amp;&amp; exec ` + home + `/.local/bin/brain stores sync --quiet --trigger timer</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>StandardErrorPath</key>
	<string>` + home + `/Library/Logs/brain/stores-sync.log</string>
	<key>StandardOutPath</key>
	<string>` + home + `/Library/Logs/brain/stores-sync.log</string>
	<key>StartInterval</key>
	<integer>300</integer>
	<key>ThrottleInterval</key>
	<integer>30</integer>
	<key>UserName</key>
	<string>` + name + `</string>
	<key>WorkingDirectory</key>
	<string>` + home + `</string>
</dict>
</plist>`
}

// withSystemDaemon puts a nix-darwin daemon plist for account name where brain
// looks for one, for this test only.
func withSystemDaemon(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "LaunchDaemons", pollerLabel+".plist")
	mustWrite(t, path, nixDarwinDaemonPlist(name), 0o444)
	orig := pollerDaemonPlistFile
	pollerDaemonPlistFile = path
	t.Cleanup(func() { pollerDaemonPlistFile = orig })
	return path
}

func currentAccount(t *testing.T) string {
	t.Helper()
	u, err := user.Current()
	if err != nil {
		t.Fatalf("no current user: %v", err)
	}
	return u.Username
}

func TestPollerInstalledCountsTheSystemDaemonOnlyForThisUser(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if pollerInstalled() {
		t.Fatal("a fresh HOME with no daemon has no poller")
	}
	withSystemDaemon(t, "someone-else")
	if pollerInstalled() {
		t.Error("a daemon that runs the sync for another account is not this user's poller")
	}
	withSystemDaemon(t, currentAccount(t))
	if !pollerInstalled() {
		t.Error("the system daemon that runs the sync for this user is the poller")
	}
}

func TestPollerInstallBesideASystemDaemonWritesOnlyTheHostCheck(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	wrapper := filepath.Join(home, "brain")
	mustWrite(t, wrapper, "#!/bin/sh\n", 0o755)
	daemon := withSystemDaemon(t, currentAccount(t))

	msg, err := installPoller(wrapper, 300, true, true)
	if err != nil || strings.Contains(msg, "would write "+pollerPlistFile()) || !strings.Contains(msg, "would write "+hostCheckPlistFile()) ||
		!strings.Contains(msg, "would leave "+pollerLabel+" to the system daemon "+daemon) {
		t.Fatalf("a dry run beside the daemon names only the host check: %v\n%s", err, msg)
	}

	msg, err = installPoller(wrapper, 300, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "Library/LaunchAgents", pollerLabel+".plist")); !os.IsNotExist(err) {
		t.Errorf("brain wrote its own %s agent beside the daemon (stat: %v)", pollerLabel, err)
	}
	written, err := os.ReadFile(filepath.Join(home, "Library/LaunchAgents", hostCheckLabel+".plist"))
	if err != nil || plistValue(t, string(written), "Label") != hostCheckLabel {
		t.Fatalf("the host check must still be installed: %v", err)
	}
	if !strings.Contains(msg, "left "+pollerLabel+" to the system daemon "+daemon) || strings.Count(msg, "wrote ") != 1 {
		t.Errorf("install says it left the sync to the daemon and wrote one agent:\n%s", msg)
	}
}

func TestPollerInstallBesideAnotherUsersDaemonWritesBothAgents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	wrapper := filepath.Join(home, "brain")
	mustWrite(t, wrapper, "#!/bin/sh\n", 0o755)
	withSystemDaemon(t, "someone-else")
	if _, err := installPoller(wrapper, 300, true, false); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{pollerLabel, hostCheckLabel} {
		if _, err := os.Stat(filepath.Join(home, "Library/LaunchAgents", label+".plist")); err != nil {
			t.Errorf("%s must be written when no daemon runs this user's sync: %v", label, err)
		}
	}
}

func TestSyncBesideASystemDaemonInstallsOnlyAMissingHostCheck(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the poller is a launchd agent")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	withSystemDaemon(t, currentAccount(t))
	calls := 0
	origInstall := installPollerFn
	t.Cleanup(func() { installPollerFn = origInstall })
	installPollerFn = func(string, int, bool, bool) (string, error) {
		calls++
		mustWrite(t, filepath.Join(home, "Library/LaunchAgents", hostCheckLabel+".plist"), "<plist/>\n", 0o644)
		return "", nil
	}
	out := captureIdentityStdout(t, ensurePollerInstalled)
	if calls != 1 || strings.Count(strings.TrimSpace(out), "\n") != 0 || !strings.Contains(out, "runs here as a system daemon") ||
		!strings.Contains(out, "installed the missing "+hostCheckLabel) {
		t.Errorf("a missing host check is installed once, in one line: calls=%d out=%q", calls, out)
	}
	// The daemon and the host check are both in place: no install, no output,
	// although brain's own sync agent is absent.
	if out := captureIdentityStdout(t, ensurePollerInstalled); out != "" || calls != 1 {
		t.Errorf("second run: calls=%d out=%q", calls, out)
	}
}

func TestPollerStatusReportsTheSystemDaemonAndAnAgentBesideIt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	daemon := withSystemDaemon(t, currentAccount(t))
	origLoaded, origSync := hostCheckLoaded, pollerLoaded
	t.Cleanup(func() { hostCheckLoaded, pollerLoaded = origLoaded, origSync })
	pollerLoaded, hostCheckLoaded = func() bool { return true }, func() bool { return true }
	mustWrite(t, filepath.Join(home, "Library/LaunchAgents", hostCheckLabel+".plist"), "<plist/>\n", 0o644)

	var st bytes.Buffer
	if !printPollerStatus(&st) || !strings.Contains(st.String(), pollerLabel+": installed=true loaded=true (system daemon "+daemon+")") {
		t.Fatalf("the daemon and the host check make a healthy status:\n%s", st.String())
	}

	mustWrite(t, filepath.Join(home, "Library/LaunchAgents", pollerLabel+".plist"), "<plist/>\n", 0o644)
	st.Reset()
	printPollerStatus(&st)
	if !strings.Contains(st.String(), "brain's own launch agent "+filepath.Join(home, "Library/LaunchAgents", pollerLabel+".plist")+" runs the same sync beside it") {
		t.Errorf("status names an agent that runs the sync beside the daemon:\n%s", st.String())
	}
}

func TestRolloutSyncScriptPassesNoPollerOnlyBesideThisUsersDaemon(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("BRAIN_REMOTE", "")
	bin := filepath.Join(home, ".local", "bin")
	// The machine's brain prints the arguments its sync was given; the
	// --help it answers decides whether it knows --no-poller.
	brainWith := func(help string) {
		mustWrite(t, filepath.Join(bin, "brain"), "#!/bin/sh\nif [ \"$3\" = --help ]; then echo '"+help+"'; exit 0; fi\necho \"args: $*\"\n", 0o755)
	}
	knowsFlag := "      --no-poller        Do not install the launchd poller when this machine lacks it"
	oldBuild := "      --quiet            Print only when something changed or failed"
	x := sshRolloutExec{self: "here"}
	m := fleetMember{Name: "here", SSH: "here"}
	run := func() string {
		t.Helper()
		out, exit, err := x.Exec(context.Background(), m, scriptSync(), nil)
		if err != nil || exit != 0 {
			t.Fatalf("sync script: %v exit %d: %s", err, exit, out)
		}
		return strings.TrimSpace(out)
	}

	brainWith(knowsFlag)
	if got := run(); got != "args: stores sync" {
		t.Errorf("no daemon: %q, want the plain sync", got)
	}
	withSystemDaemon(t, "someone-else")
	if got := run(); got != "args: stores sync" {
		t.Errorf("another account's daemon: %q, want the plain sync", got)
	}
	withSystemDaemon(t, currentAccount(t))
	if got := run(); got != "args: stores sync --no-poller" {
		t.Errorf("this user's daemon: %q, want --no-poller", got)
	}
	brainWith(oldBuild)
	if got := run(); got != "args: stores sync" {
		t.Errorf("a build without the flag: %q, want the plain sync", got)
	}

	// A client's own binary gets the same decision.
	client := filepath.Join(bin, "bd")
	mustWrite(t, client, "#!/bin/sh\nif [ \"$3\" = --help ]; then echo '"+knowsFlag+"'; exit 0; fi\necho \"args: $*\"\n", 0o755)
	out, exit, err := x.Exec(context.Background(), m, scriptSyncClient(client), nil)
	if err != nil || exit != 0 || strings.TrimSpace(out) != "args: stores sync --no-poller" {
		t.Errorf("client beside this user's daemon: %v exit %d: %q", err, exit, out)
	}
}

// Once the fleet Macs stop carrying brain's own agent, the doctor there must
// not warn that the poller is missing, nor offer 'poller install' as the fix.
func TestDoctorPollerCheckAcceptsTheSystemDaemon(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	origSync := pollerLoaded
	t.Cleanup(func() { pollerLoaded = origSync })
	pollerLoaded = func() bool { return true }
	pollerFindings := func() []healthFinding {
		env := defaultHealthEnv(home)
		env.GOOS = "darwin"
		return findingsByCheck(collectHealthFacts(env, nil).Findings)[checkPoller]
	}

	if got := pollerFindings(); len(got) != 1 || !strings.Contains(got[0].Detail, "not installed") {
		t.Fatalf("baseline, no agent and no daemon: %+v", got)
	}
	daemon := withSystemDaemon(t, currentAccount(t))
	if got := pollerFindings(); len(got) != 0 {
		t.Errorf("the loaded system daemon is the poller, so no finding: %+v", got)
	}

	pollerLoaded = func() bool { return false }
	got := pollerFindings()
	if len(got) != 1 || !strings.Contains(got[0].Detail, "system daemon "+daemon+", which is not loaded") ||
		got[0].Fix != "sudo launchctl bootstrap system "+daemon {
		t.Errorf("an unloaded daemon is reported with the command that loads it, not 'poller install': %+v", got)
	}
}
