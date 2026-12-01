---
id: 0052
title: a store can require a project label on every bead and refuse removing the last one
isc: []
status: proposed
created: 2026-11-30
updated: 2026-11-30
commits: []
touches:
  - internal/labelpolicy/labelpolicy.go
  - internal/labelpolicy/labelpolicy_test.go
  - internal/config/yaml_config.go
  - cmd/bd/label_policy.go
  - cmd/bd/label_policy_test.go
  - cmd/bd/label_policy_embedded_test.go
  - cmd/bd/config.go
  - cmd/bd/create.go
  - cmd/bd/create_form.go
  - cmd/bd/create_proxied_server.go
  - cmd/bd/graph_apply.go
  - cmd/bd/markdown.go
  - cmd/bd/quick.go
  - cmd/bd/quick_proxied_server.go
  - cmd/bd/todo.go
  - cmd/bd/todo_proxied_server.go
  - cmd/bd/batch.go
  - cmd/bd/import.go
  - cmd/bd/label.go
  - cmd/bd/update.go
  - cmd/bd/update_proxied_server.go
  - docs/reference/configuration.md
  - divergence/0052-required-label-prefix.md
  - divergence/README.md
upstream_rebase_notes: |
  `internal/labelpolicy/` and `cmd/bd/label_policy*.go` are brain-only. Every
  other cmd/bd file is an upstream file with one small brain hunk: a call to
  `checkCreateLabelPolicy`, `checkGraphPlanLabelPolicy`,
  `checkUnlabeledCreateRoute`, `checkImportLabelPolicy` or
  `checkLabelRemovalPolicy` placed right after the labels are final and before
  any write. Conflict hotspots on rebase: the label merge in `create.go` (two
  hunks, the early one is what makes `--dry-run` refuse), the per-template loop
  in `buildMarkdownBatchRequest`, and the update loop around
  `validateIssueUpdatable`. `labels.require-prefix` is registered as a
  yaml-only key in `internal/config/yaml_config.go` and as a recognized key in
  `cmd/bd/config.go`.
---

# Why

The captain's ask (task-n7aur9): tasks in the task store must be accompanied by
at least one `project:<name>` label, so the work always says which project it
belongs to. Nothing enforced that; an unlabeled task is invisible to every
per-project view.

# What changed

1. **A per-store config key, `labels.require-prefix`**, in the store's
   `config.yaml` (`bd config set labels.require-prefix project:`). Empty by
   default, so no store changes behavior until it opts in. It is a yaml key like
   `create.require-description` and `create.id-pattern`, and nothing in it names
   the `task` store.

2. **Create is refused** when the bead's final labels (after parent
   inheritance) hold nothing under the prefix, with a message that names the
   fix (`--labels project:<name>`) and the setting. Covered: `bd create`
   (including `--dry-run`, `--parent`, `--file`, `--graph` and the form),
   `bd q`, `bd import`, and the proxied-server route of each. `bd todo add` and
   `bd batch create` cannot carry labels, so a store with the rule refuses them
   and points at `bd create --labels`.

3. **Removing the last label is refused** by `bd label remove`,
   `bd update --remove-label` and `bd update --set-labels`. A swap in one edit
   (`--set-labels project:b`, or `--add-label` with `--remove-label`) is fine.
   `bd label remove` checks every id before writing the first.

4. **Exemptions, on purpose.** Wisps (scratch state). Closed issues on import
   (history restores). Beads that already lack the label: editing them is never
   refused, so the rule does not make legacy data worse and does not need a
   backfill to take effect.

# Existing unlabeled beads

Nothing is rewritten. To list them read-only:

    task list --json --limit 0 | jq -r '.[] | select(([.labels[]? | select(startswith("project:"))] | length) == 0) | .id + "  " + .title'

# Known limit

The proxied-server routes read the current labels in a unit of work before the
write, so the removal check there is advisory against a concurrent label edit.
The direct route has the same shape. The create checks run before any write on
both.
