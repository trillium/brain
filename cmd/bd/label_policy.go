package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/steveyegge/beads/internal/config"
	"github.com/steveyegge/beads/internal/labelpolicy"
	"github.com/steveyegge/beads/internal/types"
)

// requiredLabelPrefix returns the label prefix every bead in this store must
// carry (labels.require-prefix in config.yaml, e.g. "project:"), or "" when the
// store has no such rule. The rule is per store and off by default.
func requiredLabelPrefix() string {
	return labelpolicy.Prefix(config.GetString(labelpolicy.ConfigKey))
}

// checkCreateLabelPolicy refuses a create whose labels hold nothing under the
// store's required prefix. Wisps are exempt: they are scratch state, not
// filed work. When parentID is set and the create inherits its parent's labels,
// a qualifying label on the parent satisfies the rule; callers that already
// merged the inherited labels pass parentID "".
func checkCreateLabelPolicy(ctx context.Context, labels []string, parentID string, noInherit, ephemeral bool, parentLabels func(context.Context, string) ([]string, error)) error {
	prefix := requiredLabelPrefix()
	if prefix == "" || ephemeral || labelpolicy.Has(labels, prefix) {
		return nil
	}
	if parentID != "" && !noInherit && parentLabels != nil {
		if inherited, err := parentLabels(ctx, parentID); err == nil && labelpolicy.Has(inherited, prefix) {
			return nil
		}
	}
	return labelpolicy.CreateError(prefix)
}

// checkGraphPlanLabelPolicy refuses a graph plan with a node that carries no
// label under the store's required prefix. A graph node has no inheritance
// from a parent, so each node must name its own.
func checkGraphPlanLabelPolicy(plan *GraphApplyPlan, ephemeral bool) error {
	prefix := requiredLabelPrefix()
	if prefix == "" || ephemeral {
		return nil
	}
	for _, node := range plan.Nodes {
		if !labelpolicy.Has(node.Labels, prefix) {
			return fmt.Errorf("graph node %q: %w", node.Key, labelpolicy.CreateError(prefix))
		}
	}
	return nil
}

// checkImportLabelPolicy refuses an import that would bring in open work with
// no label under the store's required prefix. Wisps and closed issues are
// exempt, so history and scratch state still restore; the refusal names the
// first few offending ids so the JSONL can be fixed before a retry.
func checkImportLabelPolicy(issues []*types.Issue) error {
	prefix := requiredLabelPrefix()
	if prefix == "" {
		return nil
	}
	var missing []string
	for _, issue := range issues {
		if issue.Ephemeral || issue.Status == types.StatusClosed || labelpolicy.Has(issue.Labels, prefix) {
			continue
		}
		missing = append(missing, issue.ID)
	}
	if len(missing) == 0 {
		return nil
	}
	shown := missing
	if len(shown) > 5 {
		shown = shown[:5]
	}
	return fmt.Errorf("import refused: %d open issue(s) carry no %s<name> label (%s%s). %w",
		len(missing), prefix, strings.Join(shown, ", "), map[bool]string{true: ", ...", false: ""}[len(missing) > len(shown)], labelpolicy.CreateError(prefix))
}

// checkUnlabeledCreateRoute refuses a create route that has no way to carry
// labels (bd todo add, bd batch create) when the store requires one. route
// names the command and fix is the supported alternative, both for the message.
func checkUnlabeledCreateRoute(route string) error {
	prefix := requiredLabelPrefix()
	if prefix == "" {
		return nil
	}
	return &labelPolicyRouteError{route: route, prefix: prefix}
}

type labelPolicyRouteError struct{ route, prefix string }

func (e *labelPolicyRouteError) Error() string {
	return e.route + " cannot attach labels, and this store requires a " + e.prefix + "<name> label on every bead (" + labelpolicy.ConfigKey + " in config.yaml). Use 'bd create --labels " + e.prefix + "<name> ...' instead"
}

// checkLabelRemovalPolicy refuses a label edit that would strip the last
// required-prefix label from an issue that has one. add, remove and replace
// are the edit as the caller will apply it; getLabels reads an issue's current
// labels. An issue with no qualifying label today is never refused.
func checkLabelRemovalPolicy(ctx context.Context, issueIDs []string, add, remove []string, replace *[]string, getLabels func(context.Context, string) ([]string, error)) error {
	prefix := requiredLabelPrefix()
	if prefix == "" || (len(remove) == 0 && replace == nil) {
		return nil
	}
	for _, id := range issueIDs {
		current, err := getLabels(ctx, id)
		if err != nil {
			return err
		}
		if labelpolicy.RemovalRefused(prefix, current, add, remove, replace) {
			return labelpolicy.RemoveError(prefix, id)
		}
	}
	return nil
}

// proxiedIssueLabels reads an issue's labels through the proxied server's unit
// of work. It is the parent lookup and the current-labels read for the proxied
// routes of create and update.
func proxiedIssueLabels(ctx context.Context, issueID string) ([]string, error) {
	if uowProvider == nil {
		return nil, fmt.Errorf("proxied-server UOW provider not initialized")
	}
	uw, err := uowProvider.NewUOW(ctx)
	if err != nil {
		return nil, fmt.Errorf("open unit of work: %w", err)
	}
	defer uw.Close(ctx)
	return uw.LabelUseCase().GetLabels(ctx, issueID) //nolint:forbidigo // policy read ahead of the write; the role cannot enforce a CLI-side config rule
}

// labelsFromUpdates reads one of update's label lists out of its field map.
func labelsFromUpdates(updates map[string]interface{}, key string) []string {
	labels, _ := updates[key].([]string)
	return labels
}

// setLabelsFromUpdates returns update's --set-labels list, or nil when the
// flag was not given (an explicit empty --set-labels is a non-nil empty slice).
func setLabelsFromUpdates(updates map[string]interface{}) *[]string {
	labels, ok := updates["set_labels"].([]string)
	if !ok {
		return nil
	}
	if labels == nil {
		labels = []string{}
	}
	return &labels
}

// labelLookup returns the current-labels read for whichever route this process
// is on: the proxied server's unit of work, or the local store.
func labelLookup() func(context.Context, string) ([]string, error) {
	if usesProxiedServer() {
		return proxiedIssueLabels
	}
	return func(ctx context.Context, id string) ([]string, error) {
		return store.GetLabels(ctx, id)
	}
}
