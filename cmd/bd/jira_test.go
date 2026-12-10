package main

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/steveyegge/beads/internal/config"
	"github.com/steveyegge/beads/internal/tracker"
	"github.com/steveyegge/beads/internal/types"
)

func TestJiraSyncStats(t *testing.T) {
	stats := tracker.SyncStats{}

	if stats.Pulled != 0 {
		t.Errorf("expected Pulled to be 0, got %d", stats.Pulled)
	}
	if stats.Pushed != 0 {
		t.Errorf("expected Pushed to be 0, got %d", stats.Pushed)
	}
	if stats.Created != 0 {
		t.Errorf("expected Created to be 0, got %d", stats.Created)
	}
	if stats.Updated != 0 {
		t.Errorf("expected Updated to be 0, got %d", stats.Updated)
	}
	if stats.Skipped != 0 {
		t.Errorf("expected Skipped to be 0, got %d", stats.Skipped)
	}
	if stats.Errors != 0 {
		t.Errorf("expected Errors to be 0, got %d", stats.Errors)
	}
	if stats.Conflicts != 0 {
		t.Errorf("expected Conflicts to be 0, got %d", stats.Conflicts)
	}
}

func TestJiraSyncResult(t *testing.T) {
	result := tracker.SyncResult{
		Success: true,
		Stats: tracker.SyncStats{
			Created: 5,
			Updated: 3,
		},
		LastSync: "2025-01-15T10:30:00Z",
	}

	if !result.Success {
		t.Error("expected Success to be true")
	}
	if result.Stats.Created != 5 {
		t.Errorf("expected Created to be 5, got %d", result.Stats.Created)
	}
	if result.Stats.Updated != 3 {
		t.Errorf("expected Updated to be 3, got %d", result.Stats.Updated)
	}
	if result.LastSync != "2025-01-15T10:30:00Z" {
		t.Errorf("unexpected LastSync value: %s", result.LastSync)
	}
	if result.Error != "" {
		t.Errorf("expected Error to be empty, got %s", result.Error)
	}
	if len(result.Warnings) != 0 {
		t.Errorf("expected Warnings to be empty, got %v", result.Warnings)
	}
}

// jira.api_token is a yaml-only key: `bd config set jira.api_token` writes it to
// config.yaml, never to the database. Validation must accept a token found
// there, as the Jira tracker itself does, rather than demand JIRA_API_TOKEN.
func TestValidateJiraConfigForStoreAcceptsTokenFromConfigYaml(t *testing.T) {
	old := rootCtx
	rootCtx = context.Background()
	t.Cleanup(func() { rootCtx = old })

	config.ResetForTesting()
	t.Cleanup(config.ResetForTesting)
	if err := config.Initialize(); err != nil {
		t.Fatalf("config.Initialize(): %v", err)
	}
	t.Setenv("JIRA_API_TOKEN", "")
	config.Set("jira.api_token", "yaml-token")

	st := &configOnlyTrackerStore{config: map[string]string{
		"jira.url":     "https://example.atlassian.net",
		"jira.project": "GC",
	}}
	if err := validateJiraConfigForStore(st, nil); err != nil {
		t.Fatalf("validation rejected a token stored in config.yaml: %v", err)
	}
}

func TestValidateJiraConfigForStoreRejectsMissingToken(t *testing.T) {
	old := rootCtx
	rootCtx = context.Background()
	t.Cleanup(func() { rootCtx = old })

	config.ResetForTesting()
	t.Cleanup(config.ResetForTesting)
	if err := config.Initialize(); err != nil {
		t.Fatalf("config.Initialize(): %v", err)
	}
	t.Setenv("JIRA_API_TOKEN", "")

	st := &configOnlyTrackerStore{config: map[string]string{
		"jira.url":     "https://example.atlassian.net",
		"jira.project": "GC",
	}}
	if err := validateJiraConfigForStore(st, nil); err == nil {
		t.Fatal("validation accepted a configuration with no token anywhere")
	}
}

// emptyWorkspaceTrackerStore is a workspace with no issues and only the given
// stored config, enough for bd jira status to report on.
type emptyWorkspaceTrackerStore struct {
	configOnlyTrackerStore
}

func (s *emptyWorkspaceTrackerStore) SearchIssues(context.Context, string, types.IssueFilter) ([]*types.Issue, error) {
	return nil, nil
}

// docs/reference/configuration.md documents JIRA_URL and JIRA_PROJECT or
// JIRA_PROJECTS as fallbacks for jira.url and jira.project(s), and bd jira sync
// accepts them, so bd jira status must report that setup as configured.
func TestRunJiraStatusForStoreReportsURLAndProjectsFromEnvironment(t *testing.T) {
	oldJSON := jsonOutput
	t.Cleanup(func() { jsonOutput = oldJSON })

	for _, tc := range []struct {
		projectVar   string
		projectValue string
		wantProjects []string
	}{
		{projectVar: "JIRA_PROJECT", projectValue: "GC", wantProjects: []string{"GC"}},
		{projectVar: "JIRA_PROJECTS", projectValue: "GC,OPS", wantProjects: []string{"GC", "OPS"}},
	} {
		t.Run(tc.projectVar, func(t *testing.T) {
			t.Setenv("JIRA_URL", "https://example.atlassian.net")
			t.Setenv("JIRA_PROJECT", "")
			t.Setenv("JIRA_PROJECTS", "")
			t.Setenv(tc.projectVar, tc.projectValue)
			st := &emptyWorkspaceTrackerStore{configOnlyTrackerStore{config: map[string]string{}}}

			jsonOutput = true
			out := captureStdout(t, func() error { return runJiraStatusForStore(context.Background(), st) })
			var got struct {
				Configured   bool     `json:"configured"`
				JiraURL      string   `json:"jira_url"`
				JiraProject  string   `json:"jira_project"`
				JiraProjects []string `json:"jira_projects"`
			}
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("bd jira status --json printed invalid JSON: %v\n%s", err, out)
			}
			if !got.Configured || got.JiraURL != "https://example.atlassian.net" ||
				got.JiraProject != tc.wantProjects[0] || !reflect.DeepEqual(got.JiraProjects, tc.wantProjects) {
				t.Errorf("bd jira status --json with only JIRA_URL and %s set:\n%s", tc.projectVar, out)
			}

			jsonOutput = false
			text := captureStdout(t, func() error { return runJiraStatusForStore(context.Background(), st) })
			if strings.Contains(text, "Not configured") || !strings.Contains(text, "https://example.atlassian.net") {
				t.Errorf("bd jira status with only JIRA_URL and %s set:\n%s", tc.projectVar, text)
			}
			for _, key := range tc.wantProjects {
				if !strings.Contains(text, key) {
					t.Errorf("bd jira status does not name project %s:\n%s", key, text)
				}
			}
		})
	}
}
