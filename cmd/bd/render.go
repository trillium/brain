package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/steveyegge/beads/internal/remedy"
	"os"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/steveyegge/beads/internal/brain/exfiltrator"
	"github.com/steveyegge/beads/internal/storage"
	"github.com/steveyegge/beads/internal/types"
)

// markedDeletionSkip is the status an explicit render reports for a bead
// whose "marked-for-deletion" label stands. Not a failure: the render is
// deliberately skipped so the file stays gone until the mark is cleared
// ('bd render-marks clear').
const markedDeletionSkip = "skipped: marked-for-deletion"

var renderCmd = &cobra.Command{
	Use:     "render <id>",
	GroupID: "issues",
	Short:   "Re-render an issue's markdown to the store's exfiltration root",
	Long: `Render the markdown for a single issue and write it to disk under
<exfil-root>/entries/<kind>/<slug>.md.

Exfil root resolves in this order: BRAIN_KNOWLEDGE_ROOT env, dirname($BEADS_DIR),
~/data/brain. Every kind renders — task, knowledge, both, bug, feature, epic,
etc. — there is no kind gate.

Use this when the on-disk markdown has been deleted, corrupted, or written by
an older version of bd. The substrate row is authoritative; the markdown is a
derived view.

A bead carrying the "marked-for-deletion" label (its rendered file was
deleted and the deletion has not been cleared by 'bd render-marks clear')
skips the render and says so: a re-render never silently clears the mark,
and nothing resurrects the deleted file without a human.

The path of the rendered file is printed to stdout. Exit 0 on success.

Examples:
  bd render brain-k00042
  BRAIN_KNOWLEDGE_ROOT=/tmp/work bd render brain-k00042`,
	Args: cobra.ExactArgs(1),
	Run:  runRender,
}

var renderAllCmd = &cobra.Command{
	Use:     "render-all",
	GroupID: "issues",
	Short:   "Re-render every issue's markdown (useful after corruption or root change)",
	Long: `Walk every issue in the substrate and render its markdown to the
configured exfil root.

Beads carrying the "marked-for-deletion" label (their rendered file was
deleted, not yet reviewed) are skipped with a named status line — a
re-render never silently clears the mark.

Failed exfil writes and removals are journaled (<root>/entries/.dirty.jsonl)
and counted by 'bd stores doctor'. render-all replays journaled removals,
then clears each record once its file is repaired or its bead is confirmed
deleted.

For each issue, one tab-separated line is printed to stdout:
  <id>\t<path>\t<status>

where status is "rendered" or "failed: <reason>". A per-issue failure does not
stop the run; the exit code is 0 only if every render succeeded. Otherwise
exit 1 (and individual failure lines on stdout describe what went wrong).

A summary line is emitted on stderr at the end:
  Exfiltrated <ok> / <total> beads to <root>/entries/ (<failed> failed)

With --json, stdout is a single JSON object instead of per-line text:
  { "rendered": N, "failed": N, "total": N, "root": "<path>",
    "results": [ { "id", "path", "status", "error" }, ... ] }`,
	Args: cobra.NoArgs,
	Run:  runRenderAll,
}

func init() {
	renderCmd.ValidArgsFunction = issueIDCompletion
	rootCmd.AddCommand(renderCmd)
	rootCmd.AddCommand(renderAllCmd)
}

func runRender(_ *cobra.Command, args []string) {
	id := args[0]
	ctx := rootCtx

	if store == nil {
		FatalErrorRespectJSON("no active store")
	}

	exf := newBrainExfiltrator(store)
	if exf == nil {
		FatalErrorRespectJSON("exfiltration is disabled (cannot resolve root)")
	}

	issue, err := store.GetIssue(ctx, id)
	if err != nil {
		FatalErrorRespectJSON("%v", err)
	}
	if issue == nil {
		FatalErrorRespectJSON("issue %s not found", id)
	}

	if err := exf.Render(ctx, issue); err != nil {
		// A bead whose deletion mark stands is a deliberate skip, not a
		// failure: the render must not resurrect the file the mark
		// protects, and the mark only leaves the bead via 'bd
		// render-marks clear' — never a re-render.
		if exfiltrator.IsSkipMarked(err) {
			if jsonOutput {
				outputJSON(map[string]interface{}{
					"id":     id,
					"path":   "",
					"status": markedDeletionSkip,
				})
			} else {
				fmt.Printf("skipped: %v\n", err)
			}
			return
		}
		FatalErrorRespectJSON("%v", err)
	}

	path := renderTargetPath(exf, issue)
	emitRenderPath(id, path)
}

type renderAllResult struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

func runRenderAll(_ *cobra.Command, _ []string) {
	ctx := rootCtx

	if store == nil {
		FatalErrorRespectJSON("no active store")
	}

	exf := newBrainExfiltrator(store)
	if exf == nil {
		FatalErrorRespectJSON("exfiltration is disabled (cannot resolve root)")
	}

	if err := replayFailedRemovals(ctx, exf); err != nil {
		FatalErrorRespectJSON("replaying failed removals: %v", err)
	}

	it, err := store.IterIssues(ctx, "", types.IssueFilter{})
	if err != nil {
		FatalErrorRespectJSON("iterating issues: %v", err)
	}
	defer it.Close()

	var (
		results []renderAllResult
		ok      int
		failed  int
	)
	rendered := make(map[string]bool)
	for it.Next(ctx) {
		issue := it.Value()
		if issue == nil {
			continue
		}
		path := renderTargetPath(exf, issue)
		rendered[issue.ID] = false
		if err := exf.Render(ctx, issue); err != nil {
			// Marked-for-deletion beads skip rather than fail — the mark
			// is a pending human review, not corruption.
			if exfiltrator.IsSkipMarked(err) {
				rendered[issue.ID] = true
				results = append(results, renderAllResult{
					ID:     issue.ID,
					Path:   path,
					Status: markedDeletionSkip,
				})
				if !jsonOutput {
					arg, note := remedy.CommandArg(runtime.GOOS, issue.ID, "<id>")
					fmt.Printf("%s\t%s\tskipped: marked-for-deletion (clear with 'bd render-marks clear %s')%s\n", issue.ID, path, arg, note)
				}
				continue
			}
			failed++
			results = append(results, renderAllResult{
				ID:     issue.ID,
				Path:   path,
				Status: "failed",
				Error:  err.Error(),
			})
			if !jsonOutput {
				fmt.Printf("%s\t\tfailed: %v\n", issue.ID, err)
			}
			continue
		}
		ok++
		rendered[issue.ID] = true
		results = append(results, renderAllResult{
			ID:     issue.ID,
			Path:   path,
			Status: "rendered",
		})
		if !jsonOutput {
			fmt.Printf("%s\t%s\trendered\n", issue.ID, path)
		}
	}
	if err := it.Err(); err != nil {
		FatalErrorRespectJSON("iterating issues: %v", err)
	}
	if err := reconcileDirtyRenders(ctx, exf, rendered, issueConfirmedDeleted); err != nil {
		FatalErrorRespectJSON("reconciling failed exfiltrations: %v", err)
	}

	total := ok + failed
	root := renderRoot(exf)

	if jsonOutput {
		payload := map[string]interface{}{
			"rendered": ok,
			"failed":   failed,
			"total":    total,
			"root":     root,
			"results":  results,
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
	} else {
		fmt.Fprintln(os.Stderr, formatRenderAllSummary(ok, total, failed, root))
	}

	if failed > 0 {
		os.Exit(1)
	}
}

// replayFailedRemovals retries journaled removals and clears the ones that
// succeed. It runs before render-all re-renders, so a replayed removal can
// never untrack or delete a file the same run is about to write.
func replayFailedRemovals(ctx context.Context, exf exfiltrator.Exfiltrator) error {
	mx, ok := exf.(*exfiltrator.MarkdownExfiltrator)
	if !ok {
		return nil
	}
	records, err := exfiltrator.DirtyRecords(mx.Root())
	if err != nil {
		return err
	}
	var resolved []exfiltrator.DirtyRecord
	for _, record := range records {
		if record.Op == "remove" && record.Kind != "" && record.Slug != "" && mx.Remove(ctx, record.ID, record.Kind, record.Slug) == nil {
			resolved = append(resolved, record)
		}
	}
	return mx.ResolveDirty(resolved)
}

// reconcileDirtyRenders clears render journal records whose issue was
// re-rendered (or deliberately skipped) in this run, or is confirmed deleted.
func reconcileDirtyRenders(ctx context.Context, exf exfiltrator.Exfiltrator, rendered map[string]bool, deleted func(ctx context.Context, id string) bool) error {
	mx, ok := exf.(*exfiltrator.MarkdownExfiltrator)
	if !ok {
		return nil
	}
	records, err := exfiltrator.DirtyRecords(mx.Root())
	if err != nil {
		return err
	}
	var resolved []exfiltrator.DirtyRecord
	for _, record := range records {
		if record.Op != "render" {
			continue
		}
		if rendered[record.ID] {
			resolved = append(resolved, record)
			continue
		}
		if _, iterated := rendered[record.ID]; !iterated && deleted(ctx, record.ID) {
			resolved = append(resolved, record)
		}
	}
	return mx.ResolveDirty(resolved)
}

func issueConfirmedDeleted(ctx context.Context, id string) bool {
	_, err := store.GetIssue(ctx, id)
	return errors.Is(err, storage.ErrNotFound)
}

func renderRoot(exf exfiltrator.Exfiltrator) string {
	if mx, ok := exf.(*exfiltrator.MarkdownExfiltrator); ok {
		return mx.Root()
	}
	return ""
}

// formatRenderAllSummary builds the one-line confirmation `bd render-all`
// emits on stderr. Extracted so it can be unit-tested without running the
// full verb.
func formatRenderAllSummary(ok, total, failed int, root string) string {
	return fmt.Sprintf("Exfiltrated %d / %d beads to %s/entries/ (%d failed)",
		ok, total, root, failed)
}

// renderTargetPath returns the on-disk path the exfiltrator wrote for issue.
// Falls back to "<exfil-root>/entries/<kind>/" when slug resolution fails, so
// the stdout line is never empty.
func renderTargetPath(exf exfiltrator.Exfiltrator, issue *types.Issue) string {
	mx, ok := exf.(*exfiltrator.MarkdownExfiltrator)
	if !ok {
		return ""
	}
	slug, _, err := mx.SlugFor(issue)
	if err != nil || slug == "" {
		return mx.PathFor(issue.IssueType, "")
	}
	return mx.PathFor(issue.IssueType, slug)
}

func emitRenderPath(id, path string) {
	if jsonOutput {
		payload := map[string]interface{}{
			"id":     id,
			"path":   path,
			"status": "rendered",
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return
	}
	fmt.Println(path)
}
