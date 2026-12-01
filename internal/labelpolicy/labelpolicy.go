// Package labelpolicy implements the per-store "every bead carries a label
// with this prefix" rule.
//
// A store opts in with the `labels.require-prefix` config key in its
// config.yaml (for example `project:`). Once set, a bead created in that store
// must carry at least one label that starts with the prefix and has a name
// after it (`project:brain`, not `project:`), and a label edit may not remove
// the last such label from a bead that has one. The key is empty by default, so
// every other store is untouched.
package labelpolicy

import (
	"fmt"
	"strings"
)

// ConfigKey is the config.yaml key that selects a store's required prefix.
const ConfigKey = "labels.require-prefix"

// Prefix normalizes the raw config value to a label prefix ending in ":".
// The empty string means the store has no policy. `project` and `project:`
// both yield `project:`.
func Prefix(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.HasSuffix(raw, ":") {
		raw += ":"
	}
	return raw
}

// Has reports whether labels holds at least one label under prefix with a
// non-empty name after it.
func Has(labels []string, prefix string) bool {
	return Count(labels, prefix) > 0
}

// Count returns how many distinct labels sit under prefix with a non-empty
// name after it.
func Count(labels []string, prefix string) int {
	seen := make(map[string]struct{}, len(labels))
	for _, l := range labels {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, prefix) && strings.TrimSpace(l[len(prefix):]) != "" {
			seen[l] = struct{}{}
		}
	}
	return len(seen)
}

// kind is the human word for the prefix: `project:` reads as "project".
func kind(prefix string) string { return strings.TrimSuffix(prefix, ":") }

// CreateError is the refusal for a create that carries no label under prefix.
// It names the fix and how the rule is switched off.
func CreateError(prefix string) error {
	return fmt.Errorf("this store requires a %[1]s label on every bead: add --labels %[2]s<name> (for example --labels %[2]sbrain). The rule is the %[3]s setting in this store's config.yaml; 'bd config set %[3]s \"\"' turns it off", kind(prefix), prefix, ConfigKey)
}

// RemoveError is the refusal for an edit that would leave issueID with no label
// under prefix.
func RemoveError(prefix, issueID string) error {
	return fmt.Errorf("refusing to remove the last %[1]s label from %[2]s: this store requires a %[1]s label on every bead. Add the replacement first (bd label add %[2]s %[3]s<name>) or swap them in one step (bd update %[2]s --set-labels %[3]s<name>). The rule is the %[4]s setting in this store's config.yaml", kind(prefix), issueID, prefix, ConfigKey)
}

// Surviving returns the labels an issue holding current ends up with after an
// edit: replace (when non-nil) swaps the whole set, otherwise remove drops
// labels and add appends them.
func Surviving(current, add, remove []string, replace *[]string) []string {
	if replace != nil {
		return append([]string(nil), *replace...)
	}
	drop := make(map[string]struct{}, len(remove))
	for _, l := range remove {
		drop[strings.TrimSpace(l)] = struct{}{}
	}
	out := make([]string, 0, len(current)+len(add))
	for _, l := range current {
		if _, gone := drop[strings.TrimSpace(l)]; !gone {
			out = append(out, l)
		}
	}
	return append(out, add...)
}

// RemovalRefused reports whether an edit takes issue from having a label under
// prefix to having none. An issue that already lacks one (legacy data) is never
// refused, so an unrelated label edit on it still works.
func RemovalRefused(prefix string, current, add, remove []string, replace *[]string) bool {
	if prefix == "" || !Has(current, prefix) {
		return false
	}
	return !Has(Surviving(current, add, remove, replace), prefix)
}
