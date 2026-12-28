//go:build cgo

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
)

// bdSearch runs "bd search" with the given args and returns stdout.
func bdSearch(t *testing.T, bd, dir string, args ...string) string {
	t.Helper()
	fullArgs := append([]string{"search"}, args...)
	cmd := exec.Command(bd, fullArgs...)
	cmd.Dir = dir
	cmd.Env = bdEnv(dir)
	stdout, stderr, err := runCommandBuffers(t, cmd)
	if err != nil {
		t.Fatalf("bd search %s failed: %v\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), err, stdout.String(), stderr.String())
	}
	return stdout.String()
}

// bdSearchFail runs "bd search" and returns combined output from an expected failure.
func bdSearchFail(t *testing.T, bd, dir string, args ...string) string {
	t.Helper()
	fullArgs := append([]string{"search"}, args...)
	cmd := exec.Command(bd, fullArgs...)
	cmd.Dir = dir
	cmd.Env = bdEnv(dir)
	stdout, stderr, err := runCommandBuffers(t, cmd)
	if err == nil {
		t.Fatalf("expected bd search %s to fail, got:\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), stdout.String(), stderr.String())
	}
	return stdout.String() + stderr.String()
}

// bdSearchJSON runs "bd search --json" and returns parsed results.
func bdSearchJSON(t *testing.T, bd, dir string, args ...string) []map[string]interface{} {
	t.Helper()
	fullArgs := append([]string{"search", "--json"}, args...)
	cmd := exec.Command(bd, fullArgs...)
	cmd.Dir = dir
	cmd.Env = bdEnv(dir)
	stdout, stderr, err := runCommandBuffers(t, cmd)
	if err != nil {
		t.Fatalf("bd search --json %s failed: %v\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), err, stdout.String(), stderr.String())
	}
	s := strings.TrimSpace(stdout.String())
	start := strings.Index(s, "[")
	if start < 0 {
		// No results — empty array
		return nil
	}
	var results []map[string]interface{}
	if err := json.Unmarshal([]byte(s[start:]), &results); err != nil {
		t.Fatalf("parse search JSON: %v\n%s", err, s)
	}
	return results
}

func TestEmbeddedSearchQueryStatusAssigneeLabels(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "sr")

	// Create test fixtures
	taskA := bdCreate(t, bd, dir, "Alpha task", "--type", "task", "--priority", "1", "--assignee", "alice", "--description", "Important alpha work", "--label", "urgent")
	taskB := bdCreate(t, bd, dir, "Beta bug", "--type", "bug", "--priority", "3", "--assignee", "bob", "--description", "Beta bug description", "--label", "backend")
	taskC := bdCreate(t, bd, dir, "Gamma feature", "--type", "feature", "--priority", "2", "--label", "urgent", "--label", "frontend")
	taskD := bdCreate(t, bd, dir, "Delta task no desc", "--type", "task")
	closedTask := bdCreate(t, bd, dir, "Closed epsilon", "--type", "task")
	bdClose(t, bd, dir, closedTask.ID)

	// Multi-token ranking fixtures (task-4ja). "agentic agent" is the canonical
	// regression: before tokenization it matched nothing because no single field
	// contained the literal phrase.
	//   agenticTask: both tokens (and the phrase) in the title    → ranks first
	//   splitTask:   "agent" in title, "agentic" in description    → matched only
	//                because search now tokenizes AND scans descriptions
	//   agentTask:   only the single token "agent"                 → ranks lowest
	agenticTask := bdCreate(t, bd, dir, "Agentic agent framework", "--type", "feature", "--description", "agentic agent design")
	splitTask := bdCreate(t, bd, dir, "Agent runtime", "--type", "task", "--description", "with agentic scheduling")
	agentTask := bdCreate(t, bd, dir, "Agent login flow", "--type", "task", "--description", "user auth session")

	// ===== Basic Search =====

	t.Run("search_positional_query", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "Alpha")
		found := false
		for _, r := range results {
			if r["id"] == taskA.ID {
				found = true
			}
		}
		if !found {
			t.Errorf("expected to find %s in search for 'Alpha'", taskA.ID)
		}
	})

	t.Run("search_query_flag", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "--query", "Beta")
		found := false
		for _, r := range results {
			if r["id"] == taskB.ID {
				found = true
			}
		}
		if !found {
			t.Errorf("expected to find %s in search for 'Beta'", taskB.ID)
		}
	})

	t.Run("search_no_results", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "nonexistentxyz123")
		if len(results) != 0 {
			t.Errorf("expected 0 results, got %d", len(results))
		}
	})

	t.Run("search_multi_token_ranked", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "agentic agent")
		// Regression: a multi-word query must return matches (was 0 pre-fix).
		if len(results) == 0 {
			t.Fatal("expected matches for multi-word query 'agentic agent', got 0")
		}
		pos := map[string]int{}
		for i, r := range results {
			pos[r["id"].(string)] = i
		}
		// All three token-matching entries are found, including the split-field
		// one that only matches via description tokenization.
		for _, id := range []string{agenticTask.ID, splitTask.ID, agentTask.ID} {
			if _, ok := pos[id]; !ok {
				t.Errorf("expected %s in results for 'agentic agent'", id)
			}
		}
		// The agentic-titled entry (matches both tokens + phrase) ranks above the
		// single-"agent" entry.
		if pos[agenticTask.ID] > pos[agentTask.ID] {
			t.Errorf("expected agentic entry (pos %d) ranked above agent-only entry (pos %d)",
				pos[agenticTask.ID], pos[agentTask.ID])
		}
	})

	// ===== Status Filter =====

	t.Run("search_status_open", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "task", "--status", "open")
		for _, r := range results {
			if r["id"] == closedTask.ID {
				t.Error("should not find closed task with --status open")
			}
		}
	})

	t.Run("search_status_closed", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "epsilon", "--status", "closed")
		found := false
		for _, r := range results {
			if r["id"] == closedTask.ID {
				found = true
			}
		}
		if !found {
			t.Errorf("expected to find closed task with --status closed")
		}
	})

	t.Run("search_status_invalid", func(t *testing.T) {
		out := bdSearchFail(t, bd, dir, "sr-", "--status", "not-a-status")
		if !strings.Contains(out, "invalid status") || !strings.Contains(out, "not-a-status") {
			t.Errorf("expected useful invalid status error, got: %s", out)
		}
	})

	// ===== Assignee Filter =====

	t.Run("search_assignee", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--assignee", "alice")
		for _, r := range results {
			if r["id"] == taskB.ID {
				t.Error("bob's task should not appear with --assignee alice")
			}
		}
		found := false
		for _, r := range results {
			if r["id"] == taskA.ID {
				found = true
			}
		}
		if !found {
			t.Errorf("expected alice's task in results")
		}
	})

	t.Run("search_no_assignee", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--no-assignee")
		for _, r := range results {
			if r["id"] == taskA.ID || r["id"] == taskB.ID {
				t.Errorf("assigned tasks should not appear with --no-assignee")
			}
		}
	})

	// ===== Type Filter =====

	t.Run("search_type", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--type", "bug")
		if len(results) == 0 {
			t.Fatal("expected bug results")
		}
		for _, r := range results {
			if r["issue_type"] != "bug" {
				t.Errorf("expected type=bug, got %v", r["issue_type"])
			}
		}
	})

	// ===== Label Filters =====

	t.Run("search_label_and", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--label", "urgent", "--label", "frontend")
		// Only taskC has both urgent AND frontend
		if len(results) != 1 || results[0]["id"] != taskC.ID {
			t.Errorf("expected only %s with --label urgent --label frontend, got %d results", taskC.ID, len(results))
		}
	})

	t.Run("search_label_any", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--label-any", "urgent,frontend")
		ids := map[string]bool{}
		for _, r := range results {
			ids[r["id"].(string)] = true
		}
		// taskA has urgent, taskC has urgent+frontend
		if !ids[taskA.ID] || !ids[taskC.ID] {
			t.Errorf("expected both urgent-labeled tasks with --label-any: %v", ids)
		}
	})

	t.Run("search_no_labels", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--no-labels")
		for _, r := range results {
			if r["id"] == taskA.ID || r["id"] == taskC.ID {
				t.Errorf("labeled tasks should not appear with --no-labels")
			}
		}
	})

	// ===== Description Filters =====

	t.Run("search_desc_contains", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--desc-contains", "alpha")
		found := false
		for _, r := range results {
			if r["id"] == taskA.ID {
				found = true
			}
		}
		if !found {
			t.Error("expected to find taskA with --desc-contains alpha")
		}
	})

	t.Run("search_empty_description", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--empty-description")
		found := false
		for _, r := range results {
			if r["id"] == taskD.ID {
				found = true
			}
		}
		if !found {
			t.Error("expected to find task without description")
		}
		for _, r := range results {
			if r["id"] == taskA.ID {
				t.Error("task with description should not appear with --empty-description")
			}
		}
	})

	_ = taskB
	_ = taskC
	_ = taskD
}

func TestEmbeddedSearchStatusLimitSortDatesMetadata(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "sr")

	// Create test fixtures
	taskA := bdCreate(t, bd, dir, "Alpha task", "--type", "task", "--priority", "1", "--assignee", "alice", "--description", "Important alpha work", "--label", "urgent")
	taskB := bdCreate(t, bd, dir, "Beta bug", "--type", "bug", "--priority", "3", "--assignee", "bob", "--description", "Beta bug description", "--label", "backend")
	taskC := bdCreate(t, bd, dir, "Gamma feature", "--type", "feature", "--priority", "2", "--label", "urgent", "--label", "frontend")
	taskD := bdCreate(t, bd, dir, "Delta task no desc", "--type", "task")
	closedTask := bdCreate(t, bd, dir, "Closed epsilon", "--type", "task")
	bdClose(t, bd, dir, closedTask.ID)

	t.Run("search_status_all", func(t *testing.T) {
		// Use prefix to match all issues
		results := bdSearchJSON(t, bd, dir, "sr-", "--status", "all")
		ids := map[string]bool{}
		for _, r := range results {
			ids[r["id"].(string)] = true
		}
		if !ids[taskA.ID] || !ids[closedTask.ID] {
			t.Error("expected both open and closed issues with --status all")
		}
	})

	t.Run("search_default_includes_closed", func(t *testing.T) {
		// bd-t5yex: "was this already filed/fixed?" is the dominant search
		// query, so the default must not silently hide closed issues.
		results := bdSearchJSON(t, bd, dir, "sr-")
		ids := map[string]bool{}
		for _, r := range results {
			ids[r["id"].(string)] = true
		}
		if !ids[taskA.ID] || !ids[closedTask.ID] {
			t.Error("expected default search to include open and closed issues")
		}
	})

	t.Run("search_status_comma_separated", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--status", "open,closed")
		ids := map[string]bool{}
		for _, r := range results {
			ids[r["id"].(string)] = true
		}
		if !ids[taskA.ID] || !ids[closedTask.ID] {
			t.Error("expected both open and closed issues with --status open,closed")
		}
	})

	// ===== Limit =====

	t.Run("search_limit", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--limit", "2")
		if len(results) > 2 {
			t.Errorf("expected at most 2 results with --limit 2, got %d", len(results))
		}
	})

	t.Run("search_limit_zero", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--limit", "0", "--status", "all")
		// limit=0 means unlimited — should get all issues
		if len(results) < 5 {
			t.Errorf("expected all issues with --limit 0, got %d", len(results))
		}
	})

	// ===== Sort =====

	t.Run("search_sort_priority", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--sort", "priority")
		if len(results) < 2 {
			t.Skip("need at least 2 results to test sort")
		}
		// Priority 1 (Alpha) should come before priority 3 (Beta)
		firstPri := results[0]["priority"].(float64)
		lastPri := results[len(results)-1]["priority"].(float64)
		if firstPri > lastPri {
			t.Errorf("expected ascending priority sort, got first=%v last=%v", firstPri, lastPri)
		}
	})

	t.Run("search_sort_reverse", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--sort", "priority", "--reverse")
		if len(results) < 2 {
			t.Skip("need at least 2 results to test reverse sort")
		}
		firstPri := results[0]["priority"].(float64)
		lastPri := results[len(results)-1]["priority"].(float64)
		if firstPri < lastPri {
			t.Errorf("expected descending priority sort with --reverse, got first=%v last=%v", firstPri, lastPri)
		}
	})

	// ===== Priority Filters =====

	t.Run("search_priority_min", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--priority-min", "2")
		for _, r := range results {
			pri := int(r["priority"].(float64))
			if pri < 2 {
				t.Errorf("expected priority >= 2 with --priority-min 2, got %d for %s", pri, r["id"])
			}
		}
	})

	t.Run("search_priority_max", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--priority-max", "2")
		for _, r := range results {
			pri := int(r["priority"].(float64))
			if pri > 2 {
				t.Errorf("expected priority <= 2 with --priority-max 2, got %d for %s", pri, r["id"])
			}
		}
	})

	// ===== Long Output =====

	t.Run("search_long", func(t *testing.T) {
		out := bdSearch(t, bd, dir, "sr-", "--long", "--limit", "2")
		// Long format should have more detail than default
		if !strings.Contains(out, "Alpha task") && !strings.Contains(out, "Beta bug") {
			t.Logf("long output may not contain expected titles: %s", out)
		}
	})

	// ===== Date Filters =====

	t.Run("search_created_after", func(t *testing.T) {
		// All test issues were created today, so searching for yesterday should find them
		results := bdSearchJSON(t, bd, dir, "sr-", "--created-after", "2020-01-01")
		if len(results) == 0 {
			t.Error("expected results with --created-after 2020-01-01")
		}
	})

	t.Run("search_created_before", func(t *testing.T) {
		// Searching before 2020 should find nothing
		results := bdSearchJSON(t, bd, dir, "sr-", "--created-before", "2020-01-01")
		if len(results) != 0 {
			t.Errorf("expected 0 results with --created-before 2020-01-01, got %d", len(results))
		}
	})

	// ===== Metadata Filters =====

	t.Run("search_metadata_field", func(t *testing.T) {
		// Create an issue with metadata
		mdIssue := bdCreate(t, bd, dir, "Metadata issue", "--type", "task", "--metadata", `{"team":"platform"}`)
		results := bdSearchJSON(t, bd, dir, "sr-", "--metadata-field", "team=platform")
		found := false
		for _, r := range results {
			if r["id"] == mdIssue.ID {
				found = true
			}
		}
		if !found {
			t.Errorf("expected to find %s with --metadata-field team=platform", mdIssue.ID)
		}
	})

	t.Run("search_has_metadata_key", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--has-metadata-key", "team")
		if len(results) == 0 {
			t.Error("expected results with --has-metadata-key team")
		}
	})

	// ===== Combined Filters =====

	t.Run("search_combined_filters", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "sr-", "--type", "task", "--assignee", "alice", "--label", "urgent")
		if len(results) != 1 || results[0]["id"] != taskA.ID {
			t.Errorf("expected only %s with combined filters, got %d results", taskA.ID, len(results))
		}
	})

	// ===== Comment-body search (robots-4m0m) =====
	//
	// Reported repro: a bead whose only occurrence of the keyword lives in a
	// comment returned 0 hits, so search silently missed the majority of a
	// long-lived store's content (most of which accumulates in comments).
	commentOnly := bdCreate(t, bd, dir, "Fork sync helper", "--type", "task", "--description", "keeps clones current")
	bdComment(t, bd, dir, commentOnly.ID, "repro lives in bin/fm-fork-origin-check.sh")

	t.Run("search_matches_comment_body", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "fm-fork-origin-check")
		found := false
		for _, r := range results {
			if r["id"] == commentOnly.ID {
				found = true
			}
		}
		if !found {
			t.Errorf("expected %s (keyword only in its comment) in results, got %d hits", commentOnly.ID, len(results))
		}
	})

	t.Run("search_no_comments_flag_opts_out", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "fm-fork-origin-check", "--no-comments")
		for _, r := range results {
			if r["id"] == commentOnly.ID {
				t.Errorf("--no-comments must not match comment bodies, but returned %s", commentOnly.ID)
			}
		}
	})

	t.Run("search_comments_contains_filter", func(t *testing.T) {
		results := bdSearchJSON(t, bd, dir, "Fork sync", "--comments-contains", "fm-fork-origin-check.sh")
		if len(results) != 1 || results[0]["id"] != commentOnly.ID {
			t.Errorf("expected only %s from --comments-contains, got %d results", commentOnly.ID, len(results))
		}
	})

	t.Run("search_comment_match_non_contiguous_tokens", func(t *testing.T) {
		// Comment probes are tokenized like title/description, so a comment
		// holding the query's tokens apart still matches the multi-word query.
		split := bdCreate(t, bd, dir, "Scheduler notes", "--type", "task")
		bdComment(t, bd, dir, split.ID, "quorbly scheduling with a zilbert worker")
		results := bdSearchJSON(t, bd, dir, "quorbly zilbert")
		found := false
		for _, r := range results {
			if r["id"] == split.ID {
				found = true
			}
		}
		if !found {
			t.Errorf("expected %s (tokens non-contiguous in its comment) in results, got %d hits", split.ID, len(results))
		}
	})

	t.Run("search_comment_match_not_duplicated", func(t *testing.T) {
		// Two comments carrying the same token must still yield one row: the
		// predicate is a correlated EXISTS, not a JOIN.
		multi := bdCreate(t, bd, dir, "Multi comment carrier", "--type", "task")
		bdComment(t, bd, dir, multi.ID, "zonkerific first mention")
		bdComment(t, bd, dir, multi.ID, "zonkerific second mention")
		results := bdSearchJSON(t, bd, dir, "zonkerific")
		count := 0
		for _, r := range results {
			if r["id"] == multi.ID {
				count++
			}
		}
		if count != 1 {
			t.Errorf("expected %s exactly once, got %d", multi.ID, count)
		}
	})

	_ = taskB
	_ = taskC
	_ = taskD
}

// TestEmbeddedSearchConcurrent exercises search operations concurrently.
func TestEmbeddedSearchConcurrent(t *testing.T) {
	if os.Getenv("BEADS_TEST_EMBEDDED_DOLT") != "1" {
		t.Skip("set BEADS_TEST_EMBEDDED_DOLT=1 to run embedded dolt integration tests")
	}
	t.Parallel()

	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "sx")

	const numWorkers = 8

	// Pre-create issues for searching
	for i := 0; i < 20; i++ {
		bdCreate(t, bd, dir, fmt.Sprintf("concurrent-search-%d", i), "--type", "task", "--priority", fmt.Sprintf("%d", i%4+1))
	}

	type workerResult struct {
		worker int
		err    error
	}

	results := make([]workerResult, numWorkers)
	var wg sync.WaitGroup
	wg.Add(numWorkers)

	for w := 0; w < numWorkers; w++ {
		go func(worker int) {
			defer wg.Done()
			r := workerResult{worker: worker}

			// Each worker runs different search queries
			queries := [][]string{
				{"sx-", "--json", "--limit", "5"},
				{"sx-", "--json", "--type", "task"},
				{"sx-", "--json", "--sort", "priority"},
				{"sx-", "--json", "--sort", "priority", "--reverse"},
				{"concurrent", "--json"},
			}
			q := queries[worker%len(queries)]

			cmd := exec.Command(bd, append([]string{"search"}, q...)...)
			cmd.Dir = dir
			cmd.Env = bdEnv(dir)
			out, err := cmd.CombinedOutput()
			if err != nil {
				r.err = fmt.Errorf("search %v: %v\n%s", q, err, out)
			}

			results[worker] = r
		}(w)
	}
	wg.Wait()

	for _, r := range results {
		if r.err != nil && !strings.Contains(r.err.Error(), "one writer at a time") {
			t.Errorf("worker %d failed: %v", r.worker, r.err)
		}
	}
}
