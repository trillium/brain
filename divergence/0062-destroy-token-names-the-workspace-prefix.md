---
id: 0062
title: the destroy token names the issue prefix of the workspace being re-initialized
isc: []
status: proposed
created: 2026-12-09
updated: 2026-12-09
commits: []
touches:
  - cmd/bd/init.go
  - cmd/bd/init_safety.go
  - cmd/bd/init_safety_help.go
  - cmd/bd/init_safety_test.go
  - cmd/bd/init_reinit_token_embedded_test.go
  - docs/CLI_REFERENCE.md
  - docs/cli-reference/init-safety.md
  - divergence/0062-destroy-token-names-the-workspace-prefix.md
  - divergence/README.md
upstream_rebase_notes: |
  Upstream still checks the local re-init token against the raw --prefix
  flag (gastownhall/beads#6485). Its open fix, #7546, passes the prefix
  init resolves (flag, config.yaml, folder name) instead. If that lands,
  expect a conflict at the runInitReinitPreflight call in init.go: keep
  this change's yamlIssuePrefix/resolvedPrefix arguments, because the
  resolved prefix alone still refuses DESTROY-bd in a folder named beads.
  countExistingIssues is renamed readExistingWorkspace here; an upstream
  change to it should be carried onto the new name.
---

# Why

Non-interactive `bd init --reinit-local` compared `--destroy-token` with
the raw `--prefix` flag, captured before the config and folder-name
fallback. Without `--prefix` it expected the bare string `DESTROY-`. The
documented `DESTROY-<issue-prefix>` was refused with exit 12, a bare
`DESTROY-` passed, and `--prefix other --destroy-token=DESTROY-other`
passed on a workspace whose prefix is not `other`. The token exists so
automation names the project it is about to re-initialize or whose remote
it discards; neither passing case did. The early capture came from upstream's original check, which sat
before prefix resolution, and moving the preflight under the init gate
kept that input unchanged.

# What changed

1. The local re-init preflight reads the database's `issue_prefix` in the
   same store open that counts its issues. The token must name
   `issue-prefix` from config.yaml when set, otherwise that stored prefix.
   Only a workspace with neither falls back to the prefix init resolved.
2. The `--discard-remote` guard runs before init takes its gate, so a
   re-init that also discards the remote reads the stored prefix there
   too. Both guards expect the same token.
3. `FormatDestroyToken("")` returns `""`. No bare token can match, including
   at the interactive `--discard-remote` prompt.
4. `bd help init-safety` and the recovery page say which prefix the token
   names; the recovery page drops its `--prefix` workaround.

Checked on built binaries in a folder named `tokdir` holding prefix `tok`:
`DESTROY-tok` now passes without `--prefix`, alone and with
`--discard-remote`. `DESTROY-`, `DESTROY-tokdir` and `--prefix other` with
`DESTROY-other` exit 12.

# Brain-spec link

[`VISION.md`](../VISION.md)
