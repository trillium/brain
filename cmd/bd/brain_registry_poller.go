package main

// The launchd poller: the backstop that keeps an idle machine converged. It
// runs 'brain stores sync' at load and every five minutes. Sync installs it
// automatically when missing; pass --no-poller to skip that installation.
// A Mac whose own configuration already runs that sync as a system daemon
// (nix-darwin declares one on some fleet Macs) gets only the host check.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/spf13/cobra"
)

const (
	pollerLabel        = "com.brain.stores-sync"
	hostCheckLabel     = "com.brain.host-check"
	hostCheckSecs      = 3600
	hostCheckNice      = 10
	pollerDefaultSecs  = 300
	pollerLogDirPath   = "Library/Logs/brain"
	pollerPlistDirPath = "Library/LaunchAgents"
)

var pollerPlistTmpl = template.Must(template.New("plist").Parse(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>{{.Label}}</string>
  <key>ProgramArguments</key>
  <array>
    <string>{{.Wrapper}}</string>
{{- range .Args}}
    <string>{{.}}</string>
{{- end}}
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>StartInterval</key>
  <integer>{{.Interval}}</integer>
  <key>ThrottleInterval</key>
  <integer>30</integer>
  <key>ProcessType</key>
  <string>Background</string>
  <key>LowPriorityIO</key>
  <true/>
{{- if .Nice}}
  <key>Nice</key>
  <integer>{{.Nice}}</integer>
{{- end}}
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key>
    <string>{{.Path}}</string>
  </dict>
  <key>StandardOutPath</key>
  <string>{{.Log}}</string>
  <key>StandardErrorPath</key>
  <string>{{.Log}}</string>
</dict>
</plist>
`))

type pollerSpec struct {
	Label    string
	Wrapper  string
	Args     []string
	Interval int
	Path     string
	Log      string
	Nice     int
}

// renderPollerPlist renders the launch agent. Logs go under ~/Library/Logs/brain/.
func renderPollerPlist(home, wrapper string, interval int) (string, error) {
	if wrapper == "" {
		wrapper = filepath.Join(home, ".local", "bin", "brain")
	}
	return renderLaunchdJobPlist(pollerLabel, home, wrapper,
		[]string{"stores", "sync", "--quiet", "--trigger", "timer"}, interval, "stores-sync.log")
}

// renderHostCheckPlist renders the launch agent that runs the host's own
// self-check every hour and reports it to the shared database. It carries the
// same explicit PATH as every job rendered here, ~/.local/bin first: launchd's
// own default (/usr/bin:/bin:/usr/sbin:/sbin) lists no store command, so a job
// without one would judge every store "not on this PATH" every hour.
func renderHostCheckPlist(home, wrapper string) (string, error) {
	if wrapper == "" {
		wrapper = filepath.Join(home, ".local", "bin", "brain")
	}
	return renderLaunchdJobPlistNice(hostCheckLabel, home, wrapper,
		[]string{"stores", "verify-host", "--report", "--quiet", "--timeout", hostCheckTimeout.String()}, hostCheckSecs, "host-check.log", hostCheckNice)
}

// renderLaunchdJobPlist renders a launch agent that runs wrapper with args at
// load and every interval seconds, logging to ~/Library/Logs/brain/<logName>.
func renderLaunchdJobPlist(label, home, wrapper string, args []string, interval int, logName string) (string, error) {
	return renderLaunchdJobPlistNice(label, home, wrapper, args, interval, logName, 0)
}

// renderLaunchdJobPlistNice is renderLaunchdJobPlist with a scheduling nice
// value (0 leaves the key out).
func renderLaunchdJobPlistNice(label, home, wrapper string, args []string, interval int, logName string, nice int) (string, error) {
	if interval < 60 {
		return "", fmt.Errorf("interval %ds is too short (minimum 60)", interval)
	}
	if !filepath.IsAbs(wrapper) {
		return "", fmt.Errorf("--wrapper must be an absolute path, got %q", wrapper)
	}
	escaped := make([]string, len(args))
	for i, a := range args {
		escaped[i] = xmlEscape(a)
	}
	spec := pollerSpec{
		Label:    label,
		Wrapper:  xmlEscape(wrapper),
		Args:     escaped,
		Interval: interval,
		Path:     xmlEscape(strings.Join([]string{filepath.Join(home, ".local", "bin"), "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin"}, ":")),
		Log:      xmlEscape(filepath.Join(home, pollerLogDirPath, logName)),
		Nice:     nice,
	}
	var b bytes.Buffer
	if err := pollerPlistTmpl.Execute(&b, spec); err != nil {
		return "", err
	}
	return b.String(), nil
}

func pollerPlistFile() string {
	return homeFile(filepath.Join(pollerPlistDirPath, pollerLabel+".plist"))
}

func hostCheckPlistFile() string {
	return homeFile(filepath.Join(pollerPlistDirPath, hostCheckLabel+".plist"))
}

// hostCheckInstalled reports whether the host-check launch agent file is in place.
func hostCheckInstalled() bool { return plistPresent(hostCheckPlistFile()) }

// launchdLoaded reports whether launchd has the job loaded in this user's gui domain.
func launchdLoaded(label string) bool {
	return launchdLoadedIn("gui/"+strconv.Itoa(os.Getuid()), label)
}

// launchdLoadedIn reports whether launchd has the job loaded in domain. Reading
// the system domain needs no root.
func launchdLoadedIn(domain, label string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "launchctl", "print", domain+"/"+label).Run() == nil //nolint:gosec // domain and label come from this file, never from input
}

// hostCheckLoaded reports whether launchd has the host-check job loaded. Tests replace it.
var hostCheckLoaded = func() bool { return launchdLoaded(hostCheckLabel) }

// pollerDaemonPlistFile is where a system daemon with the poller's own label
// lives when the Mac's configuration runs the sync itself. nix-darwin's
// launchd.daemons writes it there, owned by root, so brain only ever reads it.
// TestMain points it at a path that cannot exist: no test may read the
// machine it runs on.
var pollerDaemonPlistFile = "/Library/LaunchDaemons/" + pollerLabel + ".plist"

var daemonUserNameRE = regexp.MustCompile(`<key>UserName</key>\s*<string>([^<]*)</string>`)

// pollerDaemonInstalled reports whether a system daemon runs the sync for this
// user: its plist names this user as UserName. A daemon for another user or
// for root, or a plist that is unreadable or binary, does not count, and brain
// installs its own launch agent as it did before.
func pollerDaemonInstalled() bool {
	body, err := os.ReadFile(pollerDaemonPlistFile)
	if err != nil {
		return false
	}
	m := daemonUserNameRE.FindSubmatch(body)
	if m == nil {
		return false
	}
	u, err := user.Current()
	return err == nil && string(m[1]) == u.Username
}

// pollerAgentInstalled reports whether brain's own sync launch agent file is in place.
func pollerAgentInstalled() bool { return plistPresent(pollerPlistFile()) }

// pollerInstalled reports whether something runs the sync poller here:
// brain's own launch agent or the system daemon.
func pollerInstalled() bool { return pollerAgentInstalled() || pollerDaemonInstalled() }

func plistPresent(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

var (
	pollerWrapper  string
	pollerInterval int
	pollerNoLoad   bool
	pollerDryRun   bool
)

var brainStoresPollerCmd = &cobra.Command{
	Use:   "poller",
	Short: "The per-machine launchd jobs: 'brain stores sync' and the hourly host check (print, install, uninstall, status)",
	Long: `The poller is the backstop that keeps an idle machine converged: launchd runs
'brain stores sync --quiet' at load and every 5 minutes, logging under
~/Library/Logs/brain/stores-sync.log. A laptop that slept for a week converges
within one tick of waking, in one step.

It also installs com.brain.host-check: every hour, at low priority, launchd runs
'brain stores verify-host --report --quiet --timeout 2m0s', which checks this machine's store
commands under the PATHs its agents use and writes the result to the shared
database (log ~/Library/Logs/brain/host-check.log). 'brain stores doctor --fleet'
reads those reports from every machine. The job sets its own PATH, with
~/.local/bin first, because launchd's default PATH lists no store command.

A Mac whose own configuration runs that sync as a system daemon, a
/Library/LaunchDaemons/com.brain.stores-sync.plist whose UserName is this user
(nix-darwin writes one), already has its poller: install then writes and loads
only com.brain.host-check, sync installs only that when it is missing, and
status reports the daemon. Brain never writes or removes the daemon.

  brain stores poller print        both launch agent plists, nothing written
  brain stores poller install      write both plists under ~/Library/LaunchAgents and load them
  brain stores poller uninstall    unload and remove both (sync is idempotent; stopping only stops catch-up and self-reports)
  brain stores poller status       are both installed and loaded`,
	Run: func(cmd *cobra.Command, _ []string) { _ = cmd.Help() },
}

var brainStoresPollerPrintCmd = &cobra.Command{
	Use:   "print",
	Short: "Print both launch agent plists (writes nothing)",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, _ []string) {
		home, _ := os.UserHomeDir()
		text, err := pollerPrintText(home, pollerWrapper, pollerInterval)
		if err != nil {
			FatalError("%v", err)
		}
		fmt.Print(text)
	},
}

// pollerPrintText is both plists, each under a "# <path>" line.
func pollerPrintText(home, wrapper string, interval int) (string, error) {
	body, err := renderPollerPlist(home, wrapper, interval)
	if err != nil {
		return "", err
	}
	check, err := renderHostCheckPlist(home, wrapper)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("# %s\n%s\n# %s\n%s", pollerPlistFile(), body, hostCheckPlistFile(), check), nil
}

// installPoller writes the sync launch agent and the host-check launch agent
// and (unless noLoad) loads both; where the system daemon runs the sync, it
// writes and loads only the host check. wrapper "" means ~/.local/bin/brain;
// interval is the sync job's (the host check always runs hourly). It returns
// the summary to print.
func installPoller(wrapper string, interval int, noLoad, dryRun bool) (string, error) {
	home, _ := os.UserHomeDir()
	syncBody, err := renderPollerPlist(home, wrapper, interval)
	if err != nil {
		return "", err
	}
	checkBody, err := renderHostCheckPlist(home, wrapper)
	if err != nil {
		return "", err
	}
	if wrapper == "" {
		wrapper = filepath.Join(home, ".local", "bin", "brain")
	}
	type job struct{ label, plist, body, log string }
	var jobs []job
	var out strings.Builder
	if pollerDaemonInstalled() {
		verb := "left"
		if dryRun {
			verb = "would leave"
		}
		fmt.Fprintf(&out, "%s %s to the system daemon %s, which runs it for this user\n", verb, pollerLabel, pollerDaemonPlistFile)
	} else {
		jobs = append(jobs, job{pollerLabel, pollerPlistFile(), syncBody, "stores-sync.log"})
	}
	jobs = append(jobs, job{hostCheckLabel, hostCheckPlistFile(), checkBody, "host-check.log"})
	logDir := filepath.Join(home, pollerLogDirPath)
	if dryRun {
		for _, j := range jobs {
			fmt.Fprintf(&out, "would write %s\nwould create %s\nwould run: launchctl bootstrap gui/%d %s\n", j.plist, logDir, os.Getuid(), j.plist)
		}
		return out.String(), nil
	}
	if runtime.GOOS != "darwin" && !noLoad {
		return "", errors.New("launchd is macOS only; use --no-load to just write the plist")
	}
	if st, err := os.Stat(wrapper); err != nil || st.Mode()&0o111 == 0 {
		return "", fmt.Errorf("%s is not an executable wrapper; pass --wrapper <path to the brain wrapper>", wrapper)
	}
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return "", fmt.Errorf("creating %s: %v", logDir, err)
	}
	for _, j := range jobs {
		if err := writeFileAtomic(j.plist, []byte(j.body), 0o644); err != nil {
			return "", fmt.Errorf("writing %s: %v", j.plist, err)
		}
		if noLoad {
			fmt.Fprintf(&out, "wrote %s (not loaded)\n", j.plist)
			continue
		}
		domain := "gui/" + strconv.Itoa(os.Getuid())
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		_ = exec.CommandContext(ctx, "launchctl", "bootout", domain+"/"+j.label).Run() // reload cleanly
		cmdOut, err := exec.CommandContext(ctx, "launchctl", "bootstrap", domain, j.plist).CombinedOutput()
		cancel()
		if err != nil {
			return "", fmt.Errorf("launchctl bootstrap of %s failed: %v: %s", j.label, err, strings.TrimSpace(string(cmdOut)))
		}
		secs := interval
		if j.label == hostCheckLabel {
			secs = hostCheckSecs
		}
		fmt.Fprintf(&out, "installed %s (every %ds and at load); log: %s/%s\n", j.label, secs, logDir, j.log)
	}
	return out.String(), nil
}

// installPollerFn is what 'brain stores sync' calls to self-install the poller.
// Tests replace it (nothing in the tests may touch launchd).
var installPollerFn = installPoller

// pollerLoaded reports whether launchd has the poller loaded: brain's own
// agent in the gui domain, or the system daemon in the system domain. Tests
// replace it.
var pollerLoaded = func() bool {
	return launchdLoaded(pollerLabel) || pollerDaemonInstalled() && launchdLoadedIn("system", pollerLabel)
}

var brainStoresPollerInstallCmd = &cobra.Command{
	Use:   "install",
	Short: "Install and load both launch agents (sync and host check) on this machine",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, _ []string) {
		msg, err := installPoller(pollerWrapper, pollerInterval, pollerNoLoad, pollerDryRun)
		if err != nil {
			FatalError("%v", err)
		}
		fmt.Print(msg)
	},
}

var brainStoresPollerUninstallCmd = &cobra.Command{
	Use:   "uninstall",
	Short: "Unload and remove both launch agents",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, _ []string) {
		for _, j := range []struct{ label, plist string }{{pollerLabel, pollerPlistFile()}, {hostCheckLabel, hostCheckPlistFile()}} {
			if pollerDryRun {
				fmt.Printf("would run: launchctl bootout gui/%d/%s and remove %s\n", os.Getuid(), j.label, j.plist)
				continue
			}
			if !pollerNoLoad && runtime.GOOS == "darwin" {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				_ = exec.CommandContext(ctx, "launchctl", "bootout", "gui/"+strconv.Itoa(os.Getuid())+"/"+j.label).Run()
				cancel()
			}
			if err := os.Remove(j.plist); err != nil && !os.IsNotExist(err) {
				FatalError("removing %s: %v", j.plist, err)
			}
		}
		if pollerDryRun {
			return
		}
		if pollerDaemonInstalled() {
			fmt.Printf("brain's launch agents removed; %s still runs as the system daemon %s, which brain does not install or remove\n", pollerLabel, pollerDaemonPlistFile)
			return
		}
		fmt.Println("poller and host check removed; 'brain stores sync' still works by hand and on every command")
	},
}

var brainStoresPollerStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Say whether both launch agents are installed and loaded",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, _ []string) {
		if !printPollerStatus(os.Stdout) {
			os.Exit(1)
		}
	},
}

// printPollerStatus prints both launch agents' state and reports whether both
// are installed and loaded.
func printPollerStatus(w io.Writer) bool {
	daemon, agent := pollerDaemonInstalled(), pollerAgentInstalled()
	installed := daemon || agent
	loaded := pollerLoaded()
	applied, _ := readAppliedState()
	checkInstalled, checkLoaded := hostCheckInstalled(), hostCheckLoaded()
	if jsonOutput {
		_ = outputJSON(map[string]any{"installed": installed, "loaded": loaded, "label": pollerLabel, "system_daemon": daemon, "launch_agent": agent,
			"applied_epoch": applied.Epoch, "applied_at": applied.AppliedAt,
			"host_check": map[string]any{"installed": checkInstalled, "loaded": checkLoaded, "label": hostCheckLabel}})
	} else {
		fmt.Fprintf(w, "%s: installed=%v loaded=%v%s; last applied epoch %d at %s\n", pollerLabel, installed, loaded, pollerSourceNote(daemon, agent), applied.Epoch, applied.AppliedAt)
		fmt.Fprintf(w, "%s: installed=%v loaded=%v\n", hostCheckLabel, checkInstalled, checkLoaded)
	}
	return installed && loaded && checkInstalled && checkLoaded
}

// pollerSourceNote says, for the status line, what runs the sync when the
// system daemon does, and names a launch agent of brain's beside it: two jobs
// then run every sync.
func pollerSourceNote(daemon, agent bool) string {
	switch {
	case daemon && agent:
		return fmt.Sprintf(" (system daemon %s, and brain's own launch agent %s runs the same sync beside it: 'brain stores poller uninstall' then 'brain stores poller install' leaves the daemon as the only sync job)", pollerDaemonPlistFile, pollerPlistFile())
	case daemon:
		return fmt.Sprintf(" (system daemon %s)", pollerDaemonPlistFile)
	}
	return ""
}

func init() {
	for _, c := range []*cobra.Command{brainStoresPollerPrintCmd, brainStoresPollerInstallCmd} {
		c.Flags().StringVar(&pollerWrapper, "wrapper", "", "Absolute path of the brain wrapper the job runs (default ~/.local/bin/brain)")
		c.Flags().IntVar(&pollerInterval, "interval", pollerDefaultSecs, "Seconds between sync runs (the host check always runs hourly)")
	}
	brainStoresPollerInstallCmd.Flags().BoolVar(&pollerNoLoad, "no-load", false, "Write the plist but do not run launchctl")
	brainStoresPollerInstallCmd.Flags().BoolVar(&pollerDryRun, "dry-run", false, "Say what would be done and change nothing")
	brainStoresPollerUninstallCmd.Flags().BoolVar(&pollerNoLoad, "no-load", false, "Remove the plist without running launchctl")
	brainStoresPollerUninstallCmd.Flags().BoolVar(&pollerDryRun, "dry-run", false, "Say what would be done and change nothing")
	brainStoresPollerCmd.AddCommand(brainStoresPollerPrintCmd, brainStoresPollerInstallCmd, brainStoresPollerUninstallCmd, brainStoresPollerStatusCmd)
	brainStoresCmd.AddCommand(brainStoresPollerCmd)
}
