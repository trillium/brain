package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/steveyegge/beads/internal/searchsources"
	"github.com/steveyegge/beads/internal/ui"
)

// sourceSection is one search source's slice of a federated JSON answer. It
// shares the store sections' "store" and "issues" keys so one reader handles
// both; "source" marks it and "error" says why a source gave nothing.
type sourceSection struct {
	Store  string      `json:"store"`
	Source bool        `json:"source"`
	Issues []sourceRow `json:"issues"`
	Error  string      `json:"error,omitempty"`
}

// sourceRow is a source's row as federated JSON shows it. Priority is a
// pointer so a declared P0 stays in the JSON; federatedRow's omitempty int
// cannot tell P0 from none.
type sourceRow struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	IssueType string `json:"issue_type,omitempty"`
	Priority  *int   `json:"priority,omitempty"`
	URL       string `json:"url,omitempty"`
}

// startSearchSources loads the declared sources and starts them against query.
// The returned function waits for them and yields one section per source, in
// name order, with every failure already reported on stderr. Sources never
// block a search: nothing here returns an error.
func startSearchSources(ctx context.Context, query, command string) func() []sourceSection {
	if ctx == nil {
		ctx = context.Background()
	}
	// A source or hook that itself runs a search would start the sources
	// again with no bound; sources answer only a person's own search.
	if insideHook() {
		return func() []sourceSection { return nil }
	}
	defs, loadErrs := searchsources.LoadAll(searchsources.Dir())
	if len(defs) == 0 && len(loadErrs) == 0 {
		return func() []sourceSection { return nil }
	}
	wait := searchsources.RunAll(ctx, defs, searchsources.Request{
		Query: query, Store: currentStoreName(), Command: command,
	})
	return func() []sourceSection {
		var out []sourceSection
		for _, e := range loadErrs {
			name := e.Source
			if name == "" {
				name = strings.TrimSuffix(filepath.Base(e.Path), ".toml")
			}
			out = append(out, failedSource(name, "cannot load "+e.Path+": "+e.Problem))
		}
		for _, r := range wait() {
			out = append(out, sectionFromResult(r))
		}
		sortSourceSections(out)
		return out
	}
}

func sortSourceSections(s []sourceSection) {
	sort.SliceStable(s, func(i, j int) bool { return s[i].Store < s[j].Store })
}

func failedSource(name, why string) sourceSection {
	fmt.Fprintf(os.Stderr, "brain: search source %q: %s\n", name, why)
	return sourceSection{Store: name, Source: true, Issues: []sourceRow{}, Error: why}
}

func sectionFromResult(r searchsources.Result) sourceSection {
	if r.Err != "" {
		return failedSource(r.Name, r.Err)
	}
	sec := sourceSection{Store: r.Name, Source: true, Issues: make([]sourceRow, 0, len(r.Rows))}
	for _, row := range r.Rows {
		fr := sourceRow{ID: row.ID, Title: row.Title, Status: row.Status, IssueType: row.Type, Priority: row.Priority, URL: row.URL}
		sec.Issues = append(sec.Issues, fr)
	}
	return sec
}

// printSourceSections prints each source as === name === after the store
// results, in the federated row format. A source with an empty answer prints
// nothing, like a store with no matches; a failed one prints its one line.
func printSourceSections(sections []sourceSection, leadingBlank bool) {
	printed := 0
	for _, s := range sections {
		if s.Error == "" && len(s.Issues) == 0 {
			continue
		}
		if leadingBlank || printed > 0 {
			fmt.Println()
		}
		printed++
		fmt.Printf("=== %s ===\n", s.Store)
		if s.Error != "" {
			fmt.Printf("source failed: %s\n", s.Error)
			continue
		}
		for _, row := range s.Issues {
			fmt.Println(formatSourceRow(row))
		}
	}
}

func formatSourceRow(row sourceRow) string {
	prio := ""
	if row.Priority != nil {
		prio = fmt.Sprintf("  P%d", *row.Priority)
	}
	return fmt.Sprintf("%s %s%s  %s", ui.RenderStatusIcon(row.Status), row.ID, prio, row.Title)
}

// brainSourceCmd groups the commands that inspect declared search sources.
var brainSourceCmd = &cobra.Command{
	Use:   "source",
	Short: "Search sources declared in sources.d",
	Long: `Search sources are programs declared in ~/.config/brain/sources.d/<name>.toml
(or $BRAIN_SOURCES_DIR). Every brain search runs every declared source
alongside the store query and prints each as an === <name> === section.

See docs/brain/SEARCH_SOURCES.md.`,
	Annotations:   map[string]string{skipStoreAnnotation: "1"},
	SilenceUsage:  true,
	SilenceErrors: true,
}

var brainSourceListCmd = &cobra.Command{
	Use:           "list",
	Short:         "List declared search sources and files that cannot be loaded",
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		dir := searchsources.Dir()
		defs, errs := searchsources.LoadAll(dir)
		if jsonOutput {
			type item struct {
				Name    string `json:"name"`
				Path    string `json:"path"`
				Run     string `json:"run,omitempty"`
				Timeout string `json:"timeout,omitempty"`
				Limit   int    `json:"limit,omitempty"`
				About   string `json:"about,omitempty"`
				Error   string `json:"error,omitempty"`
			}
			out := []item{}
			for _, d := range defs {
				out = append(out, item{Name: d.Name, Path: d.Path, Run: d.Run, Timeout: d.Timeout.String(), Limit: d.Limit, About: d.About})
			}
			for _, e := range errs {
				out = append(out, item{Name: e.Source, Path: e.Path, Error: e.Problem})
			}
			return outputJSON(out)
		}
		if len(defs) == 0 && len(errs) == 0 {
			fmt.Printf("No search sources declared (directory: %s)\n", dir)
			return nil
		}
		for _, d := range defs {
			fmt.Printf("%s  timeout %s  limit %d  %s\n", d.Name, d.Timeout, d.Limit, d.Path)
			if d.About != "" {
				fmt.Printf("    %s\n", d.About)
			}
		}
		for _, e := range errs {
			fmt.Printf("CANNOT LOAD  %s\n    %s\n", e.Path, e.Problem)
		}
		return nil
	},
}

var brainSourceTestCmd = &cobra.Command{
	Use:           "test <name> <words...>",
	Short:         "Run one search source against some words and show what it answers",
	Args:          cobra.MinimumNArgs(2),
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		query := strings.Join(args[1:], " ")
		defs, errs := searchsources.LoadAll(searchsources.Dir())
		for _, e := range errs {
			if e.Source == name || strings.TrimSuffix(filepath.Base(e.Path), ".toml") == name {
				return HandleErrorRespectJSON("search source %q cannot be loaded: %s (%s)", name, e.Problem, e.Path)
			}
		}
		for _, d := range defs {
			if d.Name != name {
				continue
			}
			ctx := rootCtx
			if ctx == nil {
				ctx = context.Background()
			}
			res := searchsources.Run(ctx, d, searchsources.Request{Query: query, Store: currentStoreName(), Command: "source test"})
			if res.Err != "" {
				return HandleErrorRespectJSON("search source %q: %s", name, res.Err)
			}
			sec := sectionFromResult(res)
			if jsonOutput {
				return outputJSON(sec)
			}
			fmt.Printf("=== %s ===\n", sec.Store)
			if len(sec.Issues) == 0 {
				fmt.Println("(no rows)")
			}
			for _, row := range sec.Issues {
				fmt.Println(formatSourceRow(row))
			}
			return nil
		}
		known := make([]string, 0, len(defs))
		for _, d := range defs {
			known = append(known, d.Name)
		}
		return HandleErrorRespectJSON("no search source named %q (declared: %s)", name, strings.Join(known, ", "))
	},
}

func init() {
	brainSourceCmd.AddCommand(brainSourceListCmd, brainSourceTestCmd)
	rootCmd.AddCommand(brainSourceCmd)
}

func hasVisibleSource(sections []sourceSection) bool {
	for _, s := range sections {
		if s.Error != "" || len(s.Issues) > 0 {
			return true
		}
	}
	return false
}
