package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/steveyegge/beads/internal/config"
	"github.com/steveyegge/beads/internal/labelpolicy"
	"github.com/steveyegge/beads/internal/types"
)

func withLabelPolicy(t *testing.T, value string) {
	t.Helper()
	if err := config.Initialize(); err != nil {
		t.Fatalf("config.Initialize(): %v", err)
	}
	config.Set(labelpolicy.ConfigKey, value)
	t.Cleanup(config.ResetForTesting)
}

func TestCheckCreateLabelPolicy(t *testing.T) {
	ctx := context.Background()
	parent := func(_ context.Context, id string) ([]string, error) {
		if id == "p-1" {
			return []string{"project:brain"}, nil
		}
		return nil, errors.New("boom")
	}

	t.Run("off by default", func(t *testing.T) {
		withLabelPolicy(t, "")
		if err := checkCreateLabelPolicy(ctx, nil, "", false, false, nil); err != nil {
			t.Fatalf("no rule must allow an unlabeled create, got %v", err)
		}
	})
	t.Run("on", func(t *testing.T) {
		withLabelPolicy(t, "project")
		if err := checkCreateLabelPolicy(ctx, []string{"bug"}, "", false, false, nil); err == nil || !strings.Contains(err.Error(), "--labels project:<name>") {
			t.Fatalf("want a refusal naming the fix, got %v", err)
		}
		if err := checkCreateLabelPolicy(ctx, []string{"project:brain"}, "", false, false, nil); err != nil {
			t.Fatalf("labeled create refused: %v", err)
		}
		if err := checkCreateLabelPolicy(ctx, nil, "", false, true, nil); err != nil {
			t.Fatalf("wisp must be exempt: %v", err)
		}
	})
	t.Run("parent label satisfies", func(t *testing.T) {
		withLabelPolicy(t, "project:")
		if err := checkCreateLabelPolicy(ctx, nil, "p-1", false, false, parent); err != nil {
			t.Fatalf("inherited label should satisfy the rule: %v", err)
		}
		if err := checkCreateLabelPolicy(ctx, nil, "p-1", true, false, parent); err == nil {
			t.Fatal("--no-inherit-labels must not borrow the parent's label")
		}
		if err := checkCreateLabelPolicy(ctx, nil, "p-2", false, false, parent); err == nil {
			t.Fatal("an unreadable parent must not satisfy the rule")
		}
	})
}

func TestCheckUnlabeledCreateRoute(t *testing.T) {
	withLabelPolicy(t, "")
	if err := checkUnlabeledCreateRoute("bd todo add"); err != nil {
		t.Fatalf("off: %v", err)
	}
	withLabelPolicy(t, "project:")
	err := checkUnlabeledCreateRoute("bd todo add")
	if err == nil || !strings.Contains(err.Error(), "bd todo add") || !strings.Contains(err.Error(), "bd create --labels project:<name>") {
		t.Fatalf("want the route and the fix named, got %v", err)
	}
}

func TestCheckGraphPlanLabelPolicy(t *testing.T) {
	plan := &GraphApplyPlan{Nodes: []GraphApplyNode{
		{Key: "a", Labels: []string{"project:x"}},
		{Key: "b"},
	}}
	withLabelPolicy(t, "")
	if err := checkGraphPlanLabelPolicy(plan, false); err != nil {
		t.Fatalf("off: %v", err)
	}
	withLabelPolicy(t, "project:")
	err := checkGraphPlanLabelPolicy(plan, false)
	if err == nil || !strings.Contains(err.Error(), `"b"`) {
		t.Fatalf("want the unlabeled node named, got %v", err)
	}
	if err := checkGraphPlanLabelPolicy(plan, true); err != nil {
		t.Fatalf("ephemeral plan must be exempt: %v", err)
	}
}

func TestCheckImportLabelPolicy(t *testing.T) {
	issues := []*types.Issue{
		{ID: "x-1", Status: types.StatusOpen},
		{ID: "x-2", Status: types.StatusClosed},
		{ID: "x-3", Status: types.StatusOpen, Ephemeral: true},
		{ID: "x-4", Status: types.StatusOpen, Labels: []string{"project:a"}},
	}
	withLabelPolicy(t, "")
	if err := checkImportLabelPolicy(issues); err != nil {
		t.Fatalf("off: %v", err)
	}
	withLabelPolicy(t, "project:")
	err := checkImportLabelPolicy(issues)
	if err == nil || !strings.Contains(err.Error(), "x-1") || strings.Contains(err.Error(), "x-2") || strings.Contains(err.Error(), "x-3") || strings.Contains(err.Error(), "x-4") {
		t.Fatalf("want only the open unlabeled issue named, got %v", err)
	}
}

func TestCheckLabelRemovalPolicy(t *testing.T) {
	ctx := context.Background()
	labels := map[string][]string{
		"a-1": {"project:a", "bug"},
		"a-2": {"project:a", "project:b"},
		"a-3": {"bug"},
	}
	get := func(_ context.Context, id string) ([]string, error) { return labels[id], nil }

	withLabelPolicy(t, "")
	if err := checkLabelRemovalPolicy(ctx, []string{"a-1"}, nil, []string{"project:a"}, nil, get); err != nil {
		t.Fatalf("off: %v", err)
	}
	withLabelPolicy(t, "project:")
	if err := checkLabelRemovalPolicy(ctx, []string{"a-1"}, nil, []string{"project:a"}, nil, get); err == nil || !strings.Contains(err.Error(), "a-1") {
		t.Fatalf("last label must be refused naming the id, got %v", err)
	}
	if err := checkLabelRemovalPolicy(ctx, []string{"a-2"}, nil, []string{"project:a"}, nil, get); err != nil {
		t.Fatalf("one of two must go: %v", err)
	}
	if err := checkLabelRemovalPolicy(ctx, []string{"a-3"}, nil, []string{"bug"}, nil, get); err != nil {
		t.Fatalf("legacy unlabeled bead must stay editable: %v", err)
	}
	if err := checkLabelRemovalPolicy(ctx, []string{"a-2", "a-1"}, nil, []string{"project:a"}, nil, get); err == nil {
		t.Fatal("a refusal on any id must refuse the edit")
	}
	set := []string{"bug"}
	if err := checkLabelRemovalPolicy(ctx, []string{"a-1"}, nil, nil, &set, get); err == nil {
		t.Fatal("--set-labels without a project label must be refused")
	}
}

func TestSetLabelsFromUpdates(t *testing.T) {
	if setLabelsFromUpdates(map[string]interface{}{}) != nil {
		t.Fatal("absent flag must be nil")
	}
	got := setLabelsFromUpdates(map[string]interface{}{"set_labels": []string(nil)})
	if got == nil || len(*got) != 0 {
		t.Fatalf("explicit empty --set-labels must be a non-nil empty set, got %v", got)
	}
}
