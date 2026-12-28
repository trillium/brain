package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/steveyegge/beads/internal/httpclient"
	"github.com/steveyegge/beads/internal/storage"
	"github.com/steveyegge/beads/internal/storage/kvkeys"
	"github.com/steveyegge/beads/internal/storage/sqlbuild"
	"github.com/steveyegge/beads/internal/types"
	"github.com/steveyegge/beads/internal/workapi"
	"github.com/steveyegge/beads/issueops"
)

// isLocalSearchStore reports whether `bd search` runs against a store this
// process queries itself, rather than the proxied server or a remote backend.
func isLocalSearchStore() bool {
	if usesProxiedServer() || store == nil {
		return false
	}
	_, remote := storage.UnwrapStore(store).(*httpclient.Store)
	return !remote
}

// brainLocalSearch is brain's search over a local store: the query also
// matches comment bodies, and free-text results are ranked by relevance. It
// reports whether it ranked, in which case the order must be left alone.
//
// Relevance ranking (task-4ja): for free-text queries (not ID lookups) with no
// explicit --sort, rank results by match quality. SQL applies LIMIT before Go
// scoring can run, so fetch the full match set (Limit=0) and truncate after
// ranking; otherwise the LIMIT could drop the best-scoring rows before they are
// ever scored. ID-like queries and explicitly-sorted queries keep the fast,
// LIMIT-pushed path.
func brainLocalSearch(cmd *cobra.Command, req issueops.ListRequest) (issueops.IssuePage, bool, error) {
	var page issueops.IssuePage
	if store == nil {
		return page, false, errors.New("no storage available")
	}
	cfg, err := workapi.LoadStoreListConfig(rootCtx, store)
	if err != nil {
		return page, false, err
	}
	filter, err := workapi.BuildListFilter(req, cfg)
	if err != nil {
		return page, false, err
	}
	filter.CommentsContains, _ = cmd.Flags().GetString("comments-contains")
	// Comment bodies hold most of the durable content in a long-lived store,
	// so free-text search reads them by default; --no-comments restores the
	// cheaper title/description-only scan (robots-4m0m).
	noComments, _ := cmd.Flags().GetBool("no-comments")
	filter.SearchComments = !noComments

	ranked := !sqlbuild.LooksLikeIssueID(req.Query) && !cmd.Flags().Changed("sort")
	limit := workapi.PageLimit(req)
	if ranked {
		filter.Limit = 0
	}

	rows, err := store.SearchIssuesWithCounts(rootCtx, req.Query, filter)
	if err != nil {
		return page, false, err
	}
	if ranked {
		issues := make([]*types.Issue, 0, len(rows))
		byIssue := make(map[*types.Issue]*types.IssueWithCounts, len(rows))
		for _, row := range rows {
			if row != nil && row.Issue != nil {
				issues = append(issues, row.Issue)
				byIssue[row.Issue] = row
			}
		}
		rankSearchResults(issues, req.Query)
		if limit > 0 && len(issues) > limit {
			issues = issues[:limit]
		}
		rows = rows[:0]
		for _, issue := range issues {
			rows = append(rows, byIssue[issue])
		}
	}
	page.Items = rows
	return page, ranked, nil
}

// printMemoryMatchHint reports memories whose key or body matches query. Best
// effort: a failed config read prints nothing rather than muddying the miss.
func printMemoryMatchHint(ctx context.Context, query string) {
	allConfig, err := store.GetAllConfig(ctx)
	if err != nil {
		return
	}
	needle := strings.ToLower(query)
	var keys []string
	// kv.membead.* rows pair a memory key with the issue `remember` minted for
	// it. Collected alongside so the hint can name an ID the reader can act on.
	beads := make(map[string]string)
	for k, v := range allConfig {
		if strings.HasPrefix(k, kvkeys.MemoryBeadConfigKeyPrefix) {
			beads[strings.TrimPrefix(k, kvkeys.MemoryBeadConfigKeyPrefix)] = v
			continue
		}
		if !strings.HasPrefix(k, kvkeys.MemoryConfigKeyPrefix) {
			continue
		}
		userKey := strings.TrimPrefix(k, kvkeys.MemoryConfigKeyPrefix)
		if strings.Contains(strings.ToLower(userKey), needle) || strings.Contains(strings.ToLower(v), needle) {
			keys = append(keys, userKey)
		}
	}
	if len(keys) == 0 {
		return
	}
	sort.Strings(keys)
	tool := memoryToolName()
	fmt.Printf("\nBut %d stored memory/memories match (memories are not issues and are not searched by '%s search'):\n", len(keys), tool)
	for _, k := range keys {
		if beadID := beads[k]; beadID != "" {
			fmt.Printf("  %s  (issue %s)\n", k, beadID)
			continue
		}
		fmt.Printf("  %s\n", k)
	}
	fmt.Printf("Read them with '%s memories %s'.\n", tool, query)
}
