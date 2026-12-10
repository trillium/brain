---
id: 0063
title: the printed diverged-history recovery recipe deletes the current mode's dolt directory
isc: []
status: proposed
created: 2026-12-09
updated: 2026-12-09
commits: []
touches:
  - cmd/bd/dolt.go
  - cmd/bd/dolt_test.go
  - divergence/0057-pk-fork-recipe-deletes-the-modes-dolt-dir.md
  - divergence/0063-diverged-history-recipe-deletes-the-modes-dolt-dir.md
  - divergence/README.md
upstream_rebase_notes: |
  printDivergedHistoryGuidance is upstream code, and upstream still prints
  `rm -rf .beads/dolt` in every mode. If upstream fixes the recipe itself,
  take its version and drop this change. The helper that picks the directory
  was named pkForkLocalDoltDir in 0057; it is now recipeLocalDoltDir because
  both recipes use it. The new test pins the directory per mode, so a rebase
  that brings the old line back fails it.
---

# Why

When `bd dolt pull` or `push` is refused because the local and remote Dolt
histories share no common ancestor, bd prints three recovery options. Option 3,
"Manual recovery", printed `rm -rf .beads/dolt`, then `bd bootstrap`. In the
default embedded mode the database lives in `.beads/embeddeddolt`, so that step
deleted nothing. `bd bootstrap` then found the old database, reported
"Database already exists ... Nothing to do", and the next pull was refused
again. 0057 fixed the same defect in the primary-key fork recipe.

# What changed

1. Option 3 names `.beads/embeddeddolt` when the command runs in embedded mode
   and `.beads/dolt` otherwise, chosen by `isEmbeddedMode()` at the point the
   refusal is printed. Server-mode output is unchanged.
2. The guidance is written through `writeDivergedHistoryGuidance`, which takes
   the writer and the mode, so the tests read it from a buffer.
3. The helper from 0057 is renamed `recipeLocalDoltDir` and shared by both
   recipes.
4. A test checks option 3's delete step for each mode.

Checked end to end on disposable clones that were initialized independently
against one file remote: in embedded mode the printed step now deletes the
database and `bd bootstrap` re-clones from the remote. A server-mode clone
prints `rm -rf .beads/dolt`.

# Known limit

After the re-clone, the next command in that clone is refused with
"workspace identity mismatch": `.beads/metadata.json` keeps the project id
from the clone's own `bd init`, and `bd bootstrap` does not replace it with
the cloned database's. Option 1 (`bd bootstrap` alone) does nothing while a
database exists. In server mode the recipe also needs bd's managed Dolt server
restarted, and shared-server mode or a custom `dolt_data_dir` keep data outside
`.beads/dolt`, as 0057 notes. These are outside this change.

# Brain-spec link

[`VISION.md`](../VISION.md)
