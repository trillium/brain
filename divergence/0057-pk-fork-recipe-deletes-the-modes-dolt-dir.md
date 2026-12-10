---
id: 0057
title: the printed pk-fork recovery recipe deletes the current mode's dolt directory
isc: []
status: proposed
created: 2026-12-09
updated: 2026-12-09
commits: []
touches:
  - cmd/bd/dolt.go
  - cmd/bd/dolt_test.go
  - divergence/0057-pk-fork-recipe-deletes-the-modes-dolt-dir.md
  - divergence/README.md
upstream_rebase_notes: |
  printAncestorPKMismatchGuidance is upstream code, and upstream still
  prints `rm -rf .beads/dolt` in every mode. If upstream fixes the recipe
  itself, take its version and drop this change. The new test pins the
  directory per mode, so a rebase that brings the old line back fails it.
---

# Why

After a primary-key fork refusal (`bd dolt pull` or `push` refused with
"cannot merge because table ... has different primary keys"), bd printed a
recovery recipe whose second step was `rm -rf .beads/dolt`, then
`bd bootstrap`. In the default embedded mode the database lives in
`.beads/embeddeddolt`, so that step deleted nothing. `bd bootstrap` then
found the forked database, reported "Database already exists ... Nothing to
do", and the next pull was refused again. The recovery page
(`docs/recovery/init-safety.md#pk-fork-refused`) already names
`.beads/embeddeddolt`, with `.beads/dolt` for server mode, so the printed
recipe and the page disagreed.

# What changed

1. The recipe names `.beads/embeddeddolt` when the command runs in embedded
   mode and `.beads/dolt` otherwise, chosen by `isEmbeddedMode()` at the
   point the refusal is printed.
2. The guidance is written through `writeAncestorPKMismatchGuidance`, which
   takes the writer and the mode, so the test reads it from a buffer.
3. A test checks the delete step for each mode.

Checked end to end on disposable clones: in embedded mode the printed recipe
now deletes the database, `bd bootstrap` re-clones, `bd import` restores the
local-only issue and the next pull completes. A server-mode clone prints
`rm -rf .beads/dolt`.

# Known limit

In server mode the recipe still fails while bd's managed Dolt server runs:
the server keeps the deleted database open, so `bd bootstrap` reports
"database exists" until the server is restarted.
[0059](0059-pk-fork-recipe-restarts-the-managed-server.md) fixes this for bd's
managed server. Shared-server mode and a custom `dolt_data_dir` keep data
outside `.beads/dolt`; both are outside this change.

The diverged-history recipe (`printDivergedHistoryGuidance`) had the same
defect; [0063](0063-diverged-history-recipe-deletes-the-modes-dolt-dir.md)
fixes it.

# Brain-spec link

[`VISION.md`](../VISION.md)
