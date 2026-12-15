package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"
	"github.com/steveyegge/beads/internal/beads"
	"github.com/steveyegge/beads/internal/metrics"
)

var (
	// Version is the upstream beads version (overridden by ldflags at build time)
	Version = "1.3.4"
	// BrainVersion is the brain fork version, set via -ldflags at build time from
	// the most recent brain/vX.Y.Z git tag. Falls back to the in-source default
	// below for manual builds.
	BrainVersion = "0.6.0"
	// Build can be set via ldflags at compile time
	Build = "dev"
	// Commit and branch the git revision the binary was built from (optional ldflag)
	Commit = ""
	Branch = ""
	// Landed records whether the build's commit was an ancestor of origin/main
	// at build time: "yes", "no", or "unknown". Set via ldflags by `make build`.
	// A binary built from an open PR branch reports "no" and is flagged
	// UNLANDED, so drift between what merged and what agents actually run is
	// visible from `bd version` instead of requiring a manual SHA hunt
	// (robots-k2r4).
	// The default is "unknown" so plain `go build`/`go install` — which cannot
	// know about origin/main — says nothing rather than crying wolf.
	Landed = "unknown"
)

// landedSuffix returns the marker appended to human-readable version output for
// a build that is known not to have landed on origin/main. Empty otherwise.
func landedSuffix() string {
	if Landed == "no" {
		return " [UNLANDED — built from a commit not on origin/main]"
	}
	return ""
}

// versionCombinedOnly, when set via `bd version --combined`, prints only the
// canonical combined version token and nothing else.
var versionCombinedOnly bool

// combinedVersion composes the canonical combined version token in SemVer
// build-metadata form: <beadsVersion>+brain.<brainVersion>, e.g.
// "1.1.0-rc.1+brain.0.5.0". It is the single source of truth for the combined
// string, derived from the two existing ldflags-set vars. The beads core stays
// semver-sortable because "+brain.x" is build metadata after "+", which tooling
// ignores when comparing precedence.
func combinedVersion() string {
	return fmt.Sprintf("%s+brain.%s", Version, BrainVersion)
}

var versionCmd = &cobra.Command{
	Use:           "version",
	Short:         "Print version information",
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		evt := metrics.NewCommandEvent("version")
		defer func() {
			if c := metrics.Global(); c != nil {
				c.CloseEventAndAdd(evt)
			}
		}()

		if versionCombinedOnly {
			fmt.Println(combinedVersion())
			return nil
		}

		commit := resolveCommitHash()
		branch := resolveBranch()

		if jsonOutput {
			result := map[string]interface{}{
				"version":  Version,
				"brain":    BrainVersion,
				"combined": combinedVersion(),
				"build":    Build,
			}
			if commit != "" {
				result["commit"] = commit
			}
			if branch != "" {
				result["branch"] = branch
			}
			if st := currentBuildStamp(); st.stamped() {
				result["stamp"] = st
			}
			// Only report landedness when the build actually determined it;
			// "unknown" stays absent rather than asserting a guess.
			if Landed == "yes" || Landed == "no" {
				result["landed"] = Landed == "yes"
			}
			if err := outputJSON(result); err != nil {
				return err
			}
		} else {
			fmt.Println(buildVersionLine())
		}

		if !jsonOutput {
			if line := currentBuildStamp().stampLine(); line != "" {
				fmt.Println("  " + line)
			}
		}

		// Check for multiple bd binaries in PATH
		if dups := findDuplicateBinaries(); len(dups) > 1 {
			fmt.Fprintf(os.Stderr, "\nWarning: multiple 'bd' binaries found in PATH:\n")
			for _, p := range dups {
				fmt.Fprintf(os.Stderr, "  %s\n", p)
			}
			fmt.Fprintf(os.Stderr, "The first one is being used. Remove duplicates to avoid confusion.\n")
		}
		return nil
	},
}

func init() {
	versionCmd.Flags().BoolVar(&versionCombinedOnly, "combined", false, "print only the canonical combined version token (<beadsVersion>+brain.<brainVersion>)")
	rootCmd.AddCommand(versionCmd)
}

var readBuildInfo = debug.ReadBuildInfo

func resolveCommitHash() string {
	if Commit != "" {
		return Commit
	}

	if info, ok := readBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && setting.Value != "" {
				return setting.Value
			}
		}
	}

	return ""
}

func shortCommit(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}

func resolveBranch() string {
	if Branch != "" {
		return Branch
	}

	// Try to get branch from build info (build-time VCS detection)
	if info, ok := readBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.branch" && setting.Value != "" {
				return setting.Value
			}
		}
	}

	// Fallback: try to get branch from git at runtime
	// Use symbolic-ref to work in fresh repos without commits
	// Uses CWD repo context since this shows user's current branch
	if rc, err := beads.GetRepoContext(); err == nil {
		cmd := rc.GitCmdCWD(context.Background(), "symbolic-ref", "--short", "HEAD")
		if output, err := cmd.Output(); err == nil {
			if branch := strings.TrimSpace(string(output)); branch != "" && branch != "HEAD" {
				return branch
			}
		}
	}

	return ""
}

// findDuplicateBinaries searches PATH for all "bd" executables.
// Returns their full paths. If len > 1, there are duplicates.
func findDuplicateBinaries() []string {
	name := "bd"
	if runtime.GOOS == "windows" {
		name = "bd.exe"
	}

	seen := make(map[string]bool)
	var paths []string

	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		candidate := filepath.Join(dir, name)
		// Resolve symlinks so we don't double-count
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			// Try the raw path (might be a valid binary without symlinks)
			resolved = candidate
		}
		info, err := os.Stat(candidate)
		if err != nil {
			continue
		}
		if info.IsDir() {
			continue
		}
		if !seen[resolved] {
			seen[resolved] = true
			paths = append(paths, candidate)
		}
	}
	return paths
}

// buildVersionLine is the first line 'bd version' prints, with the build and
// commit. A bare version number is not an identity: Homebrew's stock bd prints
// the same 1.3.4 as the brain build, so anything that records which build runs
// must record this whole line.
func buildVersionLine() string {
	commit := resolveCommitHash()
	branch := resolveBranch()
	switch {
	case commit != "" && branch != "":
		return fmt.Sprintf("bd version %s (%s: %s@%s)%s", combinedVersion(), Build, branch, shortCommit(commit), landedSuffix())
	case commit != "":
		return fmt.Sprintf("bd version %s (%s: %s)%s", combinedVersion(), Build, shortCommit(commit), landedSuffix())
	}
	return fmt.Sprintf("bd version %s (%s)%s", combinedVersion(), Build, landedSuffix())
}

// buildLine is the build identity recorded in the shared registry: version,
// build and commit, as 'bd version' prints them but without the branch (which
// is the caller's working directory's) and the UNLANDED sentence. A bare version
// is not an identity, since Homebrew's stock bd prints the same 1.3.4. It is
// clipped to 64 bytes, the width of brain_registry_machines.bd_version: Dolt
// refuses a longer value and the sync that wrote it would stop reporting.
func buildLine() string {
	line := fmt.Sprintf("%s (%s", combinedVersion(), Build)
	if commit := resolveCommitHash(); commit != "" {
		line += ": " + shortCommit(commit)
	}
	return clipText(line+")", 64)
}
