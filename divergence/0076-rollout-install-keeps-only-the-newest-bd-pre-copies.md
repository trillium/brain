---
id: 0076
title: brain rollout's install keeps only the newest three bd.pre copies and the recorded rollback copy
isc: []
status: proposed
created: 2026-12-29
updated: 2026-12-29
commits: []
touches:
  - cmd/bd/brain_rollout.go
  - cmd/bd/brain_rollout_machine.go
  - cmd/bd/brain_rollout_steps.go
  - cmd/bd/brain_rollout_test.go
  - cmd/bd/brain_rollout_prune_test.go
  - docs/CLI_REFERENCE.md
  - docs/cli-reference/brain.md
  - docs/cli-reference/rollout.md
  - divergence/0076-rollout-install-keeps-only-the-newest-bd-pre-copies.md
  - divergence/README.md
upstream_rebase_notes: |
  Brain-only files (divergence 0039); no upstream conflict surface.
---

# Why

Every `brain rollout --apply` that replaces a machine's bd binary keeps the old
one as `bd.pre-<sha>` beside it, and nothing ever removed one. Each bd build is
about 200 MB, so every bd pin change left another 200 MB on every machine in
the fleet roster. The store CLI seed in the dotfiles repository writes copies
under the same name into the same `~/.local/bin` and now keeps only its newest
three; the rollout's copies still piled up.

# What changed

1. After the new binary is renamed into place, the install script removes the
   `bd.pre-*` copies beside it beyond the newest three (`rolloutKeepPre`). It
   never removes the copy it just kept, nor the copy the rollout record
   (`brain_registry_rollouts.previous_binary`) names for the machine, which is
   what `brain rollout rollback` restores. Either is kept however old it is.
2. "Newest" is by status-change time (`ls -tc`), when a copy took its name. A
   copy made with `cp -p` keeps the old binary's mtime, and a binary copied out
   of the nix store has mtime 1, so mtime would rank the copy just made as the
   oldest. The dotfiles seed orders its copies the same way, so the two prunes
   agree on which three are the newest.
3. The removal runs after `set +e` with `/bin/rm`. A copy that cannot be
   removed is reported and the install still succeeds: once the candidate is in
   place, a failed script would report the install as failed with the
   candidate already installed and nothing put back.
4. The binary step's line in the report lists the copies removed and any it
   could not remove; in a plan it says how many copies are there and what the
   install will leave. Only `bd.pre-*` regular files are touched: `bd.post-*`
   (left by a rollback), links, the binary and its shim stay.

# Undo

A copy the install removed is gone; the binary it held can be rebuilt from its
commit. Reverting this change stops the pruning.
